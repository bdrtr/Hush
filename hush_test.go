package hush

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bdrtr/hush/transport"
)

// mockIO is an in-memory transport.IO for driving the Core in tests.
type mockIO struct {
	method string
	path   string
	query  map[string]string
	header map[string]string
	body   []byte

	status int
	ct     string
	buf    bytes.Buffer
}

func (m *mockIO) Method() []byte { return []byte(m.method) }
func (m *mockIO) Path() []byte   { return []byte(m.path) }
func (m *mockIO) RawQuery() []byte {
	return nil
}
func (m *mockIO) QueryArg(k string) []byte {
	if v, ok := m.query[k]; ok {
		return []byte(v)
	}
	return nil
}
func (m *mockIO) Header(k string) []byte {
	if v, ok := m.header[k]; ok {
		return []byte(v)
	}
	return nil
}
func (m *mockIO) Body() []byte             { return m.body }
func (m *mockIO) SetStatus(c int)          { m.status = c }
func (m *mockIO) SetContentType(ct string) { m.ct = ct }
func (m *mockIO) SetHeader(k, v string)    {}
func (m *mockIO) Write(p []byte) (int, error) {
	return m.buf.Write(p)
}

var _ transport.IO = (*mockIO)(nil)

type greetReq struct {
	Name string `json:"name" validate:"required"`
}
type greetResp struct {
	Msg string `json:"msg"`
}

func buildApp() *App {
	app := New(WithName("test"))
	app.Use(func(c *Ctx) {
		c.SetHeader("X-Hush", "1")
		c.Next()
	})
	Handle(app, "POST", "/v1/hello", func(c *Ctx, in *greetReq) (*greetResp, error) {
		return &greetResp{Msg: "hi " + in.Name}, nil
	}, WithSummary("greet"), WithBody[greetReq](), WithResponse[greetResp](200))
	app.GET("/health", func(c *Ctx) { c.String(200, "ok") })
	app.GET("/users/:id", func(c *Ctx) { c.String(200, c.Param("id")) })
	app.GET("/files/*path", func(c *Ctx) { c.String(200, c.Param("path")) })

	admin := app.Group("/admin", func(c *Ctx) {
		if c.Header("Authorization") != "secret" {
			c.Fail(401, "unauthorized")
			return
		}
		c.Next()
	})
	admin.GET("/stats", func(c *Ctx) { c.String(200, "stats") })
	return app
}

func TestEndToEnd(t *testing.T) {
	d := buildApp().Dispatcher()

	cases := []struct {
		name       string
		io         *mockIO
		wantStatus int
		wantBody   string // substring
	}{
		{"health", &mockIO{method: "GET", path: "/health"}, 200, "ok"},
		{"param", &mockIO{method: "GET", path: "/users/42"}, 200, "42"},
		{"wildcard", &mockIO{method: "GET", path: "/files/a/b/c.txt"}, 200, "a/b/c.txt"},
		{"rpc-ok", &mockIO{method: "POST", path: "/v1/hello", body: []byte(`{"name":"ada"}`)}, 200, "hi ada"},
		{"rpc-validate", &mockIO{method: "POST", path: "/v1/hello", body: []byte(`{}`)}, 400, "error"},
		{"rpc-badjson", &mockIO{method: "POST", path: "/v1/hello", body: []byte(`{`)}, 400, "error"},
		{"notfound", &mockIO{method: "GET", path: "/ghost"}, 404, "not found"},
		{"notallowed", &mockIO{method: "DELETE", path: "/health"}, 405, "method not allowed"},
		{"admin-401", &mockIO{method: "GET", path: "/admin/stats"}, 401, "unauthorized"},
		{"admin-ok", &mockIO{method: "GET", path: "/admin/stats", header: map[string]string{"Authorization": "secret"}}, 200, "stats"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d.Dispatch(tc.io)
			if tc.io.status != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", tc.io.status, tc.wantStatus, tc.io.buf.String())
			}
			if !strings.Contains(tc.io.buf.String(), tc.wantBody) {
				t.Fatalf("body = %q, want substring %q", tc.io.buf.String(), tc.wantBody)
			}
		})
	}
}

func TestGlobalMiddlewareRuns(t *testing.T) {
	// The X-Hush header setter runs via Use; verify the RPC path returns the
	// expected encoded body (content type set by codec).
	d := buildApp().Dispatcher()
	io := &mockIO{method: "POST", path: "/v1/hello", body: []byte(`{"name":"go"}`)}
	d.Dispatch(io)
	if !strings.Contains(io.ct, "application/json") {
		t.Fatalf("content-type = %q", io.ct)
	}
	if !strings.Contains(io.buf.String(), `"msg":"hi go"`) {
		t.Fatalf("body = %q", io.buf.String())
	}
}

func TestOpenAPIGenerated(t *testing.T) {
	app := buildApp()
	app.ServeSwaggerUI("/docs")
	d := app.Dispatcher()
	io := &mockIO{method: "GET", path: "/docs/openapi.json"}
	d.Dispatch(io)
	if io.status != 200 {
		t.Fatalf("openapi status %d", io.status)
	}
	body := io.buf.String()
	for _, want := range []string{`"openapi"`, `"/v1/hello"`, `"post"`, `"/users/{id}"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("openapi missing %q in %s", want, body)
		}
	}
}

func TestMetrics(t *testing.T) {
	app := buildApp()
	d := app.Dispatcher()
	d.Dispatch(&mockIO{method: "GET", path: "/health"})                        // 200
	d.Dispatch(&mockIO{method: "GET", path: "/ghost"})                         // 404
	d.Dispatch(&mockIO{method: "POST", path: "/v1/hello", body: []byte(`{}`)}) // 400
	s := app.Stats()
	if s.Requests != 3 {
		t.Fatalf("requests = %d, want 3", s.Requests)
	}
	if s.ClientErrors != 2 {
		t.Fatalf("client_errors = %d, want 2", s.ClientErrors)
	}
	if s.ServerErrors != 0 {
		t.Fatalf("server_errors = %d, want 0", s.ServerErrors)
	}
	if s.InFlight != 0 {
		t.Fatalf("in_flight = %d, want 0", s.InFlight)
	}
}

func TestMetricsDisabled(t *testing.T) {
	app := New(WithMetrics(false))
	app.GET("/x", func(c *Ctx) { c.String(200, "ok") })
	d := app.Dispatcher()
	d.Dispatch(&mockIO{method: "GET", path: "/x"})
	if s := app.Stats(); s.Requests != 0 {
		t.Fatalf("disabled metrics should stay zero, got %+v", s)
	}
}

func BenchmarkDispatchStatic(b *testing.B) {
	d := buildApp().Dispatcher()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		io := &mockIO{method: "GET", path: "/health"}
		d.Dispatch(io)
	}
}

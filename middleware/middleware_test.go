package middleware_test

import (
	"bytes"
	"testing"

	"github.com/bdrtr/hush"
	"github.com/bdrtr/hush/middleware"
	"github.com/bdrtr/hush/transport"
)

type mio struct {
	method, path string
	reqHeaders   map[string]string
	status       int
	ct           string
	respHeaders  map[string]string
	buf          bytes.Buffer
}

func newMIO(method, path string) *mio {
	return &mio{method: method, path: path, reqHeaders: map[string]string{}, respHeaders: map[string]string{}}
}

func (m *mio) Method() []byte           { return []byte(m.method) }
func (m *mio) Path() []byte             { return []byte(m.path) }
func (m *mio) RawQuery() []byte         { return nil }
func (m *mio) QueryArg(k string) []byte { return nil }
func (m *mio) Header(k string) []byte {
	if v, ok := m.reqHeaders[k]; ok {
		return []byte(v)
	}
	return nil
}
func (m *mio) Body() []byte                { return nil }
func (m *mio) SetStatus(c int)             { m.status = c }
func (m *mio) SetContentType(ct string)    { m.ct = ct }
func (m *mio) SetHeader(k, v string)       { m.respHeaders[k] = v }
func (m *mio) Write(p []byte) (int, error) { return m.buf.Write(p) }

var _ transport.IO = (*mio)(nil)

func TestRecover(t *testing.T) {
	app := hush.New(hush.WithMetrics(false))
	app.Use(middleware.Recover())
	app.GET("/boom", func(c *hush.Ctx) { panic("kaboom") })
	d := app.Dispatcher()
	io := newMIO("GET", "/boom")
	d.Dispatch(io)
	if io.status != 500 {
		t.Fatalf("status = %d, want 500", io.status)
	}
}

func TestRequestID(t *testing.T) {
	app := hush.New(hush.WithMetrics(false))
	app.Use(middleware.RequestID())
	app.GET("/x", func(c *hush.Ctx) { c.String(200, "ok") })
	d := app.Dispatcher()

	// Generates one when absent.
	io := newMIO("GET", "/x")
	d.Dispatch(io)
	if io.respHeaders["X-Request-ID"] == "" {
		t.Fatal("expected generated X-Request-ID")
	}

	// Honours an inbound one.
	io2 := newMIO("GET", "/x")
	io2.reqHeaders["X-Request-ID"] = "abc-123"
	d.Dispatch(io2)
	if got := io2.respHeaders["X-Request-ID"]; got != "abc-123" {
		t.Fatalf("X-Request-ID = %q, want abc-123", got)
	}
}

func TestCORSPreflight(t *testing.T) {
	app := hush.New(hush.WithMetrics(false))
	app.Use(middleware.CORS(middleware.CORSConfig{}))
	app.GET("/x", func(c *hush.Ctx) { c.String(200, "ok") })
	d := app.Dispatcher()
	io := newMIO("OPTIONS", "/x")
	d.Dispatch(io)
	if io.status != 204 {
		t.Fatalf("preflight status = %d, want 204", io.status)
	}
	if io.respHeaders["Access-Control-Allow-Origin"] != "*" {
		t.Fatalf("missing CORS origin header: %v", io.respHeaders)
	}
}

func TestSecureHeaders(t *testing.T) {
	app := hush.New(hush.WithMetrics(false))
	app.Use(middleware.SecureHeaders())
	app.GET("/x", func(c *hush.Ctx) { c.String(200, "ok") })
	d := app.Dispatcher()
	io := newMIO("GET", "/x")
	d.Dispatch(io)
	if io.respHeaders["X-Content-Type-Options"] != "nosniff" {
		t.Fatal("missing nosniff header")
	}
}

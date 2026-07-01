package router

import (
	"testing"

	"github.com/bdrtr/hush/internal/ctx"
)

func noop(c *ctx.Ctx) {}

func buildTable(t testing.TB) *Table {
	b := NewBuilder()
	chain := []ctx.Handler{noop}
	b.Add(MethodGET, "/v1/bid", chain)
	b.Add(MethodGET, "/health", chain)
	b.Add(MethodGET, "/api/v1/users/list", chain)
	b.Add(MethodGET, "/users/:id", chain)
	b.Add(MethodGET, "/users/:id/posts/:pid", chain)
	b.Add(MethodGET, "/files/*path", chain)
	b.Add(MethodPOST, "/v1/bid", chain)
	return b.Freeze()
}

func TestStaticLookup(t *testing.T) {
	tbl := buildTable(t)
	c := ctx.Acquire()
	defer ctx.Release(c)
	for _, p := range []string{"/v1/bid", "/health", "/api/v1/users/list"} {
		c.ResetParams()
		if _, ok := tbl.Lookup(MethodGET, []byte(p), c); !ok {
			t.Fatalf("static %q not found", p)
		}
	}
	c.ResetParams()
	if _, ok := tbl.Lookup(MethodGET, []byte("/nope"), c); ok {
		t.Fatal("unexpected match for /nope")
	}
}

func TestParamLookup(t *testing.T) {
	tbl := buildTable(t)
	c := ctx.Acquire()
	defer ctx.Release(c)

	c.ResetParams()
	if _, ok := tbl.Lookup(MethodGET, []byte("/users/42"), c); !ok {
		t.Fatal("/users/42 not found")
	}
	if got := c.Param("id"); got != "42" {
		t.Fatalf("id = %q, want 42", got)
	}

	c.ResetParams()
	if _, ok := tbl.Lookup(MethodGET, []byte("/users/7/posts/99"), c); !ok {
		t.Fatal("/users/7/posts/99 not found")
	}
	if c.Param("id") != "7" || c.Param("pid") != "99" {
		t.Fatalf("params id=%q pid=%q", c.Param("id"), c.Param("pid"))
	}
}

func TestWildcardLookup(t *testing.T) {
	tbl := buildTable(t)
	c := ctx.Acquire()
	defer ctx.Release(c)
	c.ResetParams()
	if _, ok := tbl.Lookup(MethodGET, []byte("/files/a/b/c.txt"), c); !ok {
		t.Fatal("wildcard not found")
	}
	if got := c.Param("path"); got != "a/b/c.txt" {
		t.Fatalf("path = %q, want a/b/c.txt", got)
	}
}

func TestMethodMatrix(t *testing.T) {
	tbl := buildTable(t)
	c := ctx.Acquire()
	defer ctx.Release(c)

	// POST /v1/bid exists; GET too. DELETE does not -> HasMethodForPath true.
	c.ResetParams()
	if !tbl.HasMethodForPath(MethodDELETE, []byte("/v1/bid"), c) {
		t.Fatal("expected another method to match /v1/bid")
	}
	// No method matches /ghost.
	c.ResetParams()
	if tbl.HasMethodForPath(MethodGET, []byte("/ghost"), c) {
		t.Fatal("no method should match /ghost")
	}
}

func TestMethodOf(t *testing.T) {
	for s, want := range map[string]Method{
		"GET": MethodGET, "POST": MethodPOST, "DELETE": MethodDELETE, "PATCH": MethodPATCH,
	} {
		if m, ok := MethodOf([]byte(s)); !ok || m != want {
			t.Fatalf("MethodOf(%q) = %v,%v", s, m, ok)
		}
	}
	if _, ok := MethodOf([]byte("BREW")); ok {
		t.Fatal("BREW should be unknown")
	}
}

func TestAtomicSwap(t *testing.T) {
	r := NewRouter()
	if r.Load() == nil {
		t.Fatal("Load nil before store")
	}
	b := NewBuilder()
	b.Add(MethodGET, "/a", []ctx.Handler{noop})
	r.Store(b.Freeze())
	c := ctx.Acquire()
	defer ctx.Release(c)
	if _, ok := r.Load().Lookup(MethodGET, []byte("/a"), c); !ok {
		t.Fatal("route /a missing after swap")
	}
}

// --- Zero-allocation benchmarks (the marquee claim, matching the deck) ---

func BenchmarkStaticLookup(b *testing.B) {
	tbl := buildTable(b)
	c := ctx.Acquire()
	path := []byte("/v1/bid")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.ResetParams()
		if _, ok := tbl.Lookup(MethodGET, path, c); !ok {
			b.Fatal("miss")
		}
	}
}

func BenchmarkParamLookup(b *testing.B) {
	tbl := buildTable(b)
	c := ctx.Acquire()
	path := []byte("/users/1234567890")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.ResetParams()
		if _, ok := tbl.Lookup(MethodGET, path, c); !ok {
			b.Fatal("miss")
		}
	}
}

func BenchmarkWildcardLookup(b *testing.B) {
	tbl := buildTable(b)
	c := ctx.Acquire()
	path := []byte("/files/assets/img/logo.png")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.ResetParams()
		if _, ok := tbl.Lookup(MethodGET, path, c); !ok {
			b.Fatal("miss")
		}
	}
}

package router

import (
	"sync/atomic"

	"github.com/bdrtr/hush/internal/ctx"
)

// Router holds the current Table behind an atomic pointer. Readers do a single
// atomic load; there is no lock on the hot path. Live reloads build a new Table
// off-path and Store it.
type Router struct {
	cur atomic.Pointer[Table]
}

// NewRouter returns a Router pre-loaded with an empty Table (so Load never returns
// nil before the first Store).
func NewRouter() *Router {
	r := &Router{}
	r.cur.Store(&Table{})
	return r
}

// Load returns the current Table (single atomic load).
func (r *Router) Load() *Table { return r.cur.Load() }

// Store atomically publishes a new Table.
func (r *Router) Store(t *Table) { r.cur.Store(t) }

// Builder accumulates routes at boot and freezes them into an immutable Table in a
// single pass, so the static index and the dynamic trees are always consistent.
type Builder struct {
	staticRoutes [methodCount]map[string][]ctx.Handler
	trees        [methodCount]*node
	maxParams    int
}

// NewBuilder returns an empty Builder.
func NewBuilder() *Builder { return &Builder{} }

// Add registers a pre-merged chain for (method, pattern). Panics on duplicate
// routes, conflicting param names, misplaced wildcards, or a param count exceeding
// ctx.MaxParams — all boot-time programmer errors, surfaced loudly.
func (b *Builder) Add(m Method, pattern string, chain []ctx.Handler) {
	if int(m) >= int(methodCount) {
		panic("hush/router: invalid method")
	}
	np := countParams(pattern)
	if np > ctx.MaxParams {
		panic("hush/router: route declares more than ctx.MaxParams params: " + pattern)
	}
	if np > b.maxParams {
		b.maxParams = np
	}
	if !isDynamic(pattern) {
		if b.staticRoutes[m] == nil {
			b.staticRoutes[m] = make(map[string][]ctx.Handler)
		}
		if _, dup := b.staticRoutes[m][pattern]; dup {
			panic("hush/router: duplicate route " + pattern)
		}
		b.staticRoutes[m][pattern] = chain
		return
	}
	if b.trees[m] == nil {
		b.trees[m] = &node{}
	}
	b.trees[m].insert(pattern, chain)
}

// Freeze produces the immutable Table.
func (b *Builder) Freeze() *Table {
	t := &Table{maxParams: b.maxParams}
	for m := Method(0); m < methodCount; m++ {
		t.static[m] = buildStaticIndex(b.staticRoutes[m])
		t.trees[m] = b.trees[m]
	}
	return t
}

func isDynamic(pattern string) bool {
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == ':' || pattern[i] == '*' {
			return true
		}
	}
	return false
}

func countParams(pattern string) int {
	n := 0
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == ':' || pattern[i] == '*' {
			n++
		}
	}
	return n
}

// Package hush is an ultra-low-latency, type-safe Go microservice/RPC core.
//
//	Sessiz. Ama yıkıcı hızlı.  (Silent. But brutally fast.)
//
// A handler written against Hush runs byte-for-byte unchanged from a prefork
// fasthttp baseline up to an io_uring per-core shared-nothing runtime; climbing the
// performance ladder is a single config option, never a rewrite. The hot path is
// zero-allocation, the router is lock-free (atomic.Pointer snapshot, no RWMutex),
// and the public API is frozen: what you learn in v0 keeps working forever.
package hush

import (
	"context"
	"log"

	"github.com/bdrtr/hush/codec"
	"github.com/bdrtr/hush/internal/core"
	"github.com/bdrtr/hush/internal/ctx"
	"github.com/bdrtr/hush/internal/router"
	"github.com/bdrtr/hush/obs"
	"github.com/bdrtr/hush/transport"
	fhtransport "github.com/bdrtr/hush/transport/fasthttp"
	iouringtransport "github.com/bdrtr/hush/transport/iouring"
	percoretransport "github.com/bdrtr/hush/transport/percore"
	rawtransport "github.com/bdrtr/hush/transport/raw"
)

// Ctx is the per-request context handed to every handler. It is re-exported from
// the internal ctx package so handlers never import internals.
type Ctx = ctx.Ctx

// Handler is the erased handler form: func(*Ctx). Middleware share this type and
// drive the chain with c.Next()/c.Abort().
type Handler = ctx.Handler

// App is the Hush application: a registration surface for routes and middleware,
// plus the serving entrypoint.
type App struct {
	cfg    Config
	cdc    codec.Appender
	router *router.Router

	global  []Handler
	routes  []*routeDef
	trans   transport.Transport
	metrics *obs.Metrics

	notFoundChain   []Handler
	notAllowedChain []Handler

	openapiSpec []byte
}

// New creates an App from the given options.
func New(opts ...Option) *App {
	cfg := defaultConfig()
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.GOMEMLIMIT != "" {
		applyMemLimit(cfg.GOMEMLIMIT)
	}
	var m *obs.Metrics
	if cfg.MetricsEnabled {
		m = obs.New(cfg.MetricsShards)
	}
	return &App{
		cfg:     cfg,
		cdc:     cfg.Codec,
		router:  router.NewRouter(),
		metrics: m,
	}
}

type routeDef struct {
	method  router.Method
	pattern string
	handler Handler
	group   *Group
	info    *routeInfo
}

// Route is the handle returned by a registration call, supporting fluent metadata.
type Route struct {
	def *routeDef
}

// WithSummary sets the OpenAPI summary for this route.
func (r *Route) WithSummary(s string) *Route { r.def.info.summary = s; return r }

// WithTags adds OpenAPI tags to this route.
func (r *Route) WithTags(tags ...string) *Route {
	r.def.info.tags = append(r.def.info.tags, tags...)
	return r
}

// WithDescription sets the OpenAPI description for this route.
func (r *Route) WithDescription(d string) *Route { r.def.info.description = d; return r }

// Group is a route group sharing a path prefix and middleware.
type Group struct {
	app        *App
	prefix     string
	middleware []Handler
}

// Group creates a sub-group. Middleware given here run (after global middleware)
// for every route registered on the group.
func (a *App) Group(prefix string, mw ...Handler) *Group {
	return &Group{app: a, prefix: prefix, middleware: append([]Handler(nil), mw...)}
}

// Use appends global middleware, run for every request (including 404/405).
func (a *App) Use(mw ...Handler) { a.global = append(a.global, mw...) }

// --- Registration ---

func (a *App) register(m router.Method, pattern string, h Handler, g *Group, meta []Meta) *Route {
	ri := &routeInfo{method: m, pattern: pattern}
	for _, mt := range meta {
		if mt != nil {
			mt(ri)
		}
	}
	rd := &routeDef{method: m, pattern: pattern, handler: h, group: g, info: ri}
	a.routes = append(a.routes, rd)
	return &Route{def: rd}
}

// GET registers a GET route.
func (a *App) GET(path string, h Handler, meta ...Meta) *Route {
	return a.register(router.MethodGET, path, h, nil, meta)
}

// POST registers a POST route.
func (a *App) POST(path string, h Handler, meta ...Meta) *Route {
	return a.register(router.MethodPOST, path, h, nil, meta)
}

// PUT registers a PUT route.
func (a *App) PUT(path string, h Handler, meta ...Meta) *Route {
	return a.register(router.MethodPUT, path, h, nil, meta)
}

// DELETE registers a DELETE route.
func (a *App) DELETE(path string, h Handler, meta ...Meta) *Route {
	return a.register(router.MethodDELETE, path, h, nil, meta)
}

// PATCH registers a PATCH route.
func (a *App) PATCH(path string, h Handler, meta ...Meta) *Route {
	return a.register(router.MethodPATCH, path, h, nil, meta)
}

// HEAD registers a HEAD route.
func (a *App) HEAD(path string, h Handler, meta ...Meta) *Route {
	return a.register(router.MethodHEAD, path, h, nil, meta)
}

// OPTIONS registers an OPTIONS route.
func (a *App) OPTIONS(path string, h Handler, meta ...Meta) *Route {
	return a.register(router.MethodOPTIONS, path, h, nil, meta)
}

// Group registration methods mirror App but carry the group prefix + middleware.

func (g *Group) GET(path string, h Handler, meta ...Meta) *Route {
	return g.app.register(router.MethodGET, g.prefix+path, h, g, meta)
}
func (g *Group) POST(path string, h Handler, meta ...Meta) *Route {
	return g.app.register(router.MethodPOST, g.prefix+path, h, g, meta)
}
func (g *Group) PUT(path string, h Handler, meta ...Meta) *Route {
	return g.app.register(router.MethodPUT, g.prefix+path, h, g, meta)
}
func (g *Group) DELETE(path string, h Handler, meta ...Meta) *Route {
	return g.app.register(router.MethodDELETE, g.prefix+path, h, g, meta)
}
func (g *Group) PATCH(path string, h Handler, meta ...Meta) *Route {
	return g.app.register(router.MethodPATCH, g.prefix+path, h, g, meta)
}

// Group creates a nested sub-group.
func (g *Group) Group(prefix string, mw ...Handler) *Group {
	return &Group{
		app:        g.app,
		prefix:     g.prefix + prefix,
		middleware: append(append([]Handler(nil), g.middleware...), mw...),
	}
}

// --- Freeze + serve ---

// buildChain flattens global + group + route middleware and the leaf handler into
// one immutable slice, computed once at boot.
func (a *App) buildChain(rd *routeDef) []Handler {
	n := len(a.global) + 1
	if rd.group != nil {
		n += len(rd.group.middleware)
	}
	chain := make([]Handler, 0, n)
	chain = append(chain, a.global...)
	if rd.group != nil {
		chain = append(chain, rd.group.middleware...)
	}
	chain = append(chain, rd.handler)
	return chain
}

func (a *App) freeze() {
	b := router.NewBuilder()
	for _, rd := range a.routes {
		b.Add(rd.method, rd.pattern, a.buildChain(rd))
	}
	a.router.Store(b.Freeze())

	a.notFoundChain = append(append([]Handler{}, a.global...), defaultNotFound)
	a.notAllowedChain = append(append([]Handler{}, a.global...), defaultNotAllowed)

	a.openapiSpec = a.buildOpenAPI()
}

func defaultNotFound(c *Ctx)   { c.Fail(404, "not found") }
func defaultNotAllowed(c *Ctx) { c.Fail(405, "method not allowed") }

// selectTransport resolves the configured tier to a concrete transport, falling
// back to fasthttp for tiers not yet built in this version.
func (a *App) selectTransport() transport.Transport {
	fh := fhtransport.New(fhtransport.Options{
		Addr:         a.cfg.Addr,
		Prefork:      a.cfg.Prefork,
		MaxBodySize:  a.cfg.MaxBodySize,
		ReadTimeout:  a.cfg.ReadTimeout,
		WriteTimeout: a.cfg.WriteTimeout,
		IdleTimeout:  a.cfg.IdleTimeout,
		Concurrency:  a.cfg.Concurrency,
		Name:         a.cfg.Name,
	})
	switch a.cfg.Tier {
	case TierFastHTTP:
		return fh
	case TierNet:
		return rawtransport.New(rawtransport.Options{
			Addr:         a.cfg.Addr,
			MaxBodySize:  a.cfg.MaxBodySize,
			ReadTimeout:  a.cfg.ReadTimeout,
			WriteTimeout: a.cfg.WriteTimeout,
			IdleTimeout:  a.cfg.IdleTimeout,
			Name:         a.cfg.Name,
		})
	case TierIOUring:
		iou := iouringtransport.New(iouringtransport.Options{
			Addr:        a.cfg.Addr,
			MaxBodySize: a.cfg.MaxBodySize,
			IdleTimeout: a.cfg.IdleTimeout,
			Name:        a.cfg.Name,
		})
		if ok, reason := iou.Probe(); ok {
			return iou
		} else {
			log.Printf("hush: io_uring tier unavailable (%s); falling back to fasthttp (handlers unchanged)", reason)
			return fh
		}
	case TierPerCore:
		pc := percoretransport.New(percoretransport.Options{
			Addr:         a.cfg.Addr,
			MaxBodySize:  a.cfg.MaxBodySize,
			ReadTimeout:  a.cfg.ReadTimeout,
			WriteTimeout: a.cfg.WriteTimeout,
			IdleTimeout:  a.cfg.IdleTimeout,
			Name:         a.cfg.Name,
		})
		if ok, reason := pc.Probe(); ok {
			return pc
		} else {
			log.Printf("hush: per-core tier unavailable (%s); falling back to fasthttp (handlers unchanged)", reason)
			return fh
		}
	default:
		log.Printf("hush: transport tier %q is not built in this version; falling back to fasthttp (handlers unchanged)", a.cfg.Tier)
		return fh
	}
}

// core assembles the frozen Core from the current router + fallback chains.
func (a *App) core() *core.Core {
	return core.New(a.router, a.cdc, a.notFoundChain, a.notAllowedChain, a.metrics)
}

// Stats returns a summed snapshot of the built-in counters (zero value if metrics
// are disabled).
func (a *App) Stats() obs.Snapshot {
	if a.metrics == nil {
		return obs.Snapshot{}
	}
	return a.metrics.Snapshot()
}

// ServeMetrics registers a JSON metrics endpoint at path. Call before Run.
func (a *App) ServeMetrics(path string) {
	a.GET(path, func(c *Ctx) {
		s := a.Stats()
		buf, err := c.Codec().MarshalAppend(c.Scratch(), &s)
		if err != nil {
			c.Fail(500, "metrics encode error")
			return
		}
		c.WriteEncoded(200, c.Codec().ContentType(), buf)
	}).WithSummary("Runtime metrics").WithTags("meta")
}

// Run freezes the route table, selects the transport, and serves addr until the
// process is stopped. After Run, the API is frozen and routes are immutable except
// via an atomic Table swap (Reload).
func (a *App) Run(addr string) error {
	a.cfg.Addr = addr
	a.freeze()
	a.trans = a.selectTransport()
	co := a.core()
	if ok, reason := a.trans.Probe(); !ok {
		log.Printf("hush: transport %q unavailable (%s); this should not happen for fasthttp", a.trans.Name(), reason)
	}
	log.Printf("hush: serving %s via %q tier (prefork=%v)", addr, a.trans.Name(), a.cfg.Prefork)
	return a.trans.Serve(context.Background(), co)
}

// Dispatcher exposes the Core as a transport.Dispatcher for tests and embedding.
func (a *App) Dispatcher() transport.Dispatcher {
	a.freeze()
	return a.core()
}

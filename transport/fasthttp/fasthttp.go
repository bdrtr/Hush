// Package fasthttp implements Hush's Tier 0/1 transport: the always-available
// fasthttp baseline with an optional SO_REUSEPORT prefork. Every other tier falls
// back to this one, so it is the mandatory floor. It adapts *fasthttp.RequestCtx to
// the transport.IO seam with zero-copy views and never exposes fasthttp types past
// the boundary.
package fasthttp

import (
	"context"
	"sync"
	"time"

	fh "github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/prefork"

	"github.com/bdrtr/hush/transport"
)

// Options configures the fasthttp transport.
type Options struct {
	Addr         string
	Prefork      bool
	MaxBodySize  int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	Concurrency  int
	Name         string
}

// Transport is the fasthttp-backed serving tier.
type Transport struct {
	opts   Options
	server *fh.Server
}

// New builds a fasthttp Transport.
func New(opts Options) *Transport { return &Transport{opts: opts} }

func (t *Transport) Name() string { return "fasthttp" }

// Probe always succeeds: fasthttp is the mandatory baseline.
func (t *Transport) Probe() (bool, string) { return true, "" }

func (t *Transport) Capabilities() transport.Caps {
	return transport.Caps{Model: transport.Readiness}
}

// Serve builds the fasthttp server around d and listens. Prefork uses SO_REUSEPORT
// (one child process per core, kernel-balanced accept).
func (t *Transport) Serve(ctx context.Context, d transport.Dispatcher) error {
	handler := func(rc *fh.RequestCtx) {
		io := acquireIO(rc)
		d.Dispatch(io)
		releaseIO(io)
	}
	t.server = &fh.Server{
		Handler:               handler,
		Name:                  t.opts.Name,
		MaxRequestBodySize:    t.opts.MaxBodySize,
		ReadTimeout:           t.opts.ReadTimeout,
		WriteTimeout:          t.opts.WriteTimeout,
		IdleTimeout:           t.opts.IdleTimeout,
		Concurrency:           t.opts.Concurrency,
		NoDefaultServerHeader: true,
		TCPKeepalive:          true,
	}

	go func() {
		<-ctx.Done()
		_ = t.server.Shutdown()
	}()

	if t.opts.Prefork {
		pf := prefork.New(t.server)
		return pf.ListenAndServe(t.opts.Addr)
	}
	return t.server.ListenAndServe(t.opts.Addr)
}

func (t *Transport) Shutdown(ctx context.Context) error {
	if t.server == nil {
		return nil
	}
	return t.server.Shutdown()
}

// --- IO adapter over *fasthttp.RequestCtx (pooled, zero-copy views) ---

type ioAdapter struct {
	rc *fh.RequestCtx
}

var ioPool = sync.Pool{New: func() any { return &ioAdapter{} }}

func acquireIO(rc *fh.RequestCtx) *ioAdapter {
	a := ioPool.Get().(*ioAdapter)
	a.rc = rc
	return a
}

func releaseIO(a *ioAdapter) {
	a.rc = nil
	ioPool.Put(a)
}

func (a *ioAdapter) Method() []byte           { return a.rc.Method() }
func (a *ioAdapter) Path() []byte             { return a.rc.Path() }
func (a *ioAdapter) RawQuery() []byte         { return a.rc.URI().QueryString() }
func (a *ioAdapter) QueryArg(k string) []byte { return a.rc.QueryArgs().Peek(k) }
func (a *ioAdapter) Header(k string) []byte   { return a.rc.Request.Header.Peek(k) }
func (a *ioAdapter) Body() []byte             { return a.rc.Request.Body() }

func (a *ioAdapter) SetStatus(code int)       { a.rc.SetStatusCode(code) }
func (a *ioAdapter) SetContentType(ct string) { a.rc.SetContentType(ct) }
func (a *ioAdapter) SetHeader(k, v string)    { a.rc.Response.Header.Set(k, v) }
func (a *ioAdapter) Write(p []byte) (int, error) {
	return a.rc.Write(p)
}

// compile-time check.
var _ transport.IO = (*ioAdapter)(nil)
var _ transport.Transport = (*Transport)(nil)

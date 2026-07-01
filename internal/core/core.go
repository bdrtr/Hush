// Package core bundles the frozen routing snapshot, the response codec and the
// fallback chains into the single object every transport tier drives. It is the
// Dispatcher side of the transport seam: it knows how to route a request and write
// a response, and nothing about sockets.
package core

import (
	"github.com/bdrtr/hush/codec"
	"github.com/bdrtr/hush/internal/ctx"
	"github.com/bdrtr/hush/internal/router"
	"github.com/bdrtr/hush/obs"
	"github.com/bdrtr/hush/transport"
)

// Core is the frozen request engine shared, unchanged, by every transport tier.
type Core struct {
	router     *router.Router
	cdc        codec.Appender
	notFound   []ctx.Handler
	notAllowed []ctx.Handler
	metrics    *obs.Metrics // nil disables metrics (zero hot-path cost)
}

// New builds a Core. notFound / notAllowed are pre-merged fallback chains. metrics
// may be nil to opt out of counter overhead entirely.
func New(r *router.Router, cdc codec.Appender, notFound, notAllowed []ctx.Handler, metrics *obs.Metrics) *Core {
	return &Core{router: r, cdc: cdc, notFound: notFound, notAllowed: notAllowed, metrics: metrics}
}

// Router exposes the underlying Router for live-reload (atomic Table swap).
func (co *Core) Router() *router.Router { return co.router }

// Dispatch implements transport.IO -> routed handler chain. This is the per-request
// hot path, identical across all tiers.
func (co *Core) Dispatch(io transport.IO) {
	if co.metrics != nil {
		b := co.metrics.Block(0)
		b.Requests.Add(1)
		b.InFlight.Add(1)
	}

	c := ctx.Acquire()
	c.Begin(io, co.cdc)

	t := co.router.Load()
	path := io.Path()

	m, methodKnown := router.MethodOf(io.Method())
	var chain []ctx.Handler
	found := false
	if methodKnown {
		chain, found = t.Lookup(m, path, c)
	}
	if !found {
		c.ResetParams()
		if methodKnown && t.HasMethodForPath(m, path, c) {
			c.ResetParams()
			chain = co.notAllowed
		} else {
			c.ResetParams()
			chain = co.notFound
		}
	}

	c.SetChain(chain)
	c.Run()

	if co.metrics != nil {
		b := co.metrics.Block(0)
		switch st := c.Status(); {
		case st >= 500:
			b.ServerErrors.Add(1)
		case st >= 400:
			b.ClientErrors.Add(1)
		}
		b.InFlight.Add(-1)
	}

	ctx.Release(c)
}

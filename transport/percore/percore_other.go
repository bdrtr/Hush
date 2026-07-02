//go:build !linux

// Package percore's non-Linux stub: sched_setaffinity is Linux-specific, so other
// platforms get a transport that fails Probe/Serve and the app falls back to
// fasthttp. Keeps `go build` green cross-platform.
package percore

import (
	"context"
	"errors"
	"time"

	"github.com/bdrtr/hush/transport"
)

// Options mirrors the Linux build's options.
type Options struct {
	Addr         string
	Cores        []int
	MaxBodySize  int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	Name         string
}

// Transport is the no-op per-core transport on non-Linux platforms.
type Transport struct{ opts Options }

// New builds a stub Transport.
func New(opts Options) *Transport { return &Transport{opts: opts} }

func (t *Transport) Name() string                       { return "percore" }
func (t *Transport) Probe() (bool, string)              { return false, "per-core pinning is Linux-only" }
func (t *Transport) Capabilities() transport.Caps       { return transport.Caps{} }
func (t *Transport) Addr() string                       { return "" }
func (t *Transport) Shutdown(ctx context.Context) error { return nil }
func (t *Transport) Serve(context.Context, transport.Dispatcher) error {
	return errors.New("percore: unsupported on this platform")
}

var _ transport.Transport = (*Transport)(nil)

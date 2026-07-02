//go:build !linux

// Package iouring's non-Linux stub: io_uring exists only on Linux, so every other
// platform gets a transport that fails Probe and Serve, letting the app fall back
// to fasthttp. This keeps `go build` green cross-platform.
package iouring

import (
	"context"
	"errors"
	"time"

	"github.com/bdrtr/hush/transport"
)

// Options mirrors the Linux build's options.
type Options struct {
	Addr        string
	Entries     int
	MaxBodySize int
	IdleTimeout time.Duration
	Name        string
}

// Transport is the no-op io_uring transport on non-Linux platforms.
type Transport struct{ opts Options }

// New builds a stub Transport.
func New(opts Options) *Transport { return &Transport{opts: opts} }

func (t *Transport) Name() string                       { return "iouring" }
func (t *Transport) Probe() (bool, string)              { return false, "io_uring is Linux-only" }
func (t *Transport) Capabilities() transport.Caps       { return transport.Caps{} }
func (t *Transport) Addr() string                       { return "" }
func (t *Transport) Shutdown(ctx context.Context) error { return nil }
func (t *Transport) Serve(context.Context, transport.Dispatcher) error {
	return errors.New("iouring: unsupported on this platform")
}

// Available reports io_uring availability (never, off Linux).
func Available(entries int) (bool, string) { return false, "io_uring is Linux-only" }

var _ transport.Transport = (*Transport)(nil)

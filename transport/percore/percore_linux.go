//go:build linux

// Package percore is Hush's experimental per-core tier (Tier 2b): one SO_REUSEPORT
// listener per core, each drained by an accept loop pinned to that core with
// runtime.LockOSThread + sched_setaffinity, so the kernel load-balances accepts and
// each acceptor stays on its core's run queue.
//
// HONEST SCOPE: this is per-core ACCEPT SHARDING, not strict shared-nothing. Go's
// scheduler migrates the per-connection worker goroutines (go raw.ServeConn) across
// Ps regardless of the acceptor's affinity (golang#59410), so only the acceptors are
// pinned. True thread-per-core would require an on-thread event loop (no
// goroutine-per-conn). It is never the default, is benchmark-gated, and only earns a
// promotion if it beats a tuned baseline on p99.9 (see bench/README.md). Prefork
// (separate processes) remains the stronger shared-nothing option in Go.
package percore

import (
	"context"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/bdrtr/hush/transport"
	"github.com/bdrtr/hush/transport/raw"
)

// Options configures the per-core transport.
type Options struct {
	Addr         string
	Cores        []int // CPUs to pin acceptors to; empty => 0..GOMAXPROCS-1
	MaxBodySize  int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	Name         string
}

// Transport is the per-core SO_REUSEPORT serving tier.
type Transport struct {
	opts      Options
	mu        sync.Mutex
	listeners []net.Listener
	boundAddr atomic.Value // string
	wg        sync.WaitGroup
	closed    atomic.Bool
}

// New builds a per-core Transport.
func New(opts Options) *Transport { return &Transport{opts: opts} }

func (t *Transport) Name() string { return "percore" }

// Probe always succeeds on Linux (SO_REUSEPORT is universally available).
func (t *Transport) Probe() (bool, string) { return true, "" }

func (t *Transport) Capabilities() transport.Caps {
	return transport.Caps{Model: transport.Readiness}
}

// Addr returns the bound listen address once Serve has bound it.
func (t *Transport) Addr() string {
	if v, ok := t.boundAddr.Load().(string); ok {
		return v
	}
	return ""
}

// listen opens a SO_REUSEPORT TCP listener (option set before bind via Control).
func (t *Transport) listen(addr string) (net.Listener, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) {
				serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
			}); err != nil {
				return err
			}
			return serr
		},
	}
	return lc.Listen(context.Background(), "tcp", addr)
}

// Serve binds one SO_REUSEPORT listener per core and runs a pinned accept loop for
// each, until ctx is cancelled.
func (t *Transport) Serve(ctx context.Context, d transport.Dispatcher) error {
	cores := t.opts.Cores
	if len(cores) == 0 {
		n := runtime.GOMAXPROCS(0)
		cores = make([]int, n)
		for i := range cores {
			cores[i] = i
		}
	}

	// Bind the first listener to resolve the (possibly ephemeral) port; the rest
	// must reuse that exact port for SO_REUSEPORT to load-balance across them.
	first, err := t.listen(t.opts.Addr)
	if err != nil {
		return err
	}
	resolved := first.Addr().String()
	t.boundAddr.Store(resolved)
	t.mu.Lock()
	t.listeners = append(t.listeners, first)
	t.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = t.Shutdown(context.Background())
	}()

	connOpts := raw.ConnOptions{
		MaxBodySize:  t.opts.MaxBodySize,
		ReadTimeout:  t.opts.ReadTimeout,
		WriteTimeout: t.opts.WriteTimeout,
		IdleTimeout:  t.opts.IdleTimeout,
		Name:         t.opts.Name,
	}

	for idx, core := range cores {
		ln := first
		if idx > 0 {
			l, err := t.listen(resolved)
			if err != nil {
				continue // one core short is survivable
			}
			t.mu.Lock()
			t.listeners = append(t.listeners, l)
			t.mu.Unlock()
			ln = l
		}
		t.wg.Add(1)
		go t.acceptLoop(ln, d, core, connOpts)
	}

	t.wg.Wait()
	return nil
}

func (t *Transport) acceptLoop(ln net.Listener, d transport.Dispatcher, core int, o raw.ConnOptions) {
	defer t.wg.Done()

	// Pin this goroutine's OS thread to the core. Best-effort: affinity failures
	// (containers, restricted cpusets) must not stop serving.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var set unix.CPUSet
	set.Zero()
	set.Set(core)
	_ = unix.SchedSetaffinity(0, &set)

	for {
		conn, err := ln.Accept()
		if err != nil {
			return // listener closed on shutdown
		}
		go raw.ServeConn(conn, d, o) // worker migrates (see package doc)
	}
}

// Shutdown closes all listeners and waits for acceptors.
func (t *Transport) Shutdown(ctx context.Context) error {
	if !t.closed.CompareAndSwap(false, true) {
		return nil
	}
	t.mu.Lock()
	lns := t.listeners
	t.mu.Unlock()
	for _, ln := range lns {
		_ = ln.Close()
	}
	done := make(chan struct{})
	go func() { t.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var _ transport.Transport = (*Transport)(nil)

//go:build linux

// Package iouring is Hush's experimental io_uring proactor transport (Tier 2a). It
// is kernel-probed and always falls back to fasthttp when io_uring is unavailable
// or disabled by policy.
//
// PROTOTYPE SCOPE: this first cut proves the seam accommodates a proactor and that
// io_uring serves real HTTP on the host kernel. It uses the plan's single-owner
// submit/reap model — ONE reaper goroutine drains completions and routes each to
// its waiter by user_data, while submissions are serialized under a small lock —
// but keeps the existing raw.ServeConn loop, waiting on each completion
// synchronously ("proactor behind a blocking Read"). Because there is no read
// deadline yet, it serves one request per connection (ForceClose). The headline
// optimizations — multishot accept/recv, IORING_REGISTER_BUFFERS arenas, SQPOLL —
// layer on top and are benchmark-gated; none is a default.
package iouring

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/godzie44/go-uring/uring"

	"github.com/bdrtr/hush/transport"
	"github.com/bdrtr/hush/transport/raw"
)

// Options configures the io_uring transport.
type Options struct {
	Addr        string
	Entries     int
	MaxBodySize int
	IdleTimeout time.Duration // per-read timeout via linked io_uring timeout (enables keep-alive)
	Name        string
}

// Transport is the io_uring-backed serving tier.
type Transport struct {
	opts      Options
	rg        *ring
	ln        net.Listener
	lf        *os.File
	boundAddr atomic.Value // string
	closed    atomic.Bool
}

// New builds an io_uring Transport.
func New(opts Options) *Transport {
	if opts.Entries <= 0 {
		opts.Entries = 2048
	}
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = 30 * time.Second
	}
	return &Transport{opts: opts}
}

func (t *Transport) Name() string { return "iouring" }

func (t *Transport) Capabilities() transport.Caps {
	return transport.Caps{Model: transport.Proactor, RegBuffers: true}
}

// Available reports whether io_uring can be used here: not disabled by sysctl and a
// ring can actually be created.
func Available(entries int) (bool, string) {
	if b, err := os.ReadFile("/proc/sys/kernel/io_uring_disabled"); err == nil {
		if strings.TrimSpace(string(b)) == "2" {
			return false, "kernel.io_uring_disabled=2 (fully disabled)"
		}
	}
	if entries < 8 {
		entries = 8
	}
	r, err := uring.New(uint32(entries))
	if err != nil {
		return false, "io_uring_setup failed: " + err.Error()
	}
	_ = r.Close()
	return true, ""
}

func (t *Transport) Probe() (bool, string) { return Available(t.opts.Entries) }

// Addr returns the bound listen address once Serve has bound it ("" before then).
func (t *Transport) Addr() string {
	if v, ok := t.boundAddr.Load().(string); ok {
		return v
	}
	return ""
}

// Serve binds the address and runs the io_uring accept loop until ctx is cancelled.
func (t *Transport) Serve(ctx context.Context, d transport.Dispatcher) error {
	if ok, reason := t.Probe(); !ok {
		return fmt.Errorf("iouring unavailable: %s", reason)
	}
	rg, err := newRing(uint32(t.opts.Entries))
	if err != nil {
		return err
	}
	t.rg = rg

	ln, err := net.Listen("tcp", t.opts.Addr)
	if err != nil {
		_ = rg.close()
		return err
	}
	tln, ok := ln.(*net.TCPListener)
	if !ok {
		_ = ln.Close()
		_ = rg.close()
		return errors.New("iouring: expected *net.TCPListener")
	}
	lf, err := tln.File() // dup'd fd in blocking mode — io_uring works on it
	if err != nil {
		_ = ln.Close()
		_ = rg.close()
		return err
	}
	t.ln = ln
	t.lf = lf
	t.boundAddr.Store(ln.Addr().String())
	lfd := uintptr(lf.Fd())

	go func() {
		<-ctx.Done()
		_ = t.Shutdown(context.Background())
	}()

	// Keep-alive is safe now: each read is submitted with a linked io_uring timeout,
	// so an idle connection's Recv is cancelled instead of blocking a goroutine forever.
	connOpts := raw.ConnOptions{
		MaxBodySize: t.opts.MaxBodySize,
		Name:        t.opts.Name,
	}

	for {
		res, err := rg.submit(uring.Accept(lfd, 0))
		if err != nil {
			if t.closed.Load() {
				return nil
			}
			continue // transient accept error
		}
		go raw.ServeConn(&conn{rg: rg, fd: uintptr(res), readTimeout: t.opts.IdleTimeout}, d, connOpts)
	}
}

// Shutdown closes the listener and ring.
func (t *Transport) Shutdown(ctx context.Context) error {
	if !t.closed.CompareAndSwap(false, true) {
		return nil
	}
	if t.ln != nil {
		_ = t.ln.Close()
	}
	if t.lf != nil {
		_ = t.lf.Close()
	}
	if t.rg != nil {
		_ = t.rg.close()
	}
	return nil
}

// --- single-owner submit/reap ring ---

var errRingClosed = errors.New("iouring: ring closed")

type ring struct {
	r       *uring.Ring
	mu      sync.Mutex // serializes QueueSQE + Submit
	seq     atomic.Uint64
	waiters sync.Map // userData -> chan int32
	done    chan struct{}
	closeMu sync.Once
	closed  atomic.Bool
}

func newRing(entries uint32) (*ring, error) {
	r, err := uring.New(entries)
	if err != nil {
		return nil, err
	}
	rg := &ring{r: r, done: make(chan struct{})}
	go rg.reap()
	return rg, nil
}

// submit queues one op, submits it, and blocks until its completion, returning the
// op's result (bytes / fd) or the negative-errno translated to a Go error.
func (rg *ring) submit(op uring.Operation) (int32, error) {
	if rg.closed.Load() {
		return 0, errRingClosed
	}
	ud := rg.seq.Add(1)
	ch := make(chan int32, 1)
	rg.waiters.Store(ud, ch)

	rg.mu.Lock()
	err := rg.r.QueueSQE(op, 0, ud)
	if err == nil {
		_, err = rg.r.Submit()
	}
	rg.mu.Unlock()
	if err != nil {
		rg.waiters.Delete(ud)
		return 0, err
	}

	select {
	case res := <-ch:
		if res < 0 {
			return res, syscall.Errno(-res)
		}
		return res, nil
	case <-rg.done:
		rg.waiters.Delete(ud)
		return 0, errRingClosed
	}
}

// recv submits a Recv linked to a timeout: if no data arrives within timeout the
// kernel cancels the Recv (-ECANCELED), so an idle keep-alive read never blocks a
// goroutine forever. timeout <= 0 falls back to an untimed Recv.
func (rg *ring) recv(fd uintptr, p []byte, timeout time.Duration) (int32, error) {
	if timeout <= 0 {
		return rg.submit(uring.Recv(fd, p, 0))
	}
	if rg.closed.Load() {
		return 0, errRingClosed
	}
	udOp := rg.seq.Add(1)
	udTo := rg.seq.Add(1)
	chOp := make(chan int32, 1)
	chTo := make(chan int32, 1) // reaper delivers here (buffered size 1); we never read it
	rg.waiters.Store(udOp, chOp)
	rg.waiters.Store(udTo, chTo)

	rg.mu.Lock()
	err := rg.r.QueueSQE(uring.Recv(fd, p, 0), uring.SqeIOLinkFlag, udOp)
	if err == nil {
		err = rg.r.QueueSQE(uring.LinkTimeout(timeout), 0, udTo)
	}
	if err == nil {
		_, err = rg.r.Submit()
	}
	rg.mu.Unlock()
	if err != nil {
		rg.waiters.Delete(udOp)
		rg.waiters.Delete(udTo)
		return 0, err
	}

	select {
	case res := <-chOp:
		if res < 0 {
			return res, syscall.Errno(-res) // -ECANCELED on idle timeout -> drop conn
		}
		return res, nil
	case <-rg.done:
		return 0, errRingClosed
	}
}

// reap is the single owner of the completion queue: it drains CQEs and hands each
// result to its waiter keyed by user_data.
func (rg *ring) reap() {
	batch := make([]*uring.CQEvent, 256)
	for {
		if _, err := rg.r.WaitCQEvents(1); err != nil {
			if rg.closed.Load() {
				return
			}
			if errors.Is(err, syscall.EINTR) || errors.Is(err, syscall.EAGAIN) {
				continue
			}
			return
		}
		n := rg.r.PeekCQEventBatch(batch)
		for i := 0; i < n; i++ {
			cqe := batch[i]
			if chAny, ok := rg.waiters.LoadAndDelete(cqe.UserData); ok {
				chAny.(chan int32) <- cqe.Res
			}
		}
		if n > 0 {
			rg.r.AdvanceCQ(uint32(n))
		}
	}
}

func (rg *ring) close() error {
	if !rg.closed.CompareAndSwap(false, true) {
		return nil
	}
	rg.closeMu.Do(func() { close(rg.done) }) // unblock any waiter stuck in submit
	return rg.r.Close()
}

// --- io_uring-backed net.Conn (synchronous completion; raw.ServeConn drives reads
// and writes serially, so at most one op is outstanding per conn) ---

type conn struct {
	rg          *ring
	fd          uintptr
	readTimeout time.Duration
}

func (c *conn) Read(p []byte) (int, error) {
	res, err := c.rg.recv(c.fd, p, c.readTimeout)
	if err != nil {
		return 0, err
	}
	if res == 0 {
		return 0, io.EOF
	}
	return int(res), nil
}

func (c *conn) Write(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		res, err := c.rg.submit(uring.Send(c.fd, p[written:], 0))
		if err != nil {
			return written, err
		}
		if res <= 0 {
			return written, io.ErrShortWrite
		}
		written += int(res)
	}
	return written, nil
}

func (c *conn) Close() error {
	_, _ = c.rg.submit(uring.Close(c.fd))
	return nil
}

type uringAddr struct{}

func (uringAddr) Network() string { return "tcp" }
func (uringAddr) String() string  { return "io_uring" }

func (c *conn) LocalAddr() net.Addr                { return uringAddr{} }
func (c *conn) RemoteAddr() net.Addr               { return uringAddr{} }
func (c *conn) SetDeadline(t time.Time) error      { return nil }
func (c *conn) SetReadDeadline(t time.Time) error  { return nil }
func (c *conn) SetWriteDeadline(t time.Time) error { return nil }

var (
	_ net.Conn            = (*conn)(nil)
	_ transport.Transport = (*Transport)(nil)
)

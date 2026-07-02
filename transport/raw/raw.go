// Package raw is Hush's portable raw-socket HTTP/1 transport. Unlike the fasthttp
// tier (which owns its own accept loop), this tier owns the connection lifecycle
// itself — accept, read, dispatch, write, keep-alive — while reusing fasthttp's
// hardened, zero-alloc HTTP/1 parser and serializer for the wire format.
//
// It exists for two reasons:
//   - it is a real second backend behind the identical transport.IO seam, proving
//     that a handler runs unchanged when the transport swaps (TierNet vs TierFastHTTP);
//   - it is the substrate the io_uring tier builds on. The io_uring tier keeps this
//     exact serve loop and only replaces net.Conn's Read/Write with ring operations,
//     so the parser, dispatcher, and IO adapter are shared and already battle-tested
//     here on plain sockets.
package raw

import (
	"bufio"
	"context"
	"errors"
	"net"
	"sync"
	"time"

	fh "github.com/valyala/fasthttp"

	"github.com/bdrtr/hush/transport"
)

// Options configures the raw transport.
type Options struct {
	Addr         string
	MaxBodySize  int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	Name         string
}

// Transport is the stdlib-net raw HTTP/1 serving tier.
type Transport struct {
	opts Options
	ln   net.Listener
	wg   sync.WaitGroup
}

// New builds a raw Transport.
func New(opts Options) *Transport { return &Transport{opts: opts} }

func (t *Transport) Name() string { return "net" }

// Probe always succeeds: stdlib net is universally available.
func (t *Transport) Probe() (bool, string) { return true, "" }

func (t *Transport) Capabilities() transport.Caps {
	return transport.Caps{Model: transport.Readiness}
}

// Serve listens on the configured address and serves until ctx is cancelled.
func (t *Transport) Serve(ctx context.Context, d transport.Dispatcher) error {
	ln, err := net.Listen("tcp", t.opts.Addr)
	if err != nil {
		return err
	}
	return t.serveListener(ctx, d, ln)
}

// serveListener runs the accept loop over ln. Split out so tests can drive a
// listener bound to an ephemeral port.
func (t *Transport) serveListener(ctx context.Context, d transport.Dispatcher, ln net.Listener) error {
	t.ln = ln
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				t.wg.Wait()
				return nil
			}
			return err
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			t.serveConn(conn, d)
		}()
	}
}

// Shutdown closes the listener and waits for in-flight connections.
func (t *Transport) Shutdown(ctx context.Context) error {
	if t.ln != nil {
		_ = t.ln.Close()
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

var (
	brPool = sync.Pool{New: func() any { return bufio.NewReaderSize(nil, 8192) }}
	bwPool = sync.Pool{New: func() any { return bufio.NewWriterSize(nil, 8192) }}
)

// ConnOptions configures ServeConn.
type ConnOptions struct {
	MaxBodySize  int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	Name         string
	// ForceClose serves exactly one request per connection, then closes it. The
	// io_uring prototype sets this because it has no read deadline yet and would
	// otherwise block forever on an idle keep-alive read.
	ForceClose bool
}

func (t *Transport) connOptions() ConnOptions {
	return ConnOptions{
		MaxBodySize:  t.opts.MaxBodySize,
		ReadTimeout:  t.opts.ReadTimeout,
		WriteTimeout: t.opts.WriteTimeout,
		IdleTimeout:  t.opts.IdleTimeout,
		Name:         t.opts.Name,
	}
}

func (t *Transport) serveConn(conn net.Conn, d transport.Dispatcher) {
	ServeConn(conn, d, t.connOptions())
}

// ServeConn runs the HTTP/1 keep-alive request loop over a single connection,
// reusing fasthttp's parser/serializer and dispatching to d. It is exported so
// alternate transports (io_uring) can drive their own connections through the same
// battle-tested loop, swapping only how bytes move on and off the socket.
func ServeConn(conn net.Conn, d transport.Dispatcher, o ConnOptions) {
	defer conn.Close()

	br := brPool.Get().(*bufio.Reader)
	bw := bwPool.Get().(*bufio.Writer)
	br.Reset(conn)
	bw.Reset(conn)
	defer func() {
		br.Reset(nil)
		bw.Reset(nil)
		brPool.Put(br)
		bwPool.Put(bw)
	}()

	for {
		if o.IdleTimeout > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(o.IdleTimeout))
		}

		req := fh.AcquireRequest()
		var err error
		if o.MaxBodySize > 0 {
			err = req.ReadLimitBody(br, o.MaxBodySize)
		} else {
			err = req.Read(br)
		}
		if err != nil {
			fh.ReleaseRequest(req)
			return // client closed, timeout, or malformed — drop the connection
		}

		resp := fh.AcquireResponse()
		io := acquireIO(req, resp)
		d.Dispatch(io)
		releaseIO(io)

		keepAlive := !req.Header.ConnectionClose() && !o.ForceClose
		if o.Name != "" {
			resp.Header.SetServer(o.Name)
		}
		if !keepAlive {
			resp.Header.SetConnectionClose()
		}

		if o.WriteTimeout > 0 {
			_ = conn.SetWriteDeadline(time.Now().Add(o.WriteTimeout))
		}
		werr := resp.Write(bw)
		if werr == nil {
			werr = bw.Flush()
		}

		fh.ReleaseResponse(resp)
		fh.ReleaseRequest(req)

		if werr != nil || !keepAlive {
			return
		}
	}
}

// --- IO adapter over fasthttp.Request/Response (pooled, zero-copy views) ---

type rawIO struct {
	req  *fh.Request
	resp *fh.Response
}

var ioPool = sync.Pool{New: func() any { return &rawIO{} }}

func acquireIO(req *fh.Request, resp *fh.Response) *rawIO {
	a := ioPool.Get().(*rawIO)
	a.req = req
	a.resp = resp
	return a
}

func releaseIO(a *rawIO) {
	a.req = nil
	a.resp = nil
	ioPool.Put(a)
}

func (a *rawIO) Method() []byte           { return a.req.Header.Method() }
func (a *rawIO) Path() []byte             { return a.req.URI().Path() }
func (a *rawIO) RawQuery() []byte         { return a.req.URI().QueryString() }
func (a *rawIO) QueryArg(k string) []byte { return a.req.URI().QueryArgs().Peek(k) }
func (a *rawIO) Header(k string) []byte   { return a.req.Header.Peek(k) }
func (a *rawIO) Body() []byte             { return a.req.Body() }

func (a *rawIO) SetStatus(code int)       { a.resp.SetStatusCode(code) }
func (a *rawIO) SetContentType(ct string) { a.resp.Header.SetContentType(ct) }
func (a *rawIO) SetHeader(k, v string)    { a.resp.Header.Set(k, v) }
func (a *rawIO) Write(p []byte) (int, error) {
	a.resp.AppendBody(p)
	return len(p), nil
}

var (
	_ transport.IO        = (*rawIO)(nil)
	_ transport.Transport = (*Transport)(nil)
)

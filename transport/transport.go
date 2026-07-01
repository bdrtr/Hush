// Package transport defines the pluggable serving backends of Hush and the thin
// boundary the frozen Core presents to them. It is a LEAF package: it imports
// nothing from the rest of Hush, which is what lets every other package depend on
// it without an import cycle.
//
// The whole "climb the performance ladder without touching your handler" promise
// lives here. A Transport (fasthttp / gnet / io_uring / per-core) is selected by
// one config option and handed the SAME Dispatcher (the Core). It knows how to get
// bytes off a socket; it knows nothing about routing. The Core knows how to route;
// it knows nothing about sockets. They meet at exactly two interfaces: IO (per
// request) and Dispatcher (per core).
package transport

import "context"

// Model distinguishes readiness-based transports (epoll: you perform the read/
// write) from proactor transports (io_uring: the kernel already performed it and
// posts a completion). The hot path never branches on this; only buffer-lifetime
// handling does.
type Model uint8

const (
	// Readiness is the epoll model: fasthttp, gnet, the Go runtime netpoller.
	Readiness Model = iota
	// Proactor is the io_uring model: the kernel reads into a registered buffer
	// before the completion is delivered.
	Proactor
)

// Caps advertises what a transport can do so the Core and lints can adapt.
type Caps struct {
	Model        Model
	NoBlocking   bool // event-loop tiers: a handler must never block the reactor
	RegBuffers   bool // registered fixed-buffer arena available (io_uring)
	ZeroCopySend bool
}

// IO is the per-request boundary a transport presents to the Core: zero-copy
// request views in, response out. Every []byte returned here is a view into a
// reused buffer and is valid only for the duration of the Dispatch call — see
// unsafex's lifetime contract.
type IO interface {
	// Request accessors (read side). All return no-copy views.
	Method() []byte
	Path() []byte // path only, query stripped
	RawQuery() []byte
	QueryArg(key string) []byte
	Header(key string) []byte
	Body() []byte

	// Response accessors (write side).
	SetStatus(code int)
	SetContentType(ct string)
	SetHeader(key, value string)
	Write(p []byte) (int, error)
}

// Dispatcher is implemented by the frozen Core. A transport calls Dispatch once
// per ready request; Dispatch runs router + middleware chain + handler and writes
// the response through the same IO.
type Dispatcher interface {
	Dispatch(io IO)
}

// Transport is a pluggable serving backend. Selected by one config option; the
// Dispatcher it serves is byte-identical across all tiers.
type Transport interface {
	// Name identifies the tier ("fasthttp", "iouring", ...).
	Name() string
	// Probe reports whether this transport can run in the current environment
	// (kernel version, sysctls, seccomp policy). A false result triggers a
	// graceful fallback to the fasthttp baseline.
	Probe() (ok bool, reason string)
	// Capabilities describes the transport's I/O model and constraints.
	Capabilities() Caps
	// Serve accepts connections and drives Dispatcher until ctx is cancelled.
	Serve(ctx context.Context, d Dispatcher) error
	// Shutdown gracefully drains in-flight requests.
	Shutdown(ctx context.Context) error
}

// --- Raw-socket seam (used by the gnet / io_uring / per-core tiers in v2) ---
// Defined here so the architecture is present from day one; the fasthttp baseline
// does not use them because fasthttp owns its own sockets and parser.

// Listener is a per-core accept source, shareable across prefork children via
// SO_REUSEPORT.
type Listener interface {
	Accept() (Conn, error)
	Close() error
}

// Conn models the readiness-vs-proactor split at the type level. On a readiness
// transport you call ReadFrame yourself; on a proactor transport the kernel has
// already filled RegisteredBuf before the handler runs, so the handler must never
// hand the kernel a GC-movable slice — which makes proactor use-after-free
// structurally impossible.
type Conn interface {
	ReadFrame(buf []byte) (int, error)
	WriteFrame(b []byte) (int, error)
	// RegisteredBuf returns the kernel-pinned zero-copy buffer on a proactor
	// transport (pinned=true); on a readiness transport it returns (nil, false).
	RegisteredBuf() (buf []byte, pinned bool)
	Close() error
}

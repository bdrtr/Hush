// Package ctx holds Hush's pooled per-request Context. It is imported by the
// router (which writes path params into it) and the core (which drives it), and
// re-exported from the root hush package as *hush.Ctx. It depends only on the leaf
// packages transport, codec and unsafex, so it introduces no import cycle.
package ctx

import (
	"strconv"
	"sync"

	"github.com/bdrtr/hush/codec"
	"github.com/bdrtr/hush/transport"
	"github.com/bdrtr/hush/unsafex"
)

// MaxParams is the compile-time capacity of the inline param array. The router
// panics at registration if a route declares more than this, so overflow is
// structurally impossible on the hot path (no bounds surprise, no heap spill).
const MaxParams = 32

// Param is a single captured path parameter. Key/Value are no-copy views into the
// request buffer — valid only for the request lifetime.
type Param struct {
	Key   string
	Value string
}

// Handler is the internal, fully-erased handler form stored in a route's
// pre-merged chain. The generic Handle[In,Out] surface compiles down to one of
// these.
type Handler func(*Ctx)

type slot struct {
	key string
	val any
}

// Ctx is the per-request context. It is acquired from a pool, driven once through
// the middleware chain, and released. Everything on it is either inline (params,
// slots) or a reused buffer (wbuf) — nothing is allocated per request on the happy
// path once warmed.
type Ctx struct {
	io  transport.IO
	cdc codec.Appender

	params     [MaxParams]Param
	paramCount uint8

	chain   []Handler
	index   int16
	aborted bool
	status  int

	wbuf  []byte
	slots [8]slot
	nslot uint8
}

var pool = sync.Pool{
	New: func() any {
		return &Ctx{wbuf: make([]byte, 0, 512)}
	},
}

// Acquire returns a reset Ctx from the pool.
func Acquire() *Ctx { return pool.Get().(*Ctx) }

// Release resets c and returns it to the pool. After this call c must not be used.
func Release(c *Ctx) {
	c.reset()
	pool.Put(c)
}

// Begin binds c to a fresh request's IO and codec. Called by the core before
// dispatch.
func (c *Ctx) Begin(io transport.IO, cdc codec.Appender) {
	c.io = io
	c.cdc = cdc
	c.index = -1
}

func (c *Ctx) reset() {
	c.io = nil
	c.cdc = nil
	for i := 0; i < int(c.paramCount); i++ {
		c.params[i] = Param{}
	}
	c.paramCount = 0
	c.chain = nil
	c.index = -1
	c.aborted = false
	c.status = 0
	c.wbuf = c.wbuf[:0]
	for i := 0; i < int(c.nslot); i++ {
		c.slots[i] = slot{}
	}
	c.nslot = 0
}

// --- Routing plumbing (called by router / core) ---

// AddParam records a captured path parameter. Key/value must be request-lifetime
// views. Silently ignores overflow past MaxParams (the router guarantees at
// registration this never happens for a registered route).
func (c *Ctx) AddParam(key, value string) {
	if int(c.paramCount) >= MaxParams {
		return
	}
	c.params[c.paramCount] = Param{Key: key, Value: value}
	c.paramCount++
}

// ResetParams clears captured params without touching anything else (used when a
// speculative tree branch fails and the walker backtracks).
func (c *Ctx) ResetParams() { c.paramCount = 0 }

// SetChain installs the pre-merged handler chain for the matched route.
func (c *Ctx) SetChain(chain []Handler) {
	c.chain = chain
	c.index = -1
}

// Run drives the chain from the start.
func (c *Ctx) Run() { c.Next() }

// Next advances to and runs the next handler in the chain. Middleware call this to
// invoke downstream handlers; leaf handlers need not.
func (c *Ctx) Next() {
	c.index++
	for c.index < int16(len(c.chain)) {
		c.chain[c.index](c)
		if c.aborted {
			return
		}
		c.index++
	}
}

// Abort stops chain progression after the current handler returns.
func (c *Ctx) Abort() { c.aborted = true }

// Aborted reports whether the chain was aborted.
func (c *Ctx) Aborted() bool { return c.aborted }

// --- User-facing request accessors ---

// Param returns the captured path parameter for name, or "" if absent. The result
// is a request-lifetime view; CopyString it before letting it escape.
func (c *Ctx) Param(name string) string {
	for i := 0; i < int(c.paramCount); i++ {
		if c.params[i].Key == name {
			return c.params[i].Value
		}
	}
	return ""
}

// Query returns the first query-string value for key (request-lifetime view).
func (c *Ctx) Query(key string) string {
	return unsafex.B2S(c.io.QueryArg(key))
}

// Header returns request header value for key (request-lifetime view).
func (c *Ctx) Header(key string) string {
	return unsafex.B2S(c.io.Header(key))
}

// Body returns the raw request body (request-lifetime view).
func (c *Ctx) Body() []byte { return c.io.Body() }

// Method returns the request method bytes (request-lifetime view).
func (c *Ctx) Method() []byte { return c.io.Method() }

// Path returns the request path (request-lifetime view).
func (c *Ctx) Path() []byte { return c.io.Path() }

// CopyString is the escape hatch: copy a request-lifetime string before it crosses
// the request / goroutine / core boundary.
func (c *Ctx) CopyString(s string) string { return unsafex.CopyString(s) }

// Codec returns the response codec bound to this request.
func (c *Ctx) Codec() codec.Appender { return c.cdc }

// --- User-facing response helpers ---

// Status returns the status code set so far (0 if unset).
func (c *Ctx) Status() int { return c.status }

// SetStatus records the response status code.
func (c *Ctx) SetStatus(code int) *Ctx {
	c.status = code
	c.io.SetStatus(code)
	return c
}

// SetContentType sets the response Content-Type.
func (c *Ctx) SetContentType(ct string) { c.io.SetContentType(ct) }

// SetHeader sets a response header.
func (c *Ctx) SetHeader(key, value string) { c.io.SetHeader(key, value) }

// Scratch returns the pooled response buffer truncated to zero length, ready to be
// appended into. WriteEncoded should be given the (possibly grown) result so the
// capacity is retained for the next request.
func (c *Ctx) Scratch() []byte { return c.wbuf[:0] }

// WriteEncoded finalises a codec-encoded response: it retains buf as the pooled
// buffer (so a grown capacity survives into the next request), sets status +
// content type, and writes the bytes.
func (c *Ctx) WriteEncoded(status int, contentType string, buf []byte) (int, error) {
	c.wbuf = buf
	c.status = status
	c.io.SetStatus(status)
	c.io.SetContentType(contentType)
	return c.io.Write(buf)
}

// Write writes raw bytes to the response body.
func (c *Ctx) Write(p []byte) (int, error) { return c.io.Write(p) }

// String writes a plain-text response.
func (c *Ctx) String(status int, s string) {
	c.status = status
	c.io.SetStatus(status)
	c.io.SetContentType("text/plain; charset=utf-8")
	c.io.Write(unsafex.S2B(s))
}

// Bytes writes a raw byte response with an explicit content type.
func (c *Ctx) Bytes(status int, contentType string, b []byte) {
	c.status = status
	c.io.SetStatus(status)
	c.io.SetContentType(contentType)
	c.io.Write(b)
}

// Fail writes a minimal JSON error body ({"error":"..."}) with the given status
// and aborts the chain. Not on the measured hot path.
func (c *Ctx) Fail(status int, msg string) {
	c.status = status
	c.io.SetStatus(status)
	c.io.SetContentType("application/json; charset=utf-8")
	buf := c.wbuf[:0]
	buf = append(buf, `{"error":`...)
	buf = strconv.AppendQuote(buf, msg)
	buf = append(buf, '}')
	c.wbuf = buf
	c.io.Write(buf)
	c.aborted = true
}

// --- Typed slots (small inline KV for middleware -> handler hand-off) ---

// SetValue stores v under key for the duration of the request.
func (c *Ctx) SetValue(key string, v any) {
	for i := 0; i < int(c.nslot); i++ {
		if c.slots[i].key == key {
			c.slots[i].val = v
			return
		}
	}
	if int(c.nslot) < len(c.slots) {
		c.slots[c.nslot] = slot{key: key, val: v}
		c.nslot++
	}
}

// Value returns the value stored under key, or nil.
func (c *Ctx) Value(key string) any {
	for i := 0; i < int(c.nslot); i++ {
		if c.slots[i].key == key {
			return c.slots[i].val
		}
	}
	return nil
}

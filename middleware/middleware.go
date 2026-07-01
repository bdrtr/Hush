// Package middleware provides Hush's built-in middleware. Each returns a
// hush.Handler that drives the chain with c.Next()/c.Abort(). They are optional —
// installed via app.Use(...) or per-group — and none is on the hot path unless you
// add it.
package middleware

import (
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bdrtr/hush"
)

// Recover turns a panic in any downstream handler into a 500 response instead of
// crashing the connection. Put it first.
func Recover() hush.Handler {
	return func(c *hush.Ctx) {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("hush: recovered panic",
					"method", string(c.Method()), "path", string(c.Path()), "panic", r)
				if c.Status() == 0 {
					c.Fail(500, "internal server error")
				}
			}
		}()
		c.Next()
	}
}

var requestSeq atomic.Uint64

// RequestID ensures every request has an X-Request-ID (honouring an inbound one),
// mirrors it on the response, and stores it in the context under "request_id". The
// generated id uses a per-process monotonic counter — no crypto/rand syscall on the
// hot path.
func RequestID() hush.Handler {
	return func(c *hush.Ctx) {
		id := c.Header("X-Request-ID")
		if id == "" {
			id = "r" + strconv.FormatUint(requestSeq.Add(1), 36)
		} else {
			id = c.CopyString(id) // inbound view must not outlive the request buffer
		}
		c.SetHeader("X-Request-ID", id)
		c.SetValue("request_id", id)
		c.Next()
	}
}

// Logger logs one structured line per request after it completes (method, path,
// status, duration). Opt-in; uses slog's default handler.
func Logger() hush.Handler {
	return func(c *hush.Ctx) {
		start := time.Now()
		c.Next()
		slog.Info("hush.req",
			"method", string(c.Method()),
			"path", string(c.Path()),
			"status", c.Status(),
			"dur", time.Since(start),
		)
	}
}

// CORSConfig configures CORS. Zero value allows all origins with common methods.
type CORSConfig struct {
	AllowOrigins []string
	AllowMethods []string
	AllowHeaders []string
}

// CORS returns a CORS middleware. With no origins it allows "*".
func CORS(cfg CORSConfig) hush.Handler {
	origin := "*"
	if len(cfg.AllowOrigins) > 0 {
		origin = strings.Join(cfg.AllowOrigins, ", ")
	}
	methods := "GET, POST, PUT, DELETE, PATCH, OPTIONS"
	if len(cfg.AllowMethods) > 0 {
		methods = strings.Join(cfg.AllowMethods, ", ")
	}
	headers := "Content-Type, Authorization"
	if len(cfg.AllowHeaders) > 0 {
		headers = strings.Join(cfg.AllowHeaders, ", ")
	}
	return func(c *hush.Ctx) {
		c.SetHeader("Access-Control-Allow-Origin", origin)
		c.SetHeader("Access-Control-Allow-Methods", methods)
		c.SetHeader("Access-Control-Allow-Headers", headers)
		if string(c.Method()) == "OPTIONS" {
			c.SetStatus(204)
			c.Abort()
			return
		}
		c.Next()
	}
}

// SecureHeaders sets a conservative set of security response headers (a lean
// Helmet). Cheap enough to leave on.
func SecureHeaders() hush.Handler {
	return func(c *hush.Ctx) {
		c.SetHeader("X-Content-Type-Options", "nosniff")
		c.SetHeader("X-Frame-Options", "DENY")
		c.SetHeader("Referrer-Policy", "no-referrer")
		c.Next()
	}
}

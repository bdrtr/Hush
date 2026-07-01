package hush

import "github.com/bdrtr/hush/internal/router"

// Handle registers a fully type-safe RPC handler. The In body is decoded and
// validated, fn runs with typed *In and returns *Out, and *Out is encoded — all
// without the handler ever seeing `any`, the codec, or the transport. The exact
// same signature dispatches over HTTP/JSON today and the binary hushrpc codec
// later, unchanged.
//
// fn may set a non-200 status with c.SetStatus before returning (used for 201
// Created etc.), or return an *HTTPError / StatusError to control the error path.
func Handle[In, Out any](a *App, method, path string, fn func(c *Ctx, in *In) (*Out, error), meta ...Meta) *Route {
	m, ok := router.MethodFromString(method)
	if !ok {
		panic("hush: unknown HTTP method " + method)
	}
	h := func(c *Ctx) {
		in, err := BindBody[In](c)
		if err != nil {
			return // BindBody already wrote a 400
		}
		out, err := fn(c, in)
		if err != nil {
			handleError(c, err)
			return
		}
		status := c.Status()
		if status == 0 {
			status = 200
		}
		_ = Encode(c, status, out)
	}
	r := a.register(m, path, h, nil, meta)
	if r.def.info.reqType == nil {
		r.def.info.reqType = typeOf[In]()
		r.def.info.hasReq = true
	}
	if r.def.info.respType == nil {
		r.def.info.respType = typeOf[Out]()
		r.def.info.hasResp = true
		if r.def.info.respStatus == 0 {
			r.def.info.respStatus = 200
		}
	}
	return r
}

// Stream registers a type-safe streaming handler. fn receives a send callback that
// encodes and writes each *Out (NDJSON, one object per line). v0 buffers writes
// through the transport; true per-message flush + backpressure arrives with the
// event-loop tiers in v2.
func Stream[In, Out any](a *App, method, path string, fn func(c *Ctx, in *In, send func(*Out) error) error, meta ...Meta) *Route {
	m, ok := router.MethodFromString(method)
	if !ok {
		panic("hush: unknown HTTP method " + method)
	}
	h := func(c *Ctx) {
		in, err := BindBody[In](c)
		if err != nil {
			return
		}
		cd := c.Codec()
		if c.Status() == 0 {
			c.SetStatus(200)
		}
		c.SetContentType("application/x-ndjson")
		send := func(out *Out) error {
			buf, e := cd.MarshalAppend(c.Scratch(), out)
			if e != nil {
				return e
			}
			buf = append(buf, '\n')
			_, e = c.Write(buf)
			return e
		}
		if err := fn(c, in, send); err != nil {
			handleError(c, err)
		}
	}
	r := a.register(m, path, h, nil, meta)
	if r.def.info.reqType == nil {
		r.def.info.reqType = typeOf[In]()
		r.def.info.hasReq = true
	}
	if r.def.info.respType == nil {
		r.def.info.respType = typeOf[Out]()
		r.def.info.hasResp = true
	}
	return r
}

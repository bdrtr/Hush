<div align="center">
  <h1>🤫 Hush</h1>
  <p><strong>Ultra-low-latency, type-safe, zero-allocation Go microservice/RPC core.</strong></p>
  <p><em>Sessiz. Ama yıkıcı hızlı.</em> — Silent. But brutally fast.</p>

  <code>Go 1.25+</code> · <code>fasthttp + sonic (SIMD JSON)</code> · <code>generics</code> · <code>0 B/op routing</code> · <code>pluggable transports</code>
</div>

---

Hush is a Go RPC/web core built for the places where **tail latency** is the product:
adtech bidders, HFT gateways, edge, extreme high-QPS APIs. It is not a general-purpose
framework that happens to be fast — its single design axis is latency, and every
decision serves it.

The bet: a handler you write against Hush runs **byte-for-byte unchanged** from a
prefork fasthttp baseline up to an io_uring proactor runtime. Climbing the performance
ladder is one config option, never a rewrite — and this is real today: the same
handlers below already run on three different transports.

```go
app := hush.New(
    hush.WithTransport(hush.TierFastHTTP), // ← swap for TierNet / TierIOUring, handlers unchanged
    hush.WithPrefork(true),
    hush.WithGOMEMLIMIT("6GiB"),
)

app.Use(middleware.Recover(), middleware.RequestID(), middleware.SecureHeaders())

// Type-safe RPC: In is decoded + validated, Out is encoded — no interface{}, no cast,
// no reflection on the hot path. The codec (JSON now, binary hushrpc later) is invisible.
hush.Handle(app, "POST", "/v1/bid",
    func(c *hush.Ctx, in *BidRequest) (*BidResponse, error) {
        if in.Floor < 0 {
            return nil, hush.NewError(422, "floor must be non-negative")
        }
        return &BidResponse{Price: in.Floor * 1.15, CampaignID: "c-42"}, nil
    },
    hush.WithBody[BidRequest](),
    hush.WithResponse[BidResponse](200),
    hush.WithSummary("Evaluate a bid"),
)

app.GET("/health", func(c *hush.Ctx) { c.String(200, "ok") })
app.ServeSwaggerUI("/docs")     // OpenAPI 3.0 + Swagger UI, generated from the same metadata
app.ServeMetrics("/metrics")    // per-shard atomic counters as JSON
app.Run(":8091")
```

## Why not just fasthttp?

fasthttp is a superb HTTP *library*, not a *framework*. Hush adds, on top of it:

| | bare fasthttp | Hush |
|---|---|---|
| Type safety | `interface{}`, manual bind | `Handle[In,Out]`, monomorphized, no `any` on the hot path |
| Routing | roll your own | frozen immutable table, `atomic.Pointer` swap — **no RWMutex** |
| Transport | fasthttp only | fasthttp / net / io_uring, **handlers unchanged** (per-core & gnet on the roadmap) |
| Observability | none | ✅ per-shard 64B cache-line-padded atomic counters + JSON `/metrics` |
| Middleware | none | ✅ Recover / RequestID / Logger / CORS / SecureHeaders |
| Docs | none | ✅ auto OpenAPI 3.0 + Swagger UI from one declaration |
| RPC | none | drpc-style binary framing sharing one router core *(roadmap)* |
| Alloc guarantee | manual discipline | proven 0 B/op routing; mechanical CI gate *(roadmap)* |

## Benchmarks

All figures on an **AMD Ryzen 7 8845HS**, Go 1.26.

### Routing (in-process, the marquee) — `go test -bench -benchmem ./internal/router/`

| Operation | Hush | 0 B/op |
| :--- | ---: | :---: |
| **Static route** (`/v1/bid`) | **9.0 ns/op** | ✅ 0 allocs |
| **Param route** (`/users/:id`) | **24.9 ns/op** | ✅ 0 allocs |
| **Wildcard** (`/files/*path`) | **21.6 ns/op** | ✅ 0 allocs |

Static lookup is an open-addressed xxhash probe; params/wildcards walk an iterative
segment trie, writing captures straight into the pooled context. Zero allocation, no
locks, a single atomic load.

### End-to-end (`bench/load.sh`, bombardier, 8 cores, `GET /health`)

| Transport | req/sec | note |
| :--- | ---: | :--- |
| `TierNet` (raw HTTP/1) | ~484k | own conn loop, reuses fasthttp parser |
| `TierFastHTTP` (default) | ~464k | fasthttp + prefork |
| `TierPerCore` (pinned acceptors) | ~461k | SO_REUSEPORT + affinity; a wash at throughput |
| `TierIOUring` (proactor) | ~96k | **prototype — keep-alive on, deeper opts pending** |

The per-core tier is **not faster at throughput** — pinned acceptors help accept
distribution, but Go migrates the worker goroutines and the GC/scheduler dominate, so
any win would show only in p99.9 tails (measure with wrk2). This is exactly why it is
benchmark-gated and never a default, as the design predicted. Honest data over hope.

> **Honesty over marketing.** The io_uring tier is a *correct* proactor prototype, not
> yet a fast one. Enabling keep-alive (each read submitted with a linked io_uring
> timeout, so idle connections are cancelled instead of blocking) took it from ~22k to
> ~102k req/sec — but it still issues each op as a synchronous submit/wait/reap with no
> batched submission, multishot recv, or registered buffers. That is exactly why
> io_uring is **benchmark-gated and never a default**: the rest of the gap closes only
> with those optimizations, which are still on the roadmap. Closed-loop `req/sec` is a
> throughput ceiling, not a tail-latency figure; use `wrk2 -R<rate>` for tails (see
> `bench/README.md`).

## Transports

One config option selects the serving tier; the router, context, codec and every
handler are byte-identical across all of them.

```go
hush.New(hush.WithTransport(hush.TierFastHTTP)) // default, always available
hush.New(hush.WithTransport(hush.TierNet))      // portable raw HTTP/1
hush.New(hush.WithTransport(hush.TierIOUring))  // io_uring proactor; probes, falls back to fasthttp
```

The example honours `HUSH_TIER=net|iouring` (and `HUSH_ADDR`) so you can A/B the same
binary across tiers.

## Architecture

One frozen, type-safe public API sits above escalating transport tiers, all consuming
the identical `Core`:

```
        hush.New(WithTransport(...))          ← single config point
                     │
          ┌──────────┴──────────┐
          │  Frozen Core         │  no RWMutex, no map on the hot path
          │  Router[atomic.Ptr]  │  built in one pass at boot, published atomically
          │  + Codec + Chain     │
          └──────────┬──────────┘
                     │  Dispatch(io)
   ┌───────────┬─────┴─────┬───────────┬──────────┐
   ▼           ▼           ▼           ▼          ▼
 fasthttp     net       io_uring    per-core    AF_XDP
 +REUSEPORT   raw/1     proactor    pinned      (research)
 ✅ DEFAULT   ✅        ✅ proto    ✅ proto    stub
```

The request hot path never knows which transport delivered its bytes. The single `any`
boundary is the codec, crossed exactly once per request inside a monomorphized shim.
The io_uring tier reuses the raw tier's exact serve loop and swaps only how bytes move
on and off the socket.

## Layout

```
hush/                 public facade: New, App, Handle[In,Out], BindBody[T], Encode[T], middleware wiring
├── unsafex/          the single audited b2s/s2b/CopyString home (fuzzed, race-tested)
├── codec/ + codec/json  Codec/Appender seam; sonic (SIMD) JSON default
├── transport/        Transport/Listener/Conn/IO/Dispatcher leaf interfaces
│   ├── fasthttp/      Tier 0/1 — fasthttp + SO_REUSEPORT prefork (default)
│   ├── raw/           TierNet — portable raw HTTP/1 (owns the conn loop)
│   └── iouring/       TierIOUring — io_uring proactor (Linux), single-owner submit/reap
├── internal/
│   ├── ctx/           pooled Ctx: inline [32]Param, typed slots, request-lifetime views
│   ├── router/        immutable Table, atomic.Pointer swap, xxhash static + segment trie
│   └── core/          frozen dispatcher shared by every tier
├── obs/               per-shard 64B-padded atomic counters
├── middleware/        Recover / RequestID / Logger / CORS / SecureHeaders
├── openapi/           boot-only OpenAPI 3.0 generation
├── bench/             wrk2/bombardier harness + methodology
└── example/           runnable server (HUSH_TIER, HUSH_ADDR)
```

## Status & roadmap

- **v0 — core (done):** frozen public API, fasthttp/prefork tier, zero-alloc lock-free
  router (proven above), generics `Handle[In,Out]` + `BindBody[T]`, sonic JSON codec,
  auto OpenAPI/Swagger, race-clean.
- **v1 — hardening (in progress):** ✅ per-shard padded metrics + `/metrics`, middleware
  suite, bombardier load harness. ⏳ end-to-end zero-alloc handler path, binary `hushrpc`
  codec, wrk2 tail-latency suite, CI 0-B/op gate.
- **v2 — transport prototypes (in progress):** ✅ `TierNet` raw HTTP/1; ✅ `TierIOUring`
  io_uring proactor (kernel-probed, single-owner submit/reap, linked-timeout keep-alive,
  graceful fallback, real HTTP on Linux 6.17); ✅ `TierPerCore` SO_REUSEPORT + affinity-
  pinned acceptors (Linux, probed, falls back). All four tiers run the identical handlers.
  ⏳ deeper io_uring opts (multishot recv, registered buffers, batched submit/reap), gnet
  baseline, wrk2 p99.9 gate.
- **v3 — research:** AF_XDP / kernel bypass (stub + feasibility only).

**Positioning honesty:** Hush is *shared-nothing-inspired*, not a Go Seastar. Go's global
GC and migrating scheduler set the ceiling, so the primary tail-latency lever is the
**zero-alloc hot path**; CPU-pinning and io_uring are measured, benchmark-gated
experiments — never defaults.

## License

MIT

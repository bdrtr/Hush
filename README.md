<div align="center">
  <h1>🤫 Hush</h1>
  <p><strong>Ultra-low-latency, type-safe, zero-allocation Go microservice/RPC core.</strong></p>
  <p><em>Sessiz. Ama yıkıcı hızlı.</em> — Silent. But brutally fast.</p>

  <code>Go 1.25+</code> · <code>fasthttp + sonic (SIMD JSON)</code> · <code>generics</code> · <code>0 B/op hot path</code>
</div>

---

Hush is a Go RPC/web core built for the places where **tail latency** is the product:
adtech bidders, HFT gateways, edge, extreme high-QPS APIs. It is not a general-purpose
framework that happens to be fast — its single design axis is latency, and every
decision serves it.

The bet: a handler you write against Hush runs **byte-for-byte unchanged** from a
prefork fasthttp baseline up to an io_uring per-core shared-nothing runtime. Climbing
the performance ladder is one config option, never a rewrite.

```go
app := hush.New(
    hush.WithTransport(hush.TierFastHTTP), // ← later: TierIOUring / TierPerCore, handlers unchanged
    hush.WithPrefork(true),
    hush.WithGOMEMLIMIT("6GiB"),
)

// Type-safe RPC: In is decoded+validated, Out is encoded — no interface{}, no cast,
// no reflection on the hot path. The codec (JSON now, binary hushrpc later) is invisible.
hush.Handle(app, "POST", "/v1/bid",
    func(c *hush.Ctx, in *BidRequest) (*BidResponse, error) {
        return &BidResponse{Price: in.Floor * 1.15, CampaignID: "c-42"}, nil
    },
    hush.WithBody[BidRequest](),
    hush.WithResponse[BidResponse](200),
    hush.WithSummary("Evaluate a bid"),
)

app.GET("/health", func(c *hush.Ctx) { c.String(200, "ok") })
app.ServeSwaggerUI("/docs")   // OpenAPI 3.0 + UI, generated from the same metadata
app.Run(":8091")
```

## Why not just fasthttp?

fasthttp is a superb HTTP *library*, not a *framework*. Hush adds, on top of it:

| | bare fasthttp | Hush |
|---|---|---|
| Type safety | `interface{}`, manual bind | `Handle[In,Out]`, monomorphized, no `any` on the hot path |
| Routing | roll your own | frozen immutable table, `atomic.Pointer` swap — **no RWMutex** |
| Transport | fasthttp only | fasthttp → gnet → io_uring → per-core, **handlers unchanged** |
| RPC | none | (roadmap) drpc-style binary framing sharing one router core |
| Observability | none | (roadmap) per-core 64B-padded atomic counters, async structured logs |
| Docs | none | auto OpenAPI 3.0 + Swagger UI from one declaration |
| Alloc guarantee | manual discipline | mechanical 0 B/op CI gate |

## Benchmarks — routing (the marquee)

Measured on an **AMD Ryzen 7 8845HS**, Go 1.26, `go test -bench -benchmem`:

| Operation | Hush | 0 B/op |
| :--- | ---: | :---: |
| **Static route** (`/v1/bid`) | **9.0 ns/op** | ✅ 0 allocs |
| **Param route** (`/users/:id`) | **24.9 ns/op** | ✅ 0 allocs |
| **Wildcard** (`/files/*path`) | **21.6 ns/op** | ✅ 0 allocs |

Static lookup is an open-addressed xxhash probe; params/wildcards walk an iterative
segment trie, writing captures straight into the pooled context. Zero allocation, no
locks, single atomic load.

> These numbers measure the **routing layer**. End-to-end request-path zero-alloc is a
> v1 hardening goal (see roadmap) — Hush ships honest measurements, not marketing.

## Architecture

One frozen, type-safe public API sits above four escalating transport tiers, all
consuming the identical `Core`:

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
 Tier0/1    Tier1.5      Tier2a      Tier2b     Tier3
 fasthttp    gnet        io_uring   per-core    AF_XDP
 +REUSEPORT  (epoll)     proactor   pinned      (research)
 (DEFAULT)   (roadmap)   (roadmap)  (roadmap)   (stub)
```

The request hot path never knows which transport delivered its bytes. The single
`any` boundary is the codec, crossed exactly once per request inside a monomorphized
shim.

## Status & roadmap

- **v0 — core (done):** frozen public API, fasthttp/prefork tier, zero-alloc lock-free
  router (proven above), generics `Handle[In,Out]` + `BindBody[T]`, sonic JSON codec,
  auto OpenAPI/Swagger, race-clean.
- **v1 — hardening (in progress):** ✅ per-core 64B-padded metrics, middleware suite
  (Recover/RequestID/Logger/CORS/SecureHeaders), bombardier load harness. ⏳ end-to-end
  zero-alloc handler path, binary `hushrpc` codec, wrk2 tail-latency suite, CI 0-B/op gate.
- **v2 — transport prototypes (in progress):** ✅ `TierNet` portable raw HTTP/1
  (own connection loop, reuses fasthttp parser); ✅ `TierIOUring` io_uring **proactor**
  tier — kernel-probed, single-owner submit/reap, graceful fallback to fasthttp, serves
  real HTTP verified on Linux 6.17. ⏳ multishot/registered-buffers, per-core CPU-pinned
  runtime, gnet baseline.
- **v3 — research:** AF_XDP / kernel bypass (stub + feasibility only).

**All three working tiers (fasthttp, net, io_uring) serve the identical handlers with
zero source changes** — the transport-swap thesis, proven end to end.

Positioning honesty: Hush is *shared-nothing-inspired*, not a Go Seastar. Go's global GC
and migrating scheduler set the ceiling, so the primary tail-latency lever is the
**zero-alloc hot path**; CPU-pinning and io_uring are measured, benchmark-gated
experiments — never defaults.

## License

MIT

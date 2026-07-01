# Hush benchmark harness

Two layers, deliberately kept separate because they answer different questions.

## 1. Micro-benchmarks (in-process, allocation truth)

The routing hot path is benchmarked with `testing.B` + `ReportAllocs` so the **0 B/op**
guarantee is mechanical, not a claim:

```bash
go test -run=^$ -bench=Lookup -benchmem ./internal/router/
```

Reference numbers, AMD Ryzen 7 8845HS, Go 1.26:

| Operation | ns/op | allocs |
| :--- | ---: | :---: |
| Static route (`/v1/bid`) | ~9.0 | 0 |
| Param route (`/users/:id`) | ~24.9 | 0 |
| Wildcard (`/files/*path`) | ~21.6 | 0 |

This is the layer that must never regress; wire it into CI as a hard gate.

## 2. End-to-end load (`load.sh`)

`./load.sh` drives the example server with **bombardier** — a *closed-loop*
generator. It measures the **throughput ceiling** (req/sec before saturation) and is
the right tool for a CI regression gate. Reference, 8 cores, single process,
non-prefork:

| Endpoint | req/sec | avg latency |
| :--- | ---: | ---: |
| `GET /health` (plaintext) | ~518k | ~385µs |
| `POST /v1/bid` (type-safe JSON RPC) | ~475k | ~419µs |

```bash
DUR=10s CONN=200 SRV_CORES=0-7 GEN_CORES=8-15 GOMAXPROCS=8 ./load.sh
```

### ⚠️ Coordinated omission

Closed-loop generators (bombardier, wrk, hey) stop sending during a stall, so they
never sample the requests that *would* have been slow — hiding p99 by 25×–1000×.
**Never publish bombardier's p99 as a tail-latency number.** For authoritative tail
latency use an *open-loop* (fixed-rate) generator:

```bash
# Coordinated-omission-corrected tail latency at a fixed offered load:
wrk2 -t8 -c200 -d30s -R200000 --latency http://127.0.0.1:18093/health
```

Report the full HDR distribution (p50/p99/p99.9/p99.99) + max, never the mean.

### Environment lockdown (for trustworthy numbers)

- Run the generator on **different physical cores** than the server (`taskset`),
  ideally a different machine — `bombardier`/`wrk` themselves saturate CPU.
- `performance` governor, turbo/C-states pinned, SMT off, single NUMA node.
- Compare frameworks at **equal offered load** (same fixed `-R`), not each at its own
  saturation point.

### Comparison targets

fasthttp (bare), gnet (epoll baseline), gRPC-go (for the binary `hushrpc` tier),
net/http (reference floor), plus the TechEmpower plaintext/JSON matrix reproduced in
this harness.

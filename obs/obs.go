// Package obs is Hush's observability core: per-shard, cache-line-padded atomic
// counters that the owner increments lock-free and a scraper sums on demand. There
// is no global mutable AtomicStats — the same padded-block model fits both the
// prefork tier (one block per process) and the per-core tier (one block per shard),
// which is where false-sharing-free counting really pays off.
package obs

import "sync/atomic"

// Block is one shard's counter set, over-padded to its own cache line so a
// neighbouring shard's writes never invalidate it (false sharing).
type Block struct {
	Requests     atomic.Int64
	ClientErrors atomic.Int64 // 4xx
	ServerErrors atomic.Int64 // 5xx
	InFlight     atomic.Int64
	_            [64]byte // guarantee the next Block lands on a fresh cache line
}

// Metrics is a fixed set of per-shard Blocks.
type Metrics struct {
	blocks []Block
}

// New allocates metrics with n shards (minimum 1).
func New(n int) *Metrics {
	if n < 1 {
		n = 1
	}
	return &Metrics{blocks: make([]Block, n)}
}

// Shards returns the number of blocks.
func (m *Metrics) Shards() int { return len(m.blocks) }

// Block returns the counter block for shard i (callers pass their own shard id;
// the fasthttp tier uses 0, the per-core tier uses its core id).
func (m *Metrics) Block(i int) *Block {
	if i < 0 || i >= len(m.blocks) {
		i = 0
	}
	return &m.blocks[i]
}

// Snapshot is a summed, point-in-time view across all shards.
type Snapshot struct {
	Requests     int64 `json:"requests"`
	ClientErrors int64 `json:"client_errors"`
	ServerErrors int64 `json:"server_errors"`
	InFlight     int64 `json:"in_flight"`
}

// Snapshot sums every shard's counters.
func (m *Metrics) Snapshot() Snapshot {
	var s Snapshot
	for i := range m.blocks {
		b := &m.blocks[i]
		s.Requests += b.Requests.Load()
		s.ClientErrors += b.ClientErrors.Load()
		s.ServerErrors += b.ServerErrors.Load()
		s.InFlight += b.InFlight.Load()
	}
	return s
}

package hush

import (
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/bdrtr/hush/codec"
	hjson "github.com/bdrtr/hush/codec/json"
)

// Tier selects the serving transport. The whole point of Hush is that changing
// this value never changes a single handler. In v0 only TierFastHTTP is built;
// the exotic tiers compile and run but gracefully fall back to fasthttp until the
// v2 prototypes land, so code written against them is forward-compatible.
type Tier uint8

const (
	// TierFastHTTP is the default, always-available baseline: fasthttp with an
	// optional SO_REUSEPORT prefork. It is the mandatory floor every other tier
	// falls back to.
	TierFastHTTP Tier = iota
	// TierGnet is the direct-epoll multi-reactor tier (v2).
	TierGnet
	// TierIOUring is the io_uring proactor tier (v2, kernel-probed).
	TierIOUring
	// TierPerCore is the CPU-pinned shared-nothing tier (v2, bare-metal).
	TierPerCore
	// TierAFXDP is the kernel-bypass research tier (v3, stub only).
	TierAFXDP
	// TierNet is the portable stdlib-net raw HTTP/1 tier: Hush owns the connection
	// loop and keep-alive while reusing fasthttp's parser/serializer. It is the
	// substrate the io_uring tier builds on, and a real second backend proving the
	// transport seam.
	TierNet
)

func (t Tier) String() string {
	switch t {
	case TierFastHTTP:
		return "fasthttp"
	case TierGnet:
		return "gnet"
	case TierIOUring:
		return "iouring"
	case TierPerCore:
		return "percore"
	case TierAFXDP:
		return "afxdp"
	case TierNet:
		return "net"
	}
	return "unknown"
}

// Config is the fully-resolved runtime configuration, produced by applying Options
// to the defaults.
type Config struct {
	Codec        codec.Appender
	Tier         Tier
	Prefork      bool
	Addr         string
	MaxBodySize  int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	Concurrency  int
	Name         string
	GOMEMLIMIT   string

	OpenAPITitle       string
	OpenAPIVersion     string
	OpenAPIDescription string

	MetricsEnabled bool
	MetricsShards  int
}

func defaultConfig() Config {
	return Config{
		Codec:        hjson.Default,
		Tier:         TierFastHTTP,
		Prefork:      false,
		MaxBodySize:  4 << 20, // 4 MiB — Slowloris/DoS-safe default
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
		Concurrency:  256 * 1024,
		Name:         "hush",

		OpenAPIVersion: "0.1.0",

		MetricsEnabled: true,
		MetricsShards:  1,
	}
}

// Option mutates Config.
type Option func(*Config)

// WithCodec overrides the response/request codec (default: sonic JSON).
func WithCodec(c codec.Appender) Option { return func(cfg *Config) { cfg.Codec = c } }

// WithTransport selects the serving tier.
func WithTransport(t Tier) Option { return func(cfg *Config) { cfg.Tier = t } }

// WithPrefork enables SO_REUSEPORT prefork (one child process per core).
func WithPrefork(b bool) Option { return func(cfg *Config) { cfg.Prefork = b } }

// WithMaxBodySize caps the request body size in bytes.
func WithMaxBodySize(n int) Option { return func(cfg *Config) { cfg.MaxBodySize = n } }

// WithReadTimeout sets the request read timeout.
func WithReadTimeout(d time.Duration) Option { return func(cfg *Config) { cfg.ReadTimeout = d } }

// WithWriteTimeout sets the response write timeout.
func WithWriteTimeout(d time.Duration) Option { return func(cfg *Config) { cfg.WriteTimeout = d } }

// WithIdleTimeout sets the keep-alive idle timeout.
func WithIdleTimeout(d time.Duration) Option { return func(cfg *Config) { cfg.IdleTimeout = d } }

// WithName sets the server name (also the prefork child identifier).
func WithName(s string) Option { return func(cfg *Config) { cfg.Name = s } }

// WithGOMEMLIMIT sets a soft heap ceiling (e.g. "6GiB"). Applied at New().
func WithGOMEMLIMIT(s string) Option { return func(cfg *Config) { cfg.GOMEMLIMIT = s } }

// WithMetrics enables or disables the built-in per-shard atomic counters. Disabled
// removes all metric overhead from the hot path.
func WithMetrics(enabled bool) Option { return func(cfg *Config) { cfg.MetricsEnabled = enabled } }

// WithOpenAPIInfo sets the OpenAPI document title/version/description.
func WithOpenAPIInfo(title, version, description string) Option {
	return func(cfg *Config) {
		cfg.OpenAPITitle = title
		if version != "" {
			cfg.OpenAPIVersion = version
		}
		cfg.OpenAPIDescription = description
	}
}

// applyMemLimit parses a size string and installs it as the runtime soft memory
// limit. Silently ignores an unparseable value.
func applyMemLimit(s string) {
	if n, ok := parseBytes(s); ok {
		debug.SetMemoryLimit(n)
	}
}

func parseBytes(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	mult := int64(1)
	upper := strings.ToUpper(s)
	switch {
	case strings.HasSuffix(upper, "GIB"):
		mult, s = 1<<30, s[:len(s)-3]
	case strings.HasSuffix(upper, "MIB"):
		mult, s = 1<<20, s[:len(s)-3]
	case strings.HasSuffix(upper, "KIB"):
		mult, s = 1<<10, s[:len(s)-3]
	case strings.HasSuffix(upper, "GB"):
		mult, s = 1_000_000_000, s[:len(s)-2]
	case strings.HasSuffix(upper, "MB"):
		mult, s = 1_000_000, s[:len(s)-2]
	case strings.HasSuffix(upper, "KB"):
		mult, s = 1_000, s[:len(s)-2]
	case strings.HasSuffix(upper, "B"):
		mult, s = 1, s[:len(s)-1]
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n * mult, true
}

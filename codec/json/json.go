// Package json is Hush's default JSON codec, backed by bytedance/sonic (SIMD).
// It provides the Appender interface so the response path can encode into a
// pooled buffer.
package json

import (
	"github.com/bytedance/sonic"

	"github.com/bdrtr/hush/codec"
)

// Codec is a stateless sonic-backed JSON codec.
type Codec struct{}

// Default is the process-wide JSON codec instance used by hush.New().
var Default codec.Appender = Codec{}

func (Codec) Name() string        { return "json" }
func (Codec) ContentType() string { return "application/json; charset=utf-8" }

func (Codec) Unmarshal(data []byte, v any) error { return sonic.Unmarshal(data, v) }

func (Codec) Marshal(v any) ([]byte, error) { return sonic.Marshal(v) }

// MarshalAppend encodes v and appends it to dst. sonic does not yet expose a
// public append encoder across the versions we pin, so v0 marshals then appends;
// v1 hardening swaps this for a streaming encoder writing straight into dst with
// zero intermediate allocation.
func (Codec) MarshalAppend(dst []byte, v any) ([]byte, error) {
	b, err := sonic.Marshal(v)
	if err != nil {
		return dst, err
	}
	return append(dst, b...), nil
}

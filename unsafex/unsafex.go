// Package unsafex is the single, audited home for every unsafe pointer trick in
// Hush. All zero-copy []byte<->string conversions in the framework route through
// here so the unsafe surface lives in exactly one reviewable, fuzzed, race-tested
// place.
//
// # LIFETIME CONTRACT
//
// A string returned by B2S aliases the backing array of the []byte it was made
// from — no bytes are copied. It is valid ONLY for the lifetime of that backing
// array. In Hush that array is a reused per-request / per-connection buffer, so
// any B2S value that must OUTLIVE the request (escaping to another goroutine, used
// as a map key that is retained, stored in a struct kept after the handler
// returns, or crossing a core boundary) MUST first be copied with CopyString.
//
// The single rule a Hush user ever has to learn: copy before you cross a boundary.
package unsafex

import "unsafe"

// B2S converts b to a string without allocating. The result shares b's backing
// array; see the package lifetime contract before letting it escape.
func B2S(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

// S2B converts s to a []byte without allocating. The result shares s's backing
// array and MUST NOT be mutated — for string literals it points at read-only
// memory and writing to it will fault.
func S2B(s string) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// CopyString returns a freshly allocated copy of s, severing any aliasing with a
// reused buffer. Call it before a value crosses the request / goroutine / core
// boundary.
func CopyString(s string) string {
	if len(s) == 0 {
		return ""
	}
	b := make([]byte, len(s))
	copy(b, s)
	return B2S(b)
}

// Equal reports whether a (as string) and b (as bytes) hold the same content,
// without allocating. Used on the hot path to verify a hashed route key.
func Equal(a string, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	// Compare via a no-copy view of a; the compiler lowers this to memequal.
	return a == B2S(b)
}

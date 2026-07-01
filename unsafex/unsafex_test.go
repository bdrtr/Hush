package unsafex

import (
	"testing"
)

func TestB2SRoundTrip(t *testing.T) {
	cases := []string{"", "a", "hello", "/v1/bid", "çğüş-unicode-✓"}
	for _, s := range cases {
		b := S2B(s)
		got := B2S(b)
		if got != s {
			t.Fatalf("roundtrip %q -> %q", s, got)
		}
	}
}

func TestCopyStringIndependence(t *testing.T) {
	buf := []byte("mutable")
	s := B2S(buf)
	cp := CopyString(s)
	// Mutating the backing buffer must NOT change the copy (it may change s).
	buf[0] = 'X'
	if cp != "mutable" {
		t.Fatalf("CopyString aliased the buffer: %q", cp)
	}
}

func TestEqual(t *testing.T) {
	if !Equal("/health", []byte("/health")) {
		t.Fatal("Equal false for identical")
	}
	if Equal("/health", []byte("/healthz")) {
		t.Fatal("Equal true for different length")
	}
	if Equal("/health", []byte("/healtX")) {
		t.Fatal("Equal true for different content")
	}
	if !Equal("", []byte(nil)) {
		t.Fatal("Equal false for empty")
	}
}

func TestS2BEmptyNil(t *testing.T) {
	if S2B("") != nil {
		t.Fatal("S2B(\"\") should be nil")
	}
	if B2S(nil) != "" {
		t.Fatal("B2S(nil) should be empty")
	}
}

func FuzzB2SRoundTrip(f *testing.F) {
	f.Add("")
	f.Add("hello")
	f.Add("/a/b/c")
	f.Fuzz(func(t *testing.T, s string) {
		if B2S(S2B(s)) != s {
			t.Fatalf("roundtrip broke for %q", s)
		}
		if !Equal(s, S2B(s)) {
			t.Fatalf("Equal broke for %q", s)
		}
	})
}

func BenchmarkB2S(b *testing.B) {
	buf := []byte("/v1/bid/1234567890")
	b.ReportAllocs()
	var s string
	for i := 0; i < b.N; i++ {
		s = B2S(buf)
	}
	_ = s
}

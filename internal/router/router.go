// Package router is Hush's frozen, lock-free request router. A Table is built once
// at boot (in a single pass so its static index and dynamic trees can never
// diverge) and published behind an atomic.Pointer, so the read path is a single
// atomic load with no RWMutex anywhere.
//
// Lookup is two-tier:
//   - static routes (/v1/bid, /health) resolve through an open-addressed xxhash
//     table in O(1) with zero allocations — the marquee hot path;
//   - dynamic routes (:id, *rest) fall through to a per-method segment trie walked
//     iteratively, writing captured params directly into the pooled Ctx.
package router

import (
	"bytes"
	"strings"

	"github.com/cespare/xxhash/v2"

	"github.com/bdrtr/hush/internal/ctx"
	"github.com/bdrtr/hush/unsafex"
)

// Method is a compact enum indexing the per-method route tables. Keeping methods
// as an array index (not a map key) keeps the dispatch off the string-hashing path
// for the method itself.
type Method uint8

const (
	MethodGET Method = iota
	MethodPOST
	MethodPUT
	MethodDELETE
	MethodPATCH
	MethodHEAD
	MethodOPTIONS
	MethodCONNECT
	MethodTRACE
	methodCount
)

// MethodOf maps a request method's bytes to a Method. The switch over string(b)
// is lowered by the compiler to a no-allocation comparison.
func MethodOf(b []byte) (Method, bool) {
	switch string(b) {
	case "GET":
		return MethodGET, true
	case "POST":
		return MethodPOST, true
	case "PUT":
		return MethodPUT, true
	case "DELETE":
		return MethodDELETE, true
	case "PATCH":
		return MethodPATCH, true
	case "HEAD":
		return MethodHEAD, true
	case "OPTIONS":
		return MethodOPTIONS, true
	case "CONNECT":
		return MethodCONNECT, true
	case "TRACE":
		return MethodTRACE, true
	}
	return 0, false
}

// MethodFromString is the boot-time (registration) counterpart of MethodOf.
func MethodFromString(s string) (Method, bool) { return MethodOf(unsafex.S2B(s)) }

// String returns the canonical method name.
func (m Method) String() string {
	switch m {
	case MethodGET:
		return "GET"
	case MethodPOST:
		return "POST"
	case MethodPUT:
		return "PUT"
	case MethodDELETE:
		return "DELETE"
	case MethodPATCH:
		return "PATCH"
	case MethodHEAD:
		return "HEAD"
	case MethodOPTIONS:
		return "OPTIONS"
	case MethodCONNECT:
		return "CONNECT"
	case MethodTRACE:
		return "TRACE"
	}
	return "UNKNOWN"
}

// --- Static index: open-addressed xxhash table (0-alloc O(1) lookup) ---

type staticEntry struct {
	hash  uint64
	key   []byte
	chain []ctx.Handler
}

type staticIndex struct {
	entries []staticEntry
	mask    uint64
}

func buildStaticIndex(routes map[string][]ctx.Handler) staticIndex {
	n := len(routes)
	if n == 0 {
		return staticIndex{}
	}
	size := 8
	for size < n*2 {
		size <<= 1
	}
	si := staticIndex{
		entries: make([]staticEntry, size),
		mask:    uint64(size - 1),
	}
	for path, chain := range routes {
		key := []byte(path)
		h := xxhash.Sum64(key)
		i := h & si.mask
		for si.entries[i].chain != nil {
			i = (i + 1) & si.mask
		}
		si.entries[i] = staticEntry{hash: h, key: key, chain: chain}
	}
	return si
}

func (si *staticIndex) lookup(path []byte) ([]ctx.Handler, bool) {
	if len(si.entries) == 0 {
		return nil, false
	}
	h := xxhash.Sum64(path)
	i := h & si.mask
	for {
		e := &si.entries[i]
		if e.chain == nil {
			return nil, false
		}
		if e.hash == h && bytes.Equal(e.key, path) {
			return e.chain, true
		}
		i = (i + 1) & si.mask
	}
}

// --- Dynamic trie: per-segment, iterative, greedy (static > param > wildcard) ---

type node struct {
	staticChildren map[string]*node
	paramChild     *node
	paramName      string
	wildChild      *node
	wildName       string
	chain          []ctx.Handler
}

func (n *node) insert(pattern string, chain []ctx.Handler) {
	cur := n
	segs := splitSegments(pattern)
	for idx, seg := range segs {
		switch {
		case len(seg) > 0 && seg[0] == ':':
			name := seg[1:]
			if cur.paramChild == nil {
				cur.paramChild = &node{paramName: name}
			} else if cur.paramChild.paramName != name {
				panic("hush/router: conflicting param names '" + cur.paramChild.paramName + "' vs '" + name + "' at " + pattern)
			}
			cur = cur.paramChild
		case len(seg) > 0 && seg[0] == '*':
			if idx != len(segs)-1 {
				panic("hush/router: wildcard must be the final segment in " + pattern)
			}
			name := seg[1:]
			if cur.wildChild == nil {
				cur.wildChild = &node{wildName: name}
			} else if cur.wildChild.wildName != name {
				panic("hush/router: conflicting wildcard names in " + pattern)
			}
			cur = cur.wildChild
		default:
			if cur.staticChildren == nil {
				cur.staticChildren = make(map[string]*node)
			}
			ch := cur.staticChildren[seg]
			if ch == nil {
				ch = &node{}
				cur.staticChildren[seg] = ch
			}
			cur = ch
		}
	}
	if cur.chain != nil {
		panic("hush/router: duplicate route " + pattern)
	}
	cur.chain = chain
}

// lookup walks path segment by segment, writing captured params into c. Matching
// is greedy with priority static > param > wildcard and no backtracking (v0);
// registered routes are expected to be unambiguous.
func (n *node) lookup(path []byte, c *ctx.Ctx) ([]ctx.Handler, bool) {
	cur := n
	i := 0
	L := len(path)
	if i < L && path[i] == '/' {
		i++
	}
	if i >= L {
		if cur.chain != nil {
			return cur.chain, true
		}
		return nil, false
	}
	for i < L {
		j := i
		for j < L && path[j] != '/' {
			j++
		}
		seg := path[i:j]

		if cur.staticChildren != nil {
			if ch, ok := cur.staticChildren[string(seg)]; ok {
				cur = ch
				i = j
				if i < L {
					i++
				}
				continue
			}
		}
		if cur.paramChild != nil {
			c.AddParam(cur.paramChild.paramName, unsafex.B2S(seg))
			cur = cur.paramChild
			i = j
			if i < L {
				i++
			}
			continue
		}
		if cur.wildChild != nil {
			c.AddParam(cur.wildChild.wildName, unsafex.B2S(path[i:]))
			cur = cur.wildChild
			i = L
			break
		}
		return nil, false
	}
	if cur.chain != nil {
		return cur.chain, true
	}
	return nil, false
}

func splitSegments(pattern string) []string {
	pattern = strings.TrimPrefix(pattern, "/")
	if pattern == "" {
		return nil
	}
	raw := strings.Split(pattern, "/")
	out := raw[:0]
	for _, s := range raw {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// --- Table + Router ---

// Table is an immutable, fully-built routing snapshot. Never mutated after Freeze;
// swapped atomically for live reloads.
type Table struct {
	static    [methodCount]staticIndex
	trees     [methodCount]*node
	maxParams int
}

// MaxParams is the deepest param count of any registered route.
func (t *Table) MaxParams() int { return t.maxParams }

// Lookup resolves (method, path) to a pre-merged handler chain, writing any path
// params into c. Static routes never touch the trie.
func (t *Table) Lookup(m Method, path []byte, c *ctx.Ctx) ([]ctx.Handler, bool) {
	if int(m) >= int(methodCount) {
		return nil, false
	}
	if chain, ok := t.static[m].lookup(path); ok {
		return chain, true
	}
	if tr := t.trees[m]; tr != nil {
		return tr.lookup(path, c)
	}
	return nil, false
}

// HasMethodForPath reports whether any OTHER method matches path — used to answer
// 405 vs 404. Boot data only; walks all methods, so it is off the hot path (called
// only on a miss).
func (t *Table) HasMethodForPath(exclude Method, path []byte, c *ctx.Ctx) bool {
	for m := Method(0); m < methodCount; m++ {
		if m == exclude {
			continue
		}
		c.ResetParams()
		if _, ok := t.Lookup(m, path, c); ok {
			return true
		}
	}
	return false
}

package tyrecode

// Minimal PEG (parsing expression grammar) combinators over ASCII bytes.
//
// Semantics are classic PEG: ordered choice (first match wins, no
// ambiguity), greedy repetition without backtracking into the repetition,
// and syntactic predicates (and/not). Named captures record [start,end) spans
// so the semantic layer and the repair search know *where* each field is.
//
// Why combinators instead of pigeon: no code-generation step or build tool,
// the grammar stays readable Go, and spans are first-class (the candidate
// enumerator uses them to aim edits at the places the grammar rejected).

import "strings"

type pcap struct {
	name       string
	start, end int
}

type pctx struct {
	in   string
	caps []pcap
}

// pfn tries to match at i. On success it returns the new position and true;
// on failure it returns (i, false) and leaves no captures behind.
type pfn func(c *pctx, i int) (int, bool)

func lit(s string) pfn {
	return func(c *pctx, i int) (int, bool) {
		if strings.HasPrefix(c.in[i:], s) {
			return i + len(s), true
		}
		return i, false
	}
}

func byteIn(set string) pfn {
	return func(c *pctx, i int) (int, bool) {
		if i < len(c.in) && strings.IndexByte(set, c.in[i]) >= 0 {
			return i + 1, true
		}
		return i, false
	}
}

func byteRange(lo, hi byte) pfn {
	return func(c *pctx, i int) (int, bool) {
		if i < len(c.in) && c.in[i] >= lo && c.in[i] <= hi {
			return i + 1, true
		}
		return i, false
	}
}

func seq(ps ...pfn) pfn {
	return func(c *pctx, i int) (int, bool) {
		n, j := len(c.caps), i
		for _, p := range ps {
			var ok bool
			if j, ok = p(c, j); !ok {
				c.caps = c.caps[:n]
				return i, false
			}
		}
		return j, true
	}
}

// alt is PEG ordered choice.
func alt(ps ...pfn) pfn {
	return func(c *pctx, i int) (int, bool) {
		n := len(c.caps)
		for _, p := range ps {
			if j, ok := p(c, i); ok {
				return j, true
			}
			c.caps = c.caps[:n]
		}
		return i, false
	}
}

// rep matches p greedily between min and max times (max < 0: unbounded).
func rep(p pfn, min, max int) pfn {
	return func(c *pctx, i int) (int, bool) {
		n, j, k := len(c.caps), i, 0
		for max < 0 || k < max {
			nj, ok := p(c, j)
			if !ok || nj == j {
				break
			}
			j, k = nj, k+1
		}
		if k < min {
			c.caps = c.caps[:n]
			return i, false
		}
		return j, true
	}
}

func opt(p pfn) pfn { return rep(p, 0, 1) }

// not is the negative lookahead predicate !p (consumes nothing).
func not(p pfn) pfn {
	return func(c *pctx, i int) (int, bool) {
		n := len(c.caps)
		_, ok := p(c, i)
		c.caps = c.caps[:n]
		return i, !ok
	}
}

// and is the positive lookahead predicate &p (consumes nothing).
func and(p pfn) pfn {
	return func(c *pctx, i int) (int, bool) {
		n := len(c.caps)
		_, ok := p(c, i)
		c.caps = c.caps[:n]
		return i, ok
	}
}

func eof() pfn {
	return func(c *pctx, i int) (int, bool) { return i, i == len(c.in) }
}

// capt records a named span when p matches. Children are appended before
// their parent, so a parent's children are the caps preceding it that lie
// inside its span.
func capt(name string, p pfn) pfn {
	return func(c *pctx, i int) (int, bool) {
		j, ok := p(c, i)
		if ok {
			c.caps = append(c.caps, pcap{name, i, j})
		}
		return j, ok
	}
}

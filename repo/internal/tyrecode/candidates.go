package tyrecode

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Candidates for L2 (review hybrid): option C's bounded-edit enumerator
// proposes repairs of a noisy OCR string, steered by the PEG grammar in
// grammar.go / grammar_eval.go (hot spots = where that grammar failed). Every
// proposal is then decoded and scored by the L1 parser (decoder.go, Parser),
// so the values L2 can output are exactly what L1 would decode: one grammar
// for values, the PEG is only a search heuristic.

// Scored is one repair hypothesis for a (noisy) tyre string, ranked by
// Score = Plausibility * Decay^Cost, where Plausibility is Parser.Score of the
// repaired text. Distinct Normalized values only: repairs that decode to the
// same canonical form collapse into the best-scoring one.
type Scored struct {
	Text         string             `json:"text"`       // repaired normalized input
	Normalized   string             `json:"normalized"` // canonical decoded form
	Score        float64            `json:"score"`
	Plausibility float64            `json:"plausibility"`
	Cost         float64            `json:"cost"`
	Edits        []string           `json:"edits,omitempty"`
	Result       *schema.TyreResult `json:"-"`
	ev           *eval
}

// Options bound the repair search. Zero values take the defaults.
type Options struct {
	Ref             time.Time // reference date for DOT age / future checks
	AgeMode         AgeMode   // age_years policy of the judging Parser
	MaxCost         float64   // total edit budget (default 2.5)
	MaxGeneric      int       // generic edits per candidate, the "k" (default 2)
	Beam            int       // beam width for generic edits (default 12)
	MaxConfusionSet int       // cap on confusion-substitution combinations (default 1024)
	Max             int       // results returned (default 10)
	Decay           float64   // score multiplier per unit of edit cost (default 0.8)
	// SemanticRepairs also aims edits at well-formed but out-of-set values
	// (unknown load index, invalid DOT week, unusual width). On for OCR (L2),
	// off for transcribed text (L1) where those are honest warnings.
	SemanticRepairs bool
}

func (o Options) withDefaults() Options {
	if o.MaxCost == 0 {
		o.MaxCost = 2.5
	}
	if o.MaxGeneric == 0 {
		o.MaxGeneric = 2
	}
	if o.Beam == 0 {
		o.Beam = 12
	}
	if o.MaxConfusionSet == 0 {
		o.MaxConfusionSet = 1024
	}
	if o.Max == 0 {
		o.Max = 10
	}
	if o.Decay == 0 {
		o.Decay = 0.8
	}
	if o.Ref.IsZero() {
		o.Ref = time.Now().UTC()
	}
	return o
}

// Edit costs. Confusion substitutions are the typical OCR misreads and are
// cheap; separators are next; anything else is a "generic" edit bounded by k.
const (
	costConfusion = 0.25
	costSeparator = 0.5
	costGeneric   = 1.0
)

// confusions: glyph -> what OCR on embossed rubber commonly meant instead.
var confusions = map[byte]string{
	'O': "0", 'Q': "0", 'D': "0", 'U': "0",
	'I': "1/", 'L': "1", '|': "1/", '!': "1", 'J': "1", 'T': "7",
	'Z': "2", 'S': "5", 'B': "8", 'G': "6", 'A': "4",
	'0': "O", '1': "/L", '5': "S", '8': "B", '2': "Z", '6': "G", '7': "/",
}

// Candidates enumerates bounded repairs of an OCR/transcribed string and
// returns them best first. This is the L1->L2 contract: the L2 sidewall
// reader feeds every OCR line (or joined lines) through it and votes.
func Candidates(text string, ref time.Time) []Scored {
	return CandidatesWith(text, Options{Ref: ref, SemanticRepairs: true, AgeMode: AgeModeFromEnv()})
}

// CandidatesWith is Candidates with explicit search bounds. The literal text
// is always judged (cost 0), so a clean line is never displaced by a repair.
func CandidatesWith(text string, opt Options) []Scored {
	opt = opt.withDefaults()
	judge := Parser{AgeMode: opt.AgeMode}
	enumOpt := opt
	enumOpt.Max = 1 << 20 // keep every distinct proposal; the cut happens after judging
	props := append([]Scored{{Text: text}}, enumerateRepairs(Normalize(text), enumOpt)...)
	byKey := map[string]Scored{}
	for _, pr := range props {
		res, plaus := judge.Score(pr.Text, opt.Ref)
		if res == nil || res.Normalized == nil || plaus <= 0 {
			continue
		}
		res.RawText = schema.Ptr(text)
		sc := Scored{Text: pr.Text, Normalized: *res.Normalized, Plausibility: plaus,
			Score: round3(plaus * math.Pow(opt.Decay, pr.Cost)), Cost: pr.Cost, Edits: pr.Edits, Result: res}
		if old, ok := byKey[sc.Normalized]; !ok || better(sc, old) {
			byKey[sc.Normalized] = sc
		}
	}
	out := make([]Scored, 0, len(byKey))
	for _, v := range byKey {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b Scored) int {
		if better(a, b) {
			return -1
		}
		if better(b, a) {
			return 1
		}
		return 0
	})
	if len(out) > opt.Max {
		out = out[:opt.Max]
	}
	return out
}

type edit struct {
	op       byte // 's' substitute, 'd' delete, 'i' insert
	at       int
	from, to byte
}

func (e edit) String() string {
	switch e.op {
	case 'd':
		return fmt.Sprintf("del %q @%d", e.from, e.at)
	case 'i':
		return fmt.Sprintf("ins %q @%d", e.to, e.at)
	}
	return fmt.Sprintf("sub %q->%q @%d", e.from, e.to, e.at)
}

type node struct {
	s       string
	cost    float64
	generic int
	edits   []edit
}

func (n *node) editStrings() []string {
	out := make([]string, len(n.edits))
	for i, e := range n.edits {
		out[i] = e.String()
	}
	return out
}

// enumerateRepairs runs the two-stage search on already-normalized text:
//
//  1. Confusion stage: every combination of confusion substitutions at
//     confusable bytes inside the grammar's hot spots (junk spans, DOT groups
//     without a date, and — with SemanticRepairs — out-of-set fields), capped
//     at MaxConfusionSet combinations (fewest substitutions first).
//  2. Generic stage: beam search, at most MaxGeneric edits (delete a byte,
//     insert a space or '/', substitute or insert a digit; plus further
//     confusion subs) aimed at each node's own hot spots.
//
// Every visited string is parsed with the PEG and scored; the result is
// deduplicated on the canonical decoded form.
func enumerateRepairs(norm string, opt Options) []Scored {
	opt = opt.withDefaults()
	memo := map[string]*eval{}
	evalOf := func(s string) *eval {
		if e, ok := memo[s]; ok {
			return e
		}
		e := interpret(s, opt.Ref)
		memo[s] = e
		return e
	}
	best := map[string]*node{} // text -> cheapest node reaching it
	visit := func(n *node) bool {
		if n.cost > opt.MaxCost+1e-9 {
			return false
		}
		if old, ok := best[n.s]; ok && old.cost <= n.cost {
			return false
		}
		best[n.s] = n
		return true
	}
	score := func(n *node) float64 { return evalOf(n.s).plaus * math.Pow(opt.Decay, n.cost) }

	root := &node{s: norm}
	visit(root)

	// ---- stage 1: confusion combinations
	seeds := []*node{root}
	for _, n := range confusionCombos(norm, hotPositions(evalOf(norm), len(norm), opt.SemanticRepairs), opt.MaxConfusionSet) {
		if visit(n) {
			seeds = append(seeds, n)
		}
	}

	// ---- stage 2: generic beam
	// The literal string always stays in the first frontier: cheap confusion
	// combos must not crowd out generic repairs of the original.
	frontier := append([]*node{root}, topK(seeds[1:], opt.Beam-1, score)...)
	for depth := 0; depth < opt.MaxGeneric+1 && len(frontier) > 0; depth++ {
		var next []*node
		for _, n := range frontier {
			e := evalOf(n.s)
			pos := hotPositions(e, len(n.s), opt.SemanticRepairs)
			if len(pos) == 0 {
				continue
			}
			semPos := map[int]bool{}
			if opt.SemanticRepairs {
				for _, h := range e.semHot {
					for i := h.s; i < h.e; i++ {
						semPos[i] = true
					}
				}
			}
			for _, c := range expand(n, pos, semPos, opt) {
				if visit(c) {
					next = append(next, c)
				}
			}
		}
		frontier = topK(next, opt.Beam, score)
	}

	// ---- collect, dedupe on canonical form
	byKey := map[string]Scored{}
	for _, n := range best {
		e := evalOf(n.s)
		if !e.usable {
			continue
		}
		sc := Scored{Text: n.s, Normalized: e.key, Score: round3(score(n)), Plausibility: round3(e.plaus),
			Cost: n.cost, Edits: n.editStrings(), Result: e.res, ev: e}
		if old, ok := byKey[e.key]; !ok || better(sc, old) {
			byKey[e.key] = sc
		}
	}
	out := make([]Scored, 0, len(byKey))
	for _, v := range byKey {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b Scored) int {
		if better(a, b) {
			return -1
		}
		if better(b, a) {
			return 1
		}
		return 0
	})
	if len(out) > opt.Max {
		out = out[:opt.Max]
	}
	return out
}

func better(a, b Scored) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	if a.Cost != b.Cost {
		return a.Cost < b.Cost
	}
	return a.Text < b.Text
}

func topK(ns []*node, k int, score func(*node) float64) []*node {
	sc := make(map[*node]float64, len(ns))
	for _, n := range ns {
		sc[n] = score(n)
	}
	slices.SortStableFunc(ns, func(a, b *node) int {
		switch {
		case sc[a] > sc[b]:
			return -1
		case sc[a] < sc[b]:
			return 1
		case a.cost < b.cost:
			return -1
		case a.cost > b.cost:
			return 1
		}
		return strings.Compare(a.s, b.s)
	})
	if len(ns) > k {
		ns = ns[:k]
	}
	return ns
}

// hotPositions returns byte positions eligible for edits: hot spans widened
// by one byte each side (so insertions at span edges are reachable), plus the
// end of the string.
func hotPositions(e *eval, n int, semantic bool) []int {
	mark := make([]bool, n+1)
	spans := e.hot
	if !semantic {
		spans = nil
		for _, h := range e.hot {
			if !slices.Contains(e.semHot, h) {
				spans = append(spans, h)
			}
		}
	}
	for _, h := range spans {
		for i := max(0, h.s-1); i <= min(n, h.e); i++ {
			mark[i] = true
		}
	}
	var pos []int
	for i, m := range mark {
		if m {
			pos = append(pos, i)
		}
	}
	return pos
}

func confusionCombos(s string, pos []int, limit int) []*node {
	type opt struct {
		at   int
		alts string
	}
	var opts []opt
	for _, p := range pos {
		if p < len(s) {
			if a, ok := confusions[s[p]]; ok {
				opts = append(opts, opt{p, a})
			}
		}
	}
	if len(opts) == 0 {
		return nil
	}
	// Enumerate by increasing number of substitutions so the cap keeps the
	// cheapest combinations.
	var out []*node
	var rec func(start, left int, b []byte, edits []edit)
	for k := 1; k <= len(opts) && len(out) < limit; k++ {
		rec = func(start, left int, b []byte, edits []edit) {
			if len(out) >= limit {
				return
			}
			if left == 0 {
				out = append(out, &node{s: string(b), cost: costConfusion * float64(k), edits: slices.Clone(edits)})
				return
			}
			for i := start; i <= len(opts)-left; i++ {
				o := opts[i]
				orig := b[o.at]
				for j := 0; j < len(o.alts); j++ {
					b[o.at] = o.alts[j]
					rec(i+1, left-1, b, append(edits, edit{'s', o.at, orig, o.alts[j]}))
				}
				b[o.at] = orig
			}
		}
		rec(0, k, []byte(s), nil)
	}
	return out
}

// expand generates single-edit children of n at the given positions.
// Digit substitutions are only aimed at semantic hot spots (a well-formed
// field with an out-of-set value); syntax hot spots get deletions,
// separator insertions and digit insertions.
func expand(n *node, pos []int, semPos map[int]bool, opt Options) []*node {
	s := n.s
	var out []*node
	add := func(ns string, cost float64, generic bool, e edit) {
		g := n.generic
		if generic {
			if g >= opt.MaxGeneric {
				return
			}
			g++
		}
		if ns == s {
			return
		}
		ed := make([]edit, len(n.edits), len(n.edits)+1)
		copy(ed, n.edits)
		out = append(out, &node{s: ns, cost: n.cost + cost, generic: g, edits: append(ed, e)})
	}
	isD := func(i int) bool { return i >= 0 && i < len(s) && s[i] >= '0' && s[i] <= '9' }
	for _, p := range pos {
		if p < len(s) {
			c := s[p]
			for j := 0; j < len(confusions[c]); j++ {
				a := confusions[c][j]
				add(s[:p]+string(a)+s[p+1:], costConfusion, false, edit{'s', p, c, a})
			}
			if c == ' ' {
				add(s[:p]+s[p+1:], costSeparator, false, edit{'d', p, c, 0})
			} else {
				add(s[:p]+s[p+1:], costGeneric, true, edit{'d', p, c, 0})
			}
			if isD(p) && semPos[p] {
				for d := byte('0'); d <= '9'; d++ {
					if d != c {
						add(s[:p]+string(d)+s[p+1:], costGeneric, true, edit{'s', p, c, d})
					}
				}
			}
		}
		if p > 0 && s[p-1] != ' ' && (p == len(s) || s[p] != ' ') {
			add(s[:p]+" "+s[p:], costSeparator, false, edit{'i', p, 0, ' '})
		}
		if p > 0 && isD(p-1) && isD(p) {
			add(s[:p]+"/"+s[p:], costSeparator, false, edit{'i', p, 0, '/'})
		}
		if !semPos[p] && (isD(p-1) || isD(p)) {
			for d := byte('0'); d <= '9'; d++ {
				add(s[:p]+string(d)+s[p:], costGeneric, true, edit{'i', p, 0, d})
			}
		}
	}
	return out
}

// ---------- Scorer (L1 grammar exposed to L2) ----------

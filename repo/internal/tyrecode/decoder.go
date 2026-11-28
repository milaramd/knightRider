package tyrecode

// L1 option B: hand-written tokenizer + field state machine.
//
// Pipeline (see docs/03-levels/L1/B.md):
//   normalize -> tokenize -> SIZE -> SERVICE -> DOT -> SERVICE (fallback)
//   -> FLAGS -> DOT (keyword-less fallback) -> JUNK accounting -> result.
//
// Each field state is an independent reader that enumerates a handful of
// candidate readings (slot-typed OCR repair, missing/extra separators) and
// keeps the best-scoring one. Runes consumed by a field are masked, so later
// fields cannot reuse them and whatever is left over is junk. A field that
// fails leaves the others untouched: partial input yields partial output.

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Parser implements both Decoder (L1) and Scorer (L2 candidate ranking).
type Parser struct {
	// AgeMode selects how age_years is counted (see age.go). The zero value
	// is AgeCompleted.
	AgeMode AgeMode
}

// NewParser returns the tokenizer/state-machine parser with completed-years age.
func NewParser() *Parser { return &Parser{} }

type parser struct {
	src  []rune
	toks []token
	used []bool
}

// at returns the rune at i, or 0 when out of range or already consumed by a
// field. Every reader goes through it, so consumption is enforced centrally.
func (p *parser) at(i int) rune {
	if i < 0 || i >= len(p.src) || p.used[i] {
		return 0
	}
	return p.src[i]
}

func (p *parser) has(i int, s string) bool {
	for k, r := range s {
		if p.at(i+k) != r {
			return false
		}
	}
	return true
}

func (p *parser) skipSp(i int) int {
	for i < len(p.src) && p.src[i] == ' ' {
		i++
	}
	return i
}

func (p *parser) mark(a, b int) {
	for i := a; i < b && i < len(p.used); i++ {
		p.used[i] = true
	}
}

// digits reads n digit-slot runes at i (all unused, all alnum). One single
// space inside the number is tolerated ("2 05", "R1 6": OCR splits wide
// embossed glyphs) and counted as a repair. end is the rune after the last
// digit read.
func (p *parser) digits(i, n int) (val, end, rep, real int, ok bool) {
	v, gap := 0, false
	k := i
	for got := 0; got < n; got++ {
		if got > 0 && !gap && p.at(k) == ' ' && p.at(k+1) != 0 && p.at(k+1) != ' ' {
			if _, _, ok := asDigit(p.at(k + 1)); ok {
				gap = true
				rep++
				k++
			}
		}
		d, repaired, ok := asDigit(p.at(k))
		if !ok {
			return 0, 0, 0, 0, false
		}
		if repaired {
			rep++
		} else {
			real++
		}
		v = v*10 + int(d-'0')
		k++
	}
	return v, k, rep, real, true
}

// ---------------------------------------------------------------- SIZE

type sizeCand struct {
	start, end  int
	class       string // P | LT | C | ""
	classPrefix bool
	split       bool // assembled by splitSize
	hasWidth    bool // split only
	hasRim      bool // split only
	width       int
	aspect      int
	hasAspect   bool
	constr      string // R | D | B
	zr          bool
	inferred    bool
	rim         float64
	rep         int
	pen         float64
	warns       []string
	score       float64
}

var validHalfRims = map[float64]bool{14.5: true, 15.5: true, 16.5: true, 17.5: true, 19.5: true, 22.5: true, 24.5: true}

func (p *parser) sizeAt(start int) []sizeCand {
	if p.at(start) == 0 || isDigit(p.at(start-1)) {
		return nil
	}
	type pre struct {
		i     int
		class string
	}
	pres := []pre{{start, ""}}
	if p.has(start, "LT") {
		pres = append(pres, pre{p.skipSp(start + 2), "LT"})
	}
	if p.at(start) == 'P' {
		pres = append(pres, pre{p.skipSp(start + 1), "P"})
	}
	var out []sizeCand
	for _, pr := range pres {
		w, j, wrep, wreal, ok := p.digits(pr.i, 3)
		if !ok || wreal < 1 {
			continue
		}
		type asp struct {
			end, val, rep int
			has, slash    bool
			pen           float64
		}
		var asps []asp
		addAsp := func(k int, slash bool, extraRep int, pen float64) {
			minReal := 1
			if slash && extraRep == 0 {
				minReal = 0
			}
			if a, end, rep, real, ok := p.digits(k, 2); ok && real >= minReal {
				asps = append(asps, asp{end, a, rep + extraRep, true, slash, pen})
			}
		}
		k := p.skipSp(j)
		if p.at(k) == '/' || p.at(k) == '-' {
			pen := 0.0
			if p.at(k) == '-' {
				pen = 0.1
			}
			addAsp(p.skipSp(k+1), true, 0, pen)
		}
		if r := p.at(j); r == '1' || r == 'I' || r == 'L' || r == '7' { // slash misread
			addAsp(p.skipSp(j+1), true, 1, 0)
		}
		if r := p.at(k); k > j && (r == '1' || r == 'I' || r == 'L' || r == '7') && p.at(k+1) == ' ' {
			addAsp(p.skipSp(k+1), true, 1, 0) // "205 1 55": spaced slash misread
		}
		if r := p.at(k); k > j && (r == 'I' || r == 'L') && isDigit(p.at(k+1)) {
			addAsp(k+1, true, 1, 0) // "205 |55" -> "205 I55": bar read before the aspect
		}
		if k > j {
			addAsp(k, false, 0, 0.05) // "205 55 16"
		}
		addAsp(j, false, 0, 0.1) // "20555R16" (slash dropped)
		asps = append(asps, asp{end: j, has: false, pen: 0.05})

		for _, a := range asps {
			c := p.skipSp(a.end)
			type con struct {
				end          int
				constr       string
				zr, inferred bool
				rep          int
				pen          float64
			}
			var cons []con
			switch {
			case (p.at(c) == 'Z' || p.at(c) == '2') && p.at(c+1) == 'R':
				rep := 0
				if p.at(c) == '2' {
					rep = 1
				}
				cons = append(cons, con{end: c + 2, constr: "R", zr: true, rep: rep})
			case p.at(c) == 'Z' && p.at(c+1) == ' ' && p.at(c+2) == 'R': // "Z R17"
				cons = append(cons, con{end: c + 3, constr: "R", zr: true, pen: 0.05})
			case p.at(c) == 'R':
				cons = append(cons, con{end: c + 1, constr: "R"})
			case p.at(c) == 'D' || p.at(c) == 'B':
				cons = append(cons, con{end: c + 1, constr: string(p.at(c))})
			case p.at(c) == '-':
				// "205-55-R16": a dash before the letter is a separator; a dash
				// directly before the rim digits is the bias-ply marker.
				if d := p.skipSp(c + 1); p.at(d) == 'R' {
					cons = append(cons, con{end: d + 1, constr: "R", pen: 0.05})
				} else if p.at(d) == 'Z' && p.at(d+1) == 'R' {
					cons = append(cons, con{end: d + 2, constr: "R", zr: true, pen: 0.05})
				} else {
					cons = append(cons, con{end: c + 1, constr: "D"})
				}
			}
			if a.has { // construction letter lost: infer radial
				pen := 0.1
				if c == a.end {
					pen = 0.15
				}
				cons = append(cons, con{end: a.end, constr: "R", inferred: true, pen: pen})
			}
			for _, cn := range cons {
				r0 := p.skipSp(cn.end)
				if cn.inferred && r0 == cn.end && !a.slash {
					continue // three bare glued numbers: too weak
				}
				rv, e, rrep, rreal, ok := p.digits(r0, 2)
				minReal := 1
				if a.slash && !cn.inferred {
					minReal = 0
				}
				if !ok || rreal < minReal {
					continue
				}
				rim := float64(rv)
				if (p.at(e) == '.') && p.at(e+1) == '5' && !isDigit(p.at(e+2)) {
					rim += 0.5
					e += 2
				}
				cand := sizeCand{
					start: start, class: pr.class, classPrefix: pr.class != "", width: w, aspect: a.val, hasAspect: a.has,
					constr: cn.constr, zr: cn.zr, inferred: cn.inferred, rim: rim,
					rep: wrep + a.rep + cn.rep + rrep, pen: a.pen + cn.pen,
				}
				// commercial / LT suffix, glued or spaced
				s := e
				if p.at(s) == 0 || p.at(s) == ' ' {
					s = p.skipSp(s)
				}
				if p.at(s) == 'C' && !isLetter(p.at(s+1)) && cand.class == "" {
					cand.class, e = "C", s+1
				} else if p.has(s, "LT") && !isLetter(p.at(s+2)) && cand.class == "" {
					cand.class, e = "LT", s+2
				}
				cand.end = e
				p.scoreSize(&cand)
				if cand.score > 0 {
					out = append(out, cand)
				}
			}
		}
	}
	return out
}

func (p *parser) scoreSize(c *sizeCand) {
	s := 1.0 - 0.1*float64(c.rep) - c.pen
	switch {
	case c.width >= 115 && c.width <= 395 && c.width%10 == 5:
	case c.width >= 100 && c.width <= 400:
		s -= 0.2
		c.warns = append(c.warns, "WIDTH_UNUSUAL")
	default:
		c.score = 0
		return
	}
	if c.hasAspect {
		switch {
		case c.aspect >= 25 && c.aspect <= 95 && c.aspect%5 == 0:
		case c.aspect >= 20 && c.aspect <= 100:
			s -= 0.2
			c.warns = append(c.warns, "ASPECT_UNUSUAL")
		default:
			c.score = 0
			return
		}
	} else {
		c.warns = append(c.warns, "ASPECT_OMITTED")
	}
	if c.inferred {
		c.warns = append(c.warns, "CONSTRUCTION_INFERRED")
	}
	switch {
	case c.rim == math.Trunc(c.rim) && c.rim >= 10 && c.rim <= 24:
	case validHalfRims[c.rim]:
	case c.rim == math.Trunc(c.rim) && c.rim >= 8 && c.rim <= 30:
		s -= 0.2
		c.warns = append(c.warns, "RIM_UNUSUAL")
	default:
		c.score = 0
		return
	}
	// started mid-token after letters that are not a class prefix: junk glued on
	if c.class != "P" && c.class != "LT" && c.start > 0 && isLetter(p.src[c.start-1]) {
		s -= 0.1
	}
	if s < 0.01 {
		s = 0.01
	}
	c.score = s
}

// splitSize is the per-subfield recovery for a size broken by junk
// ("225/45 K9X ZR17"): it looks for the strong "WWW/AA" anchor and a
// separate "(Z)R RR" rim group, and joins them with a penalty. Either part
// alone is still returned (rim or width/aspect null), so L2 gets partial
// credit.
func (p *parser) splitSize(starts []int) *sizeCand {
	var wa *sizeCand
	for _, i := range starts {
		if isDigit(p.at(i - 1)) {
			continue
		}
		w, we, wrep, wreal, ok := p.digits(i, 3)
		if !ok || wreal < 1 {
			continue
		}
		k := p.skipSp(we)
		if p.at(k) != '/' {
			continue
		}
		k = p.skipSp(k + 1)
		a, ae, arep, _, ok := p.digits(k, 2)
		if !ok || isDigit(p.at(ae)) || w < 100 || w > 400 || a < 20 || a > 100 {
			continue
		}
		c := sizeCand{start: i, end: ae, width: w, aspect: a, hasAspect: true, rep: wrep + arep, constr: "R", inferred: true}
		if wa == nil || c.rep < wa.rep {
			wa = &c
		}
	}
	var rim *sizeCand
	rimFrom := 0
	if wa != nil {
		rimFrom = wa.end
	}
	for pass := 0; pass < 2 && rim == nil; pass++ {
		for _, i := range starts {
			if (pass == 0 && i < rimFrom) || (pass == 1 && i >= rimFrom) {
				continue
			}
			c := i
			zr, rep := false, 0
			if (p.at(c) == 'Z' || p.at(c) == '2') && p.at(c+1) == 'R' {
				zr, c = true, c+1
				if p.at(i) == '2' {
					rep++
				}
			}
			if p.at(c) != 'R' {
				continue
			}
			r0 := p.skipSp(c + 1)
			v, e, rrep, rreal, ok := p.digits(r0, 2)
			if !ok || rreal < 1 || v < 10 || v > 24 {
				continue
			}
			class := ""
			if p.at(e) == 'C' && !isLetter(p.at(e+1)) {
				class, e = "C", e+1
			}
			rim = &sizeCand{start: i, end: e, zr: zr, constr: "R", rim: float64(v), rep: rep + rrep, class: class}
			break
		}
	}
	if wa == nil && rim == nil {
		return nil
	}
	out := &sizeCand{split: true, pen: 0.2}
	if wa != nil {
		p.mark(wa.start, wa.end)
		out.start, out.end, out.width, out.aspect, out.hasAspect, out.rep = wa.start, wa.end, wa.width, wa.aspect, true, wa.rep
		out.hasWidth = true
	}
	if rim != nil {
		p.mark(rim.start, rim.end)
		out.zr, out.constr, out.rim, out.rep, out.class = rim.zr, "R", rim.rim, out.rep+rim.rep, rim.class
		out.hasRim = true
		if wa == nil {
			out.start = rim.start
		}
		out.end = rim.end
	}
	out.score = 1 - 0.1*float64(out.rep) - out.pen
	if !out.hasRim || !out.hasWidth {
		out.score -= 0.3
	}
	out.warns = append(out.warns, "SIZE_SPLIT")
	if out.hasWidth {
		if !(out.width >= 115 && out.width <= 395 && out.width%10 == 5) {
			out.score -= 0.2
			out.warns = append(out.warns, "WIDTH_UNUSUAL")
		}
		if !(out.aspect >= 25 && out.aspect <= 95 && out.aspect%5 == 0) {
			out.score -= 0.2
			out.warns = append(out.warns, "ASPECT_UNUSUAL")
		}
	}
	out.score = math.Max(out.score, 0.05)
	return out
}

// starts lists field start positions from the token stream: every token
// start, plus letter->digit transitions inside an alnum token ("P215",
// "X205/55", "XL91V"), which is where glued fields begin.
func (p *parser) starts() []int {
	var out []int
	for _, t := range p.toks {
		out = append(out, t.start)
		if t.kind != tAlnum {
			continue
		}
		for k := t.start + 1; k < t.end; k++ {
			if isLetter(p.src[k-1]) && isDigit(p.src[k]) {
				out = append(out, k)
			}
		}
	}
	return out
}

// ------------------------------------------------------------- SERVICE

type svcCand struct {
	start, end   int
	li, li2      int
	hasLI2       bool
	speed        string
	paren        bool
	unknownSpeed bool // printed symbol not in SpeedKMH
	rep          int
	pen          float64
	warns        []string
	score        float64
}

// serviceAt reads "91V", "109/107R", "(95Y)", "91 V" at i. glued means i
// directly follows the rim with no separator ("R1691V").
func (p *parser) serviceAt(i int, fallback bool) []svcCand {
	c := i
	paren := false
	if p.at(c) == '(' {
		paren = true
		c = p.skipSp(c + 1)
	}
	if fallback && !paren && isAlnum(p.at(c-1)) {
		return nil
	}
	var out []svcCand
	for _, n := range []int{2, 3} {
		li, e, rep, real, ok := p.digits(c, n)
		if !ok || li < 20 || (fallback && real < 1) {
			continue
		}
		if isDigit(p.at(e)) {
			// a longer number continues: not a load index, unless that
			// digit is a speed letter misread (915 -> 91S) ending the token
			l, _, _ := asLetter(p.at(e))
			if _, sp := SpeedKMH[string(l)]; !sp || isDigit(p.at(e+1)) {
				continue
			}
		}
		type dual struct {
			end, li2, rep int
			has           bool
		}
		duals := []dual{{end: e}}
		// "109/107", "109 / 107", and the bar misread "109|107" -> "109I107"
		sl, slRep := p.skipSp(e), 0
		if r := p.at(e); (r == 'I' || r == 'L') && isDigit(p.at(e+1)) {
			sl, slRep = e, 1
		}
		if p.at(sl) == '/' || slRep == 1 {
			d0 := p.skipSp(sl + 1)
			if slRep == 1 {
				d0 = sl + 1
			}
			for _, n2 := range []int{2, 3} {
				if v, e2, r2, real2, ok := p.digits(d0, n2); ok && real2 >= 1 {
					if slRep == 1 && (v >= li || li-v > 8) {
						continue // a bar counts as a slash only for a real dual pair
					}
					duals = append(duals, dual{e2, v, r2 + slRep, true})
				}
			}
		}
		for _, d := range duals {
			s := p.skipSp(d.end)
			cand := svcCand{start: i, li: li, li2: d.li2, hasLI2: d.has, paren: paren, rep: rep + d.rep}
			if p.has(s, "VV") {
				cand.speed, cand.end, cand.rep = "W", s+2, cand.rep+1
			} else if _, known := SpeedKMH[string(p.at(s+1))]; !paren && p.at(s) == '(' && known && p.at(s+2) == ')' {
				cand.speed, cand.end, cand.paren = string(p.at(s+1)), s+3, true // "95(Y)"
			} else if l, repaired, ok := asLetter(p.at(s)); ok && (s == d.end || standalone(p.at(s+1))) {
				// a speed letter separated by a space must stand alone
				// ("115 T"), not start a word ("11T M+S" must not give M)
				if _, known := SpeedKMH[string(l)]; known {
					cand.speed, cand.end = string(l), s+1
					if repaired {
						cand.rep++
					}
				} else if !fallback && !repaired && standalone(p.at(s+1)) {
					// a real letter that is not in tables.go (e.g. ETRTO B/C/G,
					// 50-90 km/h): keep the printed symbol, never guess km/h
					cand.speed, cand.end, cand.unknownSpeed = string(l), s+1, true
					cand.pen += 0.2
					cand.warns = append(cand.warns, "SPEED_SYMBOL_UNKNOWN")
				}
			}
			if cand.speed != "" && isDigit(p.at(cand.end)) {
				cand.pen += 0.15 // "107L105T": a letter glued to more digits is a misread slash, not a speed
			}
			if cand.speed == "" {
				if fallback {
					continue
				}
				cand.end = d.end
				cand.pen += 0.3
				cand.warns = append(cand.warns, "SPEED_SYMBOL_MISSING")
			}
			if fallback && isDigit(p.at(cand.end)) {
				continue // "65R15": a construction+rim, not a service description
			}
			if fallback && isLetter(p.at(cand.end)) && isLetter(p.at(cand.end+1)) {
				continue // "91 VOLVO"-like word, not a service description
			}
			if paren {
				if q := p.skipSp(cand.end); p.at(q) == ')' {
					cand.end = q + 1
				} else {
					cand.pen += 0.05
				}
			}
			p.scoreSvc(&cand, fallback)
			if cand.score > 0 {
				out = append(out, cand)
			}
		}
	}
	return out
}

func (p *parser) scoreSvc(c *svcCand, fallback bool) {
	s := 1.0 - 0.1*float64(c.rep) - c.pen
	if _, ok := LoadIndexKG[c.li]; !ok {
		s -= 0.3
	}
	if c.hasLI2 {
		if _, ok := LoadIndexKG[c.li2]; !ok {
			s -= 0.1
		}
		if c.li2 >= c.li || c.li-c.li2 > 8 {
			s -= 0.2
		}
	}
	if fallback {
		s -= 0.1
	}
	if s < 0.01 {
		s = 0.01
	}
	c.score = s
}

// ------------------------------------------------------------- PIECES

type piece struct{ a, b int }

func (p *parser) text(pc piece) string { return string(p.src[pc.a:pc.b]) }

// pieces: maximal runs of unused alnum runes.
func (p *parser) pieces() []piece {
	var out []piece
	for i := 0; i < len(p.src); {
		if p.at(i) == 0 || !isAlnum(p.src[i]) {
			i++
			continue
		}
		j := i
		for j < len(p.src) && p.at(j) != 0 && isAlnum(p.src[j]) {
			j++
		}
		out = append(out, piece{i, j})
		i = j
	}
	return out
}

// chunks: maximal runs of unused non-space runes (keeps M+S, M/S together).
func (p *parser) chunks() []piece {
	var out []piece
	for i := 0; i < len(p.src); {
		if p.at(i) == 0 || p.src[i] == ' ' {
			i++
			continue
		}
		j := i
		for j < len(p.src) && p.at(j) != 0 && p.src[j] != ' ' {
			j++
		}
		out = append(out, piece{i, j})
		i = j
	}
	return out
}

// ---------------------------------------------------------------- DOT

type dotRead struct {
	found   bool // keyword or fallback found
	keyword bool
	raw     string
	code    string // repaired digits, 3 or 4
	rep     int
}

// dotKeyword reports whether s starts with an OCR-tolerant "DOT".
func dotKeyword(s string) (ok bool, rep int) {
	if len(s) < 3 {
		return false, 0
	}
	if s[:3] == "DOT" {
		return true, 0
	}
	m := []rune(s[:3])
	for k, r := range m {
		if l, repaired, ok := asLetter(r); ok && repaired {
			m[k] = l
			rep++
		}
	}
	a, b, c := m[0], m[1], m[2]
	switch {
	case a == 'D' && b == 'O' && c == 'T':
	case (a == 'O' || a == 'Q') && b == 'O' && c == 'T':
		rep++
	case a == 'D' && (b == 'Q' || b == 'D' || b == 'U') && c == 'T':
		rep++
	case a == 'D' && b == 'O' && (c == 'I' || c == 'Y' || c == 'J'):
		rep++
	default:
		return false, 0
	}
	return rep <= 2, rep
}

func (p *parser) readDOT() dotRead {
	ps := p.pieces()
	for idx, pc := range ps {
		t := p.text(pc)
		kwStart, kwEnd, kwRep, next := -1, 0, 0, idx+1
		if ok, rep := dotKeyword(t); ok {
			kwStart, kwEnd, kwRep = pc.a, pc.a+3, rep
		} else if k := strings.Index(t, "DOT"); k > 0 {
			kwStart, kwEnd = pc.a+k, pc.a+k+3
		} else if len(t) <= 2 && idx+1 < len(ps) && ps[idx+1].a-pc.b == 1 {
			// keyword split by OCR: "DO T 4416", "D OT3118"
			if ok, rep := dotKeyword(t + p.text(ps[idx+1])); ok {
				q := ps[idx+1]
				kwStart, kwEnd, kwRep, next = pc.a, q.a+3-len(t), rep+1, idx+2
				if kwEnd < q.b {
					ps[idx+1] = piece{kwEnd, q.b} // the date glued after the keyword
					next = idx + 1
				}
			}
		}
		if kwStart < 0 {
			continue
		}
		// payload: rest of this piece + following pieces, stop at flags
		var pay []piece
		if kwEnd < pc.b {
			pay = append(pay, piece{kwEnd, pc.b})
		}
		for _, q := range ps[next:] {
			if len(pay) >= 5 {
				break
			}
			if _, isFlag := matchFlag(p.text(q)); isFlag {
				break
			}
			pay = append(pay, q)
		}
		// date code: rightmost 4-digit piece first; then two short adjacent
		// pieces that join to 4 ("34 23", OCR split); then 3-digit (pre-2000)
		for j := len(pay) - 1; j >= 0; j-- {
			if _, _, ok := dateCode(p.text(pay[j]), 4); ok {
				break
			}
			if j == 0 {
				break
			}
			l, r := p.text(pay[j-1]), p.text(pay[j])
			if len(l)+len(r) != 4 || len(l) > 3 || len(r) > 3 || pay[j].a-pay[j-1].b != 1 {
				continue
			}
			code, crep, ok := dateCode(l+r, 4) // "34 23", "31 I8": at most one look-alike
			if !ok || crep > 1 {
				continue
			}
			var raw []string
			for _, q := range pay[:j+1] {
				raw = append(raw, p.text(q))
			}
			p.mark(kwStart, pay[j].b)
			return dotRead{found: true, keyword: true, raw: strings.Join(raw, " "), code: code, rep: 1 + crep + kwRep}
		}
		for _, want := range []int{4, 3} {
			for j := len(pay) - 1; j >= 0; j-- {
				code, rep, ok := dateCode(p.text(pay[j]), want)
				if !ok {
					continue
				}
				var raw []string
				for _, q := range pay[:j+1] {
					raw = append(raw, p.text(q))
				}
				p.mark(kwStart, pay[j].b)
				return dotRead{found: true, keyword: true, raw: strings.Join(raw, " "), code: code, rep: rep + kwRep}
			}
		}
		// keyword without a readable date: consume only the keyword
		if kwRep == 0 || len(pay) > 0 {
			var raw []string
			for _, q := range pay {
				raw = append(raw, p.text(q))
			}
			p.mark(kwStart, kwStart+3)
			return dotRead{found: false, keyword: true, raw: strings.Join(raw, " ")}
		}
	}
	return dotRead{}
}

// dateCode extracts a WWYY (want=4) or pre-2000 WWY (want=3) code from a
// DOT payload piece. Pieces longer than 4 are glued payloads
// ("XXXXXXXX3423"): their last 4 runes are tried.
func dateCode(s string, want int) (code string, rep int, ok bool) {
	conv := func(t string) (string, int, int, bool) {
		var b strings.Builder
		rep, real := 0, 0
		for _, r := range t {
			d, repaired, ok := asDigit(r)
			if !ok {
				return "", 0, 0, false
			}
			if repaired {
				rep++
			} else {
				real++
			}
			b.WriteRune(d)
		}
		return b.String(), rep, real, true
	}
	switch {
	case len(s) == want:
		if c, rep, real, ok := conv(s); ok && real >= 2 {
			return c, rep, true
		}
	case want == 4 && len(s) > 4:
		if c, rep, real, ok := conv(s[len(s)-4:]); ok && real >= 3 && !isDigit(rune(s[len(s)-5])) {
			return c, rep, true
		}
	}
	return "", 0, false
}

// ---------------------------------------------------------------- FLAGS

var flagWords = map[string]string{
	"XL": "XL", "EXTRALOAD": "XL", "REINFORCED": "XL", "REINF": "XL",
	"RF":  "RF",
	"RFT": "RFT", "RUNFLAT": "RFT", "RUN-FLAT": "RFT", "ROF": "RFT", "SSR": "RFT", "ZP": "RFT",
	"RSC": "RFT", "EMT": "RFT", "DSST": "RFT",
	"M+S": "M+S", "M/S": "M+S", "M&S": "M+S", "M.S": "M+S", "MS": "M+S", "M-S": "M+S",
	"3PMSF": "3PMSF", "3PMS": "3PMSF",
}

// ignorable sidewall words that are not junk (no penalty).
var ignorable = map[string]bool{"TUBELESS": true, "TL": true, "RADIAL": true, "TT": true}

// matchFlag returns the canonical flag for a chunk, allowing letter-slot
// OCR repair (X1 -> XL, M+5 -> M+S).
func matchFlag(s string) (string, bool) {
	if f, ok := flagWords[s]; ok {
		return f, true
	}
	for _, one := range []rune{'I', 'L'} {
		m := []rune(s)
		for k, r := range m {
			if r == '1' {
				m[k] = one
			} else if l, rep, ok := asLetter(r); ok && rep {
				m[k] = l
			}
		}
		if f, ok := flagWords[string(m)]; ok {
			return f, true
		}
	}
	return "", false
}

// segmentFlags splits a glued chunk ("XLRFT", "XLM+S", "XL3PMSF") into
// exact flag words covering it entirely, fewest pieces first. nil if none.
func segmentFlags(s string) []string {
	best := make([][]string, len(s)+1)
	ok := make([]bool, len(s)+1)
	ok[0] = true
	for i := 0; i < len(s); i++ {
		if !ok[i] {
			continue
		}
		for w, f := range flagWords {
			j := i + len(w)
			if j <= len(s) && s[i:j] == w {
				cand := append(append([]string{}, best[i]...), f)
				if !ok[j] || len(cand) < len(best[j]) || (len(cand) == len(best[j]) && strings.Join(cand, ",") < strings.Join(best[j], ",")) {
					ok[j], best[j] = true, cand
				}
			}
		}
	}
	if !ok[len(s)] || len(best[len(s)]) < 2 {
		return nil
	}
	return best[len(s)]
}

// --------------------------------------------------------------- DECODE

type parsed struct {
	size     *sizeCand
	svc      *svcCand
	dot      dotRead
	dotNoKW  bool
	flags    []string
	flagRep  int
	junk     []string
	junkRune int
	alnum    int
}

func parse(raw string) (*parser, parsed) {
	src := []rune(normalize(raw))
	p := &parser{src: src, toks: tokenize(src), used: make([]bool, len(src))}
	var out parsed
	for _, r := range src {
		if isAlnum(r) {
			out.alnum++
		}
	}

	starts := p.starts()

	// SIZE: try every candidate start, keep the best.
	for _, i := range starts {
		for _, c := range p.sizeAt(i) {
			if out.size == nil || c.score > out.size.score+1e-9 ||
				(math.Abs(c.score-out.size.score) < 1e-9 && c.end-c.start > out.size.end-out.size.start) {
				cc := c
				out.size = &cc
			}
		}
	}
	if out.size != nil && out.size.score < 0.4 {
		out.size = nil
	}
	if out.size != nil {
		p.mark(out.size.start, out.size.end)
	} else {
		out.size = p.splitSize(starts)
	}

	// SERVICE right after the size.
	if out.size != nil {
		s := p.skipSp(out.size.end)
		glued := s == out.size.end && isDigit(p.at(s))
		for _, c := range p.serviceAt(s, false) {
			if glued {
				c.score -= 0.05
			}
			if out.svc == nil || c.score > out.svc.score {
				cc := c
				out.svc = &cc
			}
		}
		if out.svc != nil && out.svc.score < 0.4 {
			out.svc = nil
		}
		if out.svc != nil {
			p.mark(out.svc.start, out.svc.end)
		}
	}

	// DOT with keyword (protects its payload from the fallback readers).
	out.dot = p.readDOT()

	// SERVICE fallback: anywhere left (size missing, or service elsewhere).
	if out.svc == nil {
		for _, i := range starts {
			for _, c := range p.serviceAt(i, true) {
				if out.svc == nil || c.score > out.svc.score {
					cc := c
					out.svc = &cc
				}
			}
		}
		if out.svc != nil && out.svc.score < 0.5 {
			out.svc = nil
		}
		if out.svc != nil {
			p.mark(out.svc.start, out.svc.end)
		}
	}

	// FLAGS: single chunks, then two-word phrases.
	seen := map[string]bool{}
	addFlag := func(f string) {
		if !seen[f] {
			seen[f] = true
			out.flags = append(out.flags, f)
		}
	}
	ch := p.chunks()
	for k := 0; k < len(ch); k++ {
		t := p.text(ch[k])
		if k+1 < len(ch) {
			two := t + p.text(ch[k+1])
			if f, ok := flagWords[two]; ok {
				addFlag(f)
				p.mark(ch[k].a, ch[k+1].b)
				k++
				continue
			}
		}
		if f, ok := matchFlag(t); ok {
			if _, exact := flagWords[t]; !exact {
				out.flagRep++
			}
			addFlag(f)
			p.mark(ch[k].a, ch[k].b)
		} else if fs := segmentFlags(t); fs != nil {
			for _, f := range fs {
				addFlag(f)
			}
			p.mark(ch[k].a, ch[k].b)
		}
	}
	if out.size != nil && out.size.class == "C" {
		addFlag("C")
	}

	// DOT without keyword: the last remaining piece, 4 real digits, valid week.
	if !out.dot.found && !out.dot.keyword {
		ps := p.pieces()
		if n := len(ps); n > 0 {
			last := ps[n-1]
			t := p.text(last)
			after := out.size == nil || last.a >= out.size.end
			if len(t) == 4 && after && allDigits(t) {
				if w, _ := strconv.Atoi(t[:2]); w >= 1 && w <= 53 {
					p.mark(last.a, last.b)
					out.dot = dotRead{found: true, raw: t, code: t}
					out.dotNoKW = true
				}
			}
		}
	}

	// JUNK: whatever alnum is left.
	for _, pc := range p.pieces() {
		t := p.text(pc)
		if ignorable[t] {
			continue
		}
		out.junk = append(out.junk, t)
		out.junkRune += pc.b - pc.a
	}
	return p, out
}

func standalone(r rune) bool { return r == 0 || r == ' ' || r == ')' }

func allDigits(s string) bool {
	for _, r := range s {
		if !isDigit(r) {
			return false
		}
	}
	return s != ""
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

func addWarn(r *schema.TyreResult, w string) {
	for _, x := range r.Warnings {
		if x == w {
			return
		}
	}
	r.Warnings = append(r.Warnings, w)
}

// build turns a parse into rodi.tyre.v1. It also returns the plausibility
// score used by Scorer.
func build(raw string, pr parsed, ref time.Time, mode AgeMode, level int, element, source string) (*schema.TyreResult, float64) {
	r := schema.NewTyreResult(level, element, source)
	r.RawText = schema.Ptr(raw)
	r.FieldsConfidence = map[string]float64{}
	var norm []string
	repaired := false

	// SIZE
	sizeConf := 0.0
	if s := pr.size; s != nil {
		sizeConf = s.score
		if s.class != "" {
			r.TyreClass = schema.Ptr(s.class)
		}
		full := !s.split
		if full || s.hasWidth {
			r.WidthMM = schema.Ptr(s.width)
		}
		if s.hasAspect {
			r.AspectPct = schema.Ptr(s.aspect)
		}
		if full || s.hasRim {
			r.Construction = schema.Ptr(s.constr)
			r.ZR = s.zr
			r.RimIn = schema.Ptr(s.rim)
		}
		for _, w := range s.warns {
			addWarn(r, w)
		}
		if s.rep > 0 {
			repaired = true
		}
		var b strings.Builder
		if s.classPrefix {
			b.WriteString(s.class)
		}
		if r.WidthMM != nil {
			b.WriteString(strconv.Itoa(s.width))
			if s.hasAspect {
				b.WriteString("/" + strconv.Itoa(s.aspect))
			}
		}
		if r.RimIn != nil {
			if b.Len() > 0 {
				b.WriteString(" ")
			}
			if s.zr {
				b.WriteString("Z")
			}
			b.WriteString(s.constr + strconv.FormatFloat(s.rim, 'f', -1, 64))
		}
		if s.class != "" && !s.classPrefix {
			b.WriteString(s.class)
		}
		norm = append(norm, b.String())
		r.FieldsConfidence["size"] = round2(sizeConf)
	} else {
		addWarn(r, "SIZE_UNPARSED")
	}

	// SERVICE
	svcConf := 0.0
	if s := pr.svc; s != nil {
		svcConf = s.score
		r.LoadIndex = schema.Ptr(s.li)
		if kg, ok := LoadIndexKG[s.li]; ok {
			r.LoadKG = schema.Ptr(kg)
		} else {
			addWarn(r, "LOAD_INDEX_UNKNOWN")
		}
		if s.hasLI2 {
			r.LoadIndexDual = schema.Ptr(s.li2)
			if kg, ok := LoadIndexKG[s.li2]; ok {
				r.LoadKGDual = schema.Ptr(kg)
			} else {
				addWarn(r, "LOAD_INDEX_UNKNOWN")
			}
		}
		if s.speed != "" {
			r.SpeedSymbol = schema.Ptr(s.speed)
			if kmh, ok := SpeedKMH[s.speed]; ok {
				r.SpeedKMH = schema.Ptr(kmh)
			}
			r.SpeedOpenEnded = s.paren
		}
		if s.hasLI2 && s.li2 >= s.li {
			addWarn(r, "LOAD_INDEX_DUAL_NOT_LOWER")
		}
		for _, w := range s.warns {
			addWarn(r, w)
		}
		if s.rep > 0 {
			repaired = true
		}
		// load index vs width plausibility (crude band, catches 19<->91 swaps)
		if pr.size != nil && r.WidthMM != nil && !loadPlausible(s.li, pr.size.width) {
			addWarn(r, "LOAD_INDEX_IMPLAUSIBLE")
			svcConf *= 0.8 // "215/45 R17 61W": likely a misread digit; keep the value, flag it amber
		}
		t := strconv.Itoa(s.li)
		if s.hasLI2 {
			t += "/" + strconv.Itoa(s.li2)
		}
		t += s.speed
		if s.paren {
			t = "(" + t + ")"
		}
		norm = append(norm, t)
		r.FieldsConfidence["load_speed"] = round2(svcConf)
	} else {
		addWarn(r, "SERVICE_UNPARSED")
	}
	if r.ZR && r.SpeedSymbol == nil {
		r.SpeedKMH = schema.Ptr(240)
		r.SpeedOpenEnded = true
		addWarn(r, "SPEED_FROM_ZR")
	}

	r.Flags = append(r.Flags, pr.flags...)
	norm = append(norm, pr.flags...)
	if pr.flagRep > 0 {
		repaired = true
	}

	// DOT
	dotConf, dotValid := 0.0, false
	d := pr.dot
	if d.keyword || d.found {
		r.DOTRaw = schema.Ptr(d.raw)
	}
	switch {
	case d.found && len(d.code) == 4:
		dotConf = 1 - 0.1*float64(d.rep)
		if pr.dotNoKW {
			dotConf -= 0.3
			addWarn(r, "DOT_KEYWORD_MISSING")
		}
		if d.rep > 0 {
			repaired = true
		}
		week, year, _ := DOTDate(d.code)
		r.DOTWeek, r.DOTYear = schema.Ptr(week), schema.Ptr(year)
		monday, err := ISOWeekMonday(year, week)
		switch {
		case err != nil:
			addWarn(r, "DOT_WEEK_INVALID")
			dotConf *= 0.5
		case monday.After(ref):
			r.ManufacturedOn = schema.Ptr(monday.Format("2006-01-02"))
			addWarn(r, "DOT_IN_FUTURE")
			dotConf *= 0.5
		default:
			dotValid = true
			r.ManufacturedOn = schema.Ptr(monday.Format("2006-01-02"))
			y, m := ageOf(mode, monday, year, ref)
			r.AgeYears, r.AgeMonths = schema.Ptr(y), schema.Ptr(m)
		}
		norm = append(norm, "DOT "+d.code)
	case d.found && len(d.code) == 3:
		w, _ := strconv.Atoi(d.code[:2])
		r.DOTWeek = schema.Ptr(w)
		addWarn(r, "PRE_2000_DOT")
		dotConf = 0.5
		if w < 1 || w > 53 {
			addWarn(r, "DOT_WEEK_INVALID")
			dotConf = 0.25
		}
		norm = append(norm, "DOT "+d.code)
	case d.keyword:
		addWarn(r, "DOT_DATE_UNPARSED")
	default:
		addWarn(r, "NO_DOT")
	}
	if dotConf > 0 {
		r.FieldsConfidence["dot"] = round2(dotConf)
	}

	if repaired {
		addWarn(r, "OCR_REPAIRED")
	}
	if len(pr.junk) > 0 {
		addWarn(r, "JUNK_IGNORED")
	}

	// overall confidence: weakest decoded field, scaled down for missing core fields
	conf := 1.0
	any := false
	for _, c := range []float64{sizeConf, svcConf, dotConf} {
		if c > 0 {
			any = true
			conf = math.Min(conf, c)
		}
	}
	if !any {
		conf = 0
	}
	if pr.size == nil {
		conf *= 0.5
	}
	if pr.svc == nil {
		conf *= 0.8
	}
	conf -= 0.05 * float64(pr.flagRep)
	conf -= math.Min(0.1, 0.05*float64(len(pr.junk)))
	conf = math.Max(0, conf)
	r.Confidence = schema.Ptr(round2(conf))
	if len(norm) > 0 {
		r.Normalized = schema.Ptr(strings.Join(norm, " "))
	}
	r.OK = any || r.WidthMM != nil
	if !r.OK {
		r.Error = "no tyre code found in input"
	}

	// plausibility for L2 ranking
	score := 0.5*sizeConf + 0.3*svcConf
	if dotValid {
		score += 0.2 * dotConf
	} else {
		score += 0.05 * dotConf
	}
	if pr.size != nil && pr.svc != nil && r.WidthMM != nil {
		if loadPlausible(pr.svc.li, pr.size.width) {
			score += 0.03
		} else {
			score -= 0.1
		}
	}
	if pr.alnum > 0 {
		score *= 1 - 0.5*float64(pr.junkRune)/float64(pr.alnum)
	}
	score = math.Max(0, math.Min(1, score))
	return r, round2(score)
}

// Decode implements Decoder.
func (p Parser) Decode(ctx context.Context, element, raw string, ref time.Time) (*schema.TyreResult, error) {
	t0 := time.Now()
	if strings.TrimSpace(raw) == "" {
		r := schema.NewTyreResult(1, element, "text")
		r.RawText = schema.Ptr(raw)
		r.Warnings = append(r.Warnings, "EMPTY_INPUT")
		r.Confidence = schema.Ptr(0.0)
		r.Fail(fmt.Errorf("empty input"))
		return r, nil
	}
	_, pr := parse(raw)
	r, _ := build(raw, pr, ref, p.AgeMode, 1, element, "text")
	r.ElapsedMS = time.Since(t0).Milliseconds()
	return r, nil
}

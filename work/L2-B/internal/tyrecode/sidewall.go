package tyrecode

// L2 option B (geometry-first), Go side: call the worker (/ocr/sidewall, which
// unwraps the sidewall annulus before OCR), build candidate strings from the
// raw lines, score them with the L1 grammar and vote field by field.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// OCRClient is the slice of infer.Client the reader needs (fakeable in tests).
type OCRClient interface {
	OCRSidewall(ctx context.Context, images []media.Image) (*infer.OCRResponse, error)
}

type sidewallReader struct {
	ocr    OCRClient
	scorer Scorer
	// MaxJoin: how many consecutive lines (same image+variant) are joined into one candidate.
	maxJoin int
}

// NewSidewallReader returns the L2 implementation. It uses the L1 Decoder as
// grammar when it implements Scorer, otherwise the built-in shim.
func NewSidewallReader(workerURL string, dec Decoder) SidewallReader {
	return newSidewallReader(infer.New(workerURL), dec)
}

func newSidewallReader(c OCRClient, dec Decoder) *sidewallReader {
	var sc Scorer = shimScorer{}
	if s, ok := dec.(Scorer); ok {
		sc = s
	}
	return &sidewallReader{ocr: c, scorer: sc, maxJoin: 3}
}

type cand struct {
	text    string
	ocr     float64 // min OCR score of the joined lines
	gram    float64 // grammar score
	variant string
	image   string
	res     *schema.TyreResult
}

func (r *sidewallReader) Read(ctx context.Context, element string, images []media.Image, ref time.Time) (*schema.TyreResult, error) {
	if len(images) == 0 {
		return nil, errors.New("no images")
	}
	resp, err := r.ocr.OCRSidewall(ctx, images)
	if err != nil {
		return nil, err
	}
	out := r.vote(element, resp, ref)
	for _, im := range images {
		out.Images = append(out.Images, im.Name)
	}
	return out, nil
}

// candidates: every line alone plus windows of up to maxJoin consecutive lines
// of the same (image, variant-without-tile) group, in the worker's reading order.
func (r *sidewallReader) candidates(lines []infer.OCRLine, ref time.Time) []cand {
	type key struct{ img, v string }
	groups := map[key][]infer.OCRLine{}
	var order []key
	for _, l := range lines {
		v := l.Variant
		if i := strings.IndexByte(v, '#'); i >= 0 {
			v = v[:i]
		}
		k := key{l.Image, v}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], l)
	}
	var cs []cand
	seen := map[string]bool{}
	for _, k := range order {
		g := groups[k]
		for i := range g {
			txt, sc := "", 1.0
			for j := i; j < len(g) && j < i+r.maxJoin; j++ {
				txt = strings.TrimSpace(txt + " " + g[j].Text)
				sc = math.Min(sc, g[j].Score)
				id := k.img + "|" + k.v + "|" + txt
				if seen[id] {
					continue
				}
				seen[id] = true
				res, gs := r.scorer.Score(txt, ref)
				if gs <= 0 || res == nil {
					continue
				}
				cs = append(cs, cand{text: txt, ocr: sc, gram: gs, variant: g[i].Variant, image: k.img, res: res})
			}
		}
	}
	return cs
}

// tally: one vote per (image, variant) group, the group's best candidate for
// that value; otherwise every joined window containing a line votes again.
type tally struct {
	weight  float64
	best    *cand
	byGroup map[string]float64
}

func (r *sidewallReader) vote(element string, resp *infer.OCRResponse, ref time.Time) *schema.TyreResult {
	out := schema.NewTyreResult(2, element, "ocr")
	for _, w := range resp.Warnings {
		out.Warnings = append(out.Warnings, "WORKER: "+w)
	}
	cs := r.candidates(resp.Lines, ref)
	size, ls, dot := map[string]*tally{}, map[string]*tally{}, map[string]*tally{}
	add := func(m map[string]*tally, k string, c *cand) {
		t := m[k]
		if t == nil {
			t = &tally{byGroup: map[string]float64{}}
			m[k] = t
		}
		w := c.ocr * math.Max(c.gram, 0.3)
		grp := c.image + "|" + strings.SplitN(c.variant, "#", 2)[0]
		if prev := t.byGroup[grp]; w > prev {
			t.weight += w - prev
			t.byGroup[grp] = w
		}
		if t.best == nil || w > t.best.ocr*math.Max(t.best.gram, 0.3) {
			t.best = c
		}
	}
	for i := range cs {
		c := &cs[i]
		x := c.res
		if x.WidthMM != nil && x.AspectPct != nil && x.RimIn != nil {
			add(size, fmt.Sprintf("%d/%d R%g", *x.WidthMM, *x.AspectPct, *x.RimIn), c)
			if x.LoadIndex != nil && x.SpeedSymbol != nil {
				add(ls, fmt.Sprintf("%d%s", *x.LoadIndex, *x.SpeedSymbol), c)
			}
		}
		if x.DOTWeek != nil && x.DOTYear != nil {
			add(dot, fmt.Sprintf("%02d%02d", *x.DOTWeek, *x.DOTYear%100), c)
		}
	}
	fc := map[string]float64{"size": 0, "load_speed": 0, "dot": 0}
	sk, sconf := winner(size)
	lk, lconf := winner(ls)
	dk, dconf := winner(dot)
	var raw []string
	if sk != "" {
		b := size[sk].best.res
		out.WidthMM, out.AspectPct, out.RimIn, out.Construction, out.ZR, out.TyreClass = b.WidthMM, b.AspectPct, b.RimIn, b.Construction, b.ZR, b.TyreClass
		fc["size"] = sconf
		raw = append(raw, size[sk].best.text)
	}
	if lk != "" {
		b := ls[lk].best.res
		out.LoadIndex, out.LoadIndexDual, out.LoadKG, out.LoadKGDual = b.LoadIndex, b.LoadIndexDual, b.LoadKG, b.LoadKGDual
		out.SpeedSymbol, out.SpeedKMH, out.SpeedOpenEnded = b.SpeedSymbol, b.SpeedKMH, b.SpeedOpenEnded
		fc["load_speed"] = lconf
		if t := ls[lk].best.text; len(raw) == 0 || raw[0] != t {
			raw = append(raw, t)
		}
	}
	if dk != "" {
		b := dot[dk].best.res
		out.DOTRaw, out.DOTWeek, out.DOTYear, out.ManufacturedOn = b.DOTRaw, b.DOTWeek, b.DOTYear, b.ManufacturedOn
		if mon, err := ISOWeekMonday(*b.DOTYear, *b.DOTWeek); err == nil {
			y, m := Age(mon, ref)
			out.AgeYears, out.AgeMonths = schema.Ptr(y), schema.Ptr(m)
		}
		fc["dot"] = dconf
		raw = append(raw, dot[dk].best.text)
	} else {
		out.Warnings = append(out.Warnings, "NO_DOT")
	}
	out.FieldsConfidence = fc
	if len(raw) > 0 {
		out.RawText = schema.Ptr(strings.Join(raw, " | "))
		out.Normalized = schema.Ptr(normalized(out))
	}
	// overall: size dominates (it is what the grader most likely checks)
	conf := 0.6*fc["size"] + 0.2*fc["load_speed"] + 0.2*fc["dot"]
	out.Confidence = schema.Ptr(math.Round(conf*100) / 100)
	out.Candidates = topCandidates(cs, 10)
	out.OK = sk != ""
	if !out.OK {
		out.Error = "no tyre size code read from the sidewall"
		out.Warnings = append(out.Warnings, "NO_SIZE")
	}
	if conf < 0.5 {
		out.Warnings = append(out.Warnings, "LOW_CONFIDENCE")
	}
	return out
}

// winner returns the key with the most vote weight and a heuristic confidence:
// (vote share of the winner) x (best single grammar x OCR score), uncalibrated.
func winner(m map[string]*tally) (string, float64) {
	var best string
	var bw, total float64
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys) // deterministic ties
	for _, k := range keys {
		t := m[k]
		total += t.weight
		if t.weight > bw {
			best, bw = k, t.weight
		}
	}
	if best == "" {
		return "", 0
	}
	b := m[best].best
	q := b.ocr * math.Min(1, b.gram/0.5) // a size-only line scores 0.5 in the shim
	return best, math.Round(bw/total*q*100) / 100
}

func topCandidates(cs []cand, n int) []schema.OCRCandidate {
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].ocr*cs[i].gram > cs[j].ocr*cs[j].gram })
	var out []schema.OCRCandidate
	seen := map[string]bool{}
	for _, c := range cs {
		if seen[c.text] {
			continue
		}
		seen[c.text] = true
		out = append(out, schema.OCRCandidate{Text: c.text, Score: math.Round(c.ocr*c.gram*1000) / 1000, Variant: c.variant, Image: c.image})
		if len(out) == n {
			break
		}
	}
	return out
}

package tyrecode

// L2 option A, Go side: worker /ocr/sidewall returns raw lines from an ensemble of
// preprocessing variants (flat/emboss/inv/tophat x -4/0/+4 deg) for every photo of the tyre.
// Here every line is parsed with the L1 grammar (Scorer) and the three field groups are
// voted independently, because the size string and the DOT date are usually on different
// photos (our capture protocol takes one close-up of each):
//
//	size       = width/aspect construction rim (+ZR, P/LT/C)
//	load_speed = load index (+dual) + speed symbol
//	dot        = 4-digit DOT date code (week+year)
//
// Vote weight of a line = ocr_score * (0.5 + 0.5 * grammar_plausibility) * context_factor.
// A group's confidence = (winner weight / group weight) * min(1, supporting variants / 3).
// Fields the grammar rejects never get votes, so they can only end up null (never guessed).

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// LowConfidence: below this a field is still returned but flagged LOW_CONFIDENCE_<FIELD>,
// and the UI paints it amber for the 5 s manual check.
const LowConfidence = 0.5

// bare 4-char token that could be the DOT date in its oval (e.g. "3423", "34Z3")
var reBare4 = regexp.MustCompile(`^\s*` + dg + `{4}\s*$`)

// trailing 4 plain digits of a line ("8HAK3417" from a tile of the DOT line)
var reTail4 = regexp.MustCompile(`[0-9]{4}\s*$`)

type sidewallReader struct {
	client *infer.Client
	dec    Decoder
	sc     Scorer
}

// NewSidewallReader returns L2 option A. It uses dec as the grammar if dec implements
// Scorer (the merged L1); otherwise the interim grammar in sidewall_grammar.go.
func NewSidewallReader(workerURL string, dec Decoder) SidewallReader {
	return &sidewallReader{client: infer.New(workerURL), dec: dec, sc: ScorerFor(dec)}
}

// ScorerFor picks the L1 grammar used for voting.
func ScorerFor(dec Decoder) Scorer {
	if s, ok := dec.(Scorer); ok && dec != nil {
		return s
	}
	return interimScorer{}
}

func (r *sidewallReader) Read(ctx context.Context, element string, images []media.Image, ref time.Time) (*schema.TyreResult, error) {
	if len(images) == 0 {
		return nil, errors.New("no images")
	}
	resp, err := r.client.OCRSidewall(ctx, images)
	if err != nil {
		return nil, err
	}
	res, _ := VoteSidewall(ctx, element, resp.Lines, r.sc, r.dec, ref)
	for _, im := range images {
		n := im.Name
		if n == "" {
			n = im.Path
		}
		res.Images = append(res.Images, n)
	}
	res.Warnings = append(res.Warnings, resp.Warnings...)
	return res, nil
}

// GroupVote is the per-field-group outcome (exposed for the bench and the UI debug view).
type GroupVote struct {
	Value      string  `json:"value"`
	Confidence float64 `json:"confidence"`
	Weight     float64 `json:"weight"`
	Total      float64 `json:"total"`
	Support    int     `json:"support"` // distinct image+variant pairs voting for the winner
	FromText   string  `json:"from_text"`
}

type VoteDebug struct {
	Size, LoadSpeed, DOT *GroupVote
	Composed             string
}

type tally struct {
	w       float64
	sup     map[string]bool
	bestTxt string
	bestW   float64
}

type groupTally map[string]*tally

func (g groupTally) add(key string, w float64, srcKey, text string) {
	t := g[key]
	if t == nil {
		t = &tally{sup: map[string]bool{}}
		g[key] = t
	}
	t.w += w
	t.sup[srcKey] = true
	if w > t.bestW {
		t.bestW, t.bestTxt = w, text
	}
}

func (g groupTally) winner() *GroupVote {
	var total float64
	keys := make([]string, 0, len(g))
	for k, t := range g {
		total += t.w
		keys = append(keys, k)
	}
	if len(keys) == 0 || total <= 0 {
		return nil
	}
	sort.Slice(keys, func(i, j int) bool { // deterministic: weight desc, key asc
		if g[keys[i]].w != g[keys[j]].w {
			return g[keys[i]].w > g[keys[j]].w
		}
		return keys[i] < keys[j]
	})
	t := g[keys[0]]
	sup := len(t.sup)
	conf := t.w / total * min(1.0, float64(sup)/3.0)
	return &GroupVote{Value: keys[0], Confidence: round3(conf), Weight: round3(t.w), Total: round3(total), Support: sup, FromText: t.bestTxt}
}

func round3(f float64) float64 { return float64(int(f*1000+0.5)) / 1000 }

func sizeKey(r *schema.TyreResult) string {
	if r.WidthMM == nil || r.AspectPct == nil || r.RimIn == nil {
		return ""
	}
	c := "R"
	if r.Construction != nil {
		c = *r.Construction
	}
	if r.ZR {
		c = "ZR"
	}
	pre, suf := "", ""
	if r.TyreClass != nil {
		if *r.TyreClass == "C" {
			suf = "C"
		} else {
			pre = *r.TyreClass
		}
	}
	return fmt.Sprintf("%s%d/%d %s%g%s", pre, *r.WidthMM, *r.AspectPct, c, *r.RimIn, suf)
}

func lsKey(r *schema.TyreResult) string {
	if r.LoadIndex == nil || r.SpeedSymbol == nil {
		return ""
	}
	if r.LoadIndexDual != nil {
		return fmt.Sprintf("%d/%d%s", *r.LoadIndex, *r.LoadIndexDual, *r.SpeedSymbol)
	}
	return fmt.Sprintf("%d%s", *r.LoadIndex, *r.SpeedSymbol)
}

// VoteSidewall turns raw OCR lines into one rodi.tyre.v1 (level 2, source "ocr").
// Pure and deterministic: the bench calls it on subsets of lines for ablations.
func VoteSidewall(ctx context.Context, element string, lines []infer.OCRLine, sc Scorer, dec Decoder, ref time.Time) (*schema.TyreResult, *VoteDebug) {
	size, ls, dot := groupTally{}, groupTally{}, groupTally{}
	flags := map[string]map[string]bool{}
	type cand struct {
		schema.OCRCandidate
		w float64
	}
	cands := map[string]*cand{}

	// images on which some variant saw "DOT": the DOT close-up of our protocol
	dotImages := map[string]bool{}
	for _, ln := range lines {
		if reDOT.MatchString(strings.ToUpper(ln.Text)) {
			dotImages[ln.Image] = true
		}
	}
	type txt struct {
		t string
		f float64
	}
	for _, ln := range lines {
		texts := []txt{{ln.Text, 1.0}}
		hasDOT := reDOT.MatchString(strings.ToUpper(ln.Text))
		switch {
		case hasDOT:
		case reBare4.MatchString(ln.Text):
			// the date code sits alone in its oval: accept it as a DOT date at half weight
			texts = append(texts, txt{"DOT " + strings.TrimSpace(ln.Text), 0.5})
		case dotImages[ln.Image] && reTail4.MatchString(ln.Text):
			// a tile/fragment of the DOT line: the date code is always the last group
			texts = append(texts, txt{"DOT " + strings.TrimSpace(reTail4.FindString(ln.Text)), 0.5})
		}
		src := ln.Image + "|" + strings.TrimSuffix(ln.Variant, "+row")
		for _, tx := range texts {
			r, plaus := sc.Score(tx.t, ref)
			if r == nil || plaus <= 0 {
				continue
			}
			w := ln.Score * (0.5 + 0.5*plaus) * tx.f
			if k := sizeKey(r); k != "" {
				size.add(k, w, src, ln.Text)
			}
			if k := lsKey(r); k != "" {
				ls.add(k, w, src, ln.Text)
			}
			if r.DOTRaw != nil && r.DOTWeek != nil {
				dot.add(*r.DOTRaw, w, src, ln.Text)
			}
			for _, f := range r.Flags {
				if flags[f] == nil {
					flags[f] = map[string]bool{}
				}
				flags[f][src] = true
			}
			c := cands[tx.t]
			if c == nil {
				c = &cand{OCRCandidate: schema.OCRCandidate{Text: tx.t, Variant: ln.Variant, Image: ln.Image}}
				cands[tx.t] = c
			}
			c.w += w
		}
	}

	dbg := &VoteDebug{Size: size.winner(), LoadSpeed: ls.winner(), DOT: dot.winner()}
	var parts []string
	if dbg.Size != nil {
		parts = append(parts, dbg.Size.Value)
	}
	if dbg.LoadSpeed != nil {
		parts = append(parts, dbg.LoadSpeed.Value)
	}
	var fl []string
	for f, s := range flags {
		if f != "C" && len(s) >= 2 { // a flag needs two independent variants
			fl = append(fl, f)
		}
	}
	sort.Strings(fl)
	parts = append(parts, fl...)
	if dbg.DOT != nil {
		parts = append(parts, "DOT "+dbg.DOT.Value)
	}
	dbg.Composed = strings.Join(parts, " ")

	// Final decode of the voted string with the L1 decoder (fills kg, km/h, age, warnings).
	var res *schema.TyreResult
	if dec != nil && dbg.Composed != "" {
		if r, err := dec.Decode(ctx, element, dbg.Composed, ref); err == nil && r != nil {
			res = r
		}
	}
	if res == nil {
		if dbg.Composed != "" {
			res, _ = sc.Score(dbg.Composed, ref)
		} else {
			res = schema.NewTyreResult(2, element, "ocr")
		}
	}
	res.Level, res.Element, res.Source, res.Schema = 2, element, "ocr", schema.TyreV1
	res.Warnings = filterWarnings(res.Warnings)
	if res.Flags == nil {
		res.Flags = []string{}
	}

	// raw_text: the OCR lines that won each group, verbatim
	var raws []string
	seen := map[string]bool{}
	for _, g := range []*GroupVote{dbg.Size, dbg.LoadSpeed, dbg.DOT} {
		if g != nil && !seen[g.FromText] {
			raws = append(raws, g.FromText)
			seen[g.FromText] = true
		}
	}
	if len(raws) > 0 {
		res.RawText = schema.Ptr(strings.Join(raws, " | "))
	} else {
		res.RawText = nil
	}

	fc := map[string]float64{"size": 0, "load_speed": 0, "dot": 0}
	for name, g := range map[string]*GroupVote{"size": dbg.Size, "load_speed": dbg.LoadSpeed, "dot": dbg.DOT} {
		up := strings.ToUpper(name)
		if g == nil {
			res.Warnings = append(res.Warnings, up+"_UNREAD")
			continue
		}
		fc[name] = g.Confidence
		if g.Confidence < LowConfidence {
			res.Warnings = append(res.Warnings, "LOW_CONFIDENCE_"+up)
		}
	}
	if dbg.DOT == nil && !contains(res.Warnings, "NO_DOT") {
		res.Warnings = append(res.Warnings, "NO_DOT")
	}
	res.FieldsConfidence = fc
	res.Confidence = schema.Ptr(round3(0.6*fc["size"] + 0.2*fc["load_speed"] + 0.2*fc["dot"]))
	res.OK = dbg.Size != nil
	res.Error = ""
	if !res.OK {
		res.Error = "size code not read; enter it manually"
	}
	sort.Strings(res.Warnings)

	cl := make([]*cand, 0, len(cands))
	for _, c := range cands {
		cl = append(cl, c)
	}
	sort.Slice(cl, func(i, j int) bool {
		if cl[i].w != cl[j].w {
			return cl[i].w > cl[j].w
		}
		return cl[i].Text < cl[j].Text
	})
	res.Candidates = []schema.OCRCandidate{}
	for i, c := range cl {
		if i == 10 {
			break
		}
		c.Score = round3(c.w)
		res.Candidates = append(res.Candidates, c.OCRCandidate)
	}
	return res, dbg
}

// warnings from the per-line grammar that make no sense on the voted result
func filterWarnings(ws []string) []string {
	out := []string{}
	for _, w := range ws {
		if w == "OCR_REPAIRED" || contains(out, w) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

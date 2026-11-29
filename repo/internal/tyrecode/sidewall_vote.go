package tyrecode

// L2 OCR vote (review merge: option A's field-group vote + option B's line joining and
// one-vote-per-group rule, on the merged L1 grammar).
//
// The worker returns raw lines from many views of the same photos: option A's close-up
// ensemble ("flat@0", "inv@0#t2", "gray@0+row", ...; also "flat@-4", "flat@4" when
// RODI_OCR_ROTATIONS adds angles) and, on whole-wheel photos, option B's unwrapped strip
// ("unwrap:flat:out"). Every line, plus windows of up to 3 consecutive lines of
// the same (image, variant), is judged by the L1 grammar: the literal parse first (Parser.Score)
// and, when that leaves a field missing or rejected, L1's bounded repair search (Candidates).
// Three field groups are voted independently, because our protocol puts size and DOT on
// different photos and a half-read line still carries the half it got right:
//
//	size        width/aspect construction rim (+ZR, P/LT/C)
//	load_speed  load index (+dual) + speed symbol
//	dot         4-digit DOT date code (week+year)
//
// weight(line, value) = ocr_score * (0.5 + 0.5 * candidate_score) * context_factor, where
// candidate_score = L1 plausibility * 0.8^edit_cost. One (image, variant) group casts at most one
// vote per value (its best line), so joins and "+row" lines cannot stuff the ballot.
// confidence = winner_weight / all_weight * min(1, supporting_views / SupportFull), where a
// "view" is one preprocessing variant of one photo, except that all unwrap variants of a photo
// are ONE view (flat/inv of the same strip misread together: measured, see REVIEW.md), so a
// whole-wheel photo alone stays amber.
//
// Rotation weight: until 2026-11-29 the worker read every contrast kind at -4°, 0° and +4°, and
// every number here (SupportFull 3, the two-view flag rule, the 66-tyre bench) was tuned on
// that. The worker now reads each kind at 0° only by default (half the OCR time, same reads on
// the synthetic bench). So that the vote sees the same evidence, a full-frame 0° group counts
// as legacyRotations groups (in the weight sums, the support and the flag rule) when the
// response holds no rotated direct line: the vote is then exactly the old vote on the old
// 3-angle output with identical reads at each angle. With RODI_OCR_ROTATIONS=-4,0,4 every
// group counts 1, as before. Tiles ("#t1", never rotated), "+row" joins (they belong to their
// parent group) and unwrap strips keep their weights. See rotationWeight.
// A value the grammar rejects (unusual width, LI not in the table, invalid or future DOT week...)
// casts no vote, so it can only end up null: never guessed.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

// LowConfidence: below this a field is still returned but flagged LOW_CONFIDENCE_<FIELD>, the
// UI paints it amber for the 5 s manual check, and the (optional) VLM fallback is consulted.
const LowConfidence = 0.5

// L2 field group names (fields_confidence keys).
const (
	FieldSize      = "size"
	FieldLoadSpeed = "load_speed"
	FieldDOT       = "dot"
)

var l2Fields = []string{FieldSize, FieldLoadSpeed, FieldDOT}

// VoteOptions tune the vote. Zero values take the defaults.
type VoteOptions struct {
	AgeMode     AgeMode
	SupportFull int     // supporting views for full confidence (default 3; rotation-weighted, see rotationWeight)
	MaxJoin     int     // consecutive lines joined into one candidate (default 3; 1 = off)
	Repair      bool    // also vote L1 Candidates repairs when the literal parse is incomplete (default off: measured worse, see REVIEW.md)
	RepairTopK  int     // repair hypotheses kept per text (default 3)
	RepairMin   float64 // literal plausibility below which repairs are tried (default 0.75)
	MinConf     float64 // a winner below this confidence is not emitted (null + <FIELD>_TOO_UNCERTAIN); default 0.15
}

// DefaultVoteOptions is what the reader and the bench use.
func DefaultVoteOptions() VoteOptions {
	return VoteOptions{AgeMode: AgeModeFromEnv(), SupportFull: 3, MaxJoin: 3, Repair: false, RepairTopK: 3, RepairMin: 0.75, MinConf: 0.15}
}

// GroupVote is the outcome for one field group (bench and UI debug view).
type GroupVote struct {
	Value      string  `json:"value"`
	Confidence float64 `json:"confidence"`
	Weight     float64 `json:"weight"`
	Total      float64 `json:"total"`
	Support    int     `json:"support"`   // independent views voting for the winner (see viewOf)
	FromText   string  `json:"from_text"` // verbatim OCR text of the winner's best vote
	Repaired   bool    `json:"repaired"`  // winner's best vote needed an L1 repair
}

// OCRVote is the pure result of VoteOCR.
type OCRVote struct {
	Size, LoadSpeed, DOT *GroupVote
	Flags                []string
	Composed             string                // "205/55R16 91V XL DOT 3423": decoded once by L1
	Texts                []string              // NormField of every line (VLM support check)
	Top                  []schema.OCRCandidate // best texts by weight (audit trail)
	Lines                int
	Dropped              []string // winners below MinConf (not emitted)
}

// Field returns the group vote by field name.
func (v *OCRVote) Field(f string) *GroupVote {
	switch f {
	case FieldSize:
		return v.Size
	case FieldLoadSpeed:
		return v.LoadSpeed
	case FieldDOT:
		return v.DOT
	}
	return nil
}

// Conf returns the confidence of field f (0 if not voted).
func (v *OCRVote) Conf(f string) float64 {
	if g := v.Field(f); g != nil {
		return g.Confidence
	}
	return 0
}

// ---------- field keys and the grammar gate ----------

// rejection warnings per field: the L1 parser keeps such values (with a warning) for
// transcribed text, but on OCR they are almost always misreads, so they cast no vote.
var fieldRejects = map[string][]string{
	FieldSize:      {"WIDTH_UNUSUAL", "ASPECT_UNUSUAL", "RIM_UNUSUAL"},
	FieldLoadSpeed: {"LOAD_INDEX_UNKNOWN", "SPEED_SYMBOL_UNKNOWN", "SPEED_SYMBOL_MISSING", "LOAD_INDEX_DUAL_NOT_LOWER"},
	FieldDOT:       {"DOT_WEEK_INVALID", "DOT_IN_FUTURE", "PRE_2000_DOT"},
}

// FieldKey is the canonical key of field f in r ("" = absent or rejected by the grammar).
// Formats: size "205/55R16", "225/45ZR17", "LT245/75R16", "215/65R16C"; load_speed "91V",
// "109/107R"; dot "3423". The L2 evaluator (internal/l2eval) uses the same formats.
func FieldKey(r *schema.TyreResult, f string) string {
	if r == nil {
		return ""
	}
	for _, w := range fieldRejects[f] {
		if containsStr(r.Warnings, w) {
			return ""
		}
	}
	switch f {
	case FieldSize:
		if r.WidthMM == nil || r.AspectPct == nil || r.RimIn == nil || r.Construction == nil {
			return ""
		}
		c := *r.Construction
		if r.ZR {
			c = "ZR"
		}
		pre, suf := "", ""
		if r.TyreClass != nil {
			switch *r.TyreClass {
			case "C":
				suf = "C"
			case "P", "LT":
				pre = *r.TyreClass
			}
		}
		return fmt.Sprintf("%s%d/%d%s%g%s", pre, *r.WidthMM, *r.AspectPct, c, *r.RimIn, suf)
	case FieldLoadSpeed:
		if r.LoadIndex == nil || r.SpeedSymbol == nil || r.LoadKG == nil || r.SpeedKMH == nil {
			return ""
		}
		if r.LoadIndexDual != nil {
			return fmt.Sprintf("%d/%d%s", *r.LoadIndex, *r.LoadIndexDual, *r.SpeedSymbol)
		}
		return fmt.Sprintf("%d%s", *r.LoadIndex, *r.SpeedSymbol)
	case FieldDOT:
		if r.DOTWeek == nil || r.DOTYear == nil || r.ManufacturedOn == nil {
			return ""
		}
		return fmt.Sprintf("%02d%02d", *r.DOTWeek, *r.DOTYear%100)
	}
	return ""
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// ---------- line hypotheses ----------

// hyp is one grammar reading of a text: literal parse or an L1 repair.
type hyp struct {
	keys     map[string]string
	flags    []string
	score    float64 // L1 plausibility * decay^cost
	repaired bool
}

type judge struct {
	ref  time.Time
	opt  VoteOptions
	p    Parser
	memo map[string][]hyp
}

var reDigits2 = regexp.MustCompile(`[0-9].*[0-9]`)

func (j *judge) hyps(text string) []hyp {
	if h, ok := j.memo[text]; ok {
		return h
	}
	var out []hyp
	res, plaus := j.p.Score(text, j.ref)
	lit := hyp{keys: map[string]string{}, score: plaus}
	if res != nil && plaus > 0 {
		for _, f := range l2Fields {
			if k := FieldKey(res, f); k != "" {
				lit.keys[f] = k
			}
		}
		lit.flags = res.Flags
	}
	if len(lit.keys) > 0 {
		out = append(out, lit)
	}
	// Repairs: only when the literal reading is incomplete or weak, and the text has digits
	// (a brand name must not be "repaired" into a tyre code).
	complete := len(lit.keys) == 3 || (len(lit.keys) > 0 && plaus >= j.opt.RepairMin)
	if j.opt.Repair && !complete && reDigits2.MatchString(text) && len(text) <= 64 {
		cs := CandidatesWith(text, Options{Ref: j.ref, AgeMode: j.opt.AgeMode, SemanticRepairs: true, Max: j.opt.RepairTopK + 1})
		for _, c := range cs {
			if c.Cost == 0 { // the literal parse, already judged
				continue
			}
			h := hyp{keys: map[string]string{}, score: c.Score, repaired: true}
			for _, f := range l2Fields {
				if k := FieldKey(c.Result, f); k != "" && lit.keys[f] != k {
					h.keys[f] = k
				}
			}
			if len(h.keys) > 0 {
				out = append(out, h)
			}
			if len(out) > j.opt.RepairTopK {
				break
			}
		}
	}
	j.memo[text] = out
	return out
}

// ---------- vote ----------

type tallyEntry struct {
	byGroup  map[string]float64 // group -> best weight
	mult     map[string]int     // group -> how many groups it stands for (rotationWeight)
	views    map[string]int     // independent views supporting this value -> their weight
	bestW    float64
	bestText string
	repaired bool
}

type fieldTally map[string]*tallyEntry

func (t fieldTally) add(key, group, text string, w float64, repaired bool, mult int) {
	e := t[key]
	if e == nil {
		e = &tallyEntry{byGroup: map[string]float64{}, mult: map[string]int{}, views: map[string]int{}}
		t[key] = e
	}
	e.mult[group] = mult
	// a weighted group is a full-frame direct group, whose view is the group itself
	e.views[viewOf(group)] = max(e.views[viewOf(group)], mult)
	if w > e.byGroup[group] {
		e.byGroup[group] = w
	}
	if w > e.bestW {
		e.bestW, e.bestText, e.repaired = w, text, repaired
	}
}

func (t fieldTally) winner(supportFull int) *GroupVote {
	var total float64
	keys := make([]string, 0, len(t))
	wt := map[string]float64{}
	for k, e := range t {
		for g, w := range e.byGroup {
			for range e.mult[g] { // added n times, not w*n: the same sum as n separate groups
				wt[k] += w
			}
		}
		total += wt[k]
		keys = append(keys, k)
	}
	if len(keys) == 0 || total <= 0 {
		return nil
	}
	sort.Slice(keys, func(i, j int) bool { // deterministic: weight desc, key asc
		if wt[keys[i]] != wt[keys[j]] {
			return wt[keys[i]] > wt[keys[j]]
		}
		return keys[i] < keys[j]
	})
	k := keys[0]
	e := t[k]
	sup := 0
	for _, n := range e.views {
		sup += n
	}
	conf := wt[k] / total * min(1.0, float64(sup)/float64(supportFull))
	return &GroupVote{Value: k, Confidence: round3(conf), Weight: round3(wt[k]), Total: round3(total), Support: sup, FromText: e.bestText, Repaired: e.repaired}
}

var (
	reHasDOT = regexp.MustCompile(`D[O0Q]T`)
	// bare 4-char token that could be the DOT date in its oval ("3423", "34Z3")
	reBare4 = regexp.MustCompile(`^\s*[0-9OQDILZSBGT]{4}\s*$`)
	// trailing 4 plain digits of a line ("8HAK3417" from a tile of the DOT line)
	reTail4 = regexp.MustCompile(`[0-9]{4}\s*$`)
	// trailing service description glued to a garbled rim ("20.98T", "R2098T" -> "98T")
	reTailService = regexp.MustCompile(`([0-9]{2,3}(?:/[0-9]{2,3})?[A-Z])\s*$`)
	reServiceOnly = regexp.MustCompile(`^\s*\(?[0-9]{2,3}(?:/[0-9]{2,3})?[A-Z]\)?\s*$`)
)

// lineGroup: the evidence unit. "+row" joins belong to their parent variant; tiles ("#t1") and
// unwrap orientations are separate views.
func lineGroup(l infer.OCRLine) string {
	v := strings.TrimSuffix(l.Variant, "+row")
	if strings.HasPrefix(v, "unwrap:") { // older workers tagged strip lines "#<x>" (an order key, not a view)
		v, _, _ = strings.Cut(v, "#")
	}
	return l.Image + "|" + v
}

// viewOf maps a vote group to its evidence view: all unwrap variants of one photo are one view.
func viewOf(group string) string {
	img, v, _ := strings.Cut(group, "|")
	if strings.HasPrefix(v, "unwrap:") {
		return img + "|unwrap"
	}
	return group
}

// legacyRotations is the number of angles the worker read each contrast kind at before
// 2026-11-29 (DEFAULT_ROTATIONS = -4, 0, +4 in worker/rodi_worker/preprocess.py). A 0°-only
// full-frame group stands for that many groups, so the vote keeps its old evidence scale.
const legacyRotations = 3

// directKinds are the worker's full-frame contrast kinds (preprocess.ALL_KINDS): the only
// variants the old default read at 3 angles.
var directKinds = map[string]bool{"gray": true, "flat": true, "emboss": true, "inv": true, "tophat": true}

// directAngle parses a full-frame direct variant "<kind>@<deg>" (with or without "+row").
// Tiles ("#t1"), unwrap strips and other backends' variants are not direct.
func directAngle(variant string) (float64, bool) {
	kind, deg, ok := strings.Cut(strings.TrimSuffix(variant, "+row"), "@")
	if !ok || !directKinds[kind] || strings.Contains(deg, "#") {
		return 0, false
	}
	a, err := strconv.ParseFloat(deg, 64)
	return a, err == nil
}

// rotationWeight returns how many groups each vote group stands for. RODI_OCR_ROTATIONS is one
// setting for the whole worker, so one rotated direct line anywhere in the response means the
// angles were run, and every group counts 1 (testing it per photo or per kind would triple a
// kind whose ±4° passes merely read nothing). Otherwise a full-frame 0° group counts
// legacyRotations. Limit: a whole-wheel request whose direct passes are restricted to 0° names
// (RODI_L2_WHEEL_DIRECT=flat@0,...) under the 3-angle setting also looks 0°-only; that is a
// non-default configuration.
func rotationWeight(lines []infer.OCRLine) func(group string) int {
	for _, ln := range lines {
		if a, ok := directAngle(ln.Variant); ok && a != 0 {
			return func(string) int { return 1 }
		}
	}
	return func(group string) int {
		_, v, _ := strings.Cut(group, "|")
		if a, ok := directAngle(v); ok && a == 0 {
			return legacyRotations
		}
		return 1
	}
}

type textUnit struct {
	text   string
	score  float64
	factor float64
	group  string
	line   infer.OCRLine
}

// units: every line, joins of consecutive lines of one (image, variant), and DOT-context texts.
func units(lines []infer.OCRLine, maxJoin int) []textUnit {
	dotImages := map[string]bool{}
	for _, ln := range lines {
		if reHasDOT.MatchString(strings.ToUpper(ln.Text)) {
			dotImages[ln.Image] = true
		}
	}
	var out []textUnit
	byGroup := map[string][]infer.OCRLine{}
	var order []string
	for _, ln := range lines {
		g := lineGroup(ln)
		out = append(out, textUnit{ln.Text, ln.Score, 1, g, ln})
		switch up := strings.ToUpper(ln.Text); {
		case reHasDOT.MatchString(up):
		case reBare4.MatchString(ln.Text):
			// the date code alone in its oval: a DOT date at half weight
			out = append(out, textUnit{"DOT " + strings.TrimSpace(ln.Text), ln.Score, 0.5, g, ln})
		case dotImages[ln.Image] && reTail4.MatchString(ln.Text):
			// a tile/fragment of the DOT line: the date code is always the last group
			out = append(out, textUnit{"DOT " + strings.TrimSpace(reTail4.FindString(ln.Text)), ln.Score, 0.5, g, ln})
		}
		if m := reTailService.FindStringSubmatch(strings.ToUpper(ln.Text)); m != nil && !reServiceOnly.MatchString(ln.Text) {
			// the service description is the last group of the size line: when OCR garbles the rim
			// into it ("20.98T"), judge the trailing group alone, at half weight (like the DOT tail)
			for _, t := range []string{m[1], m[1][1:]} {
				if len(t) >= 3 {
					out = append(out, textUnit{t, ln.Score, 0.5, g, ln})
				}
			}
		}
		if strings.HasSuffix(ln.Variant, "+row") {
			continue // already a join made by the worker
		}
		if _, ok := byGroup[g]; !ok {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], ln)
	}
	for _, g := range order {
		ls := byGroup[g]
		for i := range ls {
			txt, sc := ls[i].Text, ls[i].Score
			for j := i + 1; j < len(ls) && j < i+maxJoin; j++ {
				txt += " " + ls[j].Text
				sc = min(sc, ls[j].Score)
				out = append(out, textUnit{txt, sc, 1, g, ls[i]})
			}
		}
	}
	return out
}

// VoteOCR turns raw worker lines into per-field votes. Pure and deterministic: the bench
// calls it on subsets of lines for ablations.
func VoteOCR(lines []infer.OCRLine, ref time.Time, opt VoteOptions) *OCRVote {
	if opt.SupportFull <= 0 {
		opt.SupportFull = 3
	}
	if opt.MaxJoin <= 0 {
		opt.MaxJoin = 1
	}
	if opt.RepairTopK <= 0 {
		opt.RepairTopK = 3
	}
	j := &judge{ref: ref, opt: opt, p: Parser{AgeMode: opt.AgeMode}, memo: map[string][]hyp{}}
	mult := rotationWeight(lines)
	tallies := map[string]fieldTally{FieldSize: {}, FieldLoadSpeed: {}, FieldDOT: {}}
	flagGroups := map[string]map[string]bool{}
	type candW struct {
		c schema.OCRCandidate
		w float64
	}
	cands := map[string]*candW{}
	v := &OCRVote{Lines: len(lines)}
	for _, ln := range lines {
		v.Texts = append(v.Texts, NormField(ln.Text))
	}
	for _, u := range units(lines, opt.MaxJoin) {
		hs := j.hyps(u.text)
		for hi, h := range hs {
			w := u.score * (0.5 + 0.5*h.score) * u.factor
			for f, k := range h.keys {
				tallies[f].add(k, u.group, u.text, w, h.repaired, mult(u.group))
			}
			if hi == 0 && !h.repaired {
				for _, fl := range h.flags {
					if flagGroups[fl] == nil {
						flagGroups[fl] = map[string]bool{}
					}
					flagGroups[fl][u.group] = true
				}
			}
			c := cands[u.text]
			if c == nil {
				c = &candW{c: schema.OCRCandidate{Text: u.text, Variant: u.line.Variant, Image: u.line.Image}}
				cands[u.text] = c
			}
			c.w = max(c.w, w)
		}
	}
	v.Size = tallies[FieldSize].winner(opt.SupportFull)
	v.LoadSpeed = tallies[FieldLoadSpeed].winner(opt.SupportFull)
	v.DOT = tallies[FieldDOT].winner(opt.SupportFull)
	for _, p := range []**GroupVote{&v.Size, &v.LoadSpeed, &v.DOT} {
		if *p != nil && (*p).Confidence < opt.MinConf {
			v.Dropped = append(v.Dropped, (*p).Value)
			*p = nil
		}
	}
	if v.Size != nil {
		for f, gs := range flagGroups {
			n := 0 // supporting groups, a 0°-only full-frame group counting legacyRotations
			for g := range gs {
				n += mult(g)
			}
			if f != "C" && n >= 2 { // a flag needs two independent views
				v.Flags = append(v.Flags, f)
			}
		}
		sort.Strings(v.Flags)
	}
	v.Composed = ComposeCode(keyOf(v.Size), keyOf(v.LoadSpeed), keyOf(v.DOT), v.Flags)

	cl := make([]*candW, 0, len(cands))
	for _, c := range cands {
		cl = append(cl, c)
	}
	sort.Slice(cl, func(a, b int) bool {
		if cl[a].w != cl[b].w {
			return cl[a].w > cl[b].w
		}
		return cl[a].c.Text < cl[b].c.Text
	})
	for i, c := range cl {
		if i == 8 {
			break
		}
		c.c.Score = round3(c.w)
		v.Top = append(v.Top, c.c)
	}
	return v
}

func keyOf(g *GroupVote) string {
	if g == nil {
		return ""
	}
	return g.Value
}

// ComposeCode joins voted field keys into one code string for the final L1 decode.
func ComposeCode(size, ls, dot string, flags []string) string {
	var parts []string
	if size != "" {
		parts = append(parts, size)
	}
	if ls != "" {
		parts = append(parts, ls)
	}
	parts = append(parts, flags...)
	if dot != "" {
		parts = append(parts, "DOT "+dot)
	}
	return strings.Join(parts, " ")
}

// NormField is the comparison form shared by candidates[] and the L2 evaluator: upper case,
// no spaces, no parentheses, '|' -> '/'.
func NormField(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	return strings.NewReplacer(" ", "", "(", "", ")", "", "|", "/").Replace(s)
}

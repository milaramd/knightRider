package report

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tread"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

// Rule thresholds (LEVEL-BRIEFS L4, ARCHITECTURE ruling #15).
const (
	AlignmentDiffMM = 1.5 // |inner-outer| > 1.5 -> ALIGNMENT_CHECK
	InflationDiffMM = 1.0 // centre vs both shoulders
	AxleDiffMM      = 2.0 // |left-right| min tread on one axle
	AgeWarnYears    = 6
	AgeReplaceYears = 10
	LowConfidence   = 0.5 // AUTO reading below this -> VERIFY_WITH_GAUGE
)

// Options configure the engine. The zero value is the deterministic engine
// with no LLM (this is what rodi-grade uses).
type Options struct {
	Estimate  EstimateParams   // zero -> DefaultEstimateParams()
	Rephraser Rephraser        // nil -> no rephrase (templated sentences only)
	Decoder   tyrecode.Decoder // decodes WheelInput.TyreRaw; nil -> raw codes ignored
	Now       func() time.Time // for generated_at; nil -> time.Now
}

type engine struct{ opt Options }

// NewEngine returns the deterministic engine with LLM disabled.
func NewEngine() Engine { return NewEngineWith(Options{}) }

func NewEngineWith(opt Options) Engine {
	if opt.Estimate == (EstimateParams{}) {
		opt.Estimate = DefaultEstimateParams()
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	return &engine{opt: opt}
}

func (e *engine) Build(ctx context.Context, in Input) (*schema.Report, error) {
	r, _, err := e.BuildAudited(ctx, in)
	return r, err
}

// Audited is implemented by the engine; callers that want the rephrase audit
// trail (accepted / rejected + reasons) type-assert to it.
type Audited interface {
	BuildAudited(ctx context.Context, in Input) (*schema.Report, []RephraseAudit, error)
}

func (e *engine) BuildAudited(ctx context.Context, in Input) (*schema.Report, []RephraseAudit, error) {
	ref := in.RefDate
	if ref.IsZero() {
		ref = e.opt.Now().UTC()
	}
	lang := in.Lang
	if lang != "ca" {
		lang = "es"
	}
	rep := &schema.Report{
		Envelope:        schema.Envelope{Schema: schema.ReportV1, Level: 4, Element: in.Element, OK: true},
		GeneratedAt:     e.opt.Now().UTC().Format(time.RFC3339),
		RefDate:         ref.Format("2006-01-02"),
		Lang:            lang,
		Vehicle:         in.Vehicle,
		Wheels:          map[schema.WheelPos]schema.WheelReport{},
		Axles:           map[string]schema.AxleReport{},
		Recommendations: []schema.Recommendation{},
	}
	if len(in.Wheels) == 0 {
		return nil, nil, fmt.Errorf("report: no wheel data")
	}

	// ---- per wheel ----
	for _, pos := range schema.WheelPositions {
		rep.Wheels[pos] = e.wheel(ctx, pos, in.Wheels[pos], ref)
	}
	var recs []schema.Recommendation
	// add renders template key tk and stores it under the stable rule code.
	addT := func(code, tk, prio, scope string, estimate bool, p map[string]string) {
		es, ca := render(tk, p)
		recs = append(recs, schema.Recommendation{Code: code, Priority: prio, Scope: scope, TextES: es, TextCA: ca, Estimate: estimate})
	}
	add := func(code, prio, scope string, estimate bool, p map[string]string) {
		addT(code, code, prio, scope, estimate, p)
	}

	// ---- per axle ----
	axles := []struct {
		key, scope string
		l, r       schema.WheelPos
	}{{"front", "AXLE_FRONT", schema.FL, schema.FR}, {"rear", "AXLE_REAR", schema.RL, schema.RR}}
	nReplace := 0
	for _, ax := range axles {
		wl, wr := rep.Wheels[ax.l], rep.Wheels[ax.r]
		st := worst(wl.Status, wr.Status)
		ar := schema.AxleReport{Status: st, Action: "NONE"}
		if wl.MinMM != nil && wr.MinMM != nil {
			d := round1(math.Abs(*wl.MinMM - *wr.MinMM))
			ar.DiffMM = &d
		}
		// the wheel that drives the decision = lowest min_mm
		drv := wl
		if wl.MinMM == nil || (wr.MinMM != nil && *wr.MinMM < *wl.MinMM) {
			drv = wr
		}
		p := axleParams(ax.key)
		if drv.MinMM != nil {
			p["mm"] = fmtMM(*drv.MinMM)
			addWheel(p, drv.WheelPos)
		}
		suffix := strings.TrimPrefix(ax.scope, "AXLE_") // FRONT | REAR
		switch st {
		case schema.Illegal:
			ar.Action = "REPLACE_NOW"
			nReplace++
			addT("AXLE_"+suffix+"_REPLACE_NOW", "AXLE_REPLACE_NOW", "URGENT", ax.scope, false, p)
		case schema.Change:
			ar.Action = "REPLACE"
			nReplace++
			addT("AXLE_"+suffix+"_REPLACE", "AXLE_REPLACE", "ACTION", ax.scope, false, p)
		case schema.Plan:
			ar.Action = "PLAN"
			if lo, hi, ok := e.opt.Estimate.MonthsToTarget(*drv.MinMM); ok {
				addEst(p, lo, hi, e.opt.Estimate)
				addT("AXLE_"+suffix+"_PLAN", "AXLE_PLAN", "ADVICE", ax.scope, true, p)
			} else {
				addT("AXLE_"+suffix+"_PLAN", "AXLE_PLAN_NOEST", "ADVICE", ax.scope, false, p)
			}
		case schema.OK:
			// OK only when both wheels known (worst() returns UNKNOWN otherwise)
			if lo, hi, ok := e.opt.Estimate.MonthsToTarget(*drv.MinMM); ok {
				addEst(p, lo, hi, e.opt.Estimate)
				addT("AXLE_"+suffix+"_OK", "AXLE_OK", "INFO", ax.scope, true, p)
			}
		}
		if ar.DiffMM != nil && *ar.DiffMM > AxleDiffMM {
			q := axleParams(ax.key)
			q["diff"] = fmtMM(*ar.DiffMM)
			addT("AXLE_"+suffix+"_DIFF", "AXLE_DIFF", "ADVICE", ax.scope, false, q)
		}
		if m := mismatch(wl.Tyre, wr.Tyre); m != nil {
			q := axleParams(ax.key)
			q["left"], q["right"] = m[0], m[1]
			add("AXLE_MISMATCH", "ADVICE", ax.scope, false, q)
		}
		rep.Axles[ax.key] = ar
	}
	if nReplace == 1 {
		// Only one pair is being replaced: new tyres always go on the rear axle.
		add("NEW_TYRES_TO_REAR", "INFO", "VEHICLE", false, map[string]string{})
	}

	// ---- per wheel rules ----
	for _, pos := range schema.WheelPositions {
		w := rep.Wheels[pos]
		p := map[string]string{}
		addWheel(p, pos)
		if w.Status == schema.Unknown && w.MinMM == nil {
			add("TREAD_MISSING", "INFO", string(pos), false, p)
			continue
		}
		if w.TreadSource == "AUTO" && w.TreadConfidence != nil && *w.TreadConfidence < LowConfidence {
			add("VERIFY_WITH_GAUGE", "ADVICE", string(pos), false, p)
		}
		if w.InnerMM != nil && w.CenterMM != nil && w.OuterMM != nil {
			p["inner"], p["center"], p["outer"] = fmtMM(*w.InnerMM), fmtMM(*w.CenterMM), fmtMM(*w.OuterMM)
			switch w.WearPattern {
			case "INNER", "OUTER":
				s := sideNames[w.WearPattern]
				p["side_es"], p["side_ca"] = s.es, s.ca
				add("ALIGNMENT_CHECK", "ADVICE", string(pos), false, p)
			case "CENTER":
				add("OVERINFLATION", "ADVICE", string(pos), false, p)
			case "SHOULDERS":
				add("UNDERINFLATION", "ADVICE", string(pos), false, p)
			}
		}
		if w.Tyre != nil && w.Tyre.AgeYears != nil {
			a := *w.Tyre.AgeYears
			q := map[string]string{"age": strconv.Itoa(a), "year": "?"}
			addWheel(q, pos)
			if w.Tyre.DOTYear != nil {
				q["year"] = strconv.Itoa(*w.Tyre.DOTYear)
			}
			if a >= AgeReplaceYears {
				add("TYRE_AGE_REPLACE", "ACTION", string(pos), false, q)
			} else if a >= AgeWarnYears {
				add("TYRE_AGE_WARN", "ADVICE", string(pos), false, q)
			}
		}
	}

	sortRecs(recs)
	rep.Recommendations = recs
	rep.OverallStatus = overall(rep.Wheels)

	// summary (templated; first actionable recommendation)
	sp := map[string]string{"status_es": statusNames[rep.OverallStatus].es, "status_ca": statusNames[rep.OverallStatus].ca}
	if len(recs) > 0 {
		sp["first_es"], sp["first_ca"] = recs[0].TextES, recs[0].TextCA
		es, _ := render("SUMMARY", sp)
		rep.SummaryES = es
	} else {
		es, _ := render("SUMMARY_NONE", sp)
		rep.SummaryES = es
	}

	// optional constrained rephrase (never changes content: guard.go)
	var audit []RephraseAudit
	if e.opt.Rephraser != nil {
		for i := range rep.Recommendations {
			rc := &rep.Recommendations[i]
			var a RephraseAudit
			rc.TextES, a = ConstrainedRephrase(ctx, e.opt.Rephraser, "es", rc.Code, rc.TextES)
			audit = append(audit, a)
			if rc.TextCA != "" {
				rc.TextCA, a = ConstrainedRephrase(ctx, e.opt.Rephraser, "ca", rc.Code, rc.TextCA)
				audit = append(audit, a)
			}
		}
	}
	return rep, audit, nil
}

func (e *engine) wheel(ctx context.Context, pos schema.WheelPos, wi WheelInput, ref time.Time) schema.WheelReport {
	w := schema.WheelReport{WheelPos: pos, Status: schema.Unknown, TreadSource: wi.TreadSource, WearPattern: "UNKNOWN"}
	if w.TreadSource == "" {
		w.TreadSource = "MISSING"
	}
	if t := wi.Tread; t != nil {
		c := *t
		tread.Finalize(&c) // rounds to 0.1 and recomputes min/status
		w.InnerMM, w.CenterMM, w.OuterMM, w.MinMM = c.InnerMM, c.CenterMM, c.OuterMM, c.MinMM
		w.TreadConfidence = c.Confidence
		if c.MinMM != nil {
			w.Status = tread.Classify(*c.MinMM)
		}
		w.WearPattern = WearPattern(c.InnerMM, c.CenterMM, c.OuterMM)
	} else {
		w.TreadSource = "MISSING"
	}
	ty := wi.Tyre
	if ty == nil && wi.TyreRaw != "" && e.opt.Decoder != nil {
		if d, err := e.opt.Decoder.Decode(ctx, string(pos), wi.TyreRaw, ref); err == nil {
			ty = d
		}
	}
	if ty != nil {
		w.Tyre = tyreSummary(ty, wi.TyreSource, ref)
	}
	return w
}

// WearPattern classifies the 3-zone profile. Needs all three zones.
// Precedence: alignment (inner vs outer) > centre > shoulders > even.
func WearPattern(inner, center, outer *float64) string {
	if inner == nil || center == nil || outer == nil {
		return "UNKNOWN"
	}
	i, c, o := *inner, *center, *outer
	const eps = 1e-9
	switch {
	case math.Abs(i-o) > AlignmentDiffMM+eps:
		if i < o {
			return "INNER"
		}
		return "OUTER"
	case c < math.Min(i, o)-InflationDiffMM-eps:
		return "CENTER"
	case math.Max(i, o) < c-InflationDiffMM-eps:
		return "SHOULDERS"
	}
	return "EVEN"
}

func tyreSummary(t *schema.TyreResult, src string, ref time.Time) *schema.TyreSummary {
	s := &schema.TyreSummary{LoadIndex: t.LoadIndex, SpeedSymbol: t.SpeedSymbol, DOTWeek: t.DOTWeek, DOTYear: t.DOTYear, AgeYears: t.AgeYears, Source: src}
	if s.Source == "" {
		s.Source = t.Source
	}
	if t.WidthMM != nil && t.AspectPct != nil && t.RimIn != nil {
		c := "R"
		if t.Construction != nil && *t.Construction != "" {
			c = *t.Construction
		}
		rim := strconv.FormatFloat(*t.RimIn, 'f', -1, 64)
		v := fmt.Sprintf("%d/%d %s%s", *t.WidthMM, *t.AspectPct, c, rim)
		s.Size = &v
	}
	if s.AgeYears == nil && t.DOTWeek != nil && t.DOTYear != nil {
		if mon, err := tyrecode.ISOWeekMonday(*t.DOTYear, *t.DOTWeek); err == nil && !mon.After(ref) {
			y, _ := tyrecode.Age(mon, ref)
			s.AgeYears = &y
		}
	}
	return s
}

// mismatch returns the two differing descriptions, or nil when equal/unknown.
func mismatch(a, b *schema.TyreSummary) []string {
	if a == nil || b == nil {
		return nil
	}
	desc := func(t *schema.TyreSummary) string {
		parts := []string{}
		if t.Size != nil {
			parts = append(parts, *t.Size)
		}
		if t.LoadIndex != nil || t.SpeedSymbol != nil {
			li, ss := "", ""
			if t.LoadIndex != nil {
				li = strconv.Itoa(*t.LoadIndex)
			}
			if t.SpeedSymbol != nil {
				ss = *t.SpeedSymbol
			}
			parts = append(parts, li+ss)
		}
		return strings.Join(parts, " ")
	}
	diff := false
	if a.Size != nil && b.Size != nil && *a.Size != *b.Size {
		diff = true
	}
	if a.LoadIndex != nil && b.LoadIndex != nil && *a.LoadIndex != *b.LoadIndex {
		diff = true
	}
	if a.SpeedSymbol != nil && b.SpeedSymbol != nil && *a.SpeedSymbol != *b.SpeedSymbol {
		diff = true
	}
	if !diff {
		return nil
	}
	return []string{desc(a), desc(b)}
}

var sevRank = map[schema.TreadStatus]int{schema.OK: 0, schema.Plan: 1, schema.Change: 2, schema.Illegal: 3}

// worst of two wheel statuses; UNKNOWN if either is unknown and the known one
// is not already actionable (we never call an axle OK on half the data).
func worst(a, b schema.TreadStatus) schema.TreadStatus {
	ra, oka := sevRank[a]
	rb, okb := sevRank[b]
	switch {
	case oka && okb:
		if ra >= rb {
			return a
		}
		return b
	case oka && ra >= sevRank[schema.Plan]:
		return a
	case okb && rb >= sevRank[schema.Plan]:
		return b
	}
	return schema.Unknown
}

func overall(ws map[schema.WheelPos]schema.WheelReport) schema.TreadStatus {
	st := ws[schema.FL].Status
	for _, p := range schema.WheelPositions[1:] {
		st = worst(st, ws[p].Status)
	}
	return st
}

var prioRank = map[string]int{"URGENT": 0, "ACTION": 1, "ADVICE": 2, "INFO": 3}
var scopeRank = map[string]int{"VEHICLE": 0, "AXLE_FRONT": 1, "AXLE_REAR": 2, "FL": 3, "FR": 4, "RL": 5, "RR": 6}

func sortRecs(r []schema.Recommendation) {
	sort.SliceStable(r, func(i, j int) bool {
		if prioRank[r[i].Priority] != prioRank[r[j].Priority] {
			return prioRank[r[i].Priority] < prioRank[r[j].Priority]
		}
		return scopeRank[r[i].Scope] < scopeRank[r[j].Scope]
	})
}

func axleParams(key string) map[string]string {
	a := axleNames[key]
	return map[string]string{"axle_es": a.es, "axle_ca": a.ca}
}

func addWheel(p map[string]string, pos schema.WheelPos) {
	n := wheelNames[pos]
	p["wheel_es"], p["wheel_ca"] = n.es, n.ca
}

func addEst(p map[string]string, lo, hi int, ep EstimateParams) {
	p["m_lo"], p["m_hi"] = strconv.Itoa(lo), strconv.Itoa(hi)
	p["kmpm"] = strconv.Itoa(int(math.Round(ep.KmPerMonth)))
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

package report

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

var refDate = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

// zones: inner, centre, outer (MANUAL source).
func z(i, c, o float64) WheelInput {
	t := schema.NewTreadResult("")
	t.InnerMM, t.CenterMM, t.OuterMM = &i, &c, &o
	return WheelInput{Tread: t, TreadSource: "MANUAL"}
}

// one gauge value.
func g(mm float64) WheelInput {
	t := schema.NewTreadResult("")
	t.CenterMM = &mm
	return WheelInput{Tread: t, TreadSource: "GAUGE"}
}

func auto(mm, conf float64) WheelInput {
	w := g(mm)
	w.TreadSource = "AUTO"
	w.Tread.Confidence = &conf
	return w
}

func withTyre(w WheelInput, width, aspect int, rim float64, li int, ss string, week, year int) WheelInput {
	t := schema.NewTyreResult(1, "", "MANUAL")
	t.WidthMM, t.AspectPct, t.RimIn, t.LoadIndex, t.SpeedSymbol = &width, &aspect, &rim, &li, &ss
	r := "R"
	t.Construction = &r
	if week > 0 {
		t.DOTWeek, t.DOTYear = &week, &year
	}
	w.Tyre = t
	return w
}

func all4(w WheelInput) map[schema.WheelPos]WheelInput {
	return map[schema.WheelPos]WheelInput{schema.FL: w, schema.FR: w, schema.RL: w, schema.RR: w}
}

func wheels(fl, fr, rl, rr *WheelInput) map[schema.WheelPos]WheelInput {
	m := map[schema.WheelPos]WheelInput{}
	for pos, w := range map[schema.WheelPos]*WheelInput{schema.FL: fl, schema.FR: fr, schema.RL: rl, schema.RR: rr} {
		if w != nil {
			m[pos] = *w
		}
	}
	return m
}

func p(w WheelInput) *WheelInput { return &w }

type ruleCase struct {
	name    string
	in      map[schema.WheelPos]WheelInput
	want    []string // exact multiset of CODE@SCOPE
	front   schema.TreadStatus
	rear    schema.TreadStatus
	overall schema.TreadStatus
	text    string // substring that must appear in some text_es
}

var ok6 = z(6, 6, 6)

var ruleCases = []ruleCase{
	{name: "brief example: replace rear axle",
		in:   wheels(p(g(4.8)), p(g(4.5)), p(g(2.7)), p(g(2.9))),
		want: []string{"AXLE_REAR_REPLACE@AXLE_REAR"}, front: schema.OK, rear: schema.Change, overall: schema.Change,
		text: "Cambiar el eje trasero"},
	{name: "all new tyres",
		in:   all4(z(7.5, 7.6, 7.4)),
		want: []string{"ALL_OK@VEHICLE"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "illegal front, rear fine -> urgent + new tyres to rear",
		in:   wheels(p(g(1.2)), p(g(2.0)), p(ok6), p(ok6)),
		want: []string{"AXLE_FRONT_REPLACE_NOW@AXLE_FRONT", "NEW_TYRES_TO_REAR@VEHICLE"}, front: schema.Illegal, rear: schema.OK, overall: schema.Illegal,
		text: "No circular"},
	{name: "illegal rear only",
		in:   wheels(p(ok6), p(ok6), p(g(1.5)), p(g(5.5))),
		want: []string{"AXLE_REAR_REPLACE_NOW@AXLE_REAR", "AXLE_REAR_UNEVEN@AXLE_REAR"}, front: schema.OK, rear: schema.Illegal, overall: schema.Illegal},
	{name: "plan both axles (3.0 and 4.0 are PLAN)",
		in:   wheels(p(g(3.0)), p(g(3.5)), p(g(4.0)), p(g(3.8))),
		want: []string{"AXLE_FRONT_PLAN@AXLE_FRONT", "AXLE_REAR_PLAN@AXLE_REAR"}, front: schema.Plan, rear: schema.Plan, overall: schema.Plan},
	{name: "front replace, rear plan -> new tyres to rear",
		in:   wheels(p(g(2.5)), p(g(2.6)), p(g(3.5)), p(g(3.6))),
		want: []string{"AXLE_FRONT_REPLACE@AXLE_FRONT", "AXLE_REAR_PLAN@AXLE_REAR", "NEW_TYRES_TO_REAR@VEHICLE"}, front: schema.Change, rear: schema.Plan, overall: schema.Change},
	{name: "both axles replace -> no new-to-rear advice",
		in:   all4(g(2.2)),
		want: []string{"AXLE_FRONT_REPLACE@AXLE_FRONT", "AXLE_REAR_REPLACE@AXLE_REAR"}, front: schema.Change, rear: schema.Change, overall: schema.Change},
	{name: "1.6 is CHANGE, 1.55 rounds to 1.6",
		in:   wheels(p(g(1.6)), p(g(1.55)), p(ok6), p(ok6)),
		want: []string{"AXLE_FRONT_REPLACE@AXLE_FRONT", "NEW_TYRES_TO_REAR@VEHICLE"}, front: schema.Change, rear: schema.OK, overall: schema.Change},
	{name: "front uneven 2.5 mm",
		in:   wheels(p(g(7.0)), p(g(4.5)), p(g(7.0)), p(g(7.0))),
		want: []string{"AXLE_FRONT_UNEVEN@AXLE_FRONT"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "uneven boundary 2.0 mm is not flagged",
		in:   wheels(p(g(7.0)), p(g(5.0)), p(g(7.0)), p(g(7.0))),
		want: []string{"ALL_OK@VEHICLE"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "rear uneven",
		in:   wheels(p(ok6), p(ok6), p(g(8.0)), p(g(5.5))),
		want: []string{"AXLE_REAR_UNEVEN@AXLE_REAR"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "inner-edge wear -> alignment",
		in:   wheels(p(z(4.2, 6.0, 6.0)), p(ok6), p(ok6), p(ok6)),
		want: []string{"ALIGNMENT_CHECK@FL"}, front: schema.OK, rear: schema.OK, overall: schema.OK, text: "alineación"},
	{name: "alignment boundary 1.5 mm is not flagged",
		in:   wheels(p(z(4.5, 6.0, 6.0)), p(ok6), p(ok6), p(ok6)),
		want: []string{"ALL_OK@VEHICLE"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "outer-edge wear -> alignment",
		in:   wheels(p(ok6), p(ok6), p(ok6), p(z(6.5, 6.0, 4.8))),
		want: []string{"ALIGNMENT_CHECK@RR"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "centre wear -> overinflation",
		in:   wheels(p(ok6), p(z(6.5, 5.2, 6.4)), p(ok6), p(ok6)),
		want: []string{"OVERINFLATION@FR"}, front: schema.OK, rear: schema.OK, overall: schema.OK, text: "presión"},
	{name: "shoulder wear -> underinflation",
		in:   wheels(p(ok6), p(ok6), p(z(4.6, 6.2, 4.9)), p(ok6)),
		want: []string{"UNDERINFLATION@RL"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "inflation boundary 1.0 mm is not flagged",
		in:   wheels(p(ok6), p(z(6.0, 5.0, 6.0)), p(ok6), p(ok6)),
		want: []string{"ALL_OK@VEHICLE"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "age boundaries: 10y replace, 9y/6y warn, 5y nothing",
		in: wheels(
			p(withTyre(ok6, 205, 55, 16, 91, "V", 48, 2016)), // Mon 2016-11-28 -> 10 y
			p(withTyre(ok6, 205, 55, 16, 91, "V", 49, 2016)), // Mon 2016-12-05 -> 9 y
			p(withTyre(ok6, 205, 55, 16, 91, "V", 48, 2020)), // Mon 2020-11-23 -> 6 y
			p(withTyre(ok6, 205, 55, 16, 91, "V", 49, 2020)), // Mon 2020-11-30 -> 5 y
		),
		want:  []string{"TYRE_AGE_REPLACE@FL", "TYRE_AGE_WARN@FR", "TYRE_AGE_WARN@RL"},
		front: schema.OK, rear: schema.OK, overall: schema.OK, text: "10 años"},
	{name: "age grouped: all four the same age -> one VEHICLE rec",
		in:   all4(withTyre(ok6, 205, 55, 16, 91, "V", 18, 2018)),
		want: []string{"TYRE_AGE_WARN@VEHICLE"}, front: schema.OK, rear: schema.OK, overall: schema.OK, text: "Los cuatro neumáticos tienen 8 años"},
	{name: "age grouped: front pair + one rear wheel",
		in: wheels(p(withTyre(ok6, 205, 55, 16, 91, "V", 18, 2019)), p(withTyre(ok6, 205, 55, 16, 91, "V", 18, 2019)),
			p(withTyre(ok6, 205, 55, 16, 91, "V", 18, 2019)), p(withTyre(ok6, 205, 55, 16, 91, "V", 18, 2024))),
		want: []string{"TYRE_AGE_WARN@AXLE_FRONT", "TYRE_AGE_WARN@RL"}, front: schema.OK, rear: schema.OK, overall: schema.OK, text: "Los dos neumáticos del eje delantero tienen 7 años"},
	{name: "mismatched tyres on both axles",
		in: wheels(
			p(withTyre(ok6, 205, 55, 16, 91, "V", 0, 0)), p(withTyre(ok6, 205, 55, 16, 91, "H", 0, 0)),
			p(withTyre(ok6, 205, 55, 16, 91, "V", 0, 0)), p(withTyre(ok6, 195, 65, 15, 91, "V", 0, 0)),
		),
		want:  []string{"AXLE_FRONT_MISMATCH@AXLE_FRONT", "AXLE_REAR_MISMATCH@AXLE_REAR"},
		front: schema.OK, rear: schema.OK, overall: schema.OK, text: "velocidad V / H"},
	{name: "missing wheel never reads as OK",
		in:   wheels(p(ok6), p(ok6), p(ok6), nil),
		want: []string{"TREAD_MISSING@RR"}, front: schema.OK, rear: schema.Unknown, overall: schema.Unknown},
	{name: "missing wheel next to a worn one",
		in:   wheels(p(ok6), p(ok6), p(g(2.5)), nil),
		want: []string{"AXLE_REAR_REPLACE@AXLE_REAR", "TREAD_MISSING@RR"}, front: schema.OK, rear: schema.Change, overall: schema.Change},
	{name: "rear unknown -> no new-to-rear advice",
		in:   wheels(p(g(2.0)), p(g(2.1)), nil, nil),
		want: []string{"AXLE_FRONT_REPLACE@AXLE_FRONT", "TREAD_MISSING@RL", "TREAD_MISSING@RR"}, front: schema.Change, rear: schema.Unknown, overall: schema.Change},
	{name: "implausible value discarded",
		in:   wheels(p(g(25)), p(ok6), p(ok6), p(ok6)),
		want: []string{"TREAD_IMPLAUSIBLE@FL", "TREAD_MISSING@FL"}, front: schema.Unknown, rear: schema.OK, overall: schema.Unknown},
	{name: "negative value discarded, other zones kept",
		in:   wheels(p(z(-1, 6, 6)), p(ok6), p(ok6), p(ok6)),
		want: []string{"TREAD_IMPLAUSIBLE@FL"}, front: schema.OK, rear: schema.OK, overall: schema.OK},
	{name: "low-confidence AI reading (0.5 is not low)",
		in:   wheels(p(auto(6, 0.3)), p(auto(6, 0.5)), p(ok6), p(ok6)),
		want: []string{"TREAD_LOW_CONFIDENCE@FL"}, front: schema.OK, rear: schema.OK, overall: schema.OK, text: "profundímetro"},
	{name: "AI reading near a threshold is flagged (B); low-confidence one is not double-flagged",
		in:    wheels(p(auto(3.4, 0.9)), p(auto(4.6, 0.9)), p(auto(3.4, 0.3)), p(ok6)),
		want:  []string{"AXLE_FRONT_PLAN@AXLE_FRONT", "AXLE_REAR_PLAN@AXLE_REAR", "AXLE_REAR_UNEVEN@AXLE_REAR", "STATUS_BORDERLINE@FL", "TREAD_LOW_CONFIDENCE@RL"},
		front: schema.Plan, rear: schema.Plan, overall: schema.Plan, text: "cerca del límite de 3,0 mm"},
	{name: "no data at all",
		in:   map[schema.WheelPos]WheelInput{},
		want: []string{"TREAD_MISSING@FL", "TREAD_MISSING@FR", "TREAD_MISSING@RL", "TREAD_MISSING@RR"}, front: schema.Unknown, rear: schema.Unknown, overall: schema.Unknown},
}

func codesOf(r *schema.Report) []string {
	out := []string{}
	for _, rc := range r.Recommendations {
		out = append(out, rc.Code+"@"+rc.Scope)
	}
	sort.Strings(out)
	return out
}

func TestRules(t *testing.T) {
	eng := NewEngine()
	for _, c := range ruleCases {
		t.Run(c.name, func(t *testing.T) {
			r, err := eng.Build(context.Background(), Input{Element: "x", Wheels: c.in, RefDate: refDate})
			if err != nil {
				t.Fatal(err)
			}
			want := append([]string{}, c.want...)
			sort.Strings(want)
			if got := codesOf(r); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("codes\n got  %v\n want %v", got, want)
			}
			if r.Axles["front"].Status != c.front || r.Axles["rear"].Status != c.rear || r.OverallStatus != c.overall {
				t.Errorf("status front=%s rear=%s overall=%s, want %s %s %s",
					r.Axles["front"].Status, r.Axles["rear"].Status, r.OverallStatus, c.front, c.rear, c.overall)
			}
			for _, rc := range r.Recommendations {
				if rc.TextES == "" || rc.TextCA == "" {
					t.Errorf("%s: missing es/ca text", rc.Code)
				}
				if strings.Contains(rc.TextES, "%!") || strings.Contains(rc.TextCA, "%!") {
					t.Errorf("%s: format error in text: %s", rc.Code, rc.TextES)
				}
			}
			if c.text != "" {
				found := false
				for _, rc := range r.Recommendations {
					found = found || strings.Contains(rc.TextES, c.text)
				}
				if !found {
					t.Errorf("no recommendation text contains %q", c.text)
				}
			}
			if r.SummaryES == "" || len(r.Wheels) != 4 || r.Schema != schema.ReportV1 || !r.OK {
				t.Errorf("envelope/summary incomplete: %+v", r)
			}
		})
	}
}

// Every rule code must be exercised by at least one table case.
func TestEveryCodeCovered(t *testing.T) {
	seen := map[string]bool{}
	eng := NewEngine()
	for _, c := range ruleCases {
		r, _ := eng.Build(context.Background(), Input{Wheels: c.in, RefDate: refDate})
		for _, rc := range r.Recommendations {
			seen[rc.Code] = true
		}
	}
	for _, code := range AllCodes {
		if !seen[code] {
			t.Errorf("rule %s has no test case", code)
		}
	}
}

func TestRecommendationOrder(t *testing.T) {
	r, _ := NewEngine().Build(context.Background(), Input{RefDate: refDate,
		Wheels: wheels(p(z(1.2, 3, 3)), p(withTyre(g(2.0), 205, 55, 16, 91, "V", 1, 2015)), p(ok6), p(auto(6, 0.2)))})
	rank := -1
	for _, rc := range r.Recommendations {
		if prioRank[rc.Priority] < rank {
			t.Fatalf("not sorted by priority: %v", codesOf(r))
		}
		rank = prioRank[rc.Priority]
	}
	if r.Recommendations[0].Code != CodeFrontReplaceNow {
		t.Errorf("first rec = %s, want %s", r.Recommendations[0].Code, CodeFrontReplaceNow)
	}
}

func TestWearPattern(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		i, m, o *float64
		want    string
	}{
		{f(6), f(6), f(6), "EVEN"},
		{f(4), f(6), f(6), "INNER"},
		{f(6), f(6), f(4), "OUTER"},
		{f(6), f(4.9), f(6), "CENTER"},
		{f(4.9), f(6), f(4.9), "SHOULDERS"},
		{f(2.0), f(5), f(3.8), "INNER"}, // alignment wins over shoulder wear
		{nil, f(6), f(6), "UNKNOWN"},
		{f(5.95), f(4.95), f(5.95), "EVEN"}, // exactly 1.0 after rounding
	} {
		if got := wearPattern(c.i, c.m, c.o); got != c.want {
			t.Errorf("wearPattern(%v,%v,%v)=%s want %s", *orZero(c.i), *c.m, *c.o, got, c.want)
		}
	}
}

func orZero(p *float64) *float64 {
	if p == nil {
		v := 0.0
		return &v
	}
	return p
}

func TestCombine(t *testing.T) {
	U, O, P, C, I := schema.Unknown, schema.OK, schema.Plan, schema.Change, schema.Illegal
	for _, c := range [][3]schema.TreadStatus{
		{O, O, O}, {O, P, P}, {C, P, C}, {I, O, I}, {U, U, U}, {U, O, U}, {O, U, U}, {U, C, C}, {P, U, P},
	} {
		if got := combine(c[0], c[1]); got != c[2] {
			t.Errorf("combine(%s,%s)=%s want %s", c[0], c[1], got, c[2])
		}
	}
}

func TestCompletedYears(t *testing.T) {
	for _, c := range []struct {
		y, w, want int
		ok         bool
	}{
		{2023, 34, 3, true}, // brief: DOT 3423 -> 3 years (Mon 2023-08-21)
		{2019, 22, 7, true},
		{2016, 48, 10, true},
		{2016, 49, 9, true},
		{2026, 49, 0, false}, // future
		{2020, 54, 0, false}, // invalid week
	} {
		got, ok := completedYears(c.y, c.w, refDate)
		if got != c.want || ok != c.ok {
			t.Errorf("completedYears(%d,%d)=%d,%v want %d,%v", c.y, c.w, got, ok, c.want, c.ok)
		}
	}
}

func TestTyreSummary(t *testing.T) {
	w := withTyre(ok6, 205, 55, 16, 91, "V", 34, 2023)
	s := tyreSummary(w, refDate)
	if s.Size == nil || *s.Size != "205/55 R16" || s.AgeYears == nil || *s.AgeYears != 3 {
		t.Fatalf("summary = %+v", s)
	}
	w.Tyre.ZR = true
	if s := tyreSummary(w, refDate); *s.Size != "205/55 ZR16" {
		t.Errorf("ZR size = %s", *s.Size)
	}
}

func TestCatalanLang(t *testing.T) {
	r, _ := NewEngine().Build(context.Background(), Input{Lang: "ca", RefDate: refDate, Wheels: wheels(p(g(4.8)), p(g(4.5)), p(g(2.7)), p(g(2.9)))})
	if r.Lang != "ca" || !strings.Contains(r.Recommendations[0].TextCA, "Canviar l'eix posterior") {
		t.Errorf("ca text: %+v", r.Recommendations)
	}
}

// PLAN carries a labelled months estimate (from option C); 3,0 mm exactly has
// no margin left, so no estimate; NewEngineWith(EstimateParams{}) disables it.
func TestPlanEstimate(t *testing.T) {
	ctx := context.Background()
	build := func(e Engine, mm float64) schema.Recommendation {
		r, err := e.Build(ctx, Input{Wheels: wheels(p(g(mm)), p(g(mm)), p(ok6), p(ok6)), RefDate: refDate})
		if err != nil {
			t.Fatal(err)
		}
		for _, rc := range r.Recommendations {
			if rc.Code == CodeFrontPlan {
				return rc
			}
		}
		t.Fatalf("no plan rec for %v", mm)
		return schema.Recommendation{}
	}
	rc := build(NewEngine(), 3.8)
	if !rc.Estimate || !strings.Contains(rc.TextES, "Estimación: entre 3 y 10 meses") || !strings.Contains(rc.TextES, "no es una medida") || !strings.Contains(rc.TextCA, "Estimació") {
		t.Fatalf("estimate text: %+v", rc)
	}
	if rc := build(NewEngine(), 3.2); !strings.Contains(rc.TextES, "menos de 3 meses") {
		t.Fatalf("short estimate text: %q", rc.TextES)
	}
	if rc := build(NewEngine(), 3.0); rc.Estimate || strings.Contains(rc.TextES, "Estimación") {
		t.Fatalf("3.0 must have no estimate: %+v", rc)
	}
	if rc := build(NewEngineWith(EstimateParams{}), 3.8); rc.Estimate || strings.Contains(rc.TextES, "Estimación") {
		t.Fatalf("disabled estimate: %+v", rc)
	}
}

package report_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/schema"
)

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

func p(v float64) *float64 { return &v }

func wheel3(i, c, o float64, src string) report.WheelInput {
	t := schema.NewTreadResult("x")
	t.InnerMM, t.CenterMM, t.OuterMM = p(i), p(c), p(o)
	return report.WheelInput{Tread: t, TreadSource: src}
}

func wheel1(mm float64) report.WheelInput {
	t := schema.NewTreadResult("x")
	t.CenterMM = p(mm)
	return report.WheelInput{Tread: t, TreadSource: "GAUGE"}
}

func build(t *testing.T, w map[schema.WheelPos]report.WheelInput) *schema.Report {
	t.Helper()
	r, err := report.NewEngine().Build(context.Background(), report.Input{Element: "t", Wheels: w, RefDate: ref})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func codes(r *schema.Report) []string {
	out := []string{}
	for _, rc := range r.Recommendations {
		out = append(out, rc.Code)
	}
	return out
}

func sameSet(a, b []string) bool {
	x, y := append([]string{}, a...), append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	return strings.Join(x, ",") == strings.Join(y, ",")
}

// The brief's example must say "Cambiar el eje trasero".
func TestBriefExample(t *testing.T) {
	r := build(t, map[schema.WheelPos]report.WheelInput{
		schema.FL: wheel1(4.8), schema.FR: wheel1(4.5), schema.RL: wheel1(2.7), schema.RR: wheel1(2.9),
	})
	if len(r.Recommendations) != 1 || r.Recommendations[0].Code != report.CodeReplaceRear {
		t.Fatalf("codes %v", codes(r))
	}
	if !strings.HasPrefix(r.Recommendations[0].TextES, "Cambiar el eje trasero") {
		t.Errorf("text %q", r.Recommendations[0].TextES)
	}
	if r.Axles["rear"].Action != "REPLACE" || r.Axles["front"].Action != "NONE" || r.OverallStatus != schema.Change {
		t.Errorf("axles %+v overall %s", r.Axles, r.OverallStatus)
	}
	if got := *r.Axles["rear"].DiffMM; got != 0.2 {
		t.Errorf("rear diff %v", got)
	}
}

// Traffic-light edges, applied through the whole engine (single-value wheels).
func TestAxleActionAtThresholds(t *testing.T) {
	cases := []struct {
		mm     float64
		status schema.TreadStatus
		action string
		code   string
	}{
		{1.5, schema.Illegal, "REPLACE_NOW", report.CodeReplaceNowRear},
		{1.6, schema.Change, "REPLACE", report.CodeReplaceRear},
		{2.9, schema.Change, "REPLACE", report.CodeReplaceRear},
		{3.0, schema.Plan, "PLAN", report.CodePlanRear},
		{4.0, schema.Plan, "PLAN", report.CodePlanRear},
		{4.1, schema.OK, "NONE", ""},
	}
	for _, c := range cases {
		r := build(t, map[schema.WheelPos]report.WheelInput{
			schema.FL: wheel1(7), schema.FR: wheel1(7), schema.RL: wheel1(c.mm), schema.RR: wheel1(7),
		})
		ax := r.Axles["rear"]
		if ax.Status != c.status || ax.Action != c.action {
			t.Errorf("%.1f: got %s/%s want %s/%s", c.mm, ax.Status, ax.Action, c.status, c.action)
		}
		has := false
		for _, rc := range r.Recommendations {
			has = has || rc.Code == c.code
		}
		if c.code != "" && !has {
			t.Errorf("%.1f: missing %s in %v", c.mm, c.code, codes(r))
		}
	}
}

func TestWearPatterns(t *testing.T) {
	cases := []struct {
		name    string
		i, c, o float64
		pattern string
		code    string
	}{
		{"even", 6, 6.2, 6.1, report.WearEven, ""},
		{"inner just under", 5.0, 5.5, 6.5, report.WearEven, ""}, // 1.5 is not > 1.5
		{"inner", 4.9, 5.5, 6.5, report.WearInner, report.CodeAlignment},
		{"outer", 6.5, 5.5, 4.9, report.WearOuter, report.CodeAlignment},
		{"centre", 6, 4.9, 6, report.WearCenter, report.CodeOverinflation},
		{"centre just under", 6, 5.0, 6, report.WearEven, ""},
		{"shoulders", 4.9, 6, 4.9, report.WearShoulders, report.CodeUnderinflation},
	}
	for _, c := range cases {
		r := build(t, map[schema.WheelPos]report.WheelInput{
			schema.FL: wheel3(c.i, c.c, c.o, "GAUGE"), schema.FR: wheel1(6), schema.RL: wheel1(6), schema.RR: wheel1(6),
		})
		if got := r.Wheels[schema.FL].WearPattern; got != c.pattern {
			t.Errorf("%s: pattern %s want %s", c.name, got, c.pattern)
		}
		found := false
		for _, rc := range r.Recommendations {
			if rc.Scope == "FL" && rc.Code == c.code {
				found = true
			}
		}
		if c.code != "" && !found {
			t.Errorf("%s: missing %s in %v", c.name, c.code, codes(r))
		}
	}
	// A single gauge value cannot show a pattern.
	r := build(t, map[schema.WheelPos]report.WheelInput{schema.FL: wheel1(5)})
	if r.Wheels[schema.FL].WearPattern != report.WearUnknown {
		t.Errorf("single value pattern %s", r.Wheels[schema.FL].WearPattern)
	}
}

func TestSideDiffBoundary(t *testing.T) {
	for _, c := range []struct {
		l, r float64
		want bool
	}{{6, 4.0, false}, {6, 3.9, true}} {
		r := build(t, map[schema.WheelPos]report.WheelInput{
			schema.FL: wheel1(c.l), schema.FR: wheel1(c.r), schema.RL: wheel1(6), schema.RR: wheel1(6),
		})
		got := false
		for _, rc := range r.Recommendations {
			got = got || rc.Code == report.CodeSideDiffFront
		}
		if got != c.want {
			t.Errorf("%v/%v: side diff %v", c.l, c.r, got)
		}
	}
}

func TestTyreAge(t *testing.T) {
	mk := func(week, year int) report.WheelInput {
		w := wheel1(6)
		ty := schema.NewTyreResult(1, "x", "text")
		ty.DOTWeek, ty.DOTYear = &week, &year
		w.Tyre = ty
		return w
	}
	cases := []struct {
		week, year int
		age        int
		code       string
	}{
		{48, 2020, 6, report.CodeAgeWarn},     // Monday of W48/2020 = 2020-11-23 -> 6 completed years
		{49, 2020, 5, ""},                     // 2020-11-30 -> still 5
		{47, 2016, 10, report.CodeAgeReplace}, // 2016-11-21 -> 10
		{34, 2023, 3, ""},                     // brief example: 3423 -> 3
	}
	for _, c := range cases {
		r := build(t, map[schema.WheelPos]report.WheelInput{schema.FL: mk(c.week, c.year), schema.FR: wheel1(6), schema.RL: wheel1(6), schema.RR: wheel1(6)})
		ty := r.Wheels[schema.FL].Tyre
		if ty == nil || ty.AgeYears == nil || *ty.AgeYears != c.age {
			t.Errorf("%02d%02d: age %+v want %d", c.week, c.year%100, ty, c.age)
			continue
		}
		var got []string
		for _, rc := range r.Recommendations {
			if strings.HasPrefix(rc.Code, "TYRE_AGE") {
				got = append(got, rc.Code)
			}
		}
		if (c.code == "" && len(got) > 0) || (c.code != "" && (len(got) != 1 || got[0] != c.code)) {
			t.Errorf("%02d%02d: codes %v want %q", c.week, c.year%100, got, c.code)
		}
	}
}

func TestMissingWheelNeverLooksOK(t *testing.T) {
	r := build(t, map[schema.WheelPos]report.WheelInput{schema.FR: wheel1(7), schema.RL: wheel1(7), schema.RR: wheel1(7)})
	if r.Wheels[schema.FL].Status != schema.Unknown || r.Wheels[schema.FL].TreadSource != "MISSING" {
		t.Errorf("FL %+v", r.Wheels[schema.FL])
	}
	if r.Axles["front"].Status != schema.Unknown || r.OverallStatus != schema.Unknown {
		t.Errorf("front %s overall %s", r.Axles["front"].Status, r.OverallStatus)
	}
	for _, rc := range r.Recommendations {
		if rc.Code == report.CodeAllOK {
			t.Error("ALL_OK with a missing wheel")
		}
	}
	// Empty input still yields a valid report (all four keys present).
	r = build(t, nil)
	if len(r.Wheels) != 4 || len(r.Axles) != 2 || r.OverallStatus != schema.Unknown {
		t.Errorf("empty: %+v", r)
	}
}

func TestBuildDoesNotMutateInput(t *testing.T) {
	w := wheel3(2.345, 5, 5, "AUTO")
	_ = build(t, map[schema.WheelPos]report.WheelInput{schema.FL: w})
	if *w.Tread.InnerMM != 2.345 {
		t.Errorf("input mutated: %v", *w.Tread.InnerMM)
	}
}

// Honesty: every "N,N mm" quoted in a sentence must be a value present in the
// report (a zone, a min, an axle diff, a |inner-outer| gap or a legal threshold).
var mmRe = regexp.MustCompile(`(\d+,\d) mm`)

func checkNumbers(t *testing.T, name string, r *schema.Report) {
	allowed := map[string]bool{"1,6": true, "3,0": true, "4,0": true}
	addv := func(v *float64) {
		if v != nil {
			allowed[strings.Replace(strconv.FormatFloat(math.Round(*v*10)/10, 'f', 1, 64), ".", ",", 1)] = true
		}
	}
	for _, w := range r.Wheels {
		addv(w.InnerMM)
		addv(w.CenterMM)
		addv(w.OuterMM)
		addv(w.MinMM)
		if w.InnerMM != nil && w.OuterMM != nil {
			addv(p(math.Abs(*w.InnerMM - *w.OuterMM)))
		}
	}
	for _, a := range r.Axles {
		addv(a.DiffMM)
	}
	for _, rc := range r.Recommendations {
		if rc.TextES == "" || rc.TextCA == "" {
			t.Errorf("%s: %s missing text", name, rc.Code)
		}
		for _, txt := range []string{rc.TextES, rc.TextCA} {
			for _, m := range mmRe.FindAllStringSubmatch(txt, -1) {
				if !allowed[m[1]] {
					t.Errorf("%s: %s quotes %s mm, not in the data", name, rc.Code, m[1])
				}
			}
		}
	}
}

// testdata/l4: the example vehicles with their expected code sets.
func TestExampleInputs(t *testing.T) {
	files, _ := filepath.Glob("../../testdata/l4/*.json")
	if len(files) < 6 {
		t.Fatalf("want >= 6 examples, got %d", len(files))
	}
	for _, f := range files {
		name := filepath.Base(f)
		b, _ := os.ReadFile(f)
		var exp struct {
			Expect struct {
				Overall string   `json:"overall_status"`
				Codes   []string `json:"codes"`
			} `json:"_expect"`
		}
		if err := json.Unmarshal(b, &exp); err != nil {
			t.Fatal(name, err)
		}
		in, err := grade.LoadReportInput(f, ref)
		if err != nil {
			t.Fatal(name, err)
		}
		in.Element = name
		r, err := report.NewEngine().Build(context.Background(), *in)
		if err != nil {
			t.Fatal(name, err)
		}
		if string(r.OverallStatus) != exp.Expect.Overall {
			t.Errorf("%s: overall %s want %s", name, r.OverallStatus, exp.Expect.Overall)
		}
		if !sameSet(codes(r), exp.Expect.Codes) {
			t.Errorf("%s: codes %v want %v", name, codes(r), exp.Expect.Codes)
		}
		checkNumbers(t, name, r)
		// Priority order is non-increasing.
		rank := map[string]int{"URGENT": 0, "ACTION": 1, "ADVICE": 2, "INFO": 3}
		for i := 1; i < len(r.Recommendations); i++ {
			if rank[r.Recommendations[i].Priority] < rank[r.Recommendations[i-1].Priority] {
				t.Errorf("%s: not sorted: %v", name, codes(r))
			}
		}
		// Renders without error and shows the headline.
		var sb strings.Builder
		if err := report.NewRenderer("").HTML(context.Background(), &sb, r); err != nil {
			t.Fatal(name, err)
		}
		if !strings.Contains(sb.String(), r.SummaryES) {
			t.Errorf("%s: html lacks summary", name)
		}
		if os.Getenv("L4_PRINT") != "" {
			fmt.Printf("%s overall=%s summary=%q\n", name, r.OverallStatus, r.SummaryES)
			for _, rc := range r.Recommendations {
				fmt.Printf("   %-7s %-10s %-26s %s\n", rc.Priority, rc.Scope, rc.Code, rc.TextES)
			}
		}
	}
}

func TestPDFDisabledWithoutGotenberg(t *testing.T) {
	r := build(t, nil)
	if err := report.NewRenderer("").PDF(context.Background(), &strings.Builder{}, r); err != report.ErrPDFDisabled {
		t.Errorf("err %v", err)
	}
}

package report

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

var prevDate = time.Date(2026, 3, 12, 9, 30, 0, 0, time.UTC) // 261 days before refDate

func prevOf(m map[schema.WheelPos]float64) *PreviousVisit {
	pv := &PreviousVisit{Date: prevDate, Wheels: map[schema.WheelPos]PreviousWheel{}}
	for p, v := range m {
		pv.Wheels[p] = PreviousWheel{MinMM: v}
	}
	return pv
}

func buildH(t *testing.T, in Input) *schema.Report {
	t.Helper()
	in.RefDate = refDate
	r, err := NewEngine().Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// No previous visit => no history at all, and no "history" key in the JSON
// (rodi-grade l4 output must stay byte-identical for inputs without one).
func TestHistoryAbsentWithoutPreviousVisit(t *testing.T) {
	r := buildH(t, Input{Wheels: all4(g(5))})
	if r.History != nil {
		t.Fatalf("history without previous visit: %+v", r.History)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "history") {
		t.Fatalf("history key in JSON: %s", b)
	}
	// Too recent (same stay / re-check) or nothing measured on both visits: nothing either.
	recent := prevOf(map[schema.WheelPos]float64{schema.FL: 6})
	recent.Date = refDate.AddDate(0, 0, -(MinHistoryDays - 1))
	if r := buildH(t, Input{Wheels: all4(g(5)), Previous: recent}); r.History != nil {
		t.Fatalf("history from a visit %d days ago: %+v", MinHistoryDays-1, r.History)
	}
	if r := buildH(t, Input{Wheels: wheels(p(g(5)), nil, nil, nil), Previous: prevOf(map[schema.WheelPos]float64{schema.RR: 6})}); r.History != nil {
		t.Fatalf("history with no common wheel: %+v", r.History)
	}
	if PreviousFromReport(prevDate, &schema.Report{Wheels: map[schema.WheelPos]schema.WheelReport{schema.FL: {}}}) != nil {
		t.Fatal("previous report without tread values must give no previous visit")
	}
}

func TestHistoryWearAndEstimate(t *testing.T) {
	rl := withTyre(g(6.0), 205, 55, 16, 91, "V", 10, 2026)
	pv := prevOf(map[schema.WheelPos]float64{schema.FL: 5.0, schema.FR: 4.0, schema.RR: 2.0})
	w10, y25 := 30, 2023
	pv.Wheels[schema.RL] = PreviousWheel{MinMM: 2.5, DOTWeek: &w10, DOTYear: &y25}
	r := buildH(t, Input{Wheels: wheels(p(g(3.8)), p(g(3.9)), &rl, p(g(7.9))), Previous: pv})
	h := r.History
	if h == nil {
		t.Fatal("no history")
	}
	if h.PreviousDate != "2026-03-12" || h.Days != 261 || !strings.Contains(h.TextES, "12/03/2026") || !strings.Contains(h.TextES, "hace 8 meses") {
		t.Fatalf("header: %+v", h)
	}
	fl := h.Wheels[schema.FL]
	// 1,2 mm in 261 days = 8,57 months -> 0,14 mm/month.
	if fl.DeltaMM != -1.2 || fl.PreviousMM != 5.0 || fl.MMPerMonth == nil || *fl.MMPerMonth != 0.14 {
		t.Fatalf("FL wear: %+v", fl)
	}
	// (3,8-3)/0,14 = 5,7 -> [5,6]; (3,8-1,6)/0,14 = 15,7 -> [15,16]
	if fl.MonthsTo3 == nil || *fl.MonthsTo3 != [2]int{5, 6} || fl.MonthsTo16 == nil || *fl.MonthsTo16 != [2]int{15, 16} {
		t.Fatalf("FL months: %v %v", fl.MonthsTo3, fl.MonthsTo16)
	}
	for _, want := range []string{"−1,2 mm desde la visita del 12/03/2026 (antes 5,0 mm)", "0,14 mm al mes", "3 mm en 5–6 meses", "1,6 mm en 15–16 meses", "Estimación"} {
		if !strings.Contains(fl.TextES, want) {
			t.Errorf("FL text %q lacks %q", fl.TextES, want)
		}
	}
	if !strings.Contains(fl.TextCA, "des de la visita del 12/03/2026") {
		t.Errorf("FL text_ca %q", fl.TextCA)
	}
	// 0,1 mm is noise: change shown, no rate, no estimate.
	if fr := h.Wheels[schema.FR]; fr.DeltaMM != -0.1 || fr.MMPerMonth != nil || fr.MonthsTo3 != nil || strings.Contains(fr.TextES, "Estimación") {
		t.Errorf("FR: %+v", fr)
	}
	// Other DOT => other tyre; tread grew by >= 1 mm => not comparable. No rate.
	if rlw := h.Wheels[schema.RL]; !rlw.TyreChanged || rlw.MMPerMonth != nil || !strings.Contains(rlw.TextES, "Neumático distinto") {
		t.Errorf("RL: %+v", rlw)
	}
	if rr := h.Wheels[schema.RR]; !rr.TyreChanged || rr.MMPerMonth != nil || !strings.Contains(rr.TextES, "probablemente se cambió") {
		t.Errorf("RR: %+v", rr)
	}
	// The front axle PLAN estimate uses the measured rate (faster wheel), and says so.
	var plan *schema.Recommendation
	for i := range r.Recommendations {
		if r.Recommendations[i].Code == CodeFrontPlan {
			plan = &r.Recommendations[i]
		}
	}
	if plan == nil || !plan.Estimate || !strings.Contains(plan.TextES, "según el desgaste medido desde la visita del 12/03/2026 (0,14 mm al mes): llegaría a 3 mm en 5–6 meses") ||
		strings.Contains(plan.TextES, "km al mes") || !strings.Contains(plan.TextCA, "desgast mesurat") {
		t.Fatalf("plan rec: %+v", plan)
	}
}

// The interval runs to the day the tread was measured (InspectedAt), not to
// RefDate (the day the report is built): a late finalize keeps days=60.
func TestHistoryIntervalEndsOnInspectionDay(t *testing.T) {
	inspected := refDate.AddDate(0, 0, -270)
	pv := prevOf(map[schema.WheelPos]float64{schema.FL: 5.6, schema.RL: 3.9})
	pv.Date = inspected.AddDate(0, 0, -60)
	r := buildH(t, Input{Wheels: wheels(p(g(4.8)), p(ok6), p(g(2.7)), p(ok6)), Previous: pv, InspectedAt: inspected})
	h := r.History
	if h == nil || h.Days != 60 || !strings.Contains(h.TextES, "(hace 1 mes)") {
		t.Fatalf("history: %+v", h)
	}
	if rl := h.Wheels[schema.RL]; rl.MMPerMonth == nil || *rl.MMPerMonth != 0.61 || rl.MonthsTo16 == nil || rl.MonthsTo16[1] > 2 {
		t.Fatalf("RL: %+v %v", rl, rl.MonthsTo16)
	}
	// 20 days between the visits: no rate, however late the report is built.
	pv.Date = inspected.AddDate(0, 0, -20)
	r = buildH(t, Input{Wheels: wheels(p(g(4.8)), p(ok6), p(g(2.7)), p(ok6)), Previous: pv, InspectedAt: inspected})
	if h := r.History; h == nil || h.Days != 20 || h.Wheels[schema.RL].MMPerMonth != nil {
		t.Fatalf("20 days: %+v", h)
	}
}

// Without a measured rate the PLAN estimate keeps the km/month assumption.
func TestPlanEstimateFallsBackToAssumption(t *testing.T) {
	r := buildH(t, Input{Wheels: wheels(p(g(3.8)), p(g(3.8)), p(ok6), p(ok6)),
		Previous: prevOf(map[schema.WheelPos]float64{schema.FL: 3.9, schema.FR: 3.8})})
	for _, rc := range r.Recommendations {
		if rc.Code == CodeFrontPlan && !strings.Contains(rc.TextES, "supone 1000 km al mes") {
			t.Fatalf("plan rec: %q", rc.TextES)
		}
	}
	if r.History == nil || r.History.Wheels[schema.FL].MMPerMonth != nil {
		t.Fatalf("history: %+v", r.History)
	}
}

// A short interval gives the change but no rate (< 60 days); implausibly fast wear gives no rate.
func TestHistoryRateGuards(t *testing.T) {
	pv := prevOf(map[schema.WheelPos]float64{schema.FL: 6.0, schema.FR: 6.0})
	pv.Date = refDate.AddDate(0, 0, -30)
	r := buildH(t, Input{Wheels: all4(g(5)), Previous: pv})
	if w := r.History.Wheels[schema.FL]; w.DeltaMM != -1 || w.MMPerMonth != nil || !strings.Contains(r.History.TextES, "hace 30 días") {
		t.Fatalf("30 days: %+v %q", w, r.History.TextES)
	}
	pv = prevOf(map[schema.WheelPos]float64{schema.FL: 9.0})
	pv.Date = refDate.AddDate(0, -2, 0)
	r = buildH(t, Input{Wheels: all4(g(5)), Previous: pv})
	if w := r.History.Wheels[schema.FL]; w.MMPerMonth != nil { // 4 mm in 2 months
		t.Fatalf("implausible rate kept: %+v", w)
	}
}

func TestMeasuredEstimateAndMonthsText(t *testing.T) {
	lo, hi, ok := DefaultEstimateParams().Measured(0.2, 3).MonthsToTarget(5)
	if !ok || lo != 10 || hi != 10 {
		t.Fatalf("measured: %d %d %v", lo, hi, ok)
	}
	if _, hi, _ := DefaultEstimateParams().Measured(0.01, 3).MonthsToTarget(8); hi != 60 {
		t.Fatalf("cap: %d", hi)
	}
	if _, _, ok := (EstimateParams{}).Measured(0.2, 3).MonthsToTarget(2.5); ok {
		t.Fatal("below target must not estimate")
	}
	for _, c := range []struct {
		lo, hi int
		want   string
	}{{0, 3, "en menos de 3 meses"}, {0, 1, "en menos de 1 mes"}, {7, 7, "en unos 7 meses"}, {1, 1, "en 1 mes"}, {7, 8, "en 7–8 meses"}, {40, 60, "en más de 5 años"}} {
		if got := monthsES(c.lo, c.hi, 60); got != c.want {
			t.Errorf("monthsES(%d,%d) = %q, want %q", c.lo, c.hi, got, c.want)
		}
	}
	if signedMM(-1.2) != "−1,2 mm" || signedMM(0.3) != "+0,3 mm" {
		t.Error("signedMM")
	}
}

package tread

import (
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

func p(v float64) *float64 { return &v }

// hz turns plain zone hints into filename hints.
func hz(m map[string]schema.Zone) map[string]Hint {
	out := map[string]Hint{}
	for k, z := range m {
		if z != "" {
			out[k] = Hint{Zone: z, By: ByFilename}
		}
	}
	return out
}

func cardZone(img string, x, mm, slope, conf float64, occl bool) infer.TreadZone {
	z := infer.TreadZone{Image: img, MM: p(mm), Confidence: conf, Reference: "PROFILE_CARD", XMM: p(x), RaySlope: p(slope)}
	if occl {
		z.Warnings = []string{"occlusion_limited: groove 40 mm off the camera axis"}
	}
	return z
}

func TestAssembleCardHinted(t *testing.T) {
	// 4-groove tyre, one photo aimed at each of inner/center/outer; off-axis grooves are occlusion-limited.
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{
		cardZone("a_inner.jpg", -50, 5.1, 0.01, 0.9, false), cardZone("a_inner.jpg", -15, 1.2, 0.12, 0.3, true),
		cardZone("a_center.jpg", -50, 1.1, -0.12, 0.3, true), cardZone("a_center.jpg", -15, 6.0, 0.0, 0.9, false),
		cardZone("a_outer.jpg", 50, 3.94, 0.0, 0.9, false), cardZone("a_outer.jpg", 15, 1.0, 0.11, 0.3, true),
	}}
	order := []string{"a_inner.jpg", "a_center.jpg", "a_outer.jpg"}
	hints := map[string]schema.Zone{"a_inner.jpg": schema.ZoneInner, "a_center.jpg": schema.ZoneCenter, "a_outer.jpg": schema.ZoneOuter}
	r := Assemble(resp, order, hz(hints)).Result("t1", nil, Options{})
	if !r.OK || *r.InnerMM != 5.1 || *r.CenterMM != 6.0 || *r.OuterMM != 3.9 {
		t.Fatalf("got ok=%v %v %v %v warnings=%v", r.OK, r.InnerMM, r.CenterMM, r.OuterMM, r.Warnings)
	}
	if *r.MinMM != 3.9 || *r.Status != schema.Plan || r.Method != MethodCard || *r.Reference != "PROFILE_CARD" {
		t.Fatalf("min=%v status=%v method=%s", *r.MinMM, *r.Status, r.Method)
	}
	for _, z := range r.Zones {
		if z.ZoneAssignedBy != "filename" {
			t.Errorf("%s assigned by %s", z.Zone, z.ZoneAssignedBy)
		}
	}
}

func TestAssembleCardGeometry(t *testing.T) {
	// one far photo that can show all 4 grooves: CENTER = mean of the two middle grooves.
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{
		cardZone("w.jpg", 52, 3.0, 0.05, 0.8, false), cardZone("w.jpg", -51, 4.0, -0.05, 0.8, false),
		cardZone("w.jpg", -16, 5.0, -0.01, 0.8, false), cardZone("w.jpg", 17, 6.0, 0.02, 0.8, false),
	}}
	r := Assemble(resp, []string{"w.jpg"}, hz(map[string]schema.Zone{})).Result("t2", nil, Options{})
	if *r.InnerMM != 4.0 || *r.OuterMM != 3.0 || *r.CenterMM != 5.5 {
		t.Fatalf("got %v %v %v", *r.InnerMM, *r.CenterMM, *r.OuterMM)
	}
	if r.Zones[1].ZoneAssignedBy != "geometry" || r.Zones[1].NReadings != 2 {
		t.Fatalf("center zone %+v", r.Zones[1])
	}
}

func TestCombineWearBarRule(t *testing.T) {
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{
		cardZone("p1_inner.jpg", -40, 6.0, 0, 0.9, false), cardZone("p2_inner.jpg", -42, 4.4, 0, 0.9, false),
		cardZone("p1_outer.jpg", 40, 3.0, 0, 0.9, false), cardZone("p2_outer.jpg", 41, 3.2, 0, 0.6, false),
	}}
	order := []string{"p1_inner.jpg", "p2_inner.jpg", "p1_outer.jpg", "p2_outer.jpg"}
	hints := map[string]schema.Zone{}
	for _, o := range order {
		hints[o] = ZoneFromFilename(o)
	}
	a := Assemble(resp, order, hz(hints))
	if got := a.Zones[schema.ZoneInner].MM; got != 6.0 {
		t.Fatalf("TWI rule: inner=%v want 6.0 (max)", got)
	}
	if got := a.Zones[schema.ZoneOuter].MM; math.Abs(got-(0.9*3.0+0.6*3.2)/1.5) > 1e-9 {
		t.Fatalf("weighted mean: outer=%v", got)
	}
	if !strings.Contains(strings.Join(a.Warnings, "|"), "wear bar") {
		t.Fatalf("missing TWI warning: %v", a.Warnings)
	}
	r := a.Result("t3", nil, Options{})
	if r.CenterMM != nil || !r.OK || *r.Confidence > 0.7 {
		t.Fatalf("center should be null, conf reduced: %+v", r)
	}
}

func TestAssembleStickOrderAndCalibration(t *testing.T) {
	st := func(img string, mm float64) infer.TreadZone {
		return infer.TreadZone{Image: img, MM: p(mm), Confidence: 0.85, Reference: "ARUCO_GAUGE"}
	}
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{st("IMG_1.jpg", 1.40), st("IMG_2.jpg", 2.0), st("IMG_3.jpg", 2.5)}}
	order := []string{"IMG_1.jpg", "IMG_2.jpg", "IMG_3.jpg"}
	cal := map[string]Calibration{MethodStick: {Method: MethodStick, Gain: 1.1, Bias: 0.05}}
	r := Assemble(resp, order, hz(map[string]schema.Zone{})).Result("t4", cal, Options{})
	// 1.1*1.4+0.05 = 1.59 -> 1.6 (CHANGE, not ILLEGAL: rounding happens before the status)
	if *r.InnerMM != 1.6 || *r.CenterMM != 2.3 || *r.OuterMM != 2.8 || *r.Status != schema.Change {
		t.Fatalf("got %v %v %v %v", *r.InnerMM, *r.CenterMM, *r.OuterMM, *r.Status)
	}
	if r.Zones[0].ZoneAssignedBy != "order" || *r.Reference != "ARUCO_GAUGE" {
		t.Fatalf("zone0 %+v ref %v", r.Zones[0], *r.Reference)
	}
}

func TestAssembleNothing(t *testing.T) {
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{{Image: "x.jpg", Reference: "NONE", Warnings: []string{"no_aruco_target"}}},
		Images: []infer.TreadImageInfo{{Image: "x.jpg", Warnings: []string{"no_aruco_target"}}}}
	r := Assemble(resp, []string{"x.jpg"}, hz(map[string]schema.Zone{})).Result("t5", nil, Options{})
	if r.OK || r.InnerMM != nil || r.Status != nil || r.Error == "" || len(r.Warnings) == 0 {
		t.Fatalf("expected a null, failed result with warnings: %+v", r)
	}
}

func TestFitLOTO(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var ps []Pair
	for i := 0; i < 15; i++ {
		for _, z := range []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter} {
			g := 1.5 + rng.Float64()*6.5
			raw := (g+0.2)/1.08 + rng.NormFloat64()*0.08 // the method reads 8 % short with +0.2 offset
			ps = append(ps, Pair{Tyre: string(rune('a' + i)), Zone: z, Raw: raw, Gauge: g})
		}
	}
	cal, rep := FitLOTO(MethodCard, ps)
	if rep.Chosen != ModelLinear || math.Abs(cal.Gain-1.08) > 0.03 || math.Abs(cal.Bias+0.2) > 0.12 {
		t.Fatalf("fit: %+v chosen %s", cal, rep.Chosen)
	}
	if rep.Models[2].LOTO.MAE > 0.12 || rep.Raw.MAE < 0.2 {
		t.Fatalf("LOTO MAE %.3f raw %.3f", rep.Models[2].LOTO.MAE, rep.Raw.MAE)
	}
}

func TestParseLabels(t *testing.T) {
	in := "tyre_id,zone,gauge1_mm,gauge2_mm,gauge3_mm,tyre_size,notes\n" +
		"t01,inner,4.1,4.3,4.2,205/55R16,\n" +
		"t01,CENTRE,\"5,0\",5.1,9.9,,typo on 3rd\n"
	ls, err := ParseLabels(strings.NewReader(in))
	if err != nil || len(ls) != 2 {
		t.Fatal(err, ls)
	}
	if ls[0].GaugeMM != 4.2 || ls[1].GaugeMM != 5.1 || ls[1].Zone != schema.ZoneCenter {
		t.Fatalf("%+v", ls)
	}
}

func TestAimedGrooveMustBeNearAxis(t *testing.T) {
	// the centre photo missed its groove: the nearest one is 0.2 slope away and must
	// not inherit the CENTER hint (it is the outer groove, already measured).
	lim := 0.9
	z := cardZone("p1_center.jpg", 45, 2.0, 0.2, 0.3, false)
	z.VisibleLimitMM = &lim
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{
		cardZone("p1_outer.jpg", 45, 4.0, 0.01, 0.9, false), z,
	}}
	order := []string{"p1_outer.jpg", "p1_center.jpg"}
	hints := map[string]schema.Zone{"p1_outer.jpg": schema.ZoneOuter, "p1_center.jpg": schema.ZoneCenter}
	a := Assemble(resp, order, hz(hints))
	if _, ok := a.Zones[schema.ZoneCenter]; ok {
		t.Fatalf("CENTER must stay empty: %+v", a.Zones[schema.ZoneCenter])
	}
	if o := a.Zones[schema.ZoneOuter]; o == nil || o.MM != 4.0 || o.N != 1 {
		t.Fatalf("OUTER must keep only the aimed reading (secondary 2.0 > 0.35*limit): %+v", o)
	}
	if !strings.Contains(strings.Join(a.Warnings, "|"), "no groove near the crosshair") {
		t.Fatalf("warnings: %v", a.Warnings)
	}
}

func TestAssembleHack26OwnMethodNoStickCalibration(t *testing.T) {
	// hack-26 readings (infer.Hack26): a marker-scaled one is metric (no 0.3 cap)
	// but never gets our stick calibration; an unscaled one is capped.
	h := func(img, ref, method string, mm float64) infer.TreadZone {
		return infer.TreadZone{Image: img, MM: p(mm), Confidence: 0.8, Reference: ref, Method: method}
	}
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{
		h("a.jpg", "ARUCO_GAUGE", "hack26_aruco", 5.0), h("b.jpg", "NONE", "hack26_cross_section_geometry", 4.0)}}
	order := []string{"a.jpg", "b.jpg"}
	cal := map[string]Calibration{MethodStick: {Method: MethodStick, Gain: 2, Bias: 1}}
	a := Assemble(resp, order, hz(map[string]schema.Zone{"a.jpg": schema.ZoneInner, "b.jpg": schema.ZoneOuter}))
	in, out := a.Zones[schema.ZoneInner], a.Zones[schema.ZoneOuter]
	if in.Method != "hack26_aruco" || in.Confidence != 0.8 || out.Confidence != NoRefConfidenceCap {
		t.Fatalf("inner %+v outer %+v", in, out)
	}
	r := a.Result("t6", cal, Options{})
	if *r.InnerMM != 5.0 || *r.OuterMM != 4.0 {
		t.Fatalf("stick calibration applied to hack-26: %v %v", *r.InnerMM, *r.OuterMM)
	}
}

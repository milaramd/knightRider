package tread

// Reviewer tests for the merged measurer: rules ported from options B and C
// (single-reading methods, honesty rules) plus the bake-off decision rule.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

type fakeWorker struct {
	meta infer.TreadMeta
	resp *infer.TreadResponse
}

func (f *fakeWorker) TreadMeasure(_ context.Context, _ []media.Image, meta infer.TreadMeta) (*infer.TreadResponse, error) {
	f.meta = meta
	return f.resp, nil
}

func coinZ(img string, mm, conf float64) infer.TreadZone {
	return infer.TreadZone{Image: img, MM: p(mm), Confidence: conf, Reference: "EUR1_COIN", Method: MethodCoin}
}

func imgs(names ...string) []media.Image {
	var out []media.Image
	for _, n := range names {
		out = append(out, media.Image{Name: n, ZoneHint: string(ZoneFromFilename(n))})
	}
	return out
}

func TestCoinUIStepHintsCalibrationAndDefaults(t *testing.T) {
	fw := &fakeWorker{resp: &infer.TreadResponse{Zones: []infer.TreadZone{
		coinZ("pa.jpg", 4.0, 0.9), coinZ("pb.jpg", 2.0, 0.8), coinZ("pd.jpg", 6.0, 0.85)}}}
	in := []media.Image{{Name: "pa.jpg", ZoneHint: "OUTER"}, {Name: "pb.jpg", ZoneHint: "INNER"}, {Name: "pd.jpg", ZoneHint: "CENTER"}}
	cal := []Calibration{{Method: MethodCoin, Gain: 1, Bias: 0.3}}
	m := NewMeasurerWith(fw, cal, Options{})
	caps := []CaptureMeta{{GravityCam: []float64{0, 0.9, 0.3}}, {}, {}}
	r, err := m.Measure(context.Background(), Request{Element: "t", Images: in, Captures: caps})
	if err != nil {
		t.Fatal(err)
	}
	if *r.OuterMM != 4.3 || *r.InnerMM != 2.3 || *r.CenterMM != 6.3 || *r.Status != schema.Change || *r.Reference != "EUR1_COIN" {
		t.Fatalf("%+v", r)
	}
	for _, z := range r.Zones {
		if z.ZoneAssignedBy != ByUIStep {
			t.Fatalf("zone %s by %s, want ui_step", z.Zone, z.ZoneAssignedBy)
		}
	}
	if fw.meta.AllowCloud || fw.meta.Method != "auto" || len(fw.meta.Captures) != 3 || !fw.meta.Debug {
		t.Fatalf("meta sent to the worker: %+v", fw.meta)
	}
}

func TestSingleUnhintedPhotoIsCenterAndFillIsOptIn(t *testing.T) {
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{coinZ("x.jpg", 5.04, 0.9)}}
	r := Assemble(resp, []string{"x.jpg"}, nil).Result("t", nil, Options{})
	if !r.OK || r.InnerMM != nil || r.OuterMM != nil || *r.CenterMM != 5.0 || r.Zones[1].ZoneAssignedBy != BySingle {
		t.Fatalf("%+v", r)
	}
	if *r.Confidence > 0.31 || !strings.Contains(strings.Join(r.Warnings, "|"), "only 1 of 3 zones") {
		t.Fatalf("conf %v warnings %v", *r.Confidence, r.Warnings)
	}
	f := Assemble(resp, []string{"x.jpg"}, nil).Result("t", nil, Options{FillMissingZones: true})
	if *f.InnerMM != 5.0 || f.Zones[0].ZoneAssignedBy != ByFilled || *f.Zones[0].Confidence != 0.45 {
		t.Fatalf("fill: %+v", f.Zones)
	}
}

func TestNoRefCappedAndPooled(t *testing.T) {
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{{Image: "w.jpg", MM: p(3.3), Confidence: 0.9, Reference: "WEAR_BAR", Method: MethodNoRef}}}
	r := Assemble(resp, []string{"w.jpg"}, nil).Result("t", nil, Options{})
	if !r.OK || *r.InnerMM != 3.3 || *r.CenterMM != 3.3 || *r.OuterMM != 3.3 || *r.Confidence > NoRefConfidenceCap {
		t.Fatalf("%+v", r)
	}
	for _, z := range r.Zones {
		if z.ZoneAssignedBy != BySingle || *z.Confidence > NoRefConfidenceCap {
			t.Fatalf("%+v", z)
		}
	}
	if *r.Reference != "WEAR_BAR" || r.Method != MethodNoRef {
		t.Fatalf("ref %v method %s", *r.Reference, r.Method)
	}
}

func TestNullNeverZeroAndManualEntry(t *testing.T) {
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{
		{Image: "a_inner.jpg", Reference: "NONE", Method: "none", Warnings: []string{"coin_not_found"}},
		{Image: "a_center.jpg", Reference: "NONE", Method: "none"},
	}}
	r := Assemble(resp, []string{"a_inner.jpg", "a_center.jpg"}, nil).Result("t", nil, Options{})
	b, _ := json.Marshal(r)
	s := string(b)
	for _, k := range []string{`"inner_mm":null`, `"center_mm":null`, `"outer_mm":null`, `"mean_mm":null`, `"min_mm":null`, `"status":null`, `"confidence":null`, `"ok":false`} {
		if !strings.Contains(s, k) {
			t.Fatalf("missing %s in %s", k, s)
		}
	}
	if strings.Contains(s, `"mm":0`) || !strings.Contains(s, "MANUAL_ENTRY_REQUIRED") || r.Method != "none" {
		t.Fatalf("%s", s)
	}
	prior := 5.0
	pr := Assemble(resp, []string{"a_inner.jpg", "a_center.jpg"}, nil).Result("t", nil, Options{PriorMM: &prior})
	if !pr.OK || pr.Method != MethodPrior || *pr.Confidence != 0.05 || *pr.MinMM != 5.0 {
		t.Fatalf("prior: %+v", pr)
	}
}

func TestMixedMethodsWeakerReferenceOnTie(t *testing.T) {
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{
		{Image: "s_inner.jpg", MM: p(4), Confidence: 0.9, Reference: "ARUCO_GAUGE"},
		coinZ("c_outer.jpg", 3, 0.9),
	}}
	order := []string{"s_inner.jpg", "c_outer.jpg"}
	hints := map[string]Hint{"s_inner.jpg": {schema.ZoneInner, ByFilename}, "c_outer.jpg": {schema.ZoneOuter, ByFilename}}
	r := Assemble(resp, order, hints).Result("t", nil, Options{})
	if r.Method != "aruco_stick+eur1_coin" || *r.Reference != "EUR1_COIN" || r.CenterMM != nil {
		t.Fatalf("method %s ref %s %+v", r.Method, *r.Reference, r)
	}
	if !strings.Contains(strings.Join(r.Warnings, "|"), "uncalibrated") {
		t.Fatalf("expected uncalibrated warnings: %v", r.Warnings)
	}
}

func TestOrderSkipsHintedZones(t *testing.T) {
	resp := &infer.TreadResponse{Zones: []infer.TreadZone{coinZ("a_outer.jpg", 3, 0.9), coinZ("IMG1.jpg", 4, 0.9), coinZ("IMG2.jpg", 5, 0.9)}}
	order := []string{"a_outer.jpg", "IMG1.jpg", "IMG2.jpg"}
	r := Assemble(resp, order, map[string]Hint{"a_outer.jpg": {schema.ZoneOuter, ByFilename}}).Result("t", nil, Options{})
	if *r.InnerMM != 4 || *r.CenterMM != 5 || *r.OuterMM != 3 || r.Zones[0].ZoneAssignedBy != ByOrder {
		t.Fatalf("%+v", r.Zones)
	}
}

func TestHTTPContractCoinThroughWorker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var names []string
		var meta infer.TreadMeta
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if part.FormName() == "images" {
				names = append(names, part.FileName())
			} else if part.FormName() == "meta" {
				_ = json.NewDecoder(part).Decode(&meta)
			}
		}
		zones := []map[string]any{}
		for i, n := range names {
			zones = append(zones, map[string]any{"image": n, "zone": meta.Zones[i], "mm": 3.5 + float64(i), "confidence": 0.9,
				"reference": "EUR1_COIN", "method": "eur1_coin", "warnings": []string{}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"method": "eur1_coin", "zones": zones})
	}))
	defer srv.Close()
	dir := t.TempDir()
	var in []media.Image
	for _, n := range []string{"ty_1.jpg", "ty_2.jpg", "ty_3.jpg"} {
		fp := filepath.Join(dir, n)
		if err := os.WriteFile(fp, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		in = append(in, media.Image{Path: fp, Name: n, ZoneHint: string(ZoneFromFilename(n))})
	}
	res, err := NewMeasurer(srv.URL, nil).Measure(context.Background(), Request{Element: "ty", Images: in})
	if err != nil {
		t.Fatal(err)
	}
	if *res.InnerMM != 3.5 || *res.CenterMM != 4.5 || *res.OuterMM != 5.5 || *res.Status != schema.Plan || res.Method != MethodCoin {
		t.Fatalf("%+v", res)
	}
}

func TestTyreRadius(t *testing.T) {
	if r := TyreRadiusMM(205, 55, 16); r < 315.9 || r > 316 {
		t.Fatal(r)
	}
	if TyreRadiusMM(0, 55, 16) != 0 {
		t.Fatal("missing input must give 0")
	}
}

func TestDecideBakeOff(t *testing.T) {
	rep := func(m string, loto, w05 float64, n, tyres int) FitReport {
		return FitReport{Method: m, NTyres: tyres, Raw: Stats{N: n}, Chosen: ModelBias,
			Models: []ModelReport{{Model: ModelBias, LOTO: Stats{N: n, MAE: loto, Within05: w05}}}}
	}
	reps := []FitReport{
		rep(MethodCard, 0.20, 90, 30, 10),  // best MAE but...
		rep(MethodStick, 0.24, 95, 30, 10), // tie with card (<= 0.05): higher %<=0.5 wins
		rep(MethodCoin, 0.45, 70, 18, 10),  // 18/30 coverage: not eligible
		rep(MethodNoRef, 0.10, 99, 30, 10), // never ranked
	}
	exp := map[string]int{MethodCard: 30, MethodStick: 30, MethodCoin: 30}
	d := Decide(reps, exp, nil, false)
	if strings.Join(d.Order, ",") != "aruco_stick,profile_card,eur1_coin" || d.Primary != MethodStick || d.Fallback != MethodCard || !d.MeetsBrief {
		t.Fatalf("%+v", d)
	}
	if d.Candidates[2].Eligible || !strings.Contains(d.Candidates[2].Rejection, "coverage") {
		t.Fatalf("coin should be rejected on coverage: %+v", d.Candidates[2])
	}
	m := Decide(reps, exp, nil, true)
	if m.Primary != MethodStick || m.Fallback != "" || m.Order[len(m.Order)-1] == MethodStick {
		t.Fatalf("mounted-only: %+v", m)
	}
	// timing breaks an exact tie
	reps2 := []FitReport{rep(MethodCard, 0.30, 80, 30, 10), rep(MethodCoin, 0.32, 80, 30, 10)}
	d2 := Decide(reps2, map[string]int{MethodCard: 30, MethodCoin: 30}, map[string]Timing{MethodCard: {Seconds: 30}, MethodCoin: {Seconds: 18}}, false)
	if d2.Primary != MethodCoin {
		t.Fatalf("timing tie-break: %+v", d2)
	}
}

func TestParseTiming(t *testing.T) {
	in := "# c\ntyre_id,method,operator,seconds,retakes,notes\nt1,card,a,30,1,\nt2,card,a,20,0,\nt1,coin,a,15,,\nt1,stick,a,,,\n"
	tm, err := ParseTiming(strings.NewReader(in))
	if err != nil || tm[MethodCard].Seconds != 25 || tm[MethodCard].Retakes != 0.5 || tm[MethodCoin].N != 1 {
		t.Fatalf("%v %+v", err, tm)
	}
	if _, ok := tm[MethodStick]; ok {
		t.Fatal("blank seconds must be skipped")
	}
}

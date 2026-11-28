package tread

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"mime/multipart"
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
	resp *infer.TreadResponse
	meta infer.TreadMeta
}

func (f *fakeWorker) TreadMeasure(_ context.Context, _ []media.Image, meta infer.TreadMeta) (*infer.TreadResponse, error) {
	f.meta = meta
	return f.resp, nil
}

func img(name, hint string) media.Image { return media.Image{Path: name, Name: name, ZoneHint: hint} }

func TestAssignZones(t *testing.T) {
	got := AssignZones([]media.Image{img("t1_outer.jpg", "OUTER"), img("t1_a.jpg", ""), img("t1_b.jpg", "")})
	want := []Assignment{{schema.ZoneOuter, ByFilename}, {schema.ZoneInner, ByOrder}, {schema.ZoneCenter, ByOrder}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v want %+v", i, got[i], want[i])
		}
	}
	// UI-step hint (name carries no zone)
	if a := AssignZones([]media.Image{img("m_123.jpg", "INNER")})[0]; a != (Assignment{schema.ZoneInner, ByUIStep}) {
		t.Errorf("ui step: %+v", a)
	}
	// single image without hint
	if a := AssignZones([]media.Image{img("IMG_1.jpg", "")})[0]; a != (Assignment{schema.ZoneCenter, BySingle}) {
		t.Errorf("single: %+v", a)
	}
	// six unhinted images = two passes in protocol order
	six := AssignZones([]media.Image{img("a", ""), img("b", ""), img("c", ""), img("d", ""), img("e", ""), img("f", "")})
	if six[3].Zone != schema.ZoneInner || six[5].Zone != schema.ZoneOuter {
		t.Errorf("six: %+v", six)
	}
}

func TestMeasureCalibrationMedianFillAndStatus(t *testing.T) {
	fw := &fakeWorker{resp: &infer.TreadResponse{Method: "eur1_coin", Zones: []infer.TreadZone{
		{Image: "t_inner.jpg", MM: schema.Ptr(2.0), Confidence: 0.9, Reference: "EUR1_COIN"},
		{Image: "t_inner2.jpg", MM: schema.Ptr(2.4), Confidence: 0.7, Reference: "EUR1_COIN"},
		{Image: "t_center.jpg", MM: schema.Ptr(4.0), Confidence: 0.8, Reference: "EUR1_COIN", Warnings: []string{"coin_small_in_frame"}},
	}}}
	cal := []Calibration{{Method: "eur1_coin", Gain: 1.0, Bias: -0.1}}
	m := NewMeasurerWith(fw, cal, DefaultOptions())
	res, err := m.Measure(context.Background(), Request{Element: "t", TyreRadiusMM: 315.9, Images: []media.Image{
		img("t_inner.jpg", "INNER"), img("t_inner2.jpg", "INNER"), img("t_center.jpg", "CENTER")}})
	if err != nil {
		t.Fatal(err)
	}
	if fw.meta.Method != "eur1_coin" || fw.meta.TyreRadiusMM != 315.9 || strings.Join(fw.meta.Zones, ",") != "INNER,INNER,CENTER" {
		t.Fatalf("meta sent to worker: %+v", fw.meta)
	}
	// inner = median(1.9, 2.3) = 2.1; center = 3.9; outer filled = mean(2.1, 3.9) = 3.0
	if !res.OK || *res.InnerMM != 2.1 || *res.CenterMM != 3.9 || *res.OuterMM != 3.0 {
		t.Fatalf("zones: ok=%v %v %v %v", res.OK, *res.InnerMM, *res.CenterMM, *res.OuterMM)
	}
	if *res.MinMM != 2.1 || *res.Status != schema.Change {
		t.Fatalf("min/status: %v %v", *res.MinMM, *res.Status)
	}
	if len(res.Zones) != 3 || res.Zones[0].NReadings != 2 || res.Zones[2].ZoneAssignedBy != ByFilled {
		t.Fatalf("zone readings: %+v", res.Zones)
	}
	if *res.Confidence != 0.4 { // outer filled: min(0.8, 0.8)*0.5
		t.Fatalf("confidence %v", *res.Confidence)
	}
	if res.Reference == nil || *res.Reference != "EUR1_COIN" {
		t.Fatal("reference")
	}
	if !hasPrefix(res.Warnings, "t_center.jpg: coin_small_in_frame") || !hasPrefix(res.Warnings, "outer not photographed") {
		t.Fatalf("warnings: %v", res.Warnings)
	}
}

func TestMeasureNoCoinIsNullNotZero(t *testing.T) {
	fw := &fakeWorker{resp: &infer.TreadResponse{Method: "eur1_coin", Zones: []infer.TreadZone{
		{Image: "a.jpg", MM: nil, Reference: "NONE", Warnings: []string{"coin_not_found: no gold"}}}}}
	res, err := NewMeasurerWith(fw, nil, DefaultOptions()).Measure(context.Background(), Request{Element: "x", Images: []media.Image{img("a.jpg", "")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.InnerMM != nil || res.CenterMM != nil || res.OuterMM != nil || res.Status != nil || res.Error == "" {
		t.Fatalf("expected a null failed result, got %+v", res)
	}
	b, _ := json.Marshal(res)
	for _, k := range []string{`"inner_mm":null`, `"center_mm":null`, `"outer_mm":null`, `"min_mm":null`, `"status":null`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("missing %s in %s", k, b)
		}
	}
}

func TestNoFillKeepsNulls(t *testing.T) {
	fw := &fakeWorker{resp: &infer.TreadResponse{Method: "eur1_coin", Zones: []infer.TreadZone{{Image: "a.jpg", MM: schema.Ptr(5.0), Confidence: 1}}}}
	opt := DefaultOptions()
	opt.FillMissingZones = false
	res, _ := NewMeasurerWith(fw, nil, opt).Measure(context.Background(), Request{Element: "x", Images: []media.Image{img("a.jpg", "")}})
	if res.CenterMM == nil || *res.CenterMM != 5 || res.InnerMM != nil || res.OuterMM != nil || *res.Status != schema.OK {
		t.Fatalf("%+v", res)
	}
}

// End-to-end over HTTP with the real infer client against a fake worker: checks the multipart
// contract (images[] + meta) the Python worker implements.
func TestHTTPContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tread/measure" {
			http.NotFound(w, r)
			return
		}
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var names []string
		var meta infer.TreadMeta
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if p.FormName() == "images" {
				names = append(names, p.FileName())
			} else if p.FormName() == "meta" {
				_ = json.NewDecoder(p).Decode(&meta)
			}
		}
		zones := []map[string]any{}
		for i, n := range names {
			zones = append(zones, map[string]any{"image": n, "zone": meta.Zones[i], "mm": 3.5 + float64(i), "confidence": 0.9, "reference": "EUR1_COIN", "warnings": []string{}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"method": meta.Method, "zones": zones})
	}))
	defer srv.Close()
	dir := t.TempDir()
	var imgs []media.Image
	for _, n := range []string{"ty_1.jpg", "ty_2.jpg", "ty_3.jpg"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		imgs = append(imgs, media.Image{Path: p, Name: n, ZoneHint: string(ZoneFromFilename(n))})
	}
	res, err := NewMeasurer(srv.URL, nil).Measure(context.Background(), Request{Element: "ty", Images: imgs})
	if err != nil {
		t.Fatal(err)
	}
	if *res.InnerMM != 3.5 || *res.CenterMM != 4.5 || *res.OuterMM != 5.5 || *res.Status != schema.Plan || res.Method != "eur1_coin" {
		t.Fatalf("%+v", res)
	}
	_ = multipart.ErrMessageTooLarge
}

func TestFitLOTO(t *testing.T) {
	// raw readings with a known gain/bias: gauge = 1.1*raw - 0.2 (+ small noise per tyre)
	var s []Sample
	for i, raw := range []float64{1.5, 2.5, 3.5, 4.5, 5.5, 6.5, 7.5, 8.0} {
		s = append(s, Sample{Tyre: string(rune('A' + i/2)), RawMM: raw, Gauge: 1.1*raw - 0.2})
	}
	rep := FitLOTO("eur1_coin", s)
	if math.Abs(rep.Gain-1.1) > 1e-9 || math.Abs(rep.Bias+0.2) > 1e-9 || rep.LOTOMAE > 1e-9 || rep.NTyres != 4 || rep.Within05 != 100 {
		t.Fatalf("%+v", rep)
	}
	if c := CalibrationFor([]Calibration{rep.Calibration}, "eur1_coin"); math.Abs(c.Apply(5)-5.3) > 1e-9 {
		t.Fatalf("apply %v", c.Apply(5))
	}
	if c := CalibrationFor(nil, "x"); c.Apply(4.2) != 4.2 {
		t.Fatal("identity")
	}
}

func TestLoadCalibrationMissingIsIdentity(t *testing.T) {
	cal, err := LoadCalibration(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil || cal != nil {
		t.Fatalf("%v %v", cal, err)
	}
	p := filepath.Join(t.TempDir(), "l3.json")
	_ = os.WriteFile(p, []byte(`[{"method":"eur1_coin","gain":1.02,"bias":0.1,"mae_mm":0.3,"n":40}]`), 0o644)
	cal, err = LoadCalibration(p)
	if err != nil || len(cal) != 1 || cal[0].Gain != 1.02 {
		t.Fatalf("%v %v", cal, err)
	}
}

func TestTyreRadius(t *testing.T) {
	if r := TyreRadiusMM(205, 55, 16); math.Abs(r-315.95) > 1e-9 {
		t.Fatal(r)
	}
	if TyreRadiusMM(0, 55, 16) != 0 {
		t.Fatal("missing input must give 0")
	}
}

func hasPrefix(ws []string, p string) bool {
	for _, w := range ws {
		if strings.HasPrefix(w, p) {
			return true
		}
	}
	return false
}

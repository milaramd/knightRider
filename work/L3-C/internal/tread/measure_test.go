package tread

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// fakeWorker answers /tread/measure with fn(meta, image names).
func fakeWorker(t *testing.T, fn func(meta infer.TreadMeta, names []string) infer.TreadResponse) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tread/measure" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		var meta infer.TreadMeta
		_ = json.Unmarshal([]byte(r.FormValue("meta")), &meta)
		var names []string
		for _, fh := range r.MultipartForm.File["images"] {
			names = append(names, fh.Filename)
		}
		_ = json.NewEncoder(w).Encode(fn(meta, names))
	}))
}

func imgs(t *testing.T, names ...string) []media.Image {
	dir := t.TempDir()
	var out []media.Image
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, media.Image{Path: p, Name: n, ZoneHint: string(ZoneFromFilename(n))})
	}
	return out
}

func f(v float64) *float64 { return &v }

func TestMeasureFilenameZonesAndCalibration(t *testing.T) {
	srv := fakeWorker(t, func(meta infer.TreadMeta, names []string) infer.TreadResponse {
		if meta.AllowCloud {
			t.Error("grading path must not allow cloud")
		}
		mm := map[string]float64{"t1_inner.jpg": 4.0, "t1_center.jpg": 5.0, "t1_outer.jpg": 6.0}
		var zs []infer.TreadZone
		for i, n := range names {
			zs = append(zs, infer.TreadZone{Image: n, Zone: meta.Zones[i], MM: f(mm[n]), Confidence: 0.9, Reference: "ARUCO_GAUGE", Method: "aruco_card"})
		}
		return infer.TreadResponse{Method: "aruco_card", Zones: zs}
	})
	defer srv.Close()
	m := NewMeasurer(srv.URL, []Calibration{{Method: "aruco_card", Gain: 1.0, Bias: -0.5}})
	res, err := m.Measure(context.Background(), Request{Element: "t1", Images: imgs(t, "t1_outer.jpg", "t1_inner.jpg", "t1_center.jpg")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || *res.InnerMM != 3.5 || *res.CenterMM != 4.5 || *res.OuterMM != 5.5 || *res.MinMM != 3.5 || *res.Status != schema.Plan {
		t.Fatalf("got %+v", res)
	}
	if res.Method != "aruco_card" || *res.Reference != "ARUCO_GAUGE" || res.Zones[0].ZoneAssignedBy != "filename" {
		t.Fatalf("method/ref/assign: %s %s %s", res.Method, *res.Reference, res.Zones[0].ZoneAssignedBy)
	}
}

func TestMeasureOrderFallback(t *testing.T) {
	srv := fakeWorker(t, func(meta infer.TreadMeta, names []string) infer.TreadResponse {
		var zs []infer.TreadZone
		for i, n := range names {
			zs = append(zs, infer.TreadZone{Image: n, Zone: meta.Zones[i], MM: f(float64(2 + i)), Confidence: 0.7, Reference: "EUR1_COIN", Method: "eur1_coin"})
		}
		return infer.TreadResponse{Method: "eur1_coin", Zones: zs}
	})
	defer srv.Close()
	res, err := NewMeasurer(srv.URL, nil).Measure(context.Background(), Request{Element: "x", Images: imgs(t, "DSC_pa.jpeg", "DSC_pb.jpeg", "DSC_pd.jpeg")})
	if err != nil {
		t.Fatal(err)
	}
	if *res.InnerMM != 2 || *res.OuterMM != 4 || res.Zones[1].ZoneAssignedBy != "order" {
		t.Fatalf("got inner=%v outer=%v %+v", *res.InnerMM, *res.OuterMM, res.Zones)
	}
}

func TestMeasureNoRefSingleImageCapsConfidence(t *testing.T) {
	srv := fakeWorker(t, func(meta infer.TreadMeta, names []string) infer.TreadResponse {
		return infer.TreadResponse{Method: "noref_twi_depth", Zones: []infer.TreadZone{{
			Image: names[0], MM: f(2.34), Confidence: 0.9, Reference: "WEAR_BAR", Method: "noref_twi_depth",
			Warnings: []string{"grooves disagree by 1.1 mm"}}}}
	})
	defer srv.Close()
	res, err := NewMeasurer(srv.URL, nil).Measure(context.Background(), Request{Element: "p", Images: imgs(t, "photo.jpg")})
	if err != nil {
		t.Fatal(err)
	}
	if *res.InnerMM != 2.3 || *res.CenterMM != 2.3 || *res.OuterMM != 2.3 || *res.Status != schema.Change {
		t.Fatalf("got %+v", res)
	}
	if *res.Confidence > NoRefConfidenceCap || res.Zones[1].ZoneAssignedBy != "single_image" || *res.Reference != "WEAR_BAR" {
		t.Fatalf("conf=%v zones=%+v", *res.Confidence, res.Zones)
	}
	if len(res.Warnings) != 1 {
		t.Fatalf("warnings %v", res.Warnings)
	}
}

func TestMeasureNullNeverInvents(t *testing.T) {
	srv := fakeWorker(t, func(meta infer.TreadMeta, names []string) infer.TreadResponse {
		return infer.TreadResponse{Method: "none", Zones: []infer.TreadZone{{Image: names[0], Reference: "NONE", Method: "noref_twi_depth",
			Warnings: []string{"no TWI visible: no scale-free cue, returning null"}}}}
	})
	defer srv.Close()
	m := NewMeasurer(srv.URL, nil)
	res, err := m.Measure(context.Background(), Request{Element: "n", Images: imgs(t, "photo.jpg")})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.MinMM != nil || res.InnerMM != nil || res.Status != nil || res.Method != "none" {
		t.Fatalf("expected nulls, got %+v", res)
	}
	b, _ := json.Marshal(res)
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	for _, k := range []string{"inner_mm", "center_mm", "outer_mm", "mean_mm", "min_mm", "status"} {
		if v, ok := raw[k]; !ok || v != nil {
			t.Errorf("%s must be present and null, got %v (present=%v)", k, v, ok)
		}
	}
	// Opt-in prior.
	m.(*WorkerMeasurer).PriorMM = f(5.0)
	res, _ = m.Measure(context.Background(), Request{Element: "n", Images: imgs(t, "photo.jpg")})
	if !res.OK || *res.MinMM != 5 || res.Method != "prior" || *res.Confidence > 0.05 {
		t.Fatalf("prior: %+v", res)
	}
}

func TestDominantRefTieIsWeaker(t *testing.T) {
	if got := dominantRef(map[string]int{"ARUCO_GAUGE": 1, "WEAR_BAR": 1}); got != "WEAR_BAR" {
		t.Fatal(got)
	}
}

func TestLoadCalibrationMissingIsIdentity(t *testing.T) {
	cal, err := LoadCalibration(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil || cal != nil {
		t.Fatal(cal, err)
	}
	p := filepath.Join(t.TempDir(), "l3.json")
	_ = os.WriteFile(p, []byte(`[{"method":"noref_twi_depth","gain":0.9,"bias":0.2,"mae_mm":1.1,"n":30}]`), 0o644)
	cal, err = LoadCalibration(p)
	if err != nil || len(cal) != 1 || cal[0].Apply(2) != 0.9*2+0.2 {
		t.Fatal(cal, err)
	}
}

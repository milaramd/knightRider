package infer

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/media"
)

func writeImgs(t *testing.T, names ...string) []media.Image {
	t.Helper()
	dir := t.TempDir()
	var out []media.Image
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("img:"+n), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, media.Image{Path: p, Name: n})
	}
	return out
}

// fakeHack26 mimics the three hack-26 routes the adapter uses.
func fakeHack26(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/tires/ocr", func(w http.ResponseWriter, r *http.Request) {
		f, hdr, err := r.FormFile("image")
		if err != nil {
			t.Errorf("ocr: no image field: %v", err)
			http.Error(w, "bad", 422)
			return
		}
		defer f.Close()
		if ct := hdr.Header.Get("Content-Type"); ct != "image/jpeg" {
			t.Errorf("ocr content type %q", ct)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"regions": []map[string]any{
				{"text": "205/55 R16 91V", "confidence": 0.9, "variant": "original",
					"polygon": [][2]float64{{0.1, 0.2}, {0.5, 0.2}, {0.5, 0.3}, {0.1, 0.3}}},
				{"text": "  ", "confidence": 0.1, "variant": "original", "polygon": [][2]float64{}},
			},
			"warnings": []string{"low_contrast"}, "processing_ms": 12.5, "image_size": []int{1000, 500},
		})
	})
	mux.HandleFunc("POST /api/v1/depth/tires", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("depth: %v", err)
		}
		n := len(r.MultipartForm.File["files"])
		if n < 1 || n > 4 {
			t.Errorf("depth: %d files", n)
		}
		if got := r.FormValue("marker_size_mm"); got != "20" {
			t.Errorf("marker_size_mm = %q", got)
		}
		frames := make([]map[string]any, n)
		for i := range frames {
			frames[i] = map[string]any{
				"view": "cross_section", "quality": "ok", "rejected": false,
				"calibration": map[string]any{"method": "aruco", "mm_per_px": 0.05, "marker_id": 3},
				"zones": []map[string]any{
					{"zone": "inner", "depth_mm": 6.2, "method": "cross_section_geometry", "status": "measured", "uncertainty_mm": 0.4},
					{"zone": "center", "depth_mm": 5.0, "method": "cross_section_geometry", "status": "estimated"},
					{"zone": "outer", "depth_mm": nil, "method": "top_down_experimental", "status": "experimental"},
				},
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"frames": frames})
	})
	mux.HandleFunc("POST /api/v1/damage/image", func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "image/png" {
			t.Errorf("damage content type %q", ct)
		}
		if r.URL.Query().Get("include_evidence") != "false" || r.URL.Query().Get("confidence") != "0.3" {
			t.Errorf("damage query %q", r.URL.RawQuery)
		}
		b, _ := io.ReadAll(r.Body)
		dets := []map[string]any{}
		if strings.Contains(string(b), "b.png") {
			dets = append(dets, map[string]any{"kind": "glass_shatter", "confidence": 0.7,
				"bounding_box": map[string]any{"x_min": 0.1, "y_min": 0.2, "x_max": 0.4, "y_max": 0.6}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model_id": "colcar", "detections": dets,
			"stats": map[string]any{"processing_ms": 3}, "warnings": []string{}})
	})
	return httptest.NewServer(mux)
}

func TestHack26OCRMapsRegionsToPixelLines(t *testing.T) {
	s := fakeHack26(t)
	defer s.Close()
	r, err := NewHack26(s.URL).OCRSidewall(context.Background(), writeImgs(t, "a.jpg", "b.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Lines) != 2 {
		t.Fatalf("want 2 lines (blank region dropped), got %d", len(r.Lines))
	}
	l := r.Lines[0]
	if l.Text != "205/55 R16 91V" || l.Image != "a.jpg" || l.Score != 0.9 {
		t.Errorf("line %+v", l)
	}
	if len(l.Box) != 4 || l.Box[1][0] != 500 || l.Box[2][1] != 150 {
		t.Errorf("box not in pixels: %v", l.Box)
	}
	if r.Timings["hack26_ocr"] != 25 || len(r.Warnings) != 2 {
		t.Errorf("timings %v warnings %v", r.Timings, r.Warnings)
	}
}

func TestHack26TreadKeepsMetricZonesOnly(t *testing.T) {
	s := fakeHack26(t)
	defer s.Close()
	h := NewHack26(s.URL)
	h.MarkerMM = 20
	imgs := writeImgs(t, "1.jpg", "2.jpg", "3.jpg", "4.jpg", "5.jpg") // two requests (4 + 1)
	r, err := h.TreadMeasure(context.Background(), imgs, TreadMeta{Method: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Images) != 5 || len(r.Zones) != 10 {
		t.Fatalf("images %d zones %d", len(r.Images), len(r.Zones))
	}
	z := r.Zones[0]
	if z.Zone != "INNER" || *z.MM != 6.2 || z.Reference != "ARUCO_GAUGE" || z.Method != "hack26_cross_section_geometry" {
		t.Errorf("zone %+v", z)
	}
	if math.Abs(z.Confidence-0.8) > 1e-9 {
		t.Errorf("measured conf %v", z.Confidence)
	}
	if r.Zones[1].Zone != "CENTER" || r.Zones[1].Confidence != 0.4 {
		t.Errorf("estimated zone %+v", r.Zones[1])
	}
	if r.Zones[9].Image != "5.jpg" || r.Images[0].PxPerMM != 20 {
		t.Errorf("image mapping: %+v / %+v", r.Zones[9], r.Images[0])
	}
}

func TestHack26DamagePerFrame(t *testing.T) {
	s := fakeHack26(t)
	defer s.Close()
	r, err := NewHack26(s.URL).DamageDetect(context.Background(), writeImgs(t, "a.png", "b.png"), DamageMeta{MinScore: 0.3})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Detections) != 1 {
		t.Fatalf("detections %+v", r.Detections)
	}
	d := r.Detections[0]
	if d.Frame != 1 || d.Class != "glass_shatter" || d.Type != "CRACK" || d.Model != "hack26:colcar" {
		t.Errorf("det %+v", d)
	}
	want := []float64{0.1, 0.2, 0.3, 0.4}
	for i := range want {
		if math.Abs(d.BBox[i]-want[i]) > 1e-9 {
			t.Errorf("bbox %v want %v", d.BBox, want)
			break
		}
	}
}

func TestClientRoutesByCapability(t *testing.T) {
	s := fakeHack26(t)
	defer s.Close()
	var workerHits []string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workerHits = append(workerHits, r.URL.Path)
		switch r.URL.Path {
		case "/damage/detect":
			_ = json.NewEncoder(w).Encode(DamageResponse{
				Detections: []Detection{{Frame: 0, Class: "scratch"}},
				Views:      []FrameView{{Frame: 0, View: "LEFT", Score: 0.9}},
				Parts:      []PartSeg{{Frame: 0, Class: "front_door"}},
				Models:     map[string]string{"parts": "parts.pt"},
			})
		default:
			_ = json.NewEncoder(w).Encode(OCRResponse{Lines: []OCRLine{{Text: "native"}}})
		}
	}))
	defer worker.Close()

	t.Setenv("RODI_HACK26_URL", s.URL)
	t.Setenv("RODI_HACK26_CAPS", "damage")
	c := New(worker.URL)
	if c.Alt == nil || !c.AltCaps[CapDamage] || c.AltCaps[CapOCR] {
		t.Fatalf("caps %v", c.AltCaps)
	}
	ocr, err := c.OCRSidewall(context.Background(), writeImgs(t, "a.jpg"))
	if err != nil || ocr.Lines[0].Text != "native" {
		t.Fatalf("ocr should stay on the worker: %v %+v", err, ocr)
	}
	dmg, err := c.DamageDetect(context.Background(), writeImgs(t, "a.png", "b.png"), DamageMeta{MinScore: 0.3})
	if err != nil {
		t.Fatal(err)
	}
	if len(dmg.Detections) != 1 || dmg.Detections[0].Class != "glass_shatter" {
		t.Errorf("detections must come from hack26: %+v", dmg.Detections)
	}
	if len(dmg.Views) != 1 || len(dmg.Parts) != 1 || dmg.Models["parts"] != "parts.pt" {
		t.Errorf("views/parts must come from the worker: %+v", dmg)
	}

	t.Setenv("RODI_HACK26_URL", "")
	if New(worker.URL).Alt != nil {
		t.Error("no URL => no adapter")
	}
}

func TestParseCapsDefaultsToAll(t *testing.T) {
	if c := ParseCaps(""); !c[CapOCR] || !c[CapTread] || !c[CapDamage] {
		t.Errorf("%v", c)
	}
	if c := ParseCaps(" OCR , tread"); !c[CapOCR] || !c[CapTread] || c[CapDamage] {
		t.Errorf("%v", c)
	}
}

package infer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/marcel/rodi-vision/internal/media"
)

// encodeImg returns a small real image encoded by the extension (.png, .gif,
// .jpg; anything else is undecodable junk), followed by a name trailer the fake
// server can look for (decoders and sniffing only read the head).
func encodeImg(t *testing.T, n string, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 7)
	}
	var b bytes.Buffer
	var err error
	switch filepath.Ext(n) {
	case ".png":
		err = png.Encode(&b, img)
	case ".gif":
		err = gif.Encode(&b, img, nil)
	case ".jpg", ".jpeg":
		err = jpeg.Encode(&b, img, nil)
	default:
		b.WriteString("\x00\x00\x00\x18ftypheic not decodable")
	}
	if err != nil {
		t.Fatal(err)
	}
	b.WriteString("img:" + n)
	return b.Bytes()
}

func writeImgs(t *testing.T, names ...string) []media.Image {
	t.Helper()
	dir := t.TempDir()
	var out []media.Image
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, encodeImg(t, n, 8, 6), 0o644); err != nil {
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
		if ct := hdr.Header.Get("Content-Type"); !limOCR.types[ct] {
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
		for _, fh := range r.MultipartForm.File["files"] {
			if ct := fh.Header.Get("Content-Type"); ct != "image/jpeg" && ct != "image/png" {
				t.Errorf("depth content type %q", ct)
			}
		}
		if r.FormValue("zone_layout") != "" {
			t.Errorf("zone_layout sent: %q", r.FormValue("zone_layout"))
		}
		frames := make([]map[string]any, n)
		for i := range frames {
			frames[i] = map[string]any{
				"view": "cross_section", "quality": "ok", "rejected": false,
				"warnings":    []string{"orientacion_interior_exterior_no_determinada"},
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
		if r.URL.Query().Get("include_evidence") != "false" || r.URL.Query().Get("confidence") != "0.3" { // max(MinScore 0.3, floor 0.25)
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
	if z.Zone != "INNER" || *z.MM != 6.2 || z.Reference != "ARUCO_GAUGE" || z.Method != "hack26_aruco" {
		t.Errorf("zone %+v", z)
	}
	if len(z.Warnings) != 1 || z.Warnings[0] != orientationWarning {
		t.Errorf("orientation warning not on the zone: %v", z.Warnings)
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
				Warnings:   []string{"no tracker"},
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
	if strings.Join(dmg.Warnings, "|") != "worker: no tracker" {
		t.Errorf("worker warnings must be kept: %v", dmg.Warnings)
	}

	t.Setenv("RODI_HACK26_URL", "")
	if New(worker.URL).Alt != nil {
		t.Error("no URL => no adapter")
	}
}

func TestParseCapsDefaultsToOCRAndDamage(t *testing.T) {
	if c := ParseCaps(""); !c[CapOCR] || c[CapTread] || !c[CapDamage] {
		t.Errorf("%v", c)
	}
	if c := ParseCaps(" OCR , tread"); !c[CapOCR] || !c[CapTread] || c[CapDamage] {
		t.Errorf("%v", c)
	}
}

func TestHack26TreadZoneHintKeepsOnlyThatZone(t *testing.T) {
	s := fakeHack26(t)
	defer s.Close()
	h := NewHack26(s.URL)
	h.MarkerMM = 20
	imgs := writeImgs(t, "a.jpg", "b.jpg", "c.jpg")
	imgs[0].ZoneHint, imgs[1].ZoneHint = "CENTER", "OUTER" // outer has no mm in the fake
	r, err := h.TreadMeasure(context.Background(), imgs, TreadMeta{Method: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, z := range r.Zones {
		got = append(got, z.Image+":"+z.Zone)
	}
	if strings.Join(got, ",") != "a.jpg:CENTER,c.jpg:INNER,c.jpg:CENTER" {
		t.Errorf("zones %v", got)
	}
}

func TestTreadZoneFromUnscaledIsNoRef(t *testing.T) {
	mm := 4.0
	f := h26TreadFrame{Calibration: h26Calibration{Method: "none"}}
	z, ok := treadZoneFrom("x.jpg", "", f, h26Zone{Zone: "outer", DepthMM: &mm, Method: "cross_section_geometry", Status: "estimated"})
	if !ok || z.Reference != "NONE" || z.Method != "hack26_cross_section_geometry" || z.Zone != "OUTER" {
		t.Errorf("%+v", z)
	}
}

func TestHack26ContentTypesSniffedConvertedOrSkipped(t *testing.T) {
	s := fakeHack26(t)
	defer s.Close()
	imgs := writeImgs(t, "a.jpg", "c.gif", "d.heic")
	png8 := encodeImg(t, "x.png", 8, 6) // PNG bytes behind a .jpg name
	if err := os.WriteFile(imgs[0].Path, png8, 0o644); err != nil {
		t.Fatal(err)
	}
	p, _, err := prepImage(imgs[0], limTread)
	if err != nil || p.mime != "image/png" || !bytes.Equal(p.data, png8) {
		t.Errorf("sniffed PNG must go as is: %v %+v", err, p)
	}
	p, _, err = prepImage(imgs[1], limTread)
	if err != nil || p == nil || p.mime != "image/jpeg" || http.DetectContentType(p.data) != "image/jpeg" {
		t.Errorf("GIF must be converted to JPEG: %v %+v", err, p)
	}
	p, warn, err := prepImage(imgs[2], limTread)
	if err != nil || p != nil || !strings.Contains(warn, "d.heic skipped") {
		t.Errorf("HEIC must be skipped: %v %v %q", err, p, warn)
	}

	h := NewHack26(s.URL)
	h.MarkerMM = 20
	r, err := h.TreadMeasure(context.Background(), imgs, TreadMeta{Method: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Images) != 3 || len(r.Zones) != 4 || r.Images[0].Image != "d.heic" || len(r.Images[0].Warnings) != 1 {
		t.Errorf("images %+v zones %d", r.Images, len(r.Zones))
	}
	o, err := h.OCRSidewall(context.Background(), imgs)
	if err != nil || len(o.Lines) != 2 || !strings.Contains(strings.Join(o.Warnings, "|"), "d.heic skipped") {
		t.Errorf("ocr: %v lines %d warnings %v", err, len(o.Lines), o.Warnings)
	}
}

func TestPrepImageDownscalesOrSkips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.png")
	if err := os.WriteFile(path, encodeImg(t, "big.png", 40, 30), 0o644); err != nil {
		t.Fatal(err)
	}
	im := media.Image{Path: path, Name: "big.png"}
	all := map[string]bool{"image/jpeg": true, "image/png": true}
	p, warn, err := prepImage(im, h26Limits{all, 1 << 20, 300})
	if err != nil || p == nil || p.mime != "image/jpeg" {
		t.Fatalf("%v %q %+v", err, warn, p)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(p.data))
	if err != nil || cfg.Width*cfg.Height > 300 || cfg.Width < 10 {
		t.Errorf("downscaled to %dx%d (%v)", cfg.Width, cfg.Height, err)
	}
	p, warn, err = prepImage(im, h26Limits{all, 50, 0})
	if err != nil || p != nil || !strings.Contains(warn, "big.png skipped") {
		t.Errorf("cannot fit 50 bytes: must skip: %v %+v %q", err, p, warn)
	}
}

func TestHack26EachStopsAfterFirstError(t *testing.T) {
	h := NewHack26("http://unused")
	h.Parallel = 1
	var calls atomic.Int32
	boom := errors.New("boom")
	err := h.each(context.Background(), 10, func(ctx context.Context, i int) error {
		calls.Add(1)
		return boom
	})
	if !errors.Is(err, boom) || calls.Load() != 1 {
		t.Errorf("err %v calls %d", err, calls.Load())
	}
}

func TestHack26DamageKeepsHigherMinScore(t *testing.T) {
	var got string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query().Get("confidence")
		_ = json.NewEncoder(w).Encode(map[string]any{"detections": []any{}})
	}))
	defer s.Close()
	if _, err := NewHack26(s.URL).DamageDetect(context.Background(), writeImgs(t, "a.png"), DamageMeta{MinScore: 0.6}); err != nil {
		t.Fatal(err)
	}
	if got != "0.6" {
		t.Errorf("confidence %q", got)
	}
}

func TestClientTreadNeedsMarker(t *testing.T) {
	s := fakeHack26(t)
	defer s.Close()
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(TreadResponse{Method: "worker"})
	}))
	defer worker.Close()
	t.Setenv("RODI_HACK26_URL", s.URL)
	t.Setenv("RODI_HACK26_CAPS", "tread,ocr")
	t.Setenv("RODI_HACK26_MARKER_MM", "")
	c := New(worker.URL)
	if c.Backend(CapTread) != "worker" || c.Backend(CapOCR) != "hack26" || c.Backend(CapDamage) != "worker" {
		t.Errorf("backends %s %s %s", c.Backend(CapTread), c.Backend(CapOCR), c.Backend(CapDamage))
	}
	r, err := c.TreadMeasure(context.Background(), writeImgs(t, "a.jpg"), TreadMeta{})
	if err != nil || r.Method != "worker" {
		t.Errorf("no marker => worker: %v %+v", err, r)
	}
	t.Setenv("RODI_HACK26_MARKER_MM", "20")
	c = New(worker.URL)
	r, err = c.TreadMeasure(context.Background(), writeImgs(t, "a.jpg"), TreadMeta{})
	if err != nil || r.Method != "hack26" || c.Backend(CapTread) != "hack26" {
		t.Errorf("marker => hack26: %v %+v", err, r)
	}
	if (*Client)(nil).Backend(CapOCR) != "worker" {
		t.Error("nil client")
	}
}

func TestHack26DamageMinFromEnv(t *testing.T) {
	t.Setenv("RODI_HACK26_URL", "http://127.0.0.1:1")
	t.Setenv("RODI_HACK26_DAMAGE_MIN", "0.4")
	h, _ := Hack26FromEnv()
	if h == nil || h.DamageMin != 0.4 {
		t.Fatalf("DamageMin = %+v", h)
	}
	t.Setenv("RODI_HACK26_DAMAGE_MIN", "7")
	if h, _ := Hack26FromEnv(); h.DamageMin != 0 {
		t.Errorf("out-of-range value must be ignored, got %v", h.DamageMin)
	}
}

func TestDamageFloorFollowsBackend(t *testing.T) {
	t.Setenv("RODI_HACK26_URL", "")
	if f := New("http://127.0.0.1:1").DamageFloor(0); f != 0 {
		t.Errorf("worker floor = %v, want the MinScore as sent (0)", f)
	}
	t.Setenv("RODI_HACK26_URL", "http://127.0.0.1:1")
	t.Setenv("RODI_HACK26_CAPS", "damage")
	t.Setenv("RODI_HACK26_DAMAGE_MIN", "")
	c := New("http://127.0.0.1:1")
	if f := c.DamageFloor(0); f != h26DamageMinConf {
		t.Errorf("hack-26 default floor = %v, want %v", f, h26DamageMinConf)
	}
	if f := c.DamageFloor(0.5); f != 0.5 {
		t.Errorf("higher MinScore must win, got %v", f)
	}
	t.Setenv("RODI_HACK26_DAMAGE_MIN", "0.1")
	if f := New("http://127.0.0.1:1").DamageFloor(0); f != 0.1 {
		t.Errorf("RODI_HACK26_DAMAGE_MIN floor = %v, want 0.1", f)
	}
}

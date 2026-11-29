package infer

// Adapter for the colleague backend "hack-26" (gitlab.com/iagoprietolamas/hack-26,
// FastAPI, synchronous ONNX endpoints). It answers the same three questions as our
// Python worker (sidewall OCR, tread depth, damage boxes) and maps its JSON onto
// the worker response types, so the Go pipeline, the SSE events and the web app
// are unchanged. Selected per capability with RODI_HACK26_URL + RODI_HACK26_CAPS.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/marcel/rodi-vision/internal/media"
)

// Capabilities the hack-26 backend can take over.
const (
	CapOCR    = "ocr"
	CapTread  = "tread"
	CapDamage = "damage"
)

// Hack26 calls the hack-26 backend's public analysis routes (/api/v1/...).
type Hack26 struct {
	BaseURL  string // backend root that serves /api/v1/..., e.g. http://127.0.0.1:8000 or the Caddy origin
	HTTP     *http.Client
	MarkerMM float64 // ArUco marker side for /depth/tires (0 = let the backend decide)
	Parallel int     // concurrent per-image requests (OCR, damage)
}

// NewHack26 returns an adapter for baseURL.
func NewHack26(baseURL string) *Hack26 {
	return &Hack26{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{Timeout: 10 * time.Minute}, Parallel: 4}
}

// Hack26FromEnv reads RODI_HACK26_URL, RODI_HACK26_CAPS (default "ocr,tread,damage")
// and RODI_HACK26_MARKER_MM. It returns nil, nil when the URL is unset.
func Hack26FromEnv() (*Hack26, map[string]bool) {
	u := strings.TrimSpace(os.Getenv("RODI_HACK26_URL"))
	if u == "" {
		return nil, nil
	}
	h := NewHack26(u)
	if v, err := strconv.ParseFloat(os.Getenv("RODI_HACK26_MARKER_MM"), 64); err == nil && v > 0 {
		h.MarkerMM = v
	}
	return h, ParseCaps(os.Getenv("RODI_HACK26_CAPS"))
}

// ParseCaps turns "ocr,damage" into a set; empty means all three.
func ParseCaps(s string) map[string]bool {
	caps := map[string]bool{}
	for _, c := range strings.Split(s, ",") {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
			caps[c] = true
		}
	}
	if len(caps) == 0 {
		caps = map[string]bool{CapOCR: true, CapTread: true, CapDamage: true}
	}
	return caps
}

// ---- wire types (only the fields we use) ----

type h26OCR struct {
	Regions []struct {
		Text       string       `json:"text"`
		Confidence float64      `json:"confidence"`
		Polygon    [][2]float64 `json:"polygon"` // normalised 0-1
		Variant    string       `json:"variant"`
	} `json:"regions"`
	Warnings     []string `json:"warnings"`
	ProcessingMS float64  `json:"processing_ms"`
	ImageSize    []int    `json:"image_size"` // [w, h]
}

type h26Calibration struct {
	Method   string   `json:"method"`
	MMPerPx  *float64 `json:"mm_per_px"`
	MarkerID *int     `json:"marker_id"`
}

type h26Zone struct {
	Zone          string          `json:"zone"` // inner|center|outer
	DepthMM       *float64        `json:"depth_mm"`
	Method        string          `json:"method"`
	Status        string          `json:"status"` // measured|estimated|experimental|unknown|manual
	Warnings      []string        `json:"warnings"`
	UncertaintyMM *float64        `json:"uncertainty_mm"`
	Calibration   *h26Calibration `json:"calibration"`
}

type h26TreadFrame struct {
	View        string         `json:"view"`
	Quality     string         `json:"quality"`
	Zones       []h26Zone      `json:"zones"`
	Calibration h26Calibration `json:"calibration"`
	Warnings    []string       `json:"warnings"`
	Rejected    bool           `json:"rejected"`
}

type h26Tread struct {
	Frames []h26TreadFrame `json:"frames"`
}

type h26Damage struct {
	ModelID    string `json:"model_id"`
	Detections []struct {
		Kind        string `json:"kind"`
		BoundingBox struct {
			XMin float64 `json:"x_min"`
			YMin float64 `json:"y_min"`
			XMax float64 `json:"x_max"`
			YMax float64 `json:"y_max"`
		} `json:"bounding_box"`
		Confidence float64 `json:"confidence"`
	} `json:"detections"`
	Stats struct {
		ProcessingMS float64 `json:"processing_ms"`
	} `json:"stats"`
	Warnings []string `json:"warnings"`
}

// ---- L2: sidewall OCR ----

// OCRSidewall runs /api/v1/tires/ocr once per image and returns the regions as
// OCR lines (pixel boxes), so our own L1 grammar and voting still decode them.
func (h *Hack26) OCRSidewall(ctx context.Context, images []media.Image) (*OCRResponse, error) {
	res := make([]*h26OCR, len(images))
	err := h.each(len(images), func(i int) error {
		var r h26OCR
		if err := h.postFile(ctx, "/api/v1/tires/ocr", "image", images[i], nil, &r); err != nil {
			return err
		}
		res[i] = &r
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &OCRResponse{Lines: []OCRLine{}, Timings: map[string]float64{}, Warnings: []string{}}
	for i, r := range res {
		name := imgName(images[i])
		w, ht := 1.0, 1.0
		if len(r.ImageSize) == 2 && r.ImageSize[0] > 0 && r.ImageSize[1] > 0 {
			w, ht = float64(r.ImageSize[0]), float64(r.ImageSize[1])
		}
		for _, g := range r.Regions {
			if strings.TrimSpace(g.Text) == "" {
				continue
			}
			l := OCRLine{Text: g.Text, Score: g.Confidence, Variant: "hack26:" + g.Variant, Image: name}
			for _, p := range g.Polygon {
				l.Box = append(l.Box, []float64{p[0] * w, p[1] * ht})
			}
			out.Lines = append(out.Lines, l)
		}
		for _, wn := range r.Warnings {
			out.Warnings = append(out.Warnings, "hack26: "+wn)
		}
		out.Timings["hack26_ocr"] += r.ProcessingMS
	}
	return out, nil
}

// ---- L3: tread depth ----

// TreadMeasure posts the images to /api/v1/depth/tires (frames come back in file
// order) and returns one TreadZone per zone that carries a metric depth.
func (h *Hack26) TreadMeasure(ctx context.Context, images []media.Image, meta TreadMeta) (*TreadResponse, error) {
	out := &TreadResponse{Method: "hack26", Zones: []TreadZone{}}
	// The backend takes 1-4 files per request.
	for start := 0; start < len(images); start += 4 {
		end := min(start+4, len(images))
		fields := map[string]string{"view": "auto", "provider": "auto"}
		if h.MarkerMM > 0 {
			fields["marker_size_mm"] = strconv.FormatFloat(h.MarkerMM, 'f', -1, 64)
		}
		var r h26Tread
		if err := h.postFiles(ctx, "/api/v1/depth/tires", "files", images[start:end], fields, &r); err != nil {
			return nil, err
		}
		if len(r.Frames) != end-start {
			return nil, fmt.Errorf("hack26 /depth/tires: %d frames for %d images", len(r.Frames), end-start)
		}
		for k, f := range r.Frames {
			im := images[start+k]
			name := imgName(im)
			info := TreadImageInfo{Image: name, Warnings: append([]string{}, f.Warnings...)}
			if f.Calibration.MMPerPx != nil && *f.Calibration.MMPerPx > 0 {
				info.PxPerMM = 1 / *f.Calibration.MMPerPx
			}
			if f.Calibration.MarkerID != nil {
				info.Markers = 1
			}
			if f.Rejected {
				info.Warnings = append(info.Warnings, "hack26: frame rejected ("+f.Quality+")")
			}
			out.Images = append(out.Images, info)
			if f.Rejected {
				continue
			}
			for _, z := range f.Zones {
				tz, ok := treadZoneFrom(name, im.ZoneHint, f, z)
				if ok {
					out.Zones = append(out.Zones, tz)
				}
			}
		}
	}
	return out, nil
}

// treadZoneFrom maps one hack-26 zone. Only measured/estimated zones carry mm;
// experimental/unknown ones (top-down, neural relative depth) are dropped.
func treadZoneFrom(image, hint string, f h26TreadFrame, z h26Zone) (TreadZone, bool) {
	if z.DepthMM == nil || (z.Status != "measured" && z.Status != "estimated") {
		return TreadZone{}, false
	}
	cal := f.Calibration
	if z.Calibration != nil {
		cal = *z.Calibration
	}
	ref := "NONE"
	if cal.Method == "aruco" || cal.Method == "manual_reference" {
		ref = "ARUCO_GAUGE"
	}
	conf := 0.4 // estimated
	if z.Status == "measured" {
		conf = 0.8
		if z.UncertaintyMM != nil {
			conf = clamp(1-*z.UncertaintyMM/2, 0.3, 0.9)
		}
	}
	zone := strings.ToUpper(z.Zone)
	if zone == "" {
		zone = hint
	}
	mm := *z.DepthMM
	return TreadZone{Image: image, Zone: zone, MM: &mm, Confidence: conf, Reference: ref,
		Method: "hack26_" + z.Method, Warnings: append([]string{}, z.Warnings...)}, true
}

// ---- L5: damage ----

// DamageDetect posts every frame to /api/v1/damage/image (raw body) and returns
// the detections in worker form. It has no views or car-part masks: the router
// asks our worker for those (see Client.DamageDetect).
func (h *Hack26) DamageDetect(ctx context.Context, frames []media.Image, meta DamageMeta) (*DamageResponse, error) {
	res := make([]*h26Damage, len(frames))
	q := url.Values{"include_evidence": {"false"}}
	if meta.MinScore > 0 {
		q.Set("confidence", strconv.FormatFloat(meta.MinScore, 'f', -1, 64))
	}
	err := h.each(len(frames), func(i int) error {
		var r h26Damage
		if err := h.postRaw(ctx, "/api/v1/damage/image?"+q.Encode(), frames[i], &r); err != nil {
			return err
		}
		res[i] = &r
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &DamageResponse{Detections: []Detection{}, Views: []FrameView{}, Models: map[string]string{}, Timings: map[string]float64{}}
	seenWarn := map[string]bool{}
	for i, r := range res {
		if r.ModelID != "" {
			out.Models["damage"] = "hack26:" + r.ModelID
		}
		for _, d := range r.Detections {
			b := d.BoundingBox
			out.Detections = append(out.Detections, Detection{Frame: i, Class: d.Kind, Type: damageTypeOf(d.Kind),
				BBox: []float64{b.XMin, b.YMin, b.XMax - b.XMin, b.YMax - b.YMin}, Score: d.Confidence,
				Model: "hack26:" + r.ModelID})
		}
		for _, w := range r.Warnings {
			if !seenWarn[w] {
				seenWarn[w] = true
				out.Warnings = append(out.Warnings, "hack26: "+w)
			}
		}
		out.Timings["hack26_damage"] += r.Stats.ProcessingMS
	}
	return out, nil
}

// damageTypeOf mirrors intake.damageTypeFor for the CarDD/ColCar class names
// (crack, dent, glass_shatter, lamp_broken, scratch, tire_flat).
func damageTypeOf(cls string) string {
	switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(cls)), " ", "_") {
	case "dent":
		return "DENT"
	case "scratch":
		return "SCRATCH"
	case "crack", "glass_shatter", "lamp_broken":
		return "CRACK"
	}
	return "OTHER"
}

// ---- HTTP helpers ----

func (h *Hack26) each(n int, f func(i int) error) error {
	p := max(h.Parallel, 1)
	sem := make(chan struct{}, p)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := f(i); err != nil {
				mu.Lock()
				if first == nil {
					first = err
				}
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	return first
}

func (h *Hack26) postFile(ctx context.Context, path, field string, im media.Image, fields map[string]string, out any) error {
	return h.postFiles(ctx, path, field, []media.Image{im}, fields, out)
}

func (h *Hack26) postFiles(ctx context.Context, path, field string, imgs []media.Image, fields map[string]string, out any) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return err
		}
	}
	for _, im := range imgs {
		b, err := os.ReadFile(im.Path)
		if err != nil {
			return err
		}
		hdr := make(map[string][]string)
		hdr["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name=%q; filename=%q`, field, imgName(im))}
		hdr["Content-Type"] = []string{mimeOf(im.Path)}
		w, err := mw.CreatePart(hdr)
		if err != nil {
			return err
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.BaseURL+path, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return h.do(req, out)
}

func (h *Hack26) postRaw(ctx context.Context, path string, im media.Image, out any) error {
	b, err := os.ReadFile(im.Path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mimeOf(im.Path))
	return h.do(req, out)
}

func (h *Hack26) do(req *http.Request, out any) error {
	resp, err := h.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("hack26 %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("hack26 %s: HTTP %d: %s", req.URL.Path, resp.StatusCode, bytes.TrimSpace(b))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// mimeOf: the backend checks the declared type (JPEG, PNG, WebP only).
func mimeOf(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	}
	return "image/jpeg"
}

func imgName(im media.Image) string {
	if im.Name != "" {
		return im.Name
	}
	return filepath.Base(im.Path)
}

func clamp(v, lo, hi float64) float64 { return max(lo, min(hi, v)) }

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
	"image"
	_ "image/gif" // decoder registration (converted to JPEG before sending)
	"io"
	"math"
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
	"github.com/marcel/rodi-vision/internal/vlm"
)

// Capabilities the hack-26 backend can take over.
const (
	CapOCR    = "ocr"
	CapTread  = "tread"
	CapDamage = "damage"
)

// Hack26 calls the hack-26 backend's public analysis routes (/api/v1/...).
type Hack26 struct {
	BaseURL   string // backend root that serves /api/v1/..., e.g. http://127.0.0.1:8000 or the Caddy origin
	HTTP      *http.Client
	DamageMin float64 // floor for the damage confidence sent to hack-26 (RODI_HACK26_DAMAGE_MIN, default h26DamageMinConf)
	MarkerMM  float64 // ArUco marker side for /depth/tires; 0 = unknown, and then hack-26 has no metric scale, so Client keeps tread on the worker
	Parallel  int     // concurrent per-image requests (OCR, damage)
}

// NewHack26 returns an adapter for baseURL.
func NewHack26(baseURL string) *Hack26 {
	return &Hack26{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{Timeout: 10 * time.Minute}, Parallel: 4}
}

// Hack26FromEnv reads RODI_HACK26_URL, RODI_HACK26_CAPS (default "ocr,damage")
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
	if v, err := strconv.ParseFloat(os.Getenv("RODI_HACK26_DAMAGE_MIN"), 64); err == nil && v > 0 && v < 1 {
		h.DamageMin = v
	}
	return h, ParseCaps(os.Getenv("RODI_HACK26_CAPS"))
}

// ParseCaps turns "ocr,tread" into a set; empty means OCR and damage. Tread is
// opt-in: hack-26 only scales to mm when it is told the marker size.
func ParseCaps(s string) map[string]bool {
	caps := map[string]bool{}
	for _, c := range strings.Split(s, ",") {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
			caps[c] = true
		}
	}
	if len(caps) == 0 {
		caps = map[string]bool{CapOCR: true, CapDamage: true}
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
	skip := make([]string, len(images))
	err := h.each(ctx, len(images), func(ctx context.Context, i int) error {
		p, warn, err := prepImage(images[i], limOCR)
		if err != nil || p == nil {
			skip[i] = warn
			return err
		}
		var r h26OCR
		if err := h.postFiles(ctx, "/api/v1/tires/ocr", "image", []*h26Payload{p}, nil, &r); err != nil {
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
		if r == nil {
			out.Warnings = append(out.Warnings, skip[i])
			continue
		}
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

// orientationWarning is hack-26's note that it could not tell inner from outer
// (zone_layout "unknown", which we always send: the capture does not record it).
const orientationWarning = "orientacion_interior_exterior_no_determinada"

// TreadMeasure posts the images to /api/v1/depth/tires (frames come back in file
// order) and returns one TreadZone per zone that carries a metric depth. When an
// image has a zone hint only that hack-26 zone is kept: the pipeline files every
// reading of a hinted photo under the hint.
func (h *Hack26) TreadMeasure(ctx context.Context, images []media.Image, meta TreadMeta) (*TreadResponse, error) {
	out := &TreadResponse{Method: "hack26", Zones: []TreadZone{}}
	var send []media.Image
	var payloads []*h26Payload
	for _, im := range images {
		p, warn, err := prepImage(im, limTread)
		if err != nil {
			return nil, err
		}
		if p == nil {
			out.Images = append(out.Images, TreadImageInfo{Image: imgName(im), Warnings: []string{warn}})
			continue
		}
		send, payloads = append(send, im), append(payloads, p)
	}
	// The backend takes 1-4 files per request. zone_layout is left "unknown".
	for start := 0; start < len(send); start += 4 {
		end := min(start+4, len(send))
		fields := map[string]string{"view": "auto", "provider": "auto"}
		if h.MarkerMM > 0 {
			fields["marker_size_mm"] = strconv.FormatFloat(h.MarkerMM, 'f', -1, 64)
		}
		var r h26Tread
		if err := h.postFiles(ctx, "/api/v1/depth/tires", "files", payloads[start:end], fields, &r); err != nil {
			return nil, err
		}
		if len(r.Frames) != end-start {
			return nil, fmt.Errorf("hack26 /depth/tires: %d frames for %d images", len(r.Frames), end-start)
		}
		for k, f := range r.Frames {
			im := send[start+k]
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
			hint := strings.ToUpper(strings.TrimSpace(im.ZoneHint))
			for _, z := range f.Zones {
				if hint != "" && strings.ToUpper(z.Zone) != hint {
					continue
				}
				tz, ok := treadZoneFrom(name, hint, f, z)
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
// A reading scaled by a marker gets method "hack26_aruco" (or
// "hack26_manual_reference"): its own name, so no calibration fitted for our
// stick, coin or card applies to it, while Reference ARUCO_GAUGE keeps it metric
// (not capped as no-reference). An unscaled one keeps Reference NONE.
func treadZoneFrom(image, hint string, f h26TreadFrame, z h26Zone) (TreadZone, bool) {
	if z.DepthMM == nil || (z.Status != "measured" && z.Status != "estimated") {
		return TreadZone{}, false
	}
	cal := f.Calibration
	if z.Calibration != nil {
		cal = *z.Calibration
	}
	ref, method := "NONE", "hack26_"+z.Method
	if (cal.Method == "aruco" || cal.Method == "manual_reference") && cal.MMPerPx != nil && *cal.MMPerPx > 0 {
		ref, method = "ARUCO_GAUGE", "hack26_"+cal.Method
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
	ws := append([]string{}, z.Warnings...)
	for _, w := range f.Warnings {
		if w == orientationWarning {
			ws = append(ws, w)
		}
	}
	mm := *z.DepthMM
	return TreadZone{Image: image, Zone: zone, MM: &mm, Confidence: conf, Reference: ref,
		Method: method, Warnings: ws}, true
}

// ---- L5: damage ----

// DamageConfidence is the confidence actually sent to /damage/image for a
// requested minScore: the floor (h26DamageMinConf unless RODI_HACK26_DAMAGE_MIN
// overrides it) or minScore, whichever is higher. Our fuser then keeps only
// boxes seen on several frames.
func (h *Hack26) DamageConfidence(minScore float64) float64 {
	floor := h26DamageMinConf
	if h.DamageMin > 0 {
		floor = h.DamageMin
	}
	return max(minScore, floor)
}

// DamageDetect posts every frame to /api/v1/damage/image (raw body) and returns
// the detections in worker form. It has no views or car-part masks: the router
// asks our worker for those (see Client.DamageDetect).
func (h *Hack26) DamageDetect(ctx context.Context, frames []media.Image, meta DamageMeta) (*DamageResponse, error) {
	res := make([]*h26Damage, len(frames))
	skip := make([]string, len(frames))
	q := url.Values{"include_evidence": {"false"},
		"confidence": {strconv.FormatFloat(h.DamageConfidence(meta.MinScore), 'f', -1, 64)}}
	err := h.each(ctx, len(frames), func(ctx context.Context, i int) error {
		p, warn, err := prepImage(frames[i], limDamage)
		if err != nil || p == nil {
			skip[i] = warn
			return err
		}
		var r h26Damage
		if err := h.postRaw(ctx, "/api/v1/damage/image?"+q.Encode(), p, &r); err != nil {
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
		if r == nil {
			out.Warnings = append(out.Warnings, skip[i])
			continue
		}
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

// h26DamageMinConf is the default floor for hack-26 damage boxes. hack-26's own
// default is 0.40; on the 5 RODI walk-arounds (rodi-l5 eval, YOLO parts model)
// 0.25 tripled recall (2 -> 7 of 29 damages) at equal precision (0.20 -> 0.24).
// Every proposal is PENDING until the receptionist confirms it, so recall wins.
const h26DamageMinConf = 0.25

// h26Limits are what one hack-26 route accepts (sniffed type, bytes, pixels).
type h26Limits struct {
	types     map[string]bool
	maxBytes  int
	maxPixels int // 0 = not checked by the route
}

var (
	limOCR    = h26Limits{map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true}, 10 << 20, 24_000_000}
	limTread  = h26Limits{map[string]bool{"image/jpeg": true, "image/png": true}, 10 << 20, 0}
	limDamage = h26Limits{map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true}, 12 << 20, 24_000_000}
)

// h26Payload is one image as it goes on the wire.
type h26Payload struct {
	name, mime string
	data       []byte
}

// prepImage reads im and makes it acceptable to a route: the type is sniffed
// from the bytes (the backend checks it); other formats, too many bytes or
// pixels are re-encoded as JPEG (downscaled) when Go can decode them. When it
// cannot, it returns a nil payload and a warning: that image is skipped.
func prepImage(im media.Image, lim h26Limits) (*h26Payload, string, error) {
	b, err := os.ReadFile(im.Path)
	if err != nil {
		return nil, "", err
	}
	name := imgName(im)
	ct := http.DetectContentType(b)
	if lim.types[ct] && len(b) <= lim.maxBytes && pixelsOK(b, lim.maxPixels) {
		return &h26Payload{name, ct, b}, "", nil
	}
	img, err := vlm.LoadImage(im.Path) // also applies the EXIF rotation the re-encode would drop
	if err != nil {
		return nil, fmt.Sprintf("hack26: %s skipped: %s cannot be converted to JPEG", name, ct), nil
	}
	bd := img.Bounds()
	long := max(bd.Dx(), bd.Dy())
	if px := bd.Dx() * bd.Dy(); lim.maxPixels > 0 && px > lim.maxPixels {
		long = int(float64(long) * math.Sqrt(float64(lim.maxPixels)/float64(px)) * 0.99)
	}
	for try := 0; try < 6 && long > 0; try++ {
		enc, err := vlm.EncodeJPEG(vlm.Fit(img, long, false))
		if err == nil && len(enc) <= lim.maxBytes {
			return &h26Payload{name, "image/jpeg", enc}, "", nil
		}
		long = long * 4 / 5
	}
	return nil, fmt.Sprintf("hack26: %s skipped: cannot fit it under %d MB", name, lim.maxBytes>>20), nil
}

// pixelsOK: true when the limit is off or the header cannot be read (WebP has no
// stdlib decoder; the backend then decides).
func pixelsOK(b []byte, maxPixels int) bool {
	if maxPixels <= 0 {
		return true
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	return err != nil || cfg.Width*cfg.Height <= maxPixels
}

// each runs f for 0..n-1, Parallel at a time, and stops launching new calls
// (and cancels running ones) after the first error.
func (h *Hack26) each(ctx context.Context, n int, f func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, max(h.Parallel, 1))
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	for i := 0; i < n; i++ {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := f(ctx, i); err != nil {
				once.Do(func() { first = err; cancel() })
			}
		}(i)
	}
	wg.Wait()
	if first == nil {
		first = ctx.Err() // parent cancelled
	}
	return first
}

func (h *Hack26) postFiles(ctx context.Context, path, field string, ps []*h26Payload, fields map[string]string, out any) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return err
		}
	}
	for _, p := range ps {
		hdr := make(map[string][]string)
		hdr["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name=%q; filename=%q`, field, p.name)}
		hdr["Content-Type"] = []string{p.mime}
		w, err := mw.CreatePart(hdr)
		if err != nil {
			return err
		}
		if _, err := w.Write(p.data); err != nil {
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

func (h *Hack26) postRaw(ctx context.Context, path string, p *h26Payload, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.BaseURL+path, bytes.NewReader(p.data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", p.mime)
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

func imgName(im media.Image) string {
	if im.Name != "" {
		return im.Name
	}
	return filepath.Base(im.Path)
}

func clamp(v, lo, hi float64) float64 { return max(lo, min(hi, v)) }

// Package infer is the Go client for the stateless Python inference worker
// (worker/). The worker never touches the DB: it receives files, returns JSON.
// Wire contract (also in worker/rodi_worker/main.py):
//
//	GET  /health                -> {"status":"ready"|"loading", "models":{...}, "device":"cuda|cpu"}
//	POST /ocr/sidewall          multipart: images[]                 -> OCRResponse
//	POST /ocr/plate             multipart: images[]                 -> OCRResponse (one fast pass, licence plate)
//	POST /tread/measure         multipart: images[], meta (JSON)    -> TreadResponse
//	POST /damage/detect         multipart: frames[], meta (JSON)    -> DamageResponse
//	POST /embed                 multipart: images[]                 -> EmbedResponse (L5 YOLO proposer, optional)
//	POST /video/cues            multipart: video, meta {"fps"}      -> raw per-frame cues (L5 option C;
//	                            decoded by internal/intake.Cues — kept raw here to avoid an import cycle)
package infer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/marcel/rodi-vision/internal/media"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
	// Alt, when set, answers the capabilities in AltCaps (CapOCR, CapTread, CapDamage)
	// instead of the worker. New wires it from RODI_HACK26_URL / RODI_HACK26_CAPS.
	Alt     *Hack26
	AltCaps map[string]bool
}

// Logged once per process, so an inherited RODI_HACK26_URL never acts silently.
var altLogOnce, altTreadLogOnce sync.Once

func New(baseURL string) *Client {
	c := &Client{BaseURL: baseURL, HTTP: &http.Client{Timeout: 10 * time.Minute}}
	c.Alt, c.AltCaps = Hack26FromEnv()
	if c.Alt != nil {
		caps := make([]string, 0, len(c.AltCaps))
		for k := range c.AltCaps {
			caps = append(caps, k)
		}
		sort.Strings(caps)
		altLogOnce.Do(func() {
			log.Printf("infer: hack-26 backend %s answers %s (RODI_HACK26_URL / RODI_HACK26_CAPS)", c.Alt.BaseURL, strings.Join(caps, ","))
		})
	}
	return c
}

// useAlt: tread also needs the marker size, without it hack-26 returns no mm.
func (c *Client) useAlt(capability string) bool {
	if c == nil || c.Alt == nil || !c.AltCaps[capability] {
		return false
	}
	if capability == CapTread && c.Alt.MarkerMM <= 0 {
		altTreadLogOnce.Do(func() {
			log.Printf("infer: hack-26 tread disabled, RODI_HACK26_MARKER_MM unset (no metric scale without it): tread stays on the worker")
		})
		return false
	}
	return true
}

// Backend names who answers a capability ("worker" or "hack26"), for cache keys.
func (c *Client) Backend(capability string) string {
	if c.useAlt(capability) {
		return "hack26"
	}
	return "worker"
}

type Health struct {
	Status string            `json:"status"`
	Device string            `json:"device"`
	Models map[string]string `json:"models"`
}

type OCRLine struct {
	Text    string      `json:"text"`
	Score   float64     `json:"score"`
	Variant string      `json:"variant"`
	Image   string      `json:"image"`
	Box     [][]float64 `json:"box,omitempty"` // 4 points, pixels
}

// OCRGeometry: what the worker found per image before OCR (L2 unwrap path, option B).
type OCRGeometry struct {
	Image   string         `json:"image"`
	Wheel   map[string]any `json:"wheel"` // cx, cy, a, b, phi_deg, s_tyre, support, visible, score, method, notes; null if none
	Used    bool           `json:"used"`  // unwrap path ran (wheel score >= RODI_L2_MIN_WHEEL_SCORE)
	StripPx []int          `json:"strip_px,omitempty"`
}

// OCRResponse: raw text lines; Go applies the L1 grammar to choose.
type OCRResponse struct {
	Lines    []OCRLine          `json:"lines"`
	Geometry []OCRGeometry      `json:"geometry,omitempty"` // L2: wheel ellipse per image when found (UI overlay / debug)
	Timings  map[string]float64 `json:"timings_ms"`
	Warnings []string           `json:"warnings"`
}

type TreadMeta struct {
	Method string   `json:"method"`          // "auto" (router) | "profile_card" | "aruco_stick" | "eur1_coin" | "noref"
	Zones  []string `json:"zones,omitempty"` // per image: INNER|CENTER|OUTER|""
	Debug  bool     `json:"debug"`
	// L3: tread radius from the decoded size (L1/L2), mm; 0 = worker default (315 mm).
	TyreRadiusMM float64 `json:"tyre_radius_mm,omitempty"`
	// L3: optional phone sensor data, one entry per image (same order). Empty for rodi-grade.
	Captures []TreadCapture `json:"captures,omitempty"`
	// L3: lets option C ask a hosted VLM (also needs RODI_USE_CLOUD=1 on the worker).
	// Only the API may set it; rodi-grade never does (ARCHITECTURE ruling #16).
	AllowCloud bool `json:"allow_cloud,omitempty"`
}

// TreadCapture is per-photo phone data (L3 coin lean correction): gravity in camera
// coordinates (x right, y down, z forward, unit, pointing down), focal px when known,
// and where on the tyre the reference sits ("top").
type TreadCapture struct {
	GravityCam []float64 `json:"gravity_cam,omitempty"`
	FocalPx    float64   `json:"focal_px,omitempty"`
	TreadPlane string    `json:"tread_plane,omitempty"`
}

type TreadZone struct {
	Image      string   `json:"image"`
	Zone       string   `json:"zone"` // as assigned by the worker if it can tell, else echo
	MM         *float64 `json:"mm"`   // raw (uncalibrated) measurement
	Confidence float64  `json:"confidence"`
	Reference  string   `json:"reference"` // ARUCO_GAUGE | EUR1_COIN | PROFILE_CARD | WEAR_BAR | NONE
	DebugPNG   string   `json:"debug_png_b64,omitempty"`
	Warnings   []string `json:"warnings"`
	// L3: the option that produced this reading (router chain A/B/C) and what the router saw.
	Method string          `json:"method,omitempty"`
	Router json.RawMessage `json:"router,omitempty"`
	// L3-A profile card: one entry per groove seen in the image.
	Groove         int      `json:"groove,omitempty"`
	XMM            *float64 `json:"x_mm,omitempty"`             // lateral position on the card, +X = outer side
	WidthMM        *float64 `json:"width_mm,omitempty"`         // opening at half depth
	RaySlope       *float64 `json:"ray_slope,omitempty"`        // lateral drift of the viewing ray (0 = on the camera axis)
	VisibleLimitMM *float64 `json:"visible_limit_mm,omitempty"` // deepest depth this view can show for this groove
	ElevationDeg   *float64 `json:"elevation_deg,omitempty"`    // L3-A stick: view elevation above the rib
}

// TreadImageInfo is per-image QA from the worker (target found, pose, scale).
type TreadImageInfo struct {
	Image        string    `json:"image"`
	Target       *string   `json:"target"`
	Markers      int       `json:"markers,omitempty"`
	ReprojRMSPx  float64   `json:"reproj_rms_px,omitempty"`
	PxPerMM      float64   `json:"px_per_mm,omitempty"`
	CameraMM     []float64 `json:"camera_mm,omitempty"`
	ElevationDeg float64   `json:"elevation_deg,omitempty"`
	Warnings     []string  `json:"warnings"`
	DebugPNG     string    `json:"debug_png_b64,omitempty"`
}

type TreadResponse struct {
	Method string           `json:"method"`
	Zones  []TreadZone      `json:"zones"`
	Images []TreadImageInfo `json:"images,omitempty"`
}

type DamageMeta struct {
	Video     string    `json:"video"`
	FrameTS   []float64 `json:"frame_t_s"` // one per frame, same order
	UseCloud  bool      `json:"use_cloud"`
	MinScore  float64   `json:"min_score"`
	WantParts bool      `json:"want_parts"`      // also return car-part masks/viewpoint
	Track     bool      `json:"track,omitempty"` // L5-B: frames are one ordered sequence -> ByteTrack ids
}

type Detection struct {
	Frame     int       `json:"frame"`
	BBox      []float64 `json:"bbox"` // x,y,w,h normalised
	Type      string    `json:"type"` // SCRATCH|DENT|...
	Score     float64   `json:"score"`
	PartHint  string    `json:"part_hint,omitempty"`
	SideHint  string    `json:"side_hint,omitempty"` // only from vehicle-frame logic, never dataset L/R labels
	Model     string    `json:"model"`
	Rationale string    `json:"rationale,omitempty"`
	TrackID   int       `json:"track_id,omitempty"` // L5-B: ByteTrack id within one request (0 = untracked)
	Class     string    `json:"class,omitempty"`    // L5-B: raw model class name (Go maps it to Type)
}

// PartSeg is one car-part instance (L5-B). Class is the raw, side-agnostic
// model class (e.g. "front_door"); Go maps it to schemas/zones.json parts and
// decides left/right from vehicle-frame geometry.
type PartSeg struct {
	Frame int          `json:"frame"`
	Class string       `json:"class"`
	Score float64      `json:"score"`
	BBox  []float64    `json:"bbox"` // x,y,w,h normalised
	Poly  [][2]float64 `json:"poly"` // simplified outer contour, normalised
}

type FrameView struct {
	Frame int     `json:"frame"`
	View  string  `json:"view"` // FRONT, FRONT_LEFT, LEFT, ... vehicle frame
	Score float64 `json:"score"`
}

type DamageResponse struct {
	Detections []Detection        `json:"detections"`
	Views      []FrameView        `json:"views"`
	Parts      []PartSeg          `json:"parts,omitempty"`  // L5-B, when meta.want_parts
	Models     map[string]string  `json:"models,omitempty"` // L5-B: which weights answered
	Timings    map[string]float64 `json:"timings_ms,omitempty"`
	Warnings   []string           `json:"warnings,omitempty"`
}

// EmbedResponse: one L2-normalised vector per input crop, same order (L5-B).
type EmbedResponse struct {
	Model   string      `json:"model"` // "dinov2_vits14" | "colorhist-fallback"
	Dim     int         `json:"dim"`
	Vectors [][]float32 `json:"vectors"`
}

func (c *Client) Health(ctx context.Context) (*Health, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/health", nil)
	var h Health
	return &h, c.do(req, &h)
}

func (c *Client) OCRSidewall(ctx context.Context, images []media.Image) (*OCRResponse, error) {
	if c.useAlt(CapOCR) {
		return c.Alt.OCRSidewall(ctx, images)
	}
	var out OCRResponse
	return &out, c.postFiles(ctx, "/ocr/sidewall", "images", images, nil, &out)
}

// OCRPlate reads the text on a licence plate photo: one fast OCR pass instead of the
// sidewall ensemble (~3 s instead of ~30 s on CPU). It follows the OCR routing (hack-26
// when RODI_HACK26_URL takes "ocr"), and falls back to /ocr/sidewall on a worker that
// predates /ocr/plate.
func (c *Client) OCRPlate(ctx context.Context, img media.Image) (*OCRResponse, error) {
	if c.useAlt(CapOCR) {
		return c.Alt.OCRSidewall(ctx, []media.Image{img})
	}
	var out OCRResponse
	err := c.postFiles(ctx, "/ocr/plate", "images", []media.Image{img}, nil, &out)
	var he *HTTPError
	if errors.As(err, &he) && he.Code == http.StatusNotFound {
		return c.OCRSidewall(ctx, []media.Image{img})
	}
	return &out, err
}

func (c *Client) TreadMeasure(ctx context.Context, images []media.Image, meta TreadMeta) (*TreadResponse, error) {
	if c.useAlt(CapTread) {
		return c.Alt.TreadMeasure(ctx, images, meta)
	}
	var out TreadResponse
	return &out, c.postFiles(ctx, "/tread/measure", "images", images, meta, &out)
}

func (c *Client) DamageDetect(ctx context.Context, frames []media.Image, meta DamageMeta) (*DamageResponse, error) {
	if c.useAlt(CapDamage) {
		return c.altDamage(ctx, frames, meta)
	}
	var out DamageResponse
	return &out, c.postFiles(ctx, "/damage/detect", "frames", frames, meta, &out)
}

// DamageFloor is the detection confidence floor DamageDetect actually applies
// for meta.MinScore = minScore: hack-26 raises it to its own floor, the worker
// uses it as given. Nothing below it can be in the answer.
func (c *Client) DamageFloor(minScore float64) float64 {
	if c.useAlt(CapDamage) {
		return c.Alt.DamageConfidence(minScore)
	}
	return minScore
}

// altDamage takes the damage boxes from the alt backend and, when our worker is
// reachable, the per-frame views and car-part masks from it: hack-26 has no part
// locator, and those are what place a damage on the car diagram.
func (c *Client) altDamage(ctx context.Context, frames []media.Image, meta DamageMeta) (*DamageResponse, error) {
	out, err := c.Alt.DamageDetect(ctx, frames, meta)
	if err != nil {
		return nil, err
	}
	var native DamageResponse
	if err := c.postFiles(ctx, "/damage/detect", "frames", frames, meta, &native); err != nil {
		out.Warnings = append(out.Warnings, "views/parts unavailable (worker): "+err.Error())
		return out, nil
	}
	for _, w := range native.Warnings {
		out.Warnings = append(out.Warnings, "worker: "+w)
	}
	out.Views, out.Parts = native.Views, native.Parts
	if p, ok := native.Models["parts"]; ok {
		out.Models["parts"] = p
	}
	return out, nil
}

// VideoCues uploads a walk-around video and returns the worker's per-frame
// classical cues (plate, tail-light red, optical flow, sharpness) as raw JSON.
func (c *Client) VideoCues(ctx context.Context, video media.Video, fps float64) (json.RawMessage, error) {
	var out json.RawMessage
	return out, c.postFiles(ctx, "/video/cues", "video", []media.Image{{Path: video.Path, Name: video.Name}},
		map[string]any{"fps": fps}, &out)
}

// Embed returns crop embeddings (DINOv2 when available) for dedup and
// check-in/check-out matching (L5-B).
func (c *Client) Embed(ctx context.Context, crops []media.Image) (*EmbedResponse, error) {
	var out EmbedResponse
	return &out, c.postFiles(ctx, "/embed", "images", crops, nil, &out)
}

func (c *Client) postFiles(ctx context.Context, path, field string, imgs []media.Image, meta any, out any) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, im := range imgs {
		f, err := os.Open(im.Path)
		if err != nil {
			return err
		}
		name := im.Name
		if name == "" {
			name = filepath.Base(im.Path)
		}
		w, err := mw.CreateFormFile(field, name)
		if err == nil {
			_, err = io.Copy(w, f)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	if meta != nil {
		b, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		if err := mw.WriteField("meta", string(b)); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("worker %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &HTTPError{Path: req.URL.Path, Code: resp.StatusCode, Body: string(bytes.TrimSpace(b))}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// HTTPError is a non-2xx worker answer.
type HTTPError struct {
	Path string
	Code int
	Body string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("worker %s: HTTP %d: %s", e.Path, e.Code, e.Body)
}

// Package infer is the Go client for the stateless Python inference worker
// (worker/). The worker never touches the DB: it receives files, returns JSON.
// Wire contract (also in worker/rodi_worker/main.py):
//
//	GET  /health                -> {"status":"ready"|"loading", "models":{...}, "device":"cuda|cpu"}
//	POST /ocr/sidewall          multipart: images[]                 -> OCRResponse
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
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/marcel/rodi-vision/internal/media"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func New(baseURL string) *Client {
	return &Client{BaseURL: baseURL, HTTP: &http.Client{Timeout: 10 * time.Minute}}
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

// OCRResponse: raw text lines; Go applies the L1 grammar to choose.
type OCRResponse struct {
	Lines    []OCRLine          `json:"lines"`
	Timings  map[string]float64 `json:"timings_ms"`
	Warnings []string           `json:"warnings"`
}

type TreadMeta struct {
	Method string   `json:"method"`          // "aruco_gauge" | "eur1_coin" | "profile_card" | "wearbar" | "auto"
	Zones  []string `json:"zones,omitempty"` // per image: INNER|CENTER|OUTER|""
	Debug  bool     `json:"debug"`
}

type TreadZone struct {
	Image      string   `json:"image"`
	Zone       string   `json:"zone"` // as assigned by the worker if it can tell, else echo
	MM         *float64 `json:"mm"`   // raw (uncalibrated) measurement
	Confidence float64  `json:"confidence"`
	Reference  string   `json:"reference"` // ARUCO_GAUGE | EUR1_COIN | PROFILE_CARD | WEAR_BAR | NONE
	DebugPNG   string   `json:"debug_png_b64,omitempty"`
	Warnings   []string `json:"warnings"`
}

type TreadResponse struct {
	Method string      `json:"method"`
	Zones  []TreadZone `json:"zones"`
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
	var out OCRResponse
	return &out, c.postFiles(ctx, "/ocr/sidewall", "images", images, nil, &out)
}

func (c *Client) TreadMeasure(ctx context.Context, images []media.Image, meta TreadMeta) (*TreadResponse, error) {
	var out TreadResponse
	return &out, c.postFiles(ctx, "/tread/measure", "images", images, meta, &out)
}

func (c *Client) DamageDetect(ctx context.Context, frames []media.Image, meta DamageMeta) (*DamageResponse, error) {
	var out DamageResponse
	return &out, c.postFiles(ctx, "/damage/detect", "frames", frames, meta, &out)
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
		return fmt.Errorf("worker %s: HTTP %d: %s", req.URL.Path, resp.StatusCode, bytes.TrimSpace(b))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

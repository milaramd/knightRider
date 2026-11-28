package vlm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Fixture is one recorded exchange, stored as <dir>/<request_key>.json.
// Images are NOT stored (RODI data must not leak into fixtures); only their
// labels, sizes and hashes via the request key.
type Fixture struct {
	RequestKey string          `json:"request_key"`
	Provider   string          `json:"provider"`
	Model      string          `json:"model"`
	RecordedAt string          `json:"recorded_at"`
	Images     []FixtureImage  `json:"images"`
	Response   *Response       `json:"response,omitempty"`
	Error      string          `json:"error,omitempty"`
	Note       string          `json:"note,omitempty"` // e.g. "hand-written synthetic fixture"
	Extra      json.RawMessage `json:"extra,omitempty"`
}

type FixtureImage struct {
	Label string `json:"label"`
	Bytes int    `json:"bytes"`
}

// Recorder wraps a live provider and writes every exchange to Dir. Used at the
// venue so the evaluation (and the demo, via Replayer) can be re-run offline
// and without paying twice.
type Recorder struct {
	Inner Provider
	Dir   string
}

func (r *Recorder) Name() string  { return r.Inner.Name() }
func (r *Recorder) Model() string { return r.Inner.Model() }

func (r *Recorder) Extract(ctx context.Context, req Request) (*Response, error) {
	key := RequestKey(r.Inner.Model(), req)
	resp, err := r.Inner.Extract(ctx, req)
	if resp != nil {
		resp.RequestKey = key
	}
	fx := Fixture{RequestKey: key, Provider: r.Inner.Name(), Model: r.Inner.Model(),
		RecordedAt: time.Now().UTC().Format(time.RFC3339), Response: resp}
	for _, im := range req.Images {
		fx.Images = append(fx.Images, FixtureImage{Label: im.Label, Bytes: len(im.Data)})
	}
	if err != nil {
		fx.Error = err.Error()
	}
	if werr := writeFixture(r.Dir, fx); werr != nil && err == nil {
		err = fmt.Errorf("vlm record: %w", werr)
	}
	return resp, err
}

// Replayer answers from recorded fixtures only. Missing fixture => ErrNoFixture
// (the caller degrades to the OCR-only path, exactly like being offline).
type Replayer struct {
	Dir     string
	ModelID string // must match the model used when recording (part of the key)
}

func (r *Replayer) Name() string  { return "replay" }
func (r *Replayer) Model() string { return r.ModelID }

func (r *Replayer) Extract(ctx context.Context, req Request) (*Response, error) {
	key := RequestKey(r.ModelID, req)
	b, err := os.ReadFile(filepath.Join(r.Dir, key+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w (%s)", ErrNoFixture, key)
	}
	if err != nil {
		return nil, err
	}
	var fx Fixture
	if err := json.Unmarshal(b, &fx); err != nil {
		return nil, fmt.Errorf("vlm replay %s: %w", key, err)
	}
	if fx.Error != "" {
		return fx.Response, errors.New(fx.Error)
	}
	if fx.Response == nil {
		return nil, fmt.Errorf("vlm replay %s: fixture has no response", key)
	}
	fx.Response.RequestKey = key
	return fx.Response, nil
}

func writeFixture(dir string, fx Fixture) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(fx, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, fx.RequestKey+".json"), b, 0o644)
}

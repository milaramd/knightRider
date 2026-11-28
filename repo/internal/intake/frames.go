package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// CueSample is one sampled frame of worker/rodi_worker/frames.py output.
// Pure measurements: no view or side naming happens in the worker.
type CueSample struct {
	T          float64         `json:"t"`
	Sharpness  float64         `json:"sharpness"`
	Brightness float64         `json:"brightness"`
	FlowDX     *float64        `json:"flow_dx"`    // frame-widths/s, lower 60 % (car + near ground)
	FlowBgDX   *float64        `json:"flow_bg_dx"` // frame-widths/s, top 25 % (background)
	Plate      *PlateCue       `json:"plate"`
	RedFrac    float64         `json:"red_frac"`
	RedCX      *float64        `json:"red_cx"`
	PlateRed   *float64        `json:"plate_red"` // tail-light red around the plate: front ≈ 0, rear > 0
	Frame      string          `json:"frame,omitempty"`
	Extra      json.RawMessage `json:"extra,omitempty"`
}

// PlateCue is a licence-plate candidate, normalised [0,1] coordinates.
type PlateCue struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	Score float64 `json:"score"`
}

func (p *PlateCue) CX() float64 { return p.X + p.W/2 }

// Cues is the worker response of POST /video/cues (also the replay cache
// format in testdata/l5/cues/<stem>.cues.json).
type Cues struct {
	Version   string      `json:"version"`
	Video     string      `json:"video"`
	Width     int         `json:"width"`
	Height    int         `json:"height"`
	FPS       float64     `json:"fps"`
	DurationS float64     `json:"duration_s"`
	SampleFPS float64     `json:"sample_fps"`
	Samples   []CueSample `json:"samples"`
}

func LoadCues(path string) (*Cues, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Cues
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(c.Samples) == 0 {
		return nil, fmt.Errorf("%s: no samples", path)
	}
	return &c, nil
}

// CueSource yields cues for a video: the worker over HTTP, or the replay
// cache (RODI_REPLAY=1) for offline demos and tests.
type CueSource interface {
	Cues(ctx context.Context, videoPath string) (*Cues, error)
}

// ReplayCues reads <Dir>/<stem>.cues.json.
type ReplayCues struct{ Dir string }

func (r ReplayCues) Cues(_ context.Context, videoPath string) (*Cues, error) {
	stem := strings.TrimSuffix(filepath.Base(videoPath), filepath.Ext(videoPath))
	return LoadCues(filepath.Join(r.Dir, stem+".cues.json"))
}

// PickKeyframes chooses up to perSector sharp, time-spread samples for every
// sector of the track. Returns sample indices in time order.
func PickKeyframes(c *Cues, tr *ViewTrack, perSector int, minGapS float64) []int {
	var out []int
	for si, sec := range tr.Sectors {
		var idx []int
		for i, s := range c.Samples {
			if s.T >= sec.TStart && s.T <= sec.TEnd {
				idx = append(idx, i)
			}
		}
		sort.Slice(idx, func(a, b int) bool { return c.Samples[idx[a]].Sharpness > c.Samples[idx[b]].Sharpness })
		var chosen []int
		for _, i := range idx {
			ok := true
			for _, j := range chosen {
				if abs(c.Samples[i].T-c.Samples[j].T) < minGapS {
					ok = false
					break
				}
			}
			if ok {
				chosen = append(chosen, i)
			}
			if len(chosen) >= perSector {
				break
			}
		}
		_ = si
		out = append(out, chosen...)
	}
	sort.Ints(out)
	return out
}

// ExtractFrame writes one upright JPEG at time t with ffmpeg (which applies
// the rotation side-data, like OpenCV does in the worker).
func ExtractFrame(ctx context.Context, video string, t float64, dst string, maxW int) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	vf := fmt.Sprintf("scale='min(%d,iw)':-2", maxW)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-y", "-ss", fmt.Sprintf("%.3f", t),
		"-i", video, "-frames:v", "1", "-vf", vf, "-q:v", "3", dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg frame %.2fs: %v: %s", t, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

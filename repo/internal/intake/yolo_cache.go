package intake

// Offline replay of the YOLO proposer (option B) for parameter sweeps.
//
// The expensive part of Propose is the backend call (hack-26 per frame, the
// GPU worker for part masks) and the crop embeddings; fusion and dedup are
// pure functions of that answer. With RODI_YOLO_DUMP_DIR set, Propose writes
// one YOLOCache per video holding everything fusion reads, and
// `rodi-l5 sweep` re-runs FuseTracks + FinishProposals on it for many
// parameter sets without touching a service.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

const yoloCacheSchema = "rodi.l5b-cache.v1"

// YOLOCache is one video's raw proposer inputs.
type YOLOCache struct {
	Schema    string                `json:"schema"`
	Video     string                `json:"video"`
	FPS       float64               `json:"fps"`
	DurationS float64               `json:"duration_s"`
	FrameT    []float64             `json:"frame_t_s"`
	Views     []View                `json:"views"` // smoothed ViewTrack view per frame
	Response  *infer.DamageResponse `json:"response"`
	// DetectFloor is the confidence the damage backend was actually queried
	// with (hack-26 raises MinScore 0 to its own floor). Detections below it
	// are absent, so a sweep MinScore below it cannot be measured on this
	// cache. nil in dumps written before it was recorded.
	DetectFloor *float64             `json:"detect_floor,omitempty"`
	Backend     string               `json:"backend,omitempty"`    // damage backend: worker | hack26
	Embeddings  map[string][]float32 `json:"embeddings,omitempty"` // EmbedKey(frame, box) -> crop vector
	Notes       []string             `json:"notes,omitempty"`
}

// EmbedKey names the crop of one detection box (what a candidate's BestFrame
// and BestBox point at).
func EmbedKey(frame int, b Rect) string {
	return fmt.Sprintf("%d:%.5f,%.5f,%.5f,%.5f", frame, b.X, b.Y, b.W, b.H)
}

// NewFuseInput groups the backend answer by frame and analyses each frame's parts.
func NewFuseInput(resp *infer.DamageResponse, ts []float64, path []View) FuseInput {
	parts := map[int][]infer.PartSeg{}
	for _, ps := range resp.Parts {
		parts[ps.Frame] = append(parts[ps.Frame], ps)
	}
	geom := make([]FrameGeom, len(ts))
	for i := range ts {
		geom[i] = AnalyzeFrame(parts[i])
	}
	return FuseInput{Detections: resp.Detections, Parts: parts, Geom: geom, Path: path, FrameT: ts}
}

// FuseTracks is the parameter-dependent tail of YOLOProposer.Propose:
// fuse -> embed (optional) -> dedup -> incident groups.
func FuseTracks(in FuseInput, fp FuseParams, dp TrackDedupParams, embed func([]TrackCandidate)) ([]TrackCandidate, []*string) {
	cands := Fuse(in, fp)
	if embed != nil {
		embed(cands)
	}
	merged := DedupTracks(cands, dp)
	return merged, GroupIDs(merged, dp.GroupGapS)
}

// FuseInput returns the cache as fusion input with Locate memoised.
func (c *YOLOCache) FuseInput() FuseInput {
	in := NewFuseInput(c.Response, c.FrameT, c.Views)
	in.MemoizeLocate()
	return in
}

// Damages replays the proposer and the analyzer's proposal pass on the cache:
// the damages `rodi-grade l5` would emit with these parameters (evidence paths
// left empty). Pass a FuseInput from c.FuseInput() to reuse it across calls.
func (c *YOLOCache) Damages(z *schema.ZoneCatalog, in FuseInput, fp FuseParams, dp TrackDedupParams) []schema.Damage {
	merged, groups := FuseTracks(in, fp, dp, func(cs []TrackCandidate) {
		for i := range cs {
			cs[i].Embedding = c.Embeddings[EmbedKey(cs[i].BestFrame, cs[i].BestBox)]
		}
	})
	frames := make([]Frame, len(c.FrameT))
	for i, t := range c.FrameT {
		frames[i] = Frame{T: t}
	}
	ds := buildTrackDamages(merged, groups, frames, nil, func(string) string { return "" })
	return FinishProposals(z, ds, 0)
}

// LoadYOLOCache reads one <stem>.l5cache.json.
func LoadYOLOCache(p string) (*YOLOCache, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var c YOLOCache
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if c.Schema != yoloCacheSchema || c.Response == nil {
		return nil, fmt.Errorf("%s: not a %s file", p, yoloCacheSchema)
	}
	return &c, nil
}

// YOLOCachePath is where the dump of a video goes.
func YOLOCachePath(dir, video string) string {
	stem := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video))
	return filepath.Join(dir, stem+".l5cache.json")
}

const embedBatch = 64

// dump writes the cache: the answer (warnings and all) plus one embedding per
// detection crop, so any later fusion's BestBox has its vector.
func (p *YOLOProposer) dump(ctx context.Context, v media.Video, frames []Frame, fdir string,
	resp *infer.DamageResponse, ts []float64, path []View, dur float64) error {
	floor := p.Worker.DamageFloor(p.queryMinScore())
	c := &YOLOCache{Schema: yoloCacheSchema, Video: v.Name, FPS: p.FPS, DurationS: dur, FrameT: ts, Views: path,
		Response: resp, DetectFloor: &floor, Backend: p.Worker.Backend(infer.CapDamage), Embeddings: map[string][]float32{}}
	cdir := filepath.Join(fdir, "dumpcrops")
	if err := os.MkdirAll(cdir, 0o755); err != nil {
		return err
	}
	var keys, paths []string
	for _, d := range resp.Detections {
		if d.Frame < 0 || d.Frame >= len(frames) {
			continue
		}
		b := RectFrom(d.BBox)
		k := EmbedKey(d.Frame, b)
		if _, ok := c.Embeddings[k]; ok {
			continue
		}
		c.Embeddings[k] = nil
		cp := filepath.Join(cdir, fmt.Sprintf("d%05d.jpg", len(paths)))
		if err := WriteCrop(frames[d.Frame].Path, cp, [4]float64{b.X, b.Y, b.W, b.H}); err != nil {
			continue
		}
		keys, paths = append(keys, k), append(paths, cp)
	}
	emb := WorkerEmbedder(p.Worker)
	for i := 0; i < len(paths); i += embedBatch {
		j := min(i+embedBatch, len(paths))
		vecs, err := emb(ctx, paths[i:j])
		if err != nil || len(vecs) != j-i {
			c.Notes = append(c.Notes, fmt.Sprintf("embeddings unavailable: %v", err))
			c.Embeddings = nil
			break
		}
		for k := range vecs {
			c.Embeddings[keys[i+k]] = vecs[k]
		}
	}
	_ = os.RemoveAll(cdir)
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.DumpDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(YOLOCachePath(p.DumpDir, v.Path), b, 0o644)
}

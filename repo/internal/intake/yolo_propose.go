package intake

// YOLOProposer: optional, fully offline damage proposer (L5 option B).
//
// The worker runs YOLO11-seg (car parts, side-agnostic classes) and a damage
// model (e.g. YOLO11s-seg fine-tuned on CarDD, ByteTrack ids) on a fixed-rate
// frame sequence and returns raw geometry only. Go does the decisions:
// bbox ∩ part mask → part, persistence over frames, dedup, incident groups.
// The VIEW of every frame comes from the shared classical lap model
// (ViewTrack, views.go) — B's own parts-geometry HMM was measured weaker on
// the 5 sample videos with the CPU-trained parts model (REVIEW.md) and is
// kept only as FrameGeom.Emission for a later fused emission term.
//
// Select with RODI_L5_PROPOSER=yolo (or "vlm,yolo"). Without damage weights
// the worker answers 200 + warnings and this proposer returns no damages.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

type YOLOProposer struct {
	Worker    *infer.Client
	FPS       float64 // fixed sampling rate (ByteTrack needs a steady cadence), default 4
	MaxSide   int     // long side of the frames sent, default 960
	Fuse      FuseParams
	Dedup     TrackDedupParams
	ReplayDir string // cached worker answers <stem>.l5b.<fps>fps[.hack26].json
	Replay    bool   // RODI_REPLAY=1: use the cache when present
	// DumpDir (RODI_YOLO_DUMP_DIR) writes <stem>.l5cache.json there: the raw
	// answer even with warnings, plus frame times, views and one embedding per
	// detection, so `rodi-l5 sweep` can re-run fusion offline (yolo_cache.go).
	DumpDir string
}

func NewYOLOProposer(workerURL string) *YOLOProposer {
	rd := os.Getenv("RODI_YOLO_REPLAY_DIR")
	if rd == "" {
		rd = filepath.Join("data", "replay")
	}
	return &YOLOProposer{Worker: infer.New(workerURL), FPS: 4, MaxSide: 960, Fuse: DefaultFuse,
		Dedup: DefaultTrackDedup, ReplayDir: rd, Replay: os.Getenv("RODI_REPLAY") == "1",
		DumpDir: os.Getenv("RODI_YOLO_DUMP_DIR")}
}

func (p *YOLOProposer) Name() string { return "yolo" }

func (p *YOLOProposer) replayPath(video string) string {
	stem := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video))
	suffix := "" // worker answers keep the historical name
	if b := p.Worker.Backend(infer.CapDamage); b != "worker" {
		suffix = "." + b
	}
	return filepath.Join(p.ReplayDir, stem+fmt.Sprintf(".l5b.%gfps%s.json", p.FPS, suffix))
}

// queryMinScore is the MinScore sent to the backend: the fusion's, or 0 when
// dumping (keep everything the backend floor lets through; the sweep filters
// offline).
func (p *YOLOProposer) queryMinScore() float64 {
	if p.DumpDir != "" {
		return 0
	}
	return p.Fuse.MinScore
}

func (p *YOLOProposer) detect(ctx context.Context, v media.Video, frames []Frame) (*infer.DamageResponse, error) {
	rp := p.replayPath(v.Path)
	// A dump never reads the replay cache: that answer was fetched at the
	// production MinScore and backend floor (neither is in its name), so it
	// would silently truncate the sweep's low-threshold region.
	if p.Replay && p.DumpDir == "" {
		if b, err := os.ReadFile(rp); err == nil {
			var r infer.DamageResponse
			if err := json.Unmarshal(b, &r); err == nil {
				return &r, nil
			}
		}
	}
	imgs := make([]media.Image, len(frames))
	ts := make([]float64, len(frames))
	for i, f := range frames {
		imgs[i] = media.Image{Path: f.Path, Name: filepath.Base(f.Path)}
		ts[i] = f.T
	}
	r, err := p.Worker.DamageDetect(ctx, imgs, infer.DamageMeta{Video: v.Name, FrameTS: ts, MinScore: p.queryMinScore(),
		WantParts: true, Track: true})
	if err != nil {
		return nil, err
	}
	// Cache only complete answers: a worker without weights would otherwise be
	// replayed as "no damage" forever.
	if len(r.Warnings) == 0 && p.DumpDir == "" {
		if b, err := json.Marshal(r); err == nil && os.MkdirAll(p.ReplayDir, 0o755) == nil {
			_ = os.WriteFile(rp, b, 0o644)
		}
	}
	return r, nil
}

func (p *YOLOProposer) Propose(ctx context.Context, in ProposeInput) (*Proposals, error) {
	out := &Proposals{}
	dir := in.FramesTo
	if dir == "" {
		d, err := os.MkdirTemp("", "rodi-l5-yolo-")
		if err != nil {
			return nil, err
		}
		dir = d
	}
	fdir := filepath.Join(dir, "yolo")
	t0 := nowMS()
	frames, err := ExtractFrames(ctx, in.Video.Path, fdir, p.FPS, p.MaxSide)
	if err != nil {
		return nil, err
	}
	out.time("yolo_frames", t0)
	t0 = nowMS()
	resp, err := p.detect(ctx, in.Video, frames)
	if err != nil {
		return nil, err
	}
	out.time("yolo_worker", t0)
	for _, w := range resp.Warnings {
		out.Notes = append(out.Notes, "yolo: "+w)
	}
	ts := make([]float64, len(frames))
	path := make([]View, len(frames))
	for i, f := range frames {
		ts[i] = f.T
		if in.Track != nil {
			path[i], _ = in.Track.ViewAt(f.T)
		}
	}
	fin := NewFuseInput(resp, ts, path)
	if p.DumpDir != "" {
		if err := p.dump(ctx, in.Video, frames, fdir, resp, ts, path, in.DurationS); err != nil {
			out.Notes = append(out.Notes, "yolo: cache dump failed: "+err.Error())
		}
	}

	// Evidence crops + optional embeddings (dedup of the same spot filmed twice).
	crops := map[int]string{}
	embed := func(cands []TrackCandidate) {
		var cropPaths []string
		var cropIdx []int
		for i := range cands {
			c := &cands[i]
			cp := filepath.Join(fdir, fmt.Sprintf("crop_t%03d_%d.jpg", c.Track, c.BestFrame))
			if err := WriteCrop(frames[c.BestFrame].Path, cp, [4]float64{c.BestBox.X, c.BestBox.Y, c.BestBox.W, c.BestBox.H}); err == nil {
				cropPaths = append(cropPaths, cp)
				cropIdx = append(cropIdx, i)
				crops[c.Track] = cp
			}
		}
		if len(cropPaths) > 0 {
			if vecs, err := WorkerEmbedder(p.Worker)(ctx, cropPaths); err == nil && len(vecs) == len(cropPaths) {
				for k, i := range cropIdx {
					cands[i].Embedding = vecs[k]
				}
			} else {
				out.Notes = append(out.Notes, "yolo: embeddings unavailable; dedup used part/side/type/time only")
			}
		}
	}
	merged, groups := FuseTracks(fin, p.Fuse, p.Dedup, embed)
	out.Damages = buildTrackDamages(merged, groups, frames, crops, func(abs string) string { return in.RelPath(abs) })
	return out, nil
}

// CropEmbedder returns one vector per crop path (DINOv2 in the worker, or a
// colour-histogram fallback there).
type CropEmbedder func(ctx context.Context, paths []string) ([][]float32, error)

func WorkerEmbedder(c *infer.Client) CropEmbedder {
	return func(ctx context.Context, paths []string) ([][]float32, error) {
		imgs := make([]media.Image, len(paths))
		for i, p := range paths {
			imgs[i] = media.Image{Path: p, Name: filepath.Base(p)}
		}
		r, err := c.Embed(ctx, imgs)
		if err != nil {
			return nil, err
		}
		return r.Vectors, nil
	}
}

// buildTrackDamages turns merged tracks into intake damages (PENDING/AI; the
// analyzer enforces that again).
func buildTrackDamages(cs []TrackCandidate, groups []*string, frames []Frame, crops map[int]string, rel func(string) string) []schema.Damage {
	out := make([]schema.Damage, 0, len(cs))
	for i, c := range cs {
		d := schema.Damage{
			ID: fmt.Sprintf("yolo-%d", c.Track), Part: c.Part, Side: c.Side, Position: c.Position,
			Type: c.Type, DescriptionES: describeTrack(c), Confidence: c.Confidence(),
			Status: schema.Pending, Source: "AI", TStartS: c.TStart, TEndS: c.TEnd,
		}
		if i < len(groups) {
			d.GroupID = groups[i]
		}
		if c.BestFrame >= 0 && c.BestFrame < len(frames) {
			ev := &schema.Evidence{FrameTS: frames[c.BestFrame].T, OverviewPath: rel(frames[c.BestFrame].Path),
				BBox: []float64{round3(c.BestBox.X), round3(c.BestBox.Y), round3(c.BestBox.W), round3(c.BestBox.H)}}
			if cp, ok := crops[c.Track]; ok {
				ev.CropPath = rel(cp)
			}
			d.Evidence = ev
		}
		out = append(out, d)
	}
	return out
}

func describeTrack(c TrackCandidate) string {
	d, ok := descES[strings.ToLower(strings.ReplaceAll(c.Class, " ", "_"))]
	if !ok {
		d = "Posible daño"
	}
	return fmt.Sprintf("%s (detección automática, %d fotogramas)", d, c.NFrames)
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

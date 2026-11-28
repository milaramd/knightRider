package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// LocalModelAnalyzer is L5 option B: the worker runs YOLO11-seg (parts) and
// YOLO11s-seg (CarDD damage, ByteTrack) on a fixed-rate frame sequence; Go
// does everything that is decision-making: viewpoint HMM, left/right,
// bbox∩mask part assignment, persistence, dedup, intake JSON.
type LocalModelAnalyzer struct {
	Worker    *infer.Client
	FPS       float64 // sampling rate (default 4)
	MaxSide   int     // long side of extracted frames (default 960)
	HMM       HMMParams
	Fuse      FuseParams
	Dedup     DedupParams
	ReplayDir string // RODI_REPLAY_DIR; with RODI_REPLAY=1 cached worker output is reused
	Replay    bool
}

func NewLocalModelAnalyzer(workerURL string) *LocalModelAnalyzer {
	rd := os.Getenv("RODI_REPLAY_DIR")
	if rd == "" {
		rd = filepath.Join("data", "replay")
	}
	return &LocalModelAnalyzer{Worker: infer.New(workerURL), FPS: 4, MaxSide: 960, HMM: DefaultHMM,
		Fuse: DefaultFuse, Dedup: DefaultDedup, ReplayDir: rd, Replay: os.Getenv("RODI_REPLAY") == "1"}
}

func (a *LocalModelAnalyzer) replayPath(video string) string {
	stem := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video))
	return filepath.Join(a.ReplayDir, stem+fmt.Sprintf(".l5b.%gfps.json", a.FPS))
}

func (a *LocalModelAnalyzer) detect(ctx context.Context, v media.Video, frames []Frame) (*infer.DamageResponse, error) {
	rp := a.replayPath(v.Path)
	if a.Replay {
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
	r, err := a.Worker.DamageDetect(ctx, imgs, infer.DamageMeta{Video: v.Name, FrameTS: ts, MinScore: a.Fuse.MinScore,
		WantParts: true, Track: true})
	if err != nil {
		return nil, err
	}
	// Cache only complete answers: a response from a worker without weights
	// would otherwise be replayed as "no damage" forever.
	if len(r.Warnings) > 0 {
		return r, nil
	}
	if b, err := json.Marshal(r); err == nil && os.MkdirAll(a.ReplayDir, 0o755) == nil {
		_ = os.WriteFile(rp, b, 0o644)
	}
	return r, nil
}

func (a *LocalModelAnalyzer) Analyze(ctx context.Context, v media.Video, opt AnalyzeOptions) (*schema.Intake, error) {
	out := schema.NewIntake(opt.Element, v.Name)
	meta, err := Probe(ctx, v.Path)
	if err != nil {
		return nil, err
	}
	out.Video = meta
	out.Vehicle.Plate = nilIfEmpty(opt.Plate)
	dir := opt.FramesTo
	if dir == "" {
		dir, err = os.MkdirTemp("", "rodi-l5-")
		if err != nil {
			return nil, err
		}
	}
	frames, err := ExtractFrames(ctx, v.Path, filepath.Join(dir, "frames"), a.FPS, a.MaxSide)
	if err != nil {
		return nil, err
	}
	resp, err := a.detect(ctx, v, frames)
	if err != nil {
		return nil, err
	}
	ts := make([]float64, len(frames))
	for i, f := range frames {
		ts[i] = f.T
	}
	res := Assemble(resp, ts, a.HMM, a.Fuse)
	out.Walk = res.Walk
	out.Notes = append(out.Notes, res.Notes...)

	// Evidence crops + embeddings (for dedup and check-in/out).
	cands := res.Candidates
	var cropPaths []string
	var cropIdx []int
	for i := range cands {
		c := &cands[i]
		cp := filepath.Join(dir, fmt.Sprintf("crop_t%03d_%d.jpg", c.Track, c.BestFrame))
		if err := CropEvidence(frames[c.BestFrame].Path, cp, c.BestBox, 0.3); err == nil {
			cropPaths = append(cropPaths, cp)
			cropIdx = append(cropIdx, i)
		}
	}
	crops := map[int]string{}
	for k, i := range cropIdx {
		crops[cands[i].Track] = cropPaths[k]
	}
	if len(cropPaths) > 0 {
		if vecs, err := WorkerEmbedder(a.Worker)(ctx, cropPaths); err == nil && len(vecs) == len(cropPaths) {
			for k, i := range cropIdx {
				cands[i].Embedding = vecs[k]
			}
		} else {
			out.Notes = append(out.Notes, "embeddings unavailable; dedup used part/side/type/time only")
		}
	}
	merged := Dedup(cands, a.Dedup)
	groups := GroupIDs(merged, a.Dedup.GroupGapS)
	out.Damages = BuildDamages(merged, groups, frames, crops)
	out.OK = true
	out.SummaryES = summaryES(out)
	return out, nil
}

// AssembleResult is the pure (no I/O) part of the analysis.
type AssembleResult struct {
	Walk       schema.Walk
	Path       []View
	Geom       []FrameGeom
	Candidates []Candidate
	Notes      []string
}

// Assemble runs view smoothing and track fusion on a worker response.
func Assemble(resp *infer.DamageResponse, frameT []float64, hp HMMParams, fp FuseParams) AssembleResult {
	n := len(frameT)
	parts := map[int][]infer.PartSeg{}
	for _, p := range resp.Parts {
		parts[p.Frame] = append(parts[p.Frame], p)
	}
	geom := make([]FrameGeom, n)
	em := make([][NumViews]float64, n)
	withParts := 0
	for i := 0; i < n; i++ {
		geom[i] = AnalyzeFrame(parts[i])
		em[i] = geom[i].Emission()
		if geom[i].Evidence > 0 {
			withParts++
		}
	}
	var r AssembleResult
	r.Geom = geom
	for _, w := range resp.Warnings {
		r.Notes = append(r.Notes, "worker: "+w)
	}
	keys := make([]string, 0, len(resp.Models))
	for k := range resp.Models {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		r.Notes = append(r.Notes, fmt.Sprintf("model %s=%s", k, resp.Models[k]))
	}
	if withParts == 0 {
		r.Walk = schema.Walk{Direction: "UNKNOWN"}
		r.Notes = append(r.Notes, "no part masks: viewpoint/side unknown, every proposal needs manual side")
	} else {
		r.Path = Viterbi(em, hp)
		r.Walk.Direction = WalkDirection(r.Path)
		minLen := int(math.Max(2, math.Round(float64(n)/math.Max(frameT[n-1], 1)))) // ≈1 s
		for _, s := range Segments(r.Path, minLen) {
			r.Walk.Sectors = append(r.Walk.Sectors, schema.Sector{View: s.View.String(), TStart: frameT[s.Start], TEnd: frameT[s.End]})
		}
		r.Notes = append(r.Notes, fmt.Sprintf("part evidence in %d/%d frames", withParts, n))
	}
	path := r.Path
	if path == nil {
		path = make([]View, n) // all FRONT; sides then come out CENTER/wrong -> flagged above
	}
	r.Candidates = Fuse(FuseInput{Detections: resp.Detections, Parts: parts, Geom: geom, Path: path, FrameT: frameT}, fp)
	return r
}

// BuildDamages turns merged candidates into intake damages. Every AI damage
// is PENDING ("Pendiente de verificar"); only a human confirms.
func BuildDamages(cs []Candidate, groups []*string, frames []Frame, crops map[int]string) []schema.Damage {
	z, _ := schema.Zones()
	out := make([]schema.Damage, 0, len(cs))
	for i, c := range cs {
		pos := ""
		if c.Position != nil {
			pos = *c.Position
		}
		label := c.Part
		if z != nil {
			if l, err := z.Label(c.Part, c.Side, pos); err == nil {
				label = l
			}
		}
		d := schema.Damage{
			N: i + 1, ID: fmt.Sprintf("ai-%d", c.Track), Part: c.Part, Side: c.Side, Position: c.Position,
			ZoneLabelES: label, Type: c.Type, DescriptionES: describe(c), Confidence: c.Confidence(),
			Status: schema.Pending, Source: "AI", TStartS: c.TStart, TEndS: c.TEnd,
		}
		if i < len(groups) {
			d.GroupID = groups[i]
		}
		if c.BestFrame >= 0 && c.BestFrame < len(frames) {
			d.Evidence = &schema.Evidence{FrameTS: frames[c.BestFrame].T, OverviewPath: frames[c.BestFrame].Path,
				CropPath: crops[c.Track], BBox: []float64{round3(c.BestBox.X), round3(c.BestBox.Y), round3(c.BestBox.W), round3(c.BestBox.H)}}
		}
		if z != nil {
			if p, ok := z.Anchor(c.Part, c.Side); ok {
				d.Diagram = &p
			}
		}
		out = append(out, d)
	}
	return out
}

func describe(c Candidate) string {
	d, ok := descES[strings.ToLower(strings.ReplaceAll(c.Class, " ", "_"))]
	if !ok {
		d = "Posible daño"
	}
	return fmt.Sprintf("%s (detección automática, %d fotogramas)", d, c.NFrames)
}

func summaryES(in *schema.Intake) string {
	if len(in.Damages) == 0 {
		return "Sin propuestas automáticas de daños. Revisar el vídeo y añadir daños manualmente."
	}
	return fmt.Sprintf("%d posibles daños detectados automáticamente, todos pendientes de verificar.", len(in.Damages))
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

package intake

// The L5 analyzer (merged L5 review design, see docs/03-levels/L5/REVIEW.md):
//
//	video ─▶ cues (worker /video/cues, or RODI_REPLAY cache)            frames.go
//	      ─▶ one-lap view model → 8 sectors + walk direction (vehicle frame)  views.go
//	      ─▶ 1–2 sharpest keyframes per sector (tap-to-add review)       frames.go
//	      ─▶ Proposers (optional): VLM (A) and/or YOLO (B)               vlm_propose.go, yolo_propose.go
//	      ─▶ DedupProposals → PENDING/AI, zone label, diagram anchor     dedup.go
//	      ─▶ rodi.intake.v1
//
// The view/side engine is the classical one (C): it is the only one that
// works without a model and it never put a measured second on the opposite
// flank. Proposers receive the ViewTrack and map their camera-frame
// observations to the vehicle frame with it; they never name LEFT/RIGHT
// from their own model output.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/vlm"
)

// ProposeInput is what every proposer gets: the video plus the shared view
// track, so all proposers use the same vehicle-frame side rule.
type ProposeInput struct {
	Video     media.Video
	Element   string
	FramesTo  string // evidence directory (= AnalyzeOptions.FramesTo); may be ""
	Cues      *Cues
	Track     *ViewTrack
	Keyframes []schema.Keyframe
	DurationS float64
}

// RelPath turns a file written under FramesTo into the path stored in the
// intake JSON: relative to FramesTo's parent (the rodi-grade --out dir), so
// /api/v1/l5/files/{path} and the sheet resolve it like the keyframes.
func (in ProposeInput) RelPath(p string) string {
	if in.FramesTo == "" {
		return p
	}
	base := filepath.Dir(in.FramesTo)
	if r, err := filepath.Rel(base, p); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return p
}

// Proposals is a proposer's answer. Damages may carry any status/source: the
// analyzer forces PENDING/AI.
type Proposals struct {
	Damages   []schema.Damage
	Notes     []string
	TimingsMS map[string]int64
}

func (p *Proposals) time(k string, t0 int64) {
	if p.TimingsMS == nil {
		p.TimingsMS = map[string]int64{}
	}
	p.TimingsMS[k] += nowMS() - t0
}

// Proposer suggests damages (A: VLM, B: local YOLO). A nil/empty list means
// "no proposals": the receptionist adds damages by tapping keyframes.
type Proposer interface {
	Name() string
	Propose(ctx context.Context, in ProposeInput) (*Proposals, error)
}

// WorkerCues gets cues from the Python worker (POST /video/cues).
type WorkerCues struct {
	Client *infer.Client
	FPS    float64
}

func (w WorkerCues) Cues(ctx context.Context, videoPath string) (*Cues, error) {
	fps := w.FPS
	if fps <= 0 {
		fps = 4
	}
	raw, err := w.Client.VideoCues(ctx, media.Video{Path: videoPath, Name: filepath.Base(videoPath)}, fps)
	if err != nil {
		return nil, err
	}
	var c Cues
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("cues: %w", err)
	}
	if len(c.Samples) == 0 {
		return nil, fmt.Errorf("cues: no samples")
	}
	return &c, nil
}

// WalkAnalyzer is the L5 Analyzer.
type WalkAnalyzer struct {
	Cues         CueSource
	Proposers    []Proposer // optional; run in order, results deduplicated together
	Params       ViewParams
	PerSector    int  // keyframes per sector (default 2)
	ExtractFrame bool // write keyframe JPEGs with ffmpeg into opt.FramesTo
	SaveCues     bool // write <FramesTo>/../<element>.cues.json (replay cache) + .timings.json
	MinConf      float64
}

// NewAnalyzer builds the analyzer from the environment:
//
//	RODI_REPLAY=1          cues from RODI_REPLAY_DIR (default testdata/l5/cues), no worker
//	RODI_L5_PROPOSER       comma list of vlm | yolo | none. Default: "vlm" when a VLM
//	                       is configured (vlm.ConfigFromEnv: RODI_USE_CLOUD=1 + key,
//	                       RODI_VLM_REPLAY=DIR, or a local openai-compat server), else none.
func NewAnalyzer(workerURL string) Analyzer {
	var src CueSource = WorkerCues{Client: infer.New(workerURL), FPS: 4}
	if os.Getenv("RODI_REPLAY") == "1" {
		dir := os.Getenv("RODI_REPLAY_DIR")
		if dir == "" {
			dir = "testdata/l5/cues"
		}
		src = ReplayCues{Dir: dir}
	}
	a := &WalkAnalyzer{Cues: src, Params: DefaultViewParams(), PerSector: 2, ExtractFrame: true, SaveCues: true}
	a.Proposers = ProposersFromEnv(workerURL)
	return a
}

// ProposersFromEnv resolves RODI_L5_PROPOSER (see NewAnalyzer). A configured
// but broken VLM (e.g. RODI_USE_CLOUD=1 without key) yields a proposer that
// reports the error in the intake notes instead of failing the run.
func ProposersFromEnv(workerURL string) []Proposer {
	spec := strings.TrimSpace(os.Getenv("RODI_L5_PROPOSER"))
	cfg := vlm.ConfigFromEnv()
	if spec == "" {
		if cfg.Provider == "none" {
			return nil
		}
		spec = "vlm"
	}
	var out []Proposer
	for _, s := range strings.Split(spec, ",") {
		switch strings.TrimSpace(s) {
		case "vlm":
			prov, err := vlm.New(cfg)
			out = append(out, &VLMProposer{Provider: prov, ConfigErr: err})
		case "yolo":
			out = append(out, NewYOLOProposer(workerURL))
		}
	}
	return out
}

const viewMethod = "classical-lap-v1"

func (a *WalkAnalyzer) Analyze(ctx context.Context, v media.Video, opt AnalyzeOptions) (*schema.Intake, error) {
	z, err := schema.Zones()
	if err != nil {
		return nil, err
	}
	timings := map[string]int64{}
	t0 := nowMS()
	opt.report(StageCues, 0.05)
	c, err := a.Cues.Cues(ctx, v.Path)
	if err != nil {
		return nil, err
	}
	timings["cues"] = nowMS() - t0
	in := schema.NewIntake(opt.Element, v.Name)
	in.OK = true
	if opt.Plate != "" {
		in.Vehicle.Plate = schema.Ptr(opt.Plate)
	}
	in.Video.DurationS = schema.Ptr(round2(c.DurationS))
	in.Video.FPS = schema.Ptr(round2(c.FPS))
	if c.Width > 0 {
		in.Video.Width, in.Video.Height = schema.Ptr(c.Width), schema.Ptr(c.Height)
	}
	t0 = nowMS()
	tr := InferViews(c, a.Params)
	timings["views"] = nowMS() - t0
	in.Walk = schema.Walk{Direction: tr.Direction, Sectors: tr.Sectors, Method: viewMethod}
	if a.SaveCues && opt.FramesTo != "" {
		if b, err := json.Marshal(c); err == nil {
			_ = os.MkdirAll(filepath.Dir(opt.FramesTo), 0o755)
			_ = os.WriteFile(filepath.Join(filepath.Dir(opt.FramesTo), opt.Element+".cues.json"), b, 0o644)
		}
	}

	// Keyframes: the sharpest 1–2 samples of every sector.
	opt.report(StageKeyframes, 0.35)
	t0 = nowMS()
	per := a.PerSector
	if per <= 0 {
		per = 2
	}
	for _, i := range PickKeyframes(c, tr, per, 1.0) {
		s := c.Samples[i]
		kf := schema.Keyframe{T: s.T, View: tr.Views[i].String(), Sharpness: s.Sharpness}
		if a.ExtractFrame && opt.FramesTo != "" {
			name := fmt.Sprintf("f_%06d.jpg", int(s.T*1000+0.5))
			if err := ExtractFrame(ctx, v.Path, s.T, filepath.Join(opt.FramesTo, name), 720); err != nil {
				in.Notes = appendUnique(in.Notes, "Fotogramas no extraídos: "+err.Error())
			} else {
				kf.Path = filepath.ToSlash(filepath.Join(filepath.Base(opt.FramesTo), name))
			}
		}
		in.Walk.Keyframes = append(in.Walk.Keyframes, kf)
	}
	timings["keyframes"] = nowMS() - t0

	if len(a.Proposers) == 0 {
		in.Notes = append(in.Notes, "Sin propuestas automáticas de daños: añadir tocando el fotograma.")
	}
	pin := ProposeInput{Video: v, Element: opt.Element, FramesTo: opt.FramesTo, Cues: c, Track: tr,
		Keyframes: in.Walk.Keyframes, DurationS: c.DurationS}
	var ps []schema.Damage
	for k, p := range a.Proposers {
		// 0.45 → 0.85 shared between the detectors.
		opt.report(StageProposals, 0.45+0.4*float64(k)/float64(len(a.Proposers)))
		t0 = nowMS()
		r, err := p.Propose(ctx, pin)
		timings["propose_"+p.Name()] = nowMS() - t0
		if err != nil {
			in.Notes = append(in.Notes, fmt.Sprintf("Propuestas automáticas (%s) no disponibles: %v", p.Name(), err))
			continue
		}
		in.Notes = append(in.Notes, r.Notes...)
		for k, ms := range r.TimingsMS {
			timings[k] += ms
		}
		ps = append(ps, r.Damages...)
	}
	in.Damages = append(in.Damages, FinishProposals(z, ps, a.MinConf)...)
	Renumber(in)
	for i := range in.Damages {
		if in.Damages[i].ID == "" {
			in.Damages[i].ID = fmt.Sprintf("ai-%d", in.Damages[i].N)
		}
	}
	if len(a.Proposers) > 0 {
		pending := len(in.Damages)
		in.SummaryES = fmt.Sprintf("%d posibles daños propuestos automáticamente, todos pendientes de verificar por recepción.", pending)
	}
	in.Notes = append(in.Notes, fmt.Sprintf("Vistas: método %s, sentido %s (flujo %.3f), lado = regla del frontal en pantalla.",
		viewMethod, tr.Direction, tr.DirectionScore))
	if a.SaveCues && opt.FramesTo != "" {
		if b, err := json.MarshalIndent(timingsSorted(timings), "", " "); err == nil {
			_ = os.WriteFile(filepath.Join(filepath.Dir(opt.FramesTo), opt.Element+".timings.json"), b, 0o644)
		}
	}
	return in, nil
}

// FinishProposals merges the proposers' damages (DedupProposals), drops those
// below minConf and marks the rest PENDING/AI with the derived zone fields.
func FinishProposals(z *schema.ZoneCatalog, ps []schema.Damage, minConf float64) []schema.Damage {
	var out []schema.Damage
	for _, d := range DedupProposals(ps, 3) {
		if d.Confidence < minConf {
			continue
		}
		d.Status, d.Source = schema.Pending, "AI" // never auto-confirm
		FillDerived(z, &d)
		out = append(out, d)
	}
	return out
}

type timingKV struct {
	Stage string `json:"stage"`
	MS    int64  `json:"ms"`
}

func timingsSorted(m map[string]int64) []timingKV {
	out := make([]timingKV, 0, len(m))
	for k, v := range m {
		out = append(out, timingKV{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Stage < out[j].Stage })
	return out
}

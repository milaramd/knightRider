package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// ProposalSource suggests damages for a walk-around (options A: VLM, B: local
// YOLO, or C's classical hints). Every proposal is returned PENDING/AI; the
// analyzer enforces that. A nil source means "no proposals": the receptionist
// adds damages by tapping keyframes (option C's guaranteed path).
type ProposalSource interface {
	Propose(ctx context.Context, v media.Video, c *Cues, tr *ViewTrack, kfs []schema.Keyframe) ([]schema.Damage, error)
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

// ClassicalAnalyzer is L5 option C: deterministic sectoring + keyframes,
// optional proposals, human confirmation afterwards.
type ClassicalAnalyzer struct {
	Cues         CueSource
	Proposals    ProposalSource // optional
	Params       ViewParams
	PerSector    int  // keyframes per sector (default 2)
	ExtractFrame bool // write keyframe JPEGs with ffmpeg into opt.FramesTo
	SaveCues     bool // write <FramesTo>/../<element>.cues.json (replay cache)
}

// NewAnalyzer returns the option-C analyzer. RODI_REPLAY=1 reads cached
// cues from RODI_REPLAY_DIR (default testdata/l5/cues) instead of calling
// the worker — offline demos and CI.
func NewAnalyzer(workerURL string) Analyzer {
	var src CueSource = WorkerCues{Client: infer.New(workerURL), FPS: 4}
	if os.Getenv("RODI_REPLAY") == "1" {
		dir := os.Getenv("RODI_REPLAY_DIR")
		if dir == "" {
			dir = "testdata/l5/cues"
		}
		src = ReplayCues{Dir: dir}
	}
	return &ClassicalAnalyzer{Cues: src, Params: DefaultViewParams(), PerSector: 2, ExtractFrame: true, SaveCues: true}
}

const viewMethod = "classical-lap-v1"

func (a *ClassicalAnalyzer) Analyze(ctx context.Context, v media.Video, opt AnalyzeOptions) (*schema.Intake, error) {
	z, err := schema.Zones()
	if err != nil {
		return nil, err
	}
	c, err := a.Cues.Cues(ctx, v.Path)
	if err != nil {
		return nil, err
	}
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
	tr := InferViews(c, a.Params)
	in.Walk = schema.Walk{Direction: tr.Direction, Sectors: tr.Sectors, Method: viewMethod}
	if a.SaveCues && opt.FramesTo != "" {
		if b, err := json.Marshal(c); err == nil {
			_ = os.MkdirAll(filepath.Dir(opt.FramesTo), 0o755)
			_ = os.WriteFile(filepath.Join(filepath.Dir(opt.FramesTo), opt.Element+".cues.json"), b, 0o644)
		}
	}

	// Keyframes: the sharpest 1–2 samples of every sector.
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

	if a.Proposals != nil {
		ps, err := a.Proposals.Propose(ctx, v, c, tr, in.Walk.Keyframes)
		if err != nil {
			in.Notes = append(in.Notes, "Propuestas automáticas no disponibles: "+err.Error())
		}
		for _, d := range DedupProposals(ps, 3) {
			d.Status, d.Source = schema.Pending, "AI" // never auto-confirm
			FillDerived(z, &d)
			in.Damages = append(in.Damages, d)
		}
		Renumber(in)
	} else {
		in.Notes = append(in.Notes, "Sin propuestas automáticas de daños: añadir tocando el fotograma (opción C).")
	}
	in.Notes = append(in.Notes, fmt.Sprintf("Vistas: método %s, sentido %s (flujo %.3f), lado = regla del frontal en pantalla.",
		viewMethod, tr.Direction, tr.DirectionScore))
	return in, nil
}

// TODO(L5-C hints): classical anomaly hints as a ProposalSource —
// reflection-line distortion (dents) and top-hat blobs (chips) on keyframes,
// confidence ≤ 0.3, PENDING. Not built: on the 5 wet/reflective sample
// videos the notes already warn that drops and dirt look like chips, so the
// expected precision is far below the 0.3 bar of LEVEL-BRIEFS acceptance.

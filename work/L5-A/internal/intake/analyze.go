package intake

// Option A analyzer: keyframes -> batches -> VLM views -> Viterbi sectors ->
// VLM damages per batch -> vehicle frame -> dedup -> evidence crops ->
// rodi.intake.v1. Every AI damage is PENDING.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

type VLMAnalyzer struct {
	// VLM, when set, is used regardless of env (tests, oracle run). When nil
	// the analyzer resolves one from env per call (CallerFromEnv).
	VLM       VLM
	Sample    SampleOptions
	Group     GroupOptions
	ViewBatch int     // frames per report_views call (default 16)
	MinConf   float64 // drop clusters below this (default 0.25)
}

// NewAnalyzer keeps the scaffold signature; workerURL is unused by option A
// (the VLM is called from Go). Option B/C would use it for /damage/detect.
func NewAnalyzer(workerURL string) Analyzer { return &VLMAnalyzer{} }

var viewParts = map[string][]string{
	"FRONT": {"BUMPER_FRONT", "HEADLIGHT", "BONNET", "WINDSHIELD"},
	"REAR":  {"BUMPER_REAR", "TAILLIGHT", "TAILGATE", "REAR_WINDOW"},
	"SIDE": {"FENDER_FRONT", "WHEEL_FRONT", "RIM_FRONT", "MIRROR", "DOOR_FRONT", "SIDE_WINDOW", "SILL",
		"DOOR_REAR", "QUARTER_REAR", "WHEEL_REAR", "RIM_REAR", "FUEL_FLAP", "ROOF_EDGE"},
}

func (a *VLMAnalyzer) Analyze(ctx context.Context, v media.Video, opt AnalyzeOptions) (*schema.Intake, error) {
	out := schema.NewIntake(opt.Element, v.Name)
	if opt.Plate != "" {
		out.Vehicle.Plate = schema.Ptr(opt.Plate)
	}
	dir := opt.FramesTo
	if dir == "" {
		d, err := os.MkdirTemp("", "rodi-l5-")
		if err != nil {
			return nil, err
		}
		dir = d
	}
	so := a.Sample
	so.OutDir = filepath.Join(dir, "keyframes")
	run, err := SampleVideo(ctx, v.Path, so, a.Group)
	if err != nil {
		return nil, err
	}
	out.Video = run.Video
	out.Video.File = v.Name
	dur := 0.0
	if run.Video.DurationS != nil {
		dur = *run.Video.DurationS
	}

	vlm, label := a.VLM, "injected"
	if vlm == nil {
		if caller, l := CallerFromEnv(opt.UseCloud); caller != nil {
			vlm, label = &ClaudeVLM{Caller: caller}, l
		}
	}
	defer func() {
		b, _ := json.MarshalIndent(run, "", " ")
		_ = os.WriteFile(filepath.Join(dir, "keyframes.json"), b, 0o644)
	}()
	if vlm == nil {
		out.OK = true
		out.Notes = append(out.Notes, fmt.Sprintf("Propuestas IA desactivadas (%v). %d fotogramas clave listos para revisión manual.", ErrNoVLM, len(run.Keyframes)))
		out.SummaryES = "Sin propuestas automáticas: revisar el vídeo y añadir daños manualmente."
		return out, nil
	}
	out.Notes = append(out.Notes, "Propuestas IA: "+label)

	// --- views ---
	batch := a.ViewBatch
	if batch <= 0 {
		batch = 16
	}
	raw := make([]string, len(run.Keyframes))
	conf := make([]float64, len(run.Keyframes))
	for i := range raw {
		raw[i] = ViewUnknown
	}
	for s := 0; s < len(run.Keyframes); s += batch {
		e := min(len(run.Keyframes), s+batch)
		var refs []FrameRef
		for i := s; i < e; i++ {
			refs = append(refs, FrameRef{ID: i - s, T: run.Keyframes[i].T, Path: run.Keyframes[i].Path})
		}
		obs, err := vlm.ClassifyViews(ctx, refs)
		if err != nil {
			out.Notes = append(out.Notes, fmt.Sprintf("views %d-%d: %v", s, e-1, err))
			continue
		}
		for _, o := range obs {
			raw[s+o.Frame] = ViewFromObs(o)
			conf[s+o.Frame] = o.Confidence
		}
	}
	views := SmoothViews(raw, conf)
	out.Walk.Sectors = Sectors(run.Keyframes, views, dur)
	out.Walk.Direction = WalkDirection(views)
	for gi := range run.Groups {
		run.Groups[gi].View = majority(run.Groups[gi].Frames, views)
	}

	// --- damages per batch ---
	var cands []Candidate
	covered := map[string]bool{}
	for gi, g := range run.Groups {
		var refs []FrameRef
		for j, kf := range g.Frames {
			refs = append(refs, FrameRef{ID: j, T: run.Keyframes[kf].T, Path: run.Keyframes[kf].Path})
		}
		obs, warns, err := vlm.DetectDamages(ctx, refs, g.View)
		out.Notes = append(out.Notes, warns...)
		if err != nil {
			out.Notes = append(out.Notes, fmt.Sprintf("damages %.1f-%.1fs: %v", g.TStart, g.TEnd, err))
			continue
		}
		for _, kf := range g.Frames {
			markCovered(covered, views[kf])
		}
		for _, o := range obs {
			kf := g.Frames[o.Frame]
			cx := o.BBox[0] + o.BBox[2]/2
			side := MapSide(o.Part, views[kf], cx, o.ScreenSide)
			cands = append(cands, Candidate{DamageObs: o, View: views[kf], T: run.Keyframes[kf].T, FramePath: run.Keyframes[kf].Path, KF: kf, Group: gi,
				Side: side, SideAmbiguous: side == schema.Both && o.ScreenSide != "BOTH"})
		}
	}
	minConf := a.MinConf
	if minConf == 0 {
		minConf = 0.25
	}
	clusters := Dedup(cands, MergeGapS)
	z, _ := schema.Zones()
	damaged := map[string]bool{}
	for _, cl := range clusters {
		if cl.Conf < minConf {
			continue
		}
		b := cl.Best
		d := schema.Damage{
			Part: b.Part, Side: cl.Side, Type: schema.DamageType(b.Type), DescriptionES: b.DescriptionES,
			Confidence: cl.Conf, Status: schema.Pending, Source: "AI",
			TStartS: round2(math.Max(0, cl.TStart-0.5)), TEndS: round2(math.Min(math.Max(dur, cl.TEnd), cl.TEnd+0.5)),
		}
		if b.Position != "" {
			d.Position = schema.Ptr(b.Position)
		}
		if b.Severity != "" {
			d.Severity = schema.Ptr(b.Severity)
		}
		d.ZoneLabelES, _ = z.Label(d.Part, d.Side, b.Position)
		if p, ok := z.Anchor(d.Part, d.Side); ok {
			d.Diagram = &p
		}
		d.Evidence = &schema.Evidence{FrameTS: b.T, OverviewPath: b.FramePath, BBox: b.BBox[:]}
		damaged[d.Part] = true
		out.Damages = append(out.Damages, d)
	}
	// numbering: front-to-rear on the diagram, then left-to-right (like reading the sheet)
	sort.SliceStable(out.Damages, func(i, j int) bool {
		pi, pj := out.Damages[i].Diagram, out.Damages[j].Diagram
		if pi == nil || pj == nil {
			return pi != nil
		}
		if math.Abs(pi.Y-pj.Y) > 0.02 {
			return pi.Y < pj.Y
		}
		return pi.X < pj.X
	})
	cropDir := filepath.Join(dir, "crops")
	for i := range out.Damages {
		d := &out.Damages[i]
		d.N = i + 1
		d.ID = fmt.Sprintf("ai-%d", d.N)
		if d.Evidence != nil && d.Evidence.OverviewPath != "" {
			var bb [4]float64
			copy(bb[:], d.Evidence.BBox)
			cp := filepath.Join(cropDir, fmt.Sprintf("%02d_%s_%s.jpg", d.N, d.Part, d.Side))
			if err := WriteCrop(d.Evidence.OverviewPath, cp, bb); err == nil {
				d.Evidence.CropPath = cp
			} else {
				out.Notes = append(out.Notes, fmt.Sprintf("crop #%d: %v", d.N, err))
			}
		}
	}
	for _, p := range z.Parts {
		if covered[p.Part] && !damaged[p.Part] {
			out.NoDamageParts = append(out.NoDamageParts, p.Part)
		}
	}
	out.SummaryES = fmt.Sprintf("%d posibles daños propuestos por IA, todos pendientes de verificar por recepción.", len(out.Damages))
	out.OK = true
	return out, nil
}

func markCovered(m map[string]bool, view string) {
	add := func(k string) {
		for _, p := range viewParts[k] {
			m[p] = true
		}
	}
	switch {
	case view == ViewUnknown:
	case strings.HasPrefix(view, "FRONT"):
		add("FRONT")
		if view != "FRONT" {
			add("SIDE")
		}
	case strings.HasPrefix(view, "REAR"):
		add("REAR")
		if view != "REAR" {
			add("SIDE")
		}
	default:
		add("SIDE")
	}
}

func majority(idx []int, views []string) string {
	cnt := map[string]int{}
	best := ViewUnknown
	for _, i := range idx {
		cnt[views[i]]++
		if cnt[views[i]] > cnt[best] || (best == ViewUnknown && views[i] != ViewUnknown) {
			best = views[i]
		}
	}
	return best
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

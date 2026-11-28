package intake

// VLMProposer: primary damage proposer (L5 option A), on the shared VLM client
// internal/vlm (Anthropic Messages API with structured outputs, an
// OpenAI-compatible local server, or record/replay fixtures).
//
//	video ─▶ 24–60 keyframes (sharpness/pan/pHash, vlm_frames.go)
//	      ─▶ batches of 3–6 consecutive frames (GroupKeyframes)
//	      ─▶ one VLM call per batch: damage candidates in CAMERA terms
//	         (part, screen side, bbox, type, confidence, description)
//	      ─▶ vehicle side = MapSide(part, view from the shared ViewTrack, bbox x)
//	      ─▶ dedup (same part + side, ≤ 4 s or adjacent batch) ─▶ crops ─▶ PENDING
//
// The VLM is never asked for the vehicle's LEFT/RIGHT (RODI's own .txt
// sheets got that wrong for bea and sergi) and is no longer asked for the
// viewpoint either: the classical lap model is the single side engine.
// Hosted calls only with RODI_USE_CLOUD=1 (vlm.ConfigFromEnv).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/vlm"
)

type VLMProposer struct {
	Provider  vlm.Provider // nil => error "no VLM configured"
	ConfigErr error        // a VLM was requested but could not be built (reported, not fatal)
	Sample    SampleOptions
	Group     GroupOptions
	DamageW   int     // long edge of the frames sent (default 1280)
	MinConf   float64 // drop clusters below this (default 0.25)
}

func (p *VLMProposer) Name() string { return "vlm" }

// DamageObs is one VLM damage candidate in the CAMERA frame.
type DamageObs struct {
	Frame         int        `json:"frame"`
	Part          string     `json:"part"`
	ScreenSide    string     `json:"screen_side"` // SCREEN_LEFT|SCREEN_RIGHT|CENTER|BOTH: where in the image
	Position      string     `json:"position"`    // Spanish sub-position without left/right words
	Type          string     `json:"type"`
	BBox          [4]float64 `json:"bbox"` // x,y,w,h in 0..1
	Confidence    float64    `json:"confidence"`
	Severity      string     `json:"severity"`
	DescriptionES string     `json:"description_es"`
	Rationale     string     `json:"rationale"`
	// FrontDirection: in that frame, toward which image edge does the car's
	// front point along the visible long side? Used ONLY to resolve a side the
	// view track cannot decide (flank part seen in a FRONT/REAR sector); it
	// never overrides a sided sector (A's view cue, demoted to a tie-breaker).
	FrontDirection string `json:"front_direction"`
}

const vlmSystemPrompt = `You inspect smartphone walk-around videos of customer cars at a Spanish car workshop (RODI Motor Services) for a vehicle intake sheet.
Images are low resolution, often wet, in parking or car-wash lighting, with strong reflections.
Describe only what is visible. Never guess. Reflections, water drops, dirt, shadows and design lines are NOT damage.
Always describe positions in SCREEN terms (screen-left / screen-right). Never say the vehicle's left or right: software derives that.`

// DamageSchemaName is the structured-output schema name (also part of the
// replay fixture key).
const DamageSchemaName = "rodi_l5_damages_v1"

// damageSchema follows the internal/vlm conventions: additionalProperties
// false everywhere, every property required, no numeric bounds (ranges are
// enforced in Go by validateObs).
func damageSchema() map[string]any {
	z, _ := schema.Zones()
	var parts, types []string
	for _, p := range z.Parts {
		parts = append(parts, p.Part)
	}
	for t := range z.DamageTypes {
		types = append(types, t)
	}
	sort.Strings(types)
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	item := map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []string{"frame", "part", "screen_side", "position", "type", "bbox", "confidence", "severity", "description_es", "rationale", "front_direction"},
		"properties": map[string]any{
			"frame":          map[string]any{"type": "integer", "description": "Index of the frame where the damage is clearest."},
			"part":           map[string]any{"type": "string", "enum": parts},
			"screen_side":    map[string]any{"type": "string", "enum": []string{"SCREEN_LEFT", "SCREEN_RIGHT", "CENTER", "BOTH"}, "description": "Where the damaged area is in the image; BOTH when the same issue affects a symmetric pair (e.g. both headlights)."},
			"position":       str("Sub-position in Spanish without left/right words, e.g. 'esquina', 'zona baja', 'junto al paso de rueda'. Empty if none."),
			"type":           map[string]any{"type": "string", "enum": types},
			"bbox":           map[string]any{"type": "array", "items": map[string]any{"type": "number"}, "description": "x,y,w,h normalised to the frame, 0..1."},
			"confidence":     map[string]any{"type": "number", "description": "0..1: how sure you are this is real damage, not a reflection."},
			"severity":       map[string]any{"type": "string", "enum": []string{"LOW", "MEDIUM", "HIGH"}},
			"description_es": str("One short sentence in Spanish, RODI style: 'Rozaduras claras bajo el faro'."),
			"rationale":      str("Short visual evidence."),
			"front_direction": map[string]any{"type": "string", "enum": []string{"SCREEN_LEFT", "SCREEN_RIGHT", "UNKNOWN"},
				"description": "In that frame, along the visible long side of the car, toward which image edge does the car's FRONT point (headlights, bonnet, front wheel; the mirror sits just behind the bonnet)? UNKNOWN if no long side is visible."},
		},
	}
	return map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"damages"},
		"properties": map[string]any{"damages": map[string]any{"type": "array", "items": item}},
	}
}

// FrameLabel is the text shown before every image (the oracle parses it).
func FrameLabel(id int, t float64) string { return fmt.Sprintf("frame %d (t=%.1fs)", id, t) }

func damagePrompt(viewHint string) string {
	hint := ""
	if viewHint != "" {
		hint = fmt.Sprintf(" These frames mostly show the %s of the car (use this only to name parts).",
			strings.ToLower(strings.ReplaceAll(viewHint, "_", "-")))
	}
	return "Consecutive frames of the same car." + hint + " List every visible damage: scratches, scuffs, dents (look for distorted reflections), " +
		"paint chips, cracks, missing parts (hubcap, fuel flap), faded or sun-burnt paint, yellowed headlights, discoloured trims. " +
		"Report each physical damage once, on the frame where it is clearest. If nothing is damaged return an empty list. " +
		"Use confidence < 0.4 for 'possible' items."
}

type vlmFrame struct {
	ID   int
	T    float64
	Path string
}

// detectDamages runs one batch through the provider and validates the answer.
func (p *VLMProposer) detectDamages(ctx context.Context, frames []vlmFrame, viewHint string) ([]DamageObs, []string, error) {
	w := p.DamageW
	if w == 0 {
		w = 1280
	}
	req := vlm.Request{System: vlmSystemPrompt, Prompt: damagePrompt(viewHint), SchemaName: DamageSchemaName,
		Schema: damageSchema(), MaxTokens: 4096}
	for _, f := range frames {
		b, err := ThumbJPEG(f.Path, w)
		if err != nil {
			return nil, nil, err
		}
		req.Images = append(req.Images, vlm.Image{Label: FrameLabel(f.ID, f.T), MediaType: "image/jpeg", Data: b})
	}
	resp, err := p.Provider.Extract(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	var r struct {
		Damages []DamageObs `json:"damages"`
	}
	if err := json.Unmarshal(resp.JSON, &r); err != nil {
		return nil, nil, fmt.Errorf("damages json: %w", err)
	}
	obs, warns := validateObs(r.Damages, len(frames))
	return obs, warns, nil
}

// validateObs drops what the zone catalogue does not know and clamps ranges:
// model output is never trusted as-is.
func validateObs(in []DamageObs, nFrames int) ([]DamageObs, []string) {
	z, _ := schema.Zones()
	var out []DamageObs
	var warns []string
	for _, d := range in {
		if d.Frame < 0 || d.Frame >= nFrames {
			warns = append(warns, fmt.Sprintf("vlm: dropped damage, frame %d out of range", d.Frame))
			continue
		}
		if _, ok := z.Part(d.Part); !ok {
			warns = append(warns, fmt.Sprintf("vlm: dropped damage, unknown part %q", d.Part))
			continue
		}
		if _, ok := z.DamageTypes[d.Type]; !ok {
			d.Type = string(schema.Other)
		}
		if !oneOf(d.ScreenSide, "SCREEN_LEFT", "SCREEN_RIGHT", "CENTER", "BOTH") {
			d.ScreenSide = "CENTER"
		}
		if !oneOf(d.FrontDirection, "SCREEN_LEFT", "SCREEN_RIGHT") {
			d.FrontDirection = "UNKNOWN"
		}
		if !oneOf(d.Severity, "LOW", "MEDIUM", "HIGH") {
			d.Severity = ""
		}
		d.BBox = sanitizeBBox(d.BBox)
		d.Confidence = clamp01(d.Confidence)
		out = append(out, d)
	}
	return out, warns
}

func (p *VLMProposer) Propose(ctx context.Context, in ProposeInput) (*Proposals, error) {
	if p.ConfigErr != nil {
		return nil, p.ConfigErr
	}
	if p.Provider == nil {
		return nil, errors.New("no VLM configured (RODI_USE_CLOUD=1 + ANTHROPIC_API_KEY, RODI_VLM_REPLAY=DIR, or RODI_VLM_PROVIDER=openai-compat)")
	}
	out := &Proposals{Notes: []string{fmt.Sprintf("Propuestas IA: %s/%s", p.Provider.Name(), p.Provider.Model())}}
	so := p.Sample
	if in.FramesTo != "" {
		so.OutDir = filepath.Join(in.FramesTo, "vlm")
	} else {
		return nil, errors.New("vlm proposer needs a frames directory")
	}
	t0 := nowMS()
	run, err := SampleVideo(ctx, in.Video.Path, so, p.Group)
	if err != nil {
		return nil, err
	}
	out.time("vlm_sample", t0)
	viewAt := func(t float64) string {
		if in.Track == nil {
			return ""
		}
		v, ok := in.Track.ViewAt(t)
		if !ok {
			return ""
		}
		return v.String()
	}
	t0 = nowMS()
	var cands []VLMCandidate
	failed := 0
	for gi, g := range run.Groups {
		var refs []vlmFrame
		views := make([]string, len(g.Frames))
		for j, kf := range g.Frames {
			refs = append(refs, vlmFrame{ID: j, T: run.Keyframes[kf].T, Path: run.Keyframes[kf].Path})
			views[j] = viewAt(run.Keyframes[kf].T)
		}
		obs, warns, err := p.detectDamages(ctx, refs, majorityView(views))
		out.Notes = append(out.Notes, warns...)
		if err != nil {
			failed++
			if failed <= 3 {
				out.Notes = append(out.Notes, fmt.Sprintf("vlm: lote %.1f–%.1f s sin respuesta: %v", g.TStart, g.TEnd, err))
			}
			continue
		}
		for _, o := range obs {
			kf := run.Keyframes[g.Frames[o.Frame]]
			view := views[o.Frame]
			cx := o.BBox[0] + o.BBox[2]/2
			side := MapSide(o.Part, view, cx, o.ScreenSide)
			if side == schema.Both && o.ScreenSide != "BOTH" {
				side = resolveByFrontDirection(o.Part, o.FrontDirection)
			}
			cands = append(cands, VLMCandidate{DamageObs: o, View: view, T: kf.T, FramePath: kf.Path, Group: gi,
				Side: side, SideAmbiguous: side == schema.Both && o.ScreenSide != "BOTH"})
		}
	}
	if failed > 3 {
		out.Notes = append(out.Notes, fmt.Sprintf("vlm: %d lotes sin respuesta en total", failed))
	}
	out.time("vlm_calls", t0)
	if failed == len(run.Groups) && len(run.Groups) > 0 {
		return out, fmt.Errorf("vlm: all %d batches failed", failed)
	}
	minConf := p.MinConf
	if minConf == 0 {
		minConf = 0.25
	}
	dur := in.DurationS
	for _, cl := range DedupVLM(cands, MergeGapS) {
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
		ev := &schema.Evidence{FrameTS: b.T, OverviewPath: in.RelPath(b.FramePath), BBox: b.BBox[:]}
		cp := filepath.Join(in.FramesTo, "vlm", "crops", fmt.Sprintf("t%06d_%s_%s.jpg", int(b.T*1000), b.Part, cl.Side))
		if err := WriteCrop(b.FramePath, cp, b.BBox); err == nil {
			ev.CropPath = in.RelPath(cp)
		}
		d.Evidence = ev
		out.Damages = append(out.Damages, d)
	}
	return out, nil
}

func majorityView(vs []string) string {
	cnt := map[string]int{}
	best := ""
	for _, v := range vs {
		if v == "" {
			continue
		}
		cnt[v]++
		if cnt[v] > cnt[best] {
			best = v
		}
	}
	return best
}

// ---------- camera frame -> vehicle frame ----------

var (
	frontEndParts = map[string]bool{"BUMPER_FRONT": true, "HEADLIGHT": true}
	rearEndParts  = map[string]bool{"BUMPER_REAR": true, "TAILLIGHT": true}
)

func partSided(part string) bool {
	z, err := schema.Zones()
	if err != nil {
		return true
	}
	p, ok := z.Part(part)
	return !ok || p.Sided
}

// MapSide converts a damage seen in a frame whose vehicle-frame view is
// `view` into a vehicle side. cx is the bbox centre x (0..1, screen) and
// screenHint the VLM's SCREEN_LEFT|SCREEN_RIGHT|CENTER|BOTH.
//
//   - unsided parts (bonnet, roof, tailgate...) -> CENTER
//   - screenHint BOTH (e.g. "both headlights yellowed") -> BOTH
//   - FRONT faces the camera: screen-left = vehicle RIGHT; REAR: screen-left
//     = vehicle LEFT. Middle fifth -> CENTER for end parts, BOTH (unknown) else.
//   - flank and corner views: the visible flank's side (ARCHITECTURE §3).
func MapSide(part, view string, cx float64, screenHint string) schema.Side {
	if !partSided(part) {
		return schema.Center
	}
	if screenHint == "BOTH" {
		return schema.Both
	}
	third := func(leftIs, rightIs schema.Side) schema.Side {
		switch {
		case cx < 0.4:
			return leftIs
		case cx > 0.6:
			return rightIs
		}
		return schema.Center
	}
	v, ok := ParseView(view)
	if !ok {
		return schema.Both // view unknown: honest "don't know", reviewer picks
	}
	switch v {
	case Front:
		s := third(schema.Right, schema.Left)
		if s == schema.Center && !frontEndParts[part] {
			return schema.Both
		}
		return s
	case Rear:
		s := third(schema.Left, schema.Right)
		if s == schema.Center && !rearEndParts[part] {
			return schema.Both
		}
		return s
	}
	return v.Side()
}

// resolveByFrontDirection applies the ARCHITECTURE §3 screen rule to the
// VLM's per-frame cue (front toward screen-left on a flank => vehicle LEFT),
// for flank parts only. Returns BOTH when the cue is missing.
func resolveByFrontDirection(part, frontDir string) schema.Side {
	if groupOfPart[part] != "flank" {
		return schema.Both
	}
	switch frontDir {
	case "SCREEN_LEFT":
		return schema.Left
	case "SCREEN_RIGHT":
		return schema.Right
	}
	return schema.Both
}

// ---------- batching (keyframes -> VLM calls) ----------

type GroupOptions struct {
	MinPer     int     // default 3
	MaxPer     int     // default 6
	PanBudget  float64 // cumulative |pan| (analysis px) that closes a group, default 120
	PHashBreak int     // Hamming distance to the group's first frame that closes it, default 30
}

func (o *GroupOptions) defaults() {
	if o.MinPer <= 0 {
		o.MinPer = 3
	}
	if o.MaxPer <= 0 {
		o.MaxPer = 6
	}
	if o.PanBudget <= 0 {
		o.PanBudget = 120
	}
	if o.PHashBreak <= 0 {
		o.PHashBreak = 30
	}
}

// Group is a contiguous run of sampled frames (indices into Keyframes).
type Group struct {
	Frames []int   `json:"frames"`
	TStart float64 `json:"t_start_s"`
	TEnd   float64 `json:"t_end_s"`
}

// GroupKeyframes cuts the sampled frames into batches of MinPer..MaxPer.
// panSincePrev[i] is the pan accumulated since the previous frame (nil = by
// count and pHash only).
func GroupKeyframes(kfs []SampledFrame, panSincePrev []float64, o GroupOptions) []Group {
	o.defaults()
	var groups []Group
	var cur []int
	pan := 0.0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		groups = append(groups, Group{Frames: cur, TStart: kfs[cur[0]].T, TEnd: kfs[cur[len(cur)-1]].T})
		cur, pan = nil, 0
	}
	for i := range kfs {
		if len(cur) > 0 {
			p := 0.0
			if panSincePrev != nil {
				p = panSincePrev[i]
			}
			dist := bits.OnesCount64(kfs[cur[0]].PHash ^ kfs[i].PHash)
			if len(cur) >= o.MaxPer || (len(cur) >= o.MinPer && (pan+p > o.PanBudget || dist >= o.PHashBreak)) {
				flush()
			} else {
				pan += p
			}
		}
		cur = append(cur, i)
	}
	flush()
	// fold a too-short tail into its predecessor when that stays <= MaxPer+2
	if n := len(groups); n >= 2 && len(groups[n-1].Frames) < o.MinPer &&
		len(groups[n-2].Frames)+len(groups[n-1].Frames) <= o.MaxPer+2 {
		g := &groups[n-2]
		g.Frames = append(g.Frames, groups[n-1].Frames...)
		g.TEnd = groups[n-1].TEnd
		groups = groups[:n-1]
	}
	return groups
}

// PanBetween sums |shift| of the analysis frames between consecutive keyframes.
func PanBetween(stats []FrameStat, kfs []SampledFrame) []float64 {
	out := make([]float64, len(kfs))
	for i := 1; i < len(kfs); i++ {
		var s float64
		for j := kfs[i-1].Idx + 1; j <= kfs[i].Idx && j < len(stats); j++ {
			s += math.Abs(stats[j].ShiftX)
		}
		out[i] = s
	}
	return out
}

// ---------- dedup of per-frame candidates ----------

// VLMCandidate is a DamageObs placed in the vehicle frame and on the timeline.
type VLMCandidate struct {
	DamageObs
	Side      schema.Side
	View      string
	T         float64
	FramePath string
	Group     int // batch index; candidates from adjacent batches may merge
	// SideAmbiguous: MapSide returned BOTH because the geometry could not
	// decide, not because the VLM said both. Such a candidate merges into a
	// sided cluster of the same part.
	SideAmbiguous bool
}

type VLMCluster struct {
	Best      VLMCandidate
	Members   int
	TStart    float64
	TEnd      float64
	Conf      float64
	LastGrp   int
	Side      schema.Side
	Ambiguous bool
}

const MergeGapS = 4.0

// DedupVLM merges candidates with the same part and compatible side that are
// ≤ gap seconds apart or in the same/adjacent batch. Support from several
// frames raises confidence a little (a reflection rarely survives a viewpoint
// change; real damage does). Two distinct damages on the same part+side close
// in time become one item; the receptionist splits it if needed.
func DedupVLM(cands []VLMCandidate, gap float64) []VLMCluster {
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].T < cands[j].T })
	var out []VLMCluster
	for _, c := range cands {
		merged := false
		for i := range out {
			cl := &out[i]
			sideOK := cl.Side == c.Side || (c.SideAmbiguous && cl.Side != schema.Center) || (cl.Ambiguous && c.Side != schema.Center)
			if cl.Best.Part == c.Part && sideOK && (c.T-cl.TEnd <= gap || c.Group-cl.LastGrp <= 1) {
				if cl.Ambiguous && !c.SideAmbiguous {
					cl.Side, cl.Ambiguous = c.Side, false
				}
				cl.Members++
				cl.LastGrp = max(cl.LastGrp, c.Group)
				cl.TEnd = math.Max(cl.TEnd, c.T)
				cl.TStart = math.Min(cl.TStart, c.T)
				if c.Confidence > cl.Best.Confidence {
					cl.Best = c
				}
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, VLMCluster{Best: c, Members: 1, TStart: c.T, TEnd: c.T, LastGrp: c.Group, Side: c.Side, Ambiguous: c.SideAmbiguous})
		}
	}
	for i := range out {
		cl := &out[i]
		cl.Conf = math.Round(math.Min(0.95, cl.Best.Confidence+0.1*float64(cl.Members-1))*100) / 100
	}
	return out
}

func sanitizeBBox(b [4]float64) [4]float64 {
	for i := range b {
		if math.IsNaN(b[i]) {
			b[i] = 0
		}
		b[i] = clamp01(b[i])
	}
	if b[2] <= 0.01 || b[3] <= 0.01 { // degenerate: whole frame
		return [4]float64{0, 0, 1, 1}
	}
	b[2] = math.Min(b[2], 1-b[0])
	b[3] = math.Min(b[3], 1-b[1])
	return b
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func oneOf(s string, opts ...string) bool {
	for _, o := range opts {
		if s == o {
			return true
		}
	}
	return false
}

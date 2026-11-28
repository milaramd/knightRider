package intake

// Prompts, tool schemas and strict validation for the two VLM calls:
//   report_views    per keyframe, screen-frame viewpoint observations
//   report_damages  per batch of 3–6 keyframes, damage candidates

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

type FrameRef struct {
	ID   int     // index in the request
	T    float64 // seconds
	Path string
}

// DamageObs is one VLM damage candidate in the CAMERA frame.
type DamageObs struct {
	Frame         int        `json:"frame"`
	Part          string     `json:"part"`
	ScreenSide    string     `json:"screen_side"` // SCREEN_LEFT|SCREEN_RIGHT|CENTER|BOTH: where on the image the damage is
	Position      string     `json:"position"`    // Spanish sub-position, without left/right words
	Type          string     `json:"type"`
	BBox          [4]float64 `json:"bbox"` // x,y,w,h in 0..1
	Confidence    float64    `json:"confidence"`
	Severity      string     `json:"severity"`
	DescriptionES string     `json:"description_es"`
	Rationale     string     `json:"rationale"`
}

type VLM interface {
	ClassifyViews(ctx context.Context, frames []FrameRef) ([]ViewObs, error)
	DetectDamages(ctx context.Context, frames []FrameRef, viewHint string) ([]DamageObs, []string, error)
}

type ClaudeVLM struct {
	Caller     ToolCaller
	ViewThumbW int // long edge for view thumbnails (default 640; 110 px was too small even for a human)
	DamageW    int // long edge for damage frames (default 1280 = keyframe size)
}

const systemPrompt = `You inspect smartphone walk-around videos of customer cars at a Spanish car workshop (RODI Motor Services) for a vehicle intake sheet.
Images are low resolution, often wet, in parking or car-wash lighting, with strong reflections.
Describe only what is visible. Never guess. Reflections, water drops, dirt, shadows and design lines are NOT damage.
Always describe positions in SCREEN terms (screen-left / screen-right). Never say the vehicle's left or right: software derives that.`

var viewSchema = map[string]any{
	"type": "object", "required": []string{"frames"},
	"properties": map[string]any{"frames": map[string]any{"type": "array", "items": map[string]any{
		"type":     "object",
		"required": []string{"frame", "end_visible", "flank_visible", "front_direction", "closeup", "confidence"},
		"properties": map[string]any{
			"frame":           map[string]any{"type": "integer"},
			"end_visible":     map[string]any{"enum": []string{"FRONT", "REAR", "NONE"}, "description": "Which end face of the car is substantially visible (grille/headlights = FRONT, tailgate/taillights/rear plate = REAR)."},
			"flank_visible":   map[string]any{"type": "boolean", "description": "A long side (doors, wheels) is substantially visible."},
			"front_direction": map[string]any{"enum": []string{"SCREEN_LEFT", "SCREEN_RIGHT", "UNKNOWN"}, "description": "Along the visible long side, toward which edge of the IMAGE does the car's front (bonnet, front wheel, headlights, mirrors-ahead-of-doors) point? UNKNOWN if no long side is visible."},
			"closeup":         map[string]any{"type": "boolean", "description": "Frame is a close-up where the viewpoint cannot be judged."},
			"cue":             map[string]any{"type": "string", "description": "Short evidence, e.g. 'front wheel and bonnet at screen-left'."},
			"confidence":      map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		}}}},
}

func damageSchema() map[string]any {
	z, _ := schema.Zones()
	var parts, types []string
	for _, p := range z.Parts {
		parts = append(parts, p.Part)
	}
	for t := range z.DamageTypes {
		types = append(types, t)
	}
	return map[string]any{
		"type": "object", "required": []string{"damages"},
		"properties": map[string]any{"damages": map[string]any{"type": "array", "maxItems": 10, "items": map[string]any{
			"type":     "object",
			"required": []string{"frame", "part", "screen_side", "type", "bbox", "confidence", "description_es"},
			"properties": map[string]any{
				"frame":          map[string]any{"type": "integer", "description": "Index of the frame where the damage is clearest."},
				"part":           map[string]any{"enum": parts},
				"screen_side":    map[string]any{"enum": []string{"SCREEN_LEFT", "SCREEN_RIGHT", "CENTER", "BOTH"}, "description": "Where the damaged area is in the image; BOTH when the same issue affects a symmetric pair (e.g. both headlights)."},
				"position":       map[string]any{"type": "string", "description": "Sub-position in Spanish without left/right words, e.g. 'esquina', 'zona baja', 'junto al paso de rueda'."},
				"type":           map[string]any{"enum": types},
				"bbox":           map[string]any{"type": "array", "items": map[string]any{"type": "number", "minimum": 0, "maximum": 1}, "minItems": 4, "maxItems": 4, "description": "x,y,w,h normalised to the frame."},
				"confidence":     map[string]any{"type": "number", "minimum": 0, "maximum": 1, "description": "How sure you are this is real damage, not a reflection."},
				"severity":       map[string]any{"enum": []string{"LOW", "MEDIUM", "HIGH"}},
				"description_es": map[string]any{"type": "string", "description": "One short sentence in Spanish, RODI style: 'Rozaduras claras bajo el faro'."},
				"rationale":      map[string]any{"type": "string"},
			}}}},
	}
}

func (c *ClaudeVLM) images(frames []FrameRef, maxLong int) ([]ToolImage, error) {
	out := make([]ToolImage, len(frames))
	for i, f := range frames {
		b, err := ThumbJPEG(f.Path, maxLong)
		if err != nil {
			return nil, err
		}
		out[i] = ToolImage{Label: fmt.Sprintf("frame %d (t=%.1fs)", f.ID, f.T), JPEG: b}
	}
	return out, nil
}

func (c *ClaudeVLM) ClassifyViews(ctx context.Context, frames []FrameRef) ([]ViewObs, error) {
	w := c.ViewThumbW
	if w == 0 {
		w = 640
	}
	imgs, err := c.images(frames, w)
	if err != nil {
		return nil, err
	}
	raw, err := c.Caller.CallTool(ctx, ToolRequest{
		Tool: "report_views", Description: "Report the viewpoint of every frame.", Schema: viewSchema, System: systemPrompt,
		Prompt: fmt.Sprintf("These are %d frames, in time order, of one walk-around of a single car. For EVERY frame report what is visible. "+
			"Key question for any frame showing a long side: toward which image edge does the car's FRONT point? "+
			"(Front = headlights, bonnet, front wheel, the mirror sits just behind the bonnet.)", len(frames)),
		Images: imgs, MaxTokens: 4096,
	})
	if err != nil {
		return nil, err
	}
	var r struct {
		Frames []ViewObs `json:"frames"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("report_views: %w", err)
	}
	out := make([]ViewObs, 0, len(r.Frames))
	for _, v := range r.Frames {
		if v.Frame < 0 || v.Frame >= len(frames) {
			continue
		}
		if !oneOf(v.EndVisible, "FRONT", "REAR", "NONE") {
			v.EndVisible = "NONE"
		}
		if !oneOf(v.FrontDirection, "SCREEN_LEFT", "SCREEN_RIGHT") {
			v.FrontDirection = "UNKNOWN"
		}
		v.Confidence = clamp01(v.Confidence)
		out = append(out, v)
	}
	return out, nil
}

func (c *ClaudeVLM) DetectDamages(ctx context.Context, frames []FrameRef, viewHint string) ([]DamageObs, []string, error) {
	w := c.DamageW
	if w == 0 {
		w = 1280
	}
	imgs, err := c.images(frames, w)
	if err != nil {
		return nil, nil, err
	}
	hint := ""
	if viewHint != "" && viewHint != ViewUnknown {
		hint = fmt.Sprintf(" These frames mostly show the %s of the car (use this only to name parts).", strings.ToLower(strings.ReplaceAll(viewHint, "_", "-")))
	}
	raw, err := c.Caller.CallTool(ctx, ToolRequest{
		Tool: "report_damages", Description: "Report visible body, glass, light and wheel damage.", Schema: damageSchema(), System: systemPrompt,
		Prompt: "Consecutive frames of the same car." + hint + " List every visible damage: scratches, scuffs, dents (look for distorted reflections), " +
			"paint chips, cracks, missing parts (hubcap, fuel flap), faded or sun-burnt paint, yellowed headlights, discoloured trims. " +
			"Report each physical damage once, on the frame where it is clearest. If nothing is damaged return an empty list. " +
			"Use confidence < 0.4 for 'possible' items.",
		Images: imgs, MaxTokens: 4096,
	})
	if err != nil {
		return nil, nil, err
	}
	var r struct {
		Damages []DamageObs `json:"damages"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, nil, fmt.Errorf("report_damages: %w", err)
	}
	z, _ := schema.Zones()
	var out []DamageObs
	var warns []string
	for _, d := range r.Damages {
		if d.Frame < 0 || d.Frame >= len(frames) {
			warns = append(warns, fmt.Sprintf("dropped damage: frame %d out of range", d.Frame))
			continue
		}
		if _, ok := z.Part(d.Part); !ok {
			warns = append(warns, fmt.Sprintf("dropped damage: unknown part %q", d.Part))
			continue
		}
		if _, ok := z.DamageTypes[d.Type]; !ok {
			d.Type = string(schema.Other)
		}
		if !oneOf(d.ScreenSide, "SCREEN_LEFT", "SCREEN_RIGHT", "CENTER", "BOTH") {
			d.ScreenSide = "CENTER"
		}
		if !oneOf(d.Severity, "LOW", "MEDIUM", "HIGH") {
			d.Severity = ""
		}
		d.BBox = sanitizeBBox(d.BBox)
		d.Confidence = clamp01(d.Confidence)
		out = append(out, d)
	}
	return out, warns, nil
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

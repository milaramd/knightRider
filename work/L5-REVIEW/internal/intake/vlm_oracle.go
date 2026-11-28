package intake

// Oracle VLM: a PLUMBING / SIDE-ENGINE TEST, not a model. It implements
// vlm.Provider and answers the damage call from the ground truth, expressed
// in CAMERA terms as a perfect VLM would see it: the TRUE view (hand labels,
// testdata/l5/<v>.views.json) decides whether a GT item is visible in a frame
// and where on screen it is. The Go chain then maps it to the vehicle frame
// with the PREDICTED view track (classical lap model). So the recall it
// produces is the ceiling of the merged pipeline given our side engine and
// keyframe sampling: every miss or side error is ours, not the VLM's.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/vlm"
)

// OracleTolS widens GT ranges: GT timestamps are whole seconds and sampled
// frames are ~1.2 s apart, so a 1 s GT window can fall between two frames.
const OracleTolS = 1.0

var frameLabelRe = regexp.MustCompile(`^frame (\d+) \(t=([0-9.]+)s\)$`)

type OracleVLM struct {
	GT     *GroundTruth
	Labels *ViewLabels
	Calls  int
}

func (o *OracleVLM) Name() string  { return "oracle" }
func (o *OracleVLM) Model() string { return "gt-oracle" }

// trueView: the hand label at t, or the nearest labelled second within 3 s.
func (o *OracleVLM) trueView(t float64) (View, bool) {
	for d := 0.0; d <= 3; d++ {
		for _, tt := range []float64{float64(int(t + 0.5)), float64(int(t+0.5)) - d, float64(int(t+0.5)) + d} {
			if v, ok := o.Labels.LabelAt(tt); ok {
				return v, true
			}
		}
	}
	return 0, false
}

// partVisibleIn: could this part be seen from view v at all?
func partVisibleIn(part string, v View) bool {
	switch part {
	case "ROOF", "OTHER", "ROOF_EDGE":
		return true
	}
	g := groupOfPart[part]
	switch {
	case v == Front:
		return g == "front"
	case v == Rear:
		return g == "rear"
	case v == LeftV || v == RightV:
		return g == "flank"
	case v == FrontLeft || v == FrontRight:
		return g == "front" || g == "flank"
	}
	return g == "rear" || g == "flank" // rear corners
}

// oracleScreen returns a bbox centre and screen hint that a perfect observer
// would report for (part, side) seen from the true view v; ok=false when that
// side cannot be seen (far flank).
func oracleScreen(part string, side schema.Side, v View) (float64, string, bool) {
	if !partSided(part) {
		return 0.5, "CENTER", true
	}
	if side == schema.Both {
		return 0.5, "BOTH", true
	}
	switch v {
	case Front:
		return map[schema.Side]float64{schema.Right: 0.25, schema.Left: 0.75, schema.Center: 0.5}[side], "", true
	case Rear:
		return map[schema.Side]float64{schema.Left: 0.25, schema.Right: 0.75, schema.Center: 0.5}[side], "", true
	}
	if v.Side() == side || side == schema.Center {
		// flank and corner views: the near corner sits mid-frame (end face on
		// one half, flank on the other), so report the centre.
		return 0.5, "", true
	}
	return 0, "", false
}

func (o *OracleVLM) Extract(ctx context.Context, req vlm.Request) (*vlm.Response, error) {
	o.Calls++
	if req.SchemaName != DamageSchemaName {
		return nil, fmt.Errorf("oracle: unknown schema %q", req.SchemaName)
	}
	type fr struct {
		id int
		t  float64
	}
	var frames []fr
	for _, im := range req.Images {
		m := frameLabelRe.FindStringSubmatch(im.Label)
		if m == nil {
			return nil, fmt.Errorf("oracle: unparsable label %q", im.Label)
		}
		id, _ := strconv.Atoi(m[1])
		t, _ := strconv.ParseFloat(m[2], 64)
		frames = append(frames, fr{id, t})
	}
	out := []DamageObs{}
	for _, it := range o.GT.Items {
		for _, f := range frames {
			in := false
			for _, r := range it.TRanges {
				if f.t >= r[0]-OracleTolS && f.t <= r[1]+OracleTolS {
					in = true
				}
			}
			if !in {
				continue
			}
			v, ok := o.trueView(f.t)
			if !ok || !partVisibleIn(it.Part, v) {
				continue
			}
			cx, hint, ok := oracleScreen(it.Part, it.Side, v)
			if !ok {
				continue
			}
			if hint == "" {
				hint = "CENTER"
				if cx < 0.4 {
					hint = "SCREEN_LEFT"
				} else if cx > 0.6 {
					hint = "SCREEN_RIGHT"
				}
			}
			pos := ""
			if it.Position != nil {
				pos = strings.TrimSpace(*it.Position)
			}
			fd := "UNKNOWN"
			switch v.Side() { // a perfect observer reads the front direction off the true view
			case schema.Left:
				fd = "SCREEN_LEFT"
			case schema.Right:
				fd = "SCREEN_RIGHT"
			}
			out = append(out, DamageObs{FrontDirection: fd, Frame: f.id, Part: it.Part, ScreenSide: hint, Position: pos, Type: string(it.Type),
				BBox: [4]float64{cx - 0.1, 0.4, 0.2, 0.2}, Confidence: 0.9, Severity: "LOW",
				DescriptionES: it.DescriptionES, Rationale: "oracle"})
			break // once per batch
		}
	}
	b, _ := json.Marshal(map[string]any{"damages": out})
	return &vlm.Response{Provider: o.Name(), Model: o.Model(), JSON: b, StopReason: "end_turn"}, nil
}

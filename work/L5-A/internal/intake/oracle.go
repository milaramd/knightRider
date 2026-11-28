package intake

// Oracle mock VLM: a PLUMBING TEST, not a model. It answers the two tool calls
// from the ground truth (damages) and the hand view labels, expressed in
// CAMERA terms (screen sides, bbox x), so that the whole Go chain — strict JSON
// parsing, ViewFromObs, Viterbi smoothing, MapSide, dedup, crops, numbering,
// scorer — is exercised on the real keyframes. Any recall < 1 it produces is a
// bug or limitation of the Go chain (or of the oracle's own visibility rule),
// never a statement about VLM quality.

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type ViewLabel struct {
	View   string
	TStart float64
	TEnd   float64
}

// LoadViewLabels reads testdata/l5/views.labels.json -> video stem -> labels.
func LoadViewLabels(path string) (map[string][]ViewLabel, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Videos map[string][][3]json.RawMessage `json:"videos"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	out := map[string][]ViewLabel{}
	for k, rows := range f.Videos {
		for _, r := range rows {
			var l ViewLabel
			if err := json.Unmarshal(r[0], &l.View); err != nil {
				return nil, err
			}
			json.Unmarshal(r[1], &l.TStart)
			json.Unmarshal(r[2], &l.TEnd)
			if viewIndex(l.View) < 0 {
				return nil, fmt.Errorf("%s: bad view %q", k, l.View)
			}
			out[k] = append(out[k], l)
		}
	}
	return out, nil
}

// LabelAt returns the labelled view at t, or the nearest one within tol seconds.
func LabelAt(ls []ViewLabel, t, tol float64) string {
	best, bd := ViewUnknown, math.Inf(1)
	for _, l := range ls {
		d := 0.0
		if t < l.TStart {
			d = l.TStart - t
		} else if t > l.TEnd {
			d = t - l.TEnd
		}
		if d < bd {
			best, bd = l.View, d
		}
	}
	if bd > tol {
		return ViewUnknown
	}
	return best
}

// ObsForView is the inverse of ViewFromObs.
func ObsForView(v string) ViewObs {
	o := ViewObs{EndVisible: "NONE", FrontDirection: "UNKNOWN", Confidence: 0.9}
	if v == ViewUnknown {
		o.Closeup, o.Confidence = true, 0.2
		return o
	}
	if strings.HasPrefix(v, "FRONT") {
		o.EndVisible = "FRONT"
	}
	if strings.HasPrefix(v, "REAR") {
		o.EndVisible = "REAR"
	}
	switch viewSide(v) {
	case "LEFT":
		o.FlankVisible, o.FrontDirection = true, "SCREEN_LEFT"
	case "RIGHT":
		o.FlankVisible, o.FrontDirection = true, "SCREEN_RIGHT"
	}
	return o
}

// OracleTolS widens GT ranges: GT timestamps are whole seconds and keyframes
// are ~1.2 s apart, so a 1 s GT window can fall between two keyframes.
const OracleTolS = 1.0

var frameLabelRe = regexp.MustCompile(`^frame (\d+) \(t=([0-9.]+)s\)$`)

func partVisibleIn(part, view string) bool {
	if unsidedParts[part] && (part == "ROOF" || part == "OTHER") || part == "ROOF_EDGE" {
		return true
	}
	cov := map[string]bool{}
	markCovered(cov, view)
	return cov[part]
}

// screenX returns a bbox centre that MapSide maps back to side in view, or
// ok=false if that side cannot be seen from view (far flank).
func screenX(part string, side string, view string) (float64, string, bool) {
	if unsidedParts[part] {
		return 0.5, "CENTER", true
	}
	if side == "BOTH" {
		return 0.5, "BOTH", true
	}
	switch view {
	case "FRONT":
		return map[string]float64{"RIGHT": 0.25, "LEFT": 0.75, "CENTER": 0.5}[side], "", true
	case "REAR":
		return map[string]float64{"LEFT": 0.25, "RIGHT": 0.75, "CENTER": 0.5}[side], "", true
	}
	if viewSide(view) == side || side == "CENTER" {
		return 0.5, "", true
	}
	return 0, "", false
}

// NewOracleCaller builds a MockCaller answering from gt + labels.
func NewOracleCaller(gt *GroundTruth, labels []ViewLabel) *MockCaller {
	return &MockCaller{Fn: func(req ToolRequest) (any, error) {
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
		switch req.Tool {
		case "report_views":
			var out []ViewObs
			for _, f := range frames {
				o := ObsForView(LabelAt(labels, f.t, 0))
				o.Frame = f.id
				o.Cue = "oracle"
				out = append(out, o)
			}
			return map[string]any{"frames": out}, nil
		case "report_damages":
			var out []DamageObs
			for _, it := range gt.Items {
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
					view := LabelAt(labels, f.t, 3)
					if view == ViewUnknown || !partVisibleIn(it.Part, view) {
						continue
					}
					cx, hint, ok := screenX(it.Part, string(it.Side), view)
					if !ok {
						continue
					}
					if hint == "" {
						hint = "CENTER"
					}
					pos := ""
					if it.Position != nil {
						pos = *it.Position
					}
					out = append(out, DamageObs{Frame: f.id, Part: it.Part, ScreenSide: hint, Position: pos, Type: it.Type,
						BBox: [4]float64{cx - 0.1, 0.4, 0.2, 0.2}, Confidence: 0.9, DescriptionES: it.DescriptionES, Rationale: "oracle"})
					break // once per batch
				}
			}
			return map[string]any{"damages": out}, nil
		}
		return nil, fmt.Errorf("oracle: unknown tool %s", req.Tool)
	}}
}

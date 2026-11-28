package intake

// Sector grouping, view labelling and the camera-frame -> vehicle-frame rules
// (ARCHITECTURE §3). Everything here is pure and unit-tested.
//
// Two layers:
//  1. GroupKeyframes cuts the keyframe sequence into contiguous batches of
//     3–6 frames (pan budget + pHash jump). Runs offline, no model. Each batch
//     is one VLM damage request.
//  2. ViewFromObs turns per-frame VLM *observations made in screen terms*
//     ("which end is visible", "which screen direction does the car's front
//     point to along its length") into a vehicle-frame view; SmoothViews runs
//     Viterbi on the 8-view ring so isolated wrong labels are corrected by
//     their neighbours; Sectors/WalkDirection summarise the walk.
//
// The VLM is never asked for vehicle LEFT/RIGHT: that is exactly where RODI's
// own .txt sheets went wrong (bea, sergi). Go derives it from the
// screen-direction rule, which holds for any walk direction.

import (
	"math"
	"math/bits"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Views in clockwise order seen from above (front at the top, vehicle left on
// the viewer's left): FRONT -> FRONT_RIGHT -> RIGHT -> ... -> FRONT_LEFT.
var ViewRing = []string{"FRONT", "FRONT_RIGHT", "RIGHT", "REAR_RIGHT", "REAR", "REAR_LEFT", "LEFT", "FRONT_LEFT"}

const ViewUnknown = "UNKNOWN"

func viewIndex(v string) int {
	for i, r := range ViewRing {
		if r == v {
			return i
		}
	}
	return -1
}

// ringDist is the signed shortest step count a->b on the ring (+ = clockwise).
func ringDist(a, b int) int {
	d := (b - a + 8) % 8
	if d > 4 {
		d -= 8
	}
	return d
}

// ---------- layer 1: batching ----------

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

// Group is a contiguous run of keyframes (indices into the keyframe slice).
type Group struct {
	Frames []int   `json:"frames"`
	TStart float64 `json:"t_start_s"`
	TEnd   float64 `json:"t_end_s"`
	View   string  `json:"view,omitempty"` // majority smoothed view, once known
}

// GroupKeyframes needs the per-keyframe pan accumulated since the previous
// keyframe (panSincePrev[i]); pass nil to group by count and pHash only.
func GroupKeyframes(kfs []Keyframe, panSincePrev []float64, o GroupOptions) []Group {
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
func PanBetween(stats []FrameStat, kfs []Keyframe) []float64 {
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

// ---------- layer 2: views ----------

// ViewObs is what the VLM reports per frame, in SCREEN terms only.
type ViewObs struct {
	Frame          int     `json:"frame"`           // index within the request
	EndVisible     string  `json:"end_visible"`     // FRONT | REAR | NONE
	FlankVisible   bool    `json:"flank_visible"`   // a long side of the car is visible
	FrontDirection string  `json:"front_direction"` // SCREEN_LEFT | SCREEN_RIGHT | UNKNOWN: along the visible flank, where the car's front is
	Closeup        bool    `json:"closeup"`         // too close to tell the view
	Cue            string  `json:"cue,omitempty"`   // e.g. "headlight at screen-left, fuel flap"
	Confidence     float64 `json:"confidence"`
}

// ViewFromObs applies ARCHITECTURE §3: front of the car toward screen-left on a
// flank view => the camera sees the vehicle's LEFT side. Holds for corners too
// (front-left corner: front face screen-left, left flank screen-right).
func ViewFromObs(o ViewObs) string {
	if o.Closeup && !o.FlankVisible && o.EndVisible == "NONE" {
		return ViewUnknown
	}
	side := ""
	if o.FlankVisible {
		switch o.FrontDirection {
		case "SCREEN_LEFT":
			side = "LEFT"
		case "SCREEN_RIGHT":
			side = "RIGHT"
		}
	}
	switch {
	case o.EndVisible == "FRONT" && side != "":
		return "FRONT_" + side
	case o.EndVisible == "REAR" && side != "":
		return "REAR_" + side
	case o.EndVisible == "FRONT":
		return "FRONT"
	case o.EndVisible == "REAR":
		return "REAR"
	case side != "":
		return side
	}
	return ViewUnknown
}

// SmoothViews runs Viterbi over the 8-view ring. obs[i] is the raw view
// (or UNKNOWN) and conf[i] its confidence. Transitions favour staying or
// moving one step; a walk-around cannot jump across the car between frames.
func SmoothViews(obs []string, conf []float64) []string {
	n := len(obs)
	if n == 0 {
		return nil
	}
	const S = 8
	emit := func(i, s int) float64 {
		v := viewIndex(obs[i])
		if v < 0 {
			return math.Log(1.0 / S)
		}
		c := math.Min(0.95, math.Max(0.3, conf[i]))
		switch d := ringDist(v, s); {
		case d == 0:
			return math.Log(c)
		case d == 1 || d == -1:
			return math.Log((1 - c) * 0.35)
		default:
			return math.Log((1 - c) * 0.3 / 5)
		}
	}
	trans := func(a, b int) float64 {
		switch d := ringDist(a, b); {
		case d == 0:
			return math.Log(0.7)
		case d == 1 || d == -1:
			return math.Log(0.13)
		case d == 2 || d == -2:
			return math.Log(0.015)
		default:
			return math.Log(0.0005)
		}
	}
	score := make([][S]float64, n)
	back := make([][S]int, n)
	for s := 0; s < S; s++ {
		score[0][s] = emit(0, s)
	}
	for i := 1; i < n; i++ {
		for s := 0; s < S; s++ {
			best, bi := math.Inf(-1), 0
			for p := 0; p < S; p++ {
				if v := score[i-1][p] + trans(p, s); v > best {
					best, bi = v, p
				}
			}
			score[i][s] = best + emit(i, s)
			back[i][s] = bi
		}
	}
	bi := 0
	for s := 1; s < S; s++ {
		if score[n-1][s] > score[n-1][bi] {
			bi = s
		}
	}
	out := make([]string, n)
	for i := n - 1; i >= 0; i-- {
		out[i] = ViewRing[bi]
		bi = back[i][bi]
	}
	// If nothing at all was observed the path is arbitrary: say so.
	known := false
	for _, o := range obs {
		if viewIndex(o) >= 0 {
			known = true
			break
		}
	}
	if !known {
		for i := range out {
			out[i] = ViewUnknown
		}
	}
	return out
}

// Sectors collapses per-keyframe views into runs.
func Sectors(kfs []Keyframe, views []string, durationS float64) []schema.Sector {
	var out []schema.Sector
	for i := 0; i < len(kfs); i++ {
		if views[i] == ViewUnknown {
			continue
		}
		if len(out) > 0 && out[len(out)-1].View == views[i] {
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].TEnd = kfs[i].T
		}
		out = append(out, schema.Sector{View: views[i], TStart: kfs[i].T})
	}
	if len(out) > 0 {
		out[0].TStart = 0
		out[len(out)-1].TEnd = durationS
	}
	return out
}

// WalkDirection sums signed ring steps: CW when seen from above (front ->
// right side -> rear -> left side), CCW otherwise.
func WalkDirection(views []string) string {
	sum, prev := 0, -1
	for _, v := range views {
		i := viewIndex(v)
		if i < 0 {
			continue
		}
		if prev >= 0 {
			sum += ringDist(prev, i)
		}
		prev = i
	}
	switch {
	case sum >= 2:
		return "CW"
	case sum <= -2:
		return "CCW"
	}
	return "UNKNOWN"
}

// ---------- camera frame -> vehicle frame for a damage ----------

var (
	unsidedParts = map[string]bool{"BONNET": true, "WINDSHIELD": true, "ROOF": true, "REAR_WINDOW": true, "TAILGATE": true, "OTHER": true}
	frontEnd     = map[string]bool{"BUMPER_FRONT": true, "HEADLIGHT": true}
	rearEnd      = map[string]bool{"BUMPER_REAR": true, "TAILLIGHT": true}
)

// viewSide returns LEFT/RIGHT for flank and corner views, "" otherwise.
func viewSide(view string) string {
	switch view {
	case "LEFT", "FRONT_LEFT", "REAR_LEFT":
		return "LEFT"
	case "RIGHT", "FRONT_RIGHT", "REAR_RIGHT":
		return "RIGHT"
	}
	return ""
}

// MapSide converts a damage seen in a frame with vehicle-frame `view` to a
// vehicle side. cx is the bbox centre x (0..1, screen), screenHint is the
// VLM's SCREEN_LEFT|SCREEN_RIGHT|CENTER|BOTH.
//
//   - unsided parts (bonnet, roof, tailgate...) -> CENTER (sub-position text keeps "zona derecha")
//   - screenHint BOTH (e.g. "both headlights yellowed") -> BOTH
//   - end-on views: FRONT faces the camera, so screen-left = vehicle RIGHT;
//     REAR faces away, so screen-left = vehicle LEFT. Middle third -> CENTER.
//   - flank and corner views: the visible flank's side.
func MapSide(part, view string, cx float64, screenHint string) schema.Side {
	if unsidedParts[part] {
		return schema.Center
	}
	if screenHint == "BOTH" {
		return schema.Both
	}
	third := func(leftIsVehicle schema.Side, rightIsVehicle schema.Side) schema.Side {
		switch {
		case cx < 0.4:
			return leftIsVehicle
		case cx > 0.6:
			return rightIsVehicle
		}
		return schema.Center
	}
	switch view {
	case "FRONT":
		s := third(schema.Right, schema.Left)
		if s == schema.Center && !frontEnd[part] {
			return schema.Both // flank part dead-centre in a front view: unknown side
		}
		return s
	case "REAR":
		s := third(schema.Left, schema.Right)
		if s == schema.Center && !rearEnd[part] {
			return schema.Both
		}
		return s
	}
	if s := viewSide(view); s != "" {
		return schema.Side(s)
	}
	return schema.Both // view unknown: honest "don't know", reviewer picks
}

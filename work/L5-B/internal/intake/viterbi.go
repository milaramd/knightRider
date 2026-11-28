package intake

import (
	"fmt"
	"math"
)

// View is a camera viewpoint in the VEHICLE frame (ARCHITECTURE §3).
// The ring order below is clockwise seen from above (front at the top,
// vehicle LEFT on the viewer's left): FRONT -> FRONT_RIGHT -> RIGHT -> ...
type View int

const (
	ViewFront View = iota
	ViewFrontRight
	ViewRight
	ViewRearRight
	ViewRear
	ViewRearLeft
	ViewLeft
	ViewFrontLeft
	NumViews
)

var viewNames = [NumViews]string{"FRONT", "FRONT_RIGHT", "RIGHT", "REAR_RIGHT", "REAR", "REAR_LEFT", "LEFT", "FRONT_LEFT"}

func (v View) String() string {
	if v < 0 || v >= NumViews {
		return "UNKNOWN"
	}
	return viewNames[v]
}

// ParseView is the inverse of String.
func ParseView(s string) (View, error) {
	for i, n := range viewNames {
		if n == s {
			return View(i), nil
		}
	}
	return -1, fmt.Errorf("unknown view %q", s)
}

// ringDist is the signed shortest step count from a to b on the 8-ring
// (+ = clockwise seen from above).
func ringDist(a, b View) int {
	d := (int(b) - int(a) + int(NumViews)) % int(NumViews)
	if d > int(NumViews)/2 {
		d -= int(NumViews)
	}
	return d
}

// HMMParams tunes the view smoother. Probabilities are per transition between
// consecutive sampled frames, so they depend on the sampling rate: at 4 fps a
// walk-around of 30-75 s spends roughly 15-40 frames per view.
type HMMParams struct {
	Stay   float64 // P(stay in the same view)
	Step   float64 // P(move to one neighbour), each direction
	Jump2  float64 // P(skip one view), each direction (fast walking / dropped frames)
	Others float64 // P(anything else), spread over remaining views (cuts / close-ups)
}

// DefaultHMM is tuned for ~4 fps sampling. Walk direction is free (brief):
// CW and CCW steps are equally likely.
var DefaultHMM = HMMParams{Stay: 0.90, Step: 0.042, Jump2: 0.006, Others: 0.004}

func (p HMMParams) logTransition() [NumViews][NumViews]float64 {
	var t [NumViews][NumViews]float64
	for a := View(0); a < NumViews; a++ {
		var row [NumViews]float64
		sum := 0.0
		for b := View(0); b < NumViews; b++ {
			d := ringDist(a, b)
			if d < 0 {
				d = -d
			}
			var pr float64
			switch d {
			case 0:
				pr = p.Stay
			case 1:
				pr = p.Step
			case 2:
				pr = p.Jump2
			default:
				pr = p.Others / 3 // 3 views at distance 3 or 4
			}
			row[b] = pr
			sum += pr
		}
		for b := range row {
			t[a][b] = math.Log(row[b] / sum)
		}
	}
	return t
}

// Viterbi returns the most likely view sequence for per-frame emission
// log-likelihoods em[t][v]. A frame with no evidence should carry a flat row
// (all zeros): the transition model then carries the state through it.
func Viterbi(em [][NumViews]float64, p HMMParams) []View {
	n := len(em)
	if n == 0 {
		return nil
	}
	lt := p.logTransition()
	score := make([][NumViews]float64, n)
	back := make([][NumViews]View, n)
	prior := math.Log(1 / float64(NumViews)) // walk may start anywhere
	for v := View(0); v < NumViews; v++ {
		score[0][v] = prior + em[0][v]
	}
	for t := 1; t < n; t++ {
		for b := View(0); b < NumViews; b++ {
			best, arg := math.Inf(-1), View(0)
			for a := View(0); a < NumViews; a++ {
				s := score[t-1][a] + lt[a][b]
				if s > best {
					best, arg = s, a
				}
			}
			score[t][b] = best + em[t][b]
			back[t][b] = arg
		}
	}
	path := make([]View, n)
	best := math.Inf(-1)
	for v := View(0); v < NumViews; v++ {
		if score[n-1][v] > best {
			best, path[n-1] = score[n-1][v], v
		}
	}
	for t := n - 1; t > 0; t-- {
		path[t-1] = back[t][path[t]]
	}
	return path
}

// WalkDirection sums the signed ring steps of a smoothed path. Seen from
// above with the front at the top, clockwise = FRONT -> FRONT_RIGHT -> RIGHT.
// Returns "CW", "CCW" or "UNKNOWN" (net movement under 2 views, i.e. the
// camera barely moved or went back and forth).
func WalkDirection(path []View) string {
	net := 0
	for i := 1; i < len(path); i++ {
		net += ringDist(path[i-1], path[i])
	}
	switch {
	case net >= 2:
		return "CW"
	case net <= -2:
		return "CCW"
	}
	return "UNKNOWN"
}

// Segment is a run of identical views in the smoothed path.
type Segment struct {
	View       View
	Start, End int // frame indices, inclusive
}

// Segments run-length-encodes a path, absorbing runs shorter than minLen
// frames into the previous run (flicker that survived smoothing).
func Segments(path []View, minLen int) []Segment {
	var out []Segment
	for i, v := range path {
		if len(out) > 0 && out[len(out)-1].View == v {
			out[len(out)-1].End = i
			continue
		}
		out = append(out, Segment{View: v, Start: i, End: i})
	}
	if minLen <= 1 || len(out) < 2 {
		return out
	}
	merged := []Segment{out[0]}
	for _, s := range out[1:] {
		last := &merged[len(merged)-1]
		if s.End-s.Start+1 < minLen || s.View == last.View {
			last.End = s.End
			continue
		}
		merged = append(merged, s)
	}
	// First run may itself be short: fold it into the second.
	if len(merged) > 1 && merged[0].End-merged[0].Start+1 < minLen {
		merged[1].Start = merged[0].Start
		merged = merged[1:]
	}
	return merged
}

package intake

import (
	"math"
	"sort"

	"github.com/marcel/rodi-vision/internal/schema"
)

// View is one of 8 sectors around the car, in the vehicle frame, numbered
// clockwise as seen from above with the front at the top (zones.json frame):
// FRONT(0) → FRONT_RIGHT → RIGHT → REAR_RIGHT → REAR → REAR_LEFT → LEFT → FRONT_LEFT(7).
//
// Screen rule (ARCHITECTURE.md §3): the camera is always outside looking in,
// so "front of the car on screen-left" ⇒ LEFT side, whatever the walk direction.
// Corners follow the same rule: FRONT_LEFT shows the front face on screen-left
// with the left flank on screen-right; REAR_LEFT shows the rear face on
// screen-right; and so on.
type View int

const (
	Front View = iota
	FrontRight
	RightV
	RearRight
	Rear
	RearLeft
	LeftV
	FrontLeft
	NViews
)

var viewNames = [NViews]string{"FRONT", "FRONT_RIGHT", "RIGHT", "REAR_RIGHT", "REAR", "REAR_LEFT", "LEFT", "FRONT_LEFT"}

func (v View) String() string { return viewNames[mod8(int(v))] }

func ParseView(s string) (View, bool) {
	for i, n := range viewNames {
		if n == s {
			return View(i), true
		}
	}
	return 0, false
}

func mod8(i int) int { return ((i % 8) + 8) % 8 }

// Side is the vehicle side a view looks at (CENTER for FRONT/REAR).
func (v View) Side() schema.Side {
	switch v {
	case FrontRight, RightV, RearRight:
		return schema.Right
	case RearLeft, LeftV, FrontLeft:
		return schema.Left
	}
	return schema.Center
}

// Dist is the cyclic distance in sectors (0..4).
func (v View) Dist(w View) int {
	d := mod8(int(v) - int(w))
	if d > 4 {
		d = 8 - d
	}
	return d
}

// ViewParams are the hand-set weights of the classical view HMM. They were
// set by reasoning about the cues, then checked on the 5 sample videos; see
// docs/03-levels/L5/C.md for the measured effect. Keep them few.
type ViewParams struct {
	PlateMin    float64 // plate score below this is ignored
	WPlate      float64 // log-weight of a plate for FRONT/REAR
	WRed        float64 // log-weight of global tail-light red
	PlateRedRef float64 // plate_red at which a plate counts as fully "rear"
	WSideQuiet  float64 // log-bonus for side views when no plate and no red
	LapDeg      float64 // degrees one video is assumed to cover (sets the nominal k)
	KMin, KMax  float64 // search range of k as a factor of the nominal
	WKPrior     float64 // per-sample log-penalty on ln(k/k_nominal)²
	MinSectorS  float64 // shorter runs are merged into neighbours
}

func DefaultViewParams() ViewParams {
	return ViewParams{PlateMin: 0.35, WPlate: 2.5, WRed: 1.0, PlateRedRef: 0.001, WSideQuiet: 0.4,
		LapDeg: 330, KMin: 0.6, KMax: 1.5, WKPrior: 1.0, MinSectorS: 0.75}
}

// ViewTrack is the output of InferViews.
type ViewTrack struct {
	Direction      string          `json:"direction"`       // CW | CCW | UNKNOWN (from above)
	DirectionScore float64         `json:"direction_score"` // mean signed flow, frame-widths/s
	Theta0         float64         `json:"theta0_deg"`      // fitted start angle
	KDegPerUnit    float64         `json:"k_deg_per_unit"`  // fitted degrees per unit of integrated flow
	T              []float64       `json:"t"`
	Views          []View          `json:"-"`
	ViewNames      []string        `json:"views"`
	Sectors        []schema.Sector `json:"sectors"`
}

// ViewAt returns the view of the sample nearest to t.
func (tr *ViewTrack) ViewAt(t float64) (View, bool) {
	if len(tr.T) == 0 {
		return 0, false
	}
	i := sort.SearchFloat64s(tr.T, t)
	if i >= len(tr.T) {
		i = len(tr.T) - 1
	}
	if i > 0 && math.Abs(tr.T[i-1]-t) < math.Abs(tr.T[i]-t) {
		i--
	}
	return tr.Views[i], true
}

// signedFlow is the walk-direction signal: near-surface flow minus
// background flow. Walking clockwise (seen from above) while facing the car,
// the near surface moves right and the background left ⇒ positive.
func signedFlow(s CueSample) (float64, bool) {
	switch {
	case s.FlowDX != nil && s.FlowBgDX != nil:
		return *s.FlowDX - *s.FlowBgDX, true
	case s.FlowDX != nil:
		return *s.FlowDX, true
	case s.FlowBgDX != nil:
		return -*s.FlowBgDX, true
	}
	return 0, false
}

// InferViews maps cue samples to vehicle-frame views with a one-lap model:
//
//	θ(t) = θ0 + k · F(t),   F(t) = ∫ signed flow dt   (degrees, clockwise from the front)
//
// The signed flow (near surface minus background) grows almost linearly with
// the angle walked around the car (measured on the 5 samples: 40–55°/unit on
// 4 videos, ~140°/unit on the close-range one), and its sign gives the walk
// direction, so backtracking is followed too. k starts at LapDeg/|F(end)|
// (one lap per video) and θ0 is the only free parameter that really matters:
// it is chosen to maximise the summed plate/red evidence along the path.
// Pooling all evidence into one decision per video is what makes the side
// robust: a flank's side follows from which end came before it and in which
// direction we walked, which is the screen rule of ARCHITECTURE.md §3.
func InferViews(c *Cues, p ViewParams) *ViewTrack {
	n := len(c.Samples)
	tr := &ViewTrack{Direction: "UNKNOWN"}
	if n == 0 {
		return tr
	}
	F := make([]float64, n)
	var sum float64
	var cnt int
	for i, s := range c.Samples {
		f, ok := signedFlow(s)
		if ok {
			sum += f
			cnt++
		}
		if i > 0 {
			F[i] = F[i-1] + f*(s.T-c.Samples[i-1].T)
		}
	}
	if cnt > 0 {
		tr.DirectionScore = math.Round(sum/float64(cnt)*1e4) / 1e4
	}
	switch {
	case tr.DirectionScore > 0.005:
		tr.Direction = "CW"
	case tr.DirectionScore < -0.005:
		tr.Direction = "CCW"
	}
	redRef := percentile(redFracs(c), 0.9)
	if redRef < 0.004 {
		redRef = 0.004
	}
	emit := make([][NViews]float64, n)
	for i, s := range c.Samples {
		emit[i] = emission(s, redRef, p)
	}
	total := math.Abs(F[n-1])
	if total < 1e-3 {
		total = 1e-3
	}
	kNom := p.LapDeg / total
	bestScore, bestT0, bestK := math.Inf(-1), 0.0, kNom
	for kf := p.KMin; kf <= p.KMax+1e-9; kf += 0.05 {
		k := kNom * kf
		prior := -p.WKPrior * float64(n) * math.Pow(math.Log(kf), 2)
		for t0 := 0.0; t0 < 360; t0 += 5 {
			sc := prior
			for i := range F {
				sc += emit[i][viewOfAngle(t0+k*F[i])]
			}
			if sc > bestScore {
				bestScore, bestT0, bestK = sc, t0, k
			}
		}
	}
	tr.T = make([]float64, n)
	tr.Views = make([]View, n)
	tr.ViewNames = make([]string, n)
	tr.Theta0, tr.KDegPerUnit = bestT0, math.Round(bestK*10)/10
	for i, s := range c.Samples {
		tr.T[i] = s.T
		tr.Views[i] = viewOfAngle(bestT0 + bestK*F[i])
		tr.ViewNames[i] = tr.Views[i].String()
	}
	tr.Sectors = sectors(tr, p.MinSectorS, c.DurationS)
	return tr
}

// viewOfAngle: 0° = FRONT, clockwise from above, 45° per sector.
func viewOfAngle(deg float64) View {
	d := math.Mod(deg, 360)
	if d < 0 {
		d += 360
	}
	return View(int(math.Floor((d+22.5)/45)) % 8)
}

func emission(s CueSample, redRef float64, p ViewParams) [NViews]float64 {
	var e [NViews]float64
	pl := 0.0
	px := 0.5
	if s.Plate != nil && s.Plate.Score >= p.PlateMin {
		pl = s.Plate.Score
		px = s.Plate.CX()
	}
	if pl > 0 {
		// Which end? Tail-light red around the plate (rear), none (front).
		rear := 0.5
		if s.PlateRed != nil {
			rear = math.Min(1, *s.PlateRed/p.PlateRedRef)
		}
		front := 1 - rear
		// Corner by plate position: the end face sits on the screen side
		// named by the screen rule (FRONT_LEFT/REAR_RIGHT: end face on
		// screen-left; FRONT_RIGHT/REAR_LEFT: on screen-right).
		left, right := px < 0.4, px > 0.6
		corner := func(wantLeft bool) float64 {
			switch {
			case wantLeft && left, !wantLeft && right:
				return 0.6
			case !left && !right:
				return 0.1
			}
			return -0.5
		}
		w := p.WPlate * pl
		e[Front] += w * (2*front - 1)
		e[Rear] += w * (2*rear - 1)
		e[FrontLeft] += w * (front*corner(true) - rear*0.5)
		e[FrontRight] += w * (front*corner(false) - rear*0.5)
		e[RearRight] += w * (rear*corner(true) - front*0.5)
		e[RearLeft] += w * (rear*corner(false) - front*0.5)
		e[LeftV] -= w
		e[RightV] -= w
	}
	// Global tail-light red: weaker, it is fooled by red lamps/pillars (bea).
	red := math.Min(1, s.RedFrac/redRef)
	e[Rear] += p.WRed * red
	e[RearLeft] += p.WRed * red * 0.8
	e[RearRight] += p.WRed * red * 0.8
	e[Front] -= p.WRed * red * 0.8
	e[FrontLeft] -= p.WRed * red * 0.6
	e[FrontRight] -= p.WRed * red * 0.6
	if pl == 0 && red < 0.15 {
		e[LeftV] += p.WSideQuiet
		e[RightV] += p.WSideQuiet
	}
	return e
}

// sectors run-length encodes the per-sample views and absorbs short runs.
func sectors(tr *ViewTrack, minS, dur float64) []schema.Sector {
	type run struct {
		v      View
		i0, i1 int
	}
	var runs []run
	for i, v := range tr.Views {
		if len(runs) > 0 && runs[len(runs)-1].v == v {
			runs[len(runs)-1].i1 = i
			continue
		}
		runs = append(runs, run{v, i, i})
	}
	span := func(r run) float64 { return tr.T[r.i1] - tr.T[r.i0] }
	for changed := true; changed && len(runs) > 1; {
		changed = false
		for k := range runs {
			if span(runs[k]) >= minS {
				continue
			}
			// merge into the longer neighbour
			j := k - 1
			if k == 0 || (k+1 < len(runs) && span(runs[k+1]) > span(runs[k-1])) {
				j = k + 1
			}
			if j < k {
				runs[j].i1 = runs[k].i1
			} else {
				runs[j].i0 = runs[k].i0
			}
			runs = append(runs[:k], runs[k+1:]...)
			changed = true
			break
		}
		// re-join equal neighbours
		for k := 1; k < len(runs); k++ {
			if runs[k].v == runs[k-1].v {
				runs[k-1].i1 = runs[k].i1
				runs = append(runs[:k], runs[k+1:]...)
				k--
			}
		}
	}
	out := make([]schema.Sector, 0, len(runs))
	for k, r := range runs {
		t0 := tr.T[r.i0]
		t1 := dur
		if k+1 < len(runs) {
			t1 = tr.T[runs[k+1].i0]
		}
		if t1 < t0 {
			t1 = tr.T[r.i1]
		}
		out = append(out, schema.Sector{View: r.v.String(), TStart: round2(t0), TEnd: round2(t1)})
	}
	return out
}

func redFracs(c *Cues) []float64 {
	out := make([]float64, len(c.Samples))
	for i, s := range c.Samples {
		out[i] = s.RedFrac
	}
	return out
}

func percentile(xs []float64, q float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	return s[int(math.Round(q*float64(len(s)-1)))]
}

func clamp(x, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, x)) }
func round2(x float64) float64        { return math.Round(x*100) / 100 }

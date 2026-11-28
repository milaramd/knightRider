package intake

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Metrics is the offline L5 evaluation against testdata/l5/*.gt.json.
type Metrics struct {
	Video            string  `json:"video"`
	GTItems          int     `json:"gt_items"`
	GTConfirmed      int     `json:"gt_confirmed"`
	Predicted        int     `json:"predicted"` // non-REJECTED predictions
	Matched          int     `json:"matched"`   // GT items matched one-to-one (= true positives)
	MatchedConfirmed int     `json:"matched_confirmed"`
	Duplicates       int     `json:"duplicates"`        // unmatched predictions that hit an already-matched GT item (counted as FP)
	SideCorrect      int     `json:"side_correct"`      // part+time-hit GT items with ≥1 candidate on the right side
	PartTimeMatched  int     `json:"part_time_matched"` // GT items hit on part+time, any side
	Recall           float64 `json:"recall"`
	RecallConfirmed  float64 `json:"recall_confirmed"`
	Precision        float64 `json:"precision"`
	SideAccuracy     float64 `json:"side_accuracy"`
	FPPerMin         float64 `json:"fp_per_min"`
}

const timeTolS = 2.0

func partMatches(it GTItem, part string) bool {
	return it.Part == part || slices.Contains(it.AltParts, part)
}

func sideMatches(gt, pred schema.Side) bool {
	return gt == pred || gt == schema.Both && (pred == schema.Left || pred == schema.Right || pred == schema.Both)
}

func timeMatches(it GTItem, t0, t1 float64) bool {
	for _, r := range it.TRanges {
		if t0 <= r[1]+timeTolS && t1 >= r[0]-timeTolS {
			return true
		}
	}
	return false
}

// Evaluate scores a prediction against ground truth with the LEVEL-BRIEFS
// rule: same side (GT BOTH accepts either), part ∈ {part}∪alt_parts, time
// overlap ±2 s; type ignored; REJECTED predictions ignored. Matching is
// one-to-one (maximum bipartite, from option B), so a second prediction of an
// already-matched item is a false positive; it is also reported as a
// duplicate (option A's diagnostic).
func Evaluate(gt *GroundTruth, pred *schema.Intake) (*Metrics, error) {
	if gt == nil || pred == nil {
		return nil, fmt.Errorf("nil input")
	}
	var ds []schema.Damage
	for _, d := range pred.Damages {
		if d.Status != schema.Rejected {
			ds = append(ds, d)
		}
	}
	m := &Metrics{Video: gt.Video, GTItems: len(gt.Items), Predicted: len(ds)}
	adj := make([][]int, len(gt.Items))
	hitsSomeGT := make([]bool, len(ds))
	for i, it := range gt.Items {
		if it.PDFStatus != nil && *it.PDFStatus == "CONFIRMED" {
			m.GTConfirmed++
		}
		pt := false
		for j, d := range ds {
			if !partMatches(it, d.Part) || !timeMatches(it, d.TStartS, d.TEndS) {
				continue
			}
			pt = true
			if sideMatches(it.Side, d.Side) {
				adj[i] = append(adj[i], j)
				hitsSomeGT[j] = true
			}
		}
		if pt {
			m.PartTimeMatched++
		}
		if len(adj[i]) > 0 {
			m.SideCorrect++
		}
	}
	match := bipartite(adj, len(ds))
	used := make([]bool, len(ds))
	for i, it := range gt.Items {
		if match[i] < 0 {
			continue
		}
		used[match[i]] = true
		m.Matched++
		if it.PDFStatus != nil && *it.PDFStatus == "CONFIRMED" {
			m.MatchedConfirmed++
		}
	}
	for j := range ds {
		if !used[j] && hitsSomeGT[j] {
			m.Duplicates++
		}
	}
	m.Recall = ratio(m.Matched, m.GTItems)
	m.RecallConfirmed = ratio(m.MatchedConfirmed, m.GTConfirmed)
	m.Precision = ratio(m.Matched, m.Predicted)
	m.SideAccuracy = ratio(m.SideCorrect, m.PartTimeMatched)
	if gt.DurationS > 0 {
		m.FPPerMin = math.Round(float64(m.Predicted-m.Matched)/(gt.DurationS/60)*100) / 100
	}
	return m, nil
}

// Aggregate sums per-video metrics (micro average).
func Aggregate(ms []*Metrics, totalDurS float64) *Metrics {
	a := &Metrics{Video: "ALL"}
	for _, m := range ms {
		a.GTItems += m.GTItems
		a.GTConfirmed += m.GTConfirmed
		a.Predicted += m.Predicted
		a.Matched += m.Matched
		a.MatchedConfirmed += m.MatchedConfirmed
		a.Duplicates += m.Duplicates
		a.SideCorrect += m.SideCorrect
		a.PartTimeMatched += m.PartTimeMatched
	}
	a.Recall = ratio(a.Matched, a.GTItems)
	a.RecallConfirmed = ratio(a.MatchedConfirmed, a.GTConfirmed)
	a.Precision = ratio(a.Matched, a.Predicted)
	a.SideAccuracy = ratio(a.SideCorrect, a.PartTimeMatched)
	if totalDurS > 0 {
		a.FPPerMin = math.Round(float64(a.Predicted-a.Matched)/(totalDurS/60)*100) / 100
	}
	return a
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return math.Round(float64(a)/float64(b)*1000) / 1000
}

// bipartite returns, for each left node, the matched right node or -1 (Kuhn).
func bipartite(adj [][]int, nRight int) []int {
	matchR := make([]int, nRight)
	for i := range matchR {
		matchR[i] = -1
	}
	var try func(u int, seen []bool) bool
	try = func(u int, seen []bool) bool {
		for _, v := range adj[u] {
			if seen[v] {
				continue
			}
			seen[v] = true
			if matchR[v] < 0 || try(matchR[v], seen) {
				matchR[v] = u
				return true
			}
		}
		return false
	}
	for u := range adj {
		try(u, make([]bool, nRight))
	}
	matchL := make([]int, len(adj))
	for i := range matchL {
		matchL[i] = -1
	}
	for v, u := range matchR {
		if u >= 0 {
			matchL[u] = v
		}
	}
	return matchL
}

// ---------- hand-labelled view timelines (testdata/l5/<v>.views.json) ----------

type ViewLabels struct {
	Video         string  `json:"video"`
	WalkDirection string  `json:"walk_direction"`
	StepS         float64 `json:"step_s"`
	Segments      []struct {
		TStart float64 `json:"t_start_s"`
		TEnd   float64 `json:"t_end_s"`
		View   *string `json:"view"` // null = excluded (occlusion)
	} `json:"segments"`
}

func LoadViewLabels(path string) (*ViewLabels, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l ViewLabels
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &l, nil
}

// LabelAt returns the labelled view at an integer-second timestamp.
func (l *ViewLabels) LabelAt(t float64) (View, bool) {
	for _, s := range l.Segments {
		if t >= s.TStart && t <= s.TEnd {
			if s.View == nil {
				return 0, false
			}
			return ParseView(*s.View)
		}
	}
	return 0, false
}

// ViewMetrics: per labelled second (1 Hz hand labels).
type ViewMetrics struct {
	Video         string  `json:"video"`
	DirectionGT   string  `json:"direction_gt"`
	DirectionPred string  `json:"direction_pred"`
	Frames        int     `json:"frames"`        // labelled seconds
	ExactView     float64 `json:"exact_view"`    // 8-class accuracy
	WithinOne     float64 `json:"within_one"`    // ±1 sector
	SideFrames    int     `json:"side_frames"`   // labelled seconds whose GT side is LEFT/RIGHT
	SideAccuracy  float64 `json:"side_accuracy"` // predicted side == GT side on those
	Unpredicted   int     `json:"unpredicted"`   // labelled seconds with no predicted view (scored wrong)
	SideFlips     int     `json:"side_flips"`    // predicted the OPPOSITE flank (the dangerous error)
	EndFrames     int     `json:"end_frames"`    // GT FRONT/REAR seconds
	EndAccuracy   float64 `json:"end_accuracy"`  // FRONT vs REAR correct (corners of the same end count)
}

// EvaluateViews compares a track with the 1 Hz labels.
func EvaluateViews(l *ViewLabels, tr *ViewTrack) *ViewMetrics {
	return evaluateViewsAt(l, tr.ViewAt, tr.Direction)
}

// EvaluateSectors scores the walk of ANY intake (whatever produced its
// sectors: lap model, parts HMM, VLM) against the same 1 Hz labels. This is
// how the three L5 options were compared in REVIEW.md.
func EvaluateSectors(l *ViewLabels, w schema.Walk) *ViewMetrics {
	at := func(t float64) (View, bool) {
		for k, s := range w.Sectors {
			if t >= s.TStart && (t < s.TEnd || (k == len(w.Sectors)-1 && t <= s.TEnd+1)) {
				return ParseView(s.View)
			}
		}
		return 0, false
	}
	return evaluateViewsAt(l, at, w.Direction)
}

func evaluateViewsAt(l *ViewLabels, viewAt func(float64) (View, bool), dir string) *ViewMetrics {
	m := &ViewMetrics{Video: l.Video, DirectionGT: l.WalkDirection, DirectionPred: dir}
	var exact, near, sideOK, endN, endOK int
	last := 0.0
	for _, s := range l.Segments {
		last = math.Max(last, s.TEnd)
	}
	for t := 0.0; t <= last; t++ {
		gt, ok := l.LabelAt(t)
		if !ok {
			continue
		}
		pv, ok := viewAt(t)
		m.Frames++
		if !ok { // labelled second without a prediction counts as wrong
			m.Unpredicted++
			if gt.Side() != schema.Center {
				m.SideFrames++
			} else {
				endN++
			}
			continue
		}
		if pv == gt {
			exact++
		}
		if pv.Dist(gt) <= 1 {
			near++
		}
		if gs := gt.Side(); gs != schema.Center {
			m.SideFrames++
			ps := pv.Side()
			if ps == gs {
				sideOK++
			} else if ps != schema.Center {
				m.SideFlips++
			}
		} else {
			endN++
			if pv.Dist(gt) <= 1 {
				endOK++
			}
		}
	}
	m.EndFrames = endN
	m.ExactView = ratio(exact, m.Frames)
	m.WithinOne = ratio(near, m.Frames)
	m.SideAccuracy = ratio(sideOK, m.SideFrames)
	m.EndAccuracy = ratio(endOK, endN)
	return m
}

// ItemSideCheck: for every GT item with a LEFT/RIGHT side, would the
// tap-to-add flow (side auto-filled from the sector at the item's time) give
// the right side? This is the number that matters for option C.
type ItemSideCheck struct {
	Video   string  `json:"video"`
	N       int     `json:"n"`
	Correct int     `json:"correct"`
	Flips   int     `json:"flips"`
	Center  int     `json:"center"` // sector was FRONT/REAR: side must be picked by tap position
	Rate    float64 `json:"rate"`
}

func CheckItemSides(gt *GroundTruth, tr *ViewTrack) *ItemSideCheck {
	r := &ItemSideCheck{Video: gt.Video}
	for _, it := range gt.Items {
		if it.Side != schema.Left && it.Side != schema.Right {
			continue
		}
		if len(it.TRanges) == 0 || it.TRanges[0][1]-it.TRanges[0][0] > 20 {
			continue // whole-video items (jordi roof) carry no location in time
		}
		mid := (it.TRanges[0][0] + it.TRanges[0][1]) / 2
		v, ok := tr.ViewAt(mid)
		if !ok {
			continue
		}
		r.N++
		switch v.Side() {
		case it.Side:
			r.Correct++
		case schema.Center:
			r.Center++
		default:
			r.Flips++
		}
	}
	r.Rate = ratio(r.Correct, r.N)
	return r
}

// TrackFromSectors rebuilds a 4 Hz ViewTrack from an intake's sectors (for
// outputs that only kept walk.sectors).
func TrackFromSectors(w schema.Walk) *ViewTrack {
	tr := &ViewTrack{Direction: w.Direction}
	for _, s := range w.Sectors {
		v, ok := ParseView(s.View)
		if !ok {
			continue
		}
		for t := s.TStart; t < s.TEnd; t += 0.25 {
			tr.T = append(tr.T, t)
			tr.Views = append(tr.Views, v)
		}
	}
	return tr
}

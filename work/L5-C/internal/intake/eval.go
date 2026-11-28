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
	Matched          int     `json:"matched"`   // GT items with ≥1 matching prediction
	MatchedConfirmed int     `json:"matched_confirmed"`
	TruePositives    int     `json:"true_positives"` // predictions matching ≥1 GT item
	SideCorrect      int     `json:"side_correct"`   // part+time matched GT items whose side is also right
	PartTimeMatched  int     `json:"part_time_matched"`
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

// Evaluate scores a prediction against ground truth with the rule in
// LEVEL-BRIEFS.md: same side (BOTH accepts either), part ∈ {part}∪alt_parts,
// time overlap ±2 s. Type is ignored. REJECTED predictions are ignored.
func Evaluate(gt *GroundTruth, pred *schema.Intake) (*Metrics, error) {
	if gt == nil || pred == nil {
		return nil, fmt.Errorf("nil input")
	}
	m := &Metrics{Video: gt.Video, GTItems: len(gt.Items)}
	var preds []schema.Damage
	for _, d := range pred.Damages {
		if d.Status != schema.Rejected {
			preds = append(preds, d)
		}
	}
	m.Predicted = len(preds)
	tp := make([]bool, len(preds))
	for _, it := range gt.Items {
		confirmed := it.PDFStatus != nil && *it.PDFStatus == "CONFIRMED"
		if confirmed {
			m.GTConfirmed++
		}
		hit, ptHit, sideOK := false, false, false
		for k, d := range preds {
			if !partMatches(it, d.Part) || !timeMatches(it, d.TStartS, d.TEndS) {
				continue
			}
			ptHit = true
			if sideMatches(it.Side, d.Side) {
				hit, sideOK = true, true
				tp[k] = true
			}
		}
		if ptHit {
			m.PartTimeMatched++
		}
		if sideOK {
			m.SideCorrect++
		}
		if hit {
			m.Matched++
			if confirmed {
				m.MatchedConfirmed++
			}
		}
	}
	for _, b := range tp {
		if b {
			m.TruePositives++
		}
	}
	m.Recall = ratio(m.Matched, m.GTItems)
	m.RecallConfirmed = ratio(m.MatchedConfirmed, m.GTConfirmed)
	m.Precision = ratio(m.TruePositives, m.Predicted)
	m.SideAccuracy = ratio(m.SideCorrect, m.PartTimeMatched)
	if gt.DurationS > 0 {
		m.FPPerMin = math.Round(float64(m.Predicted-m.TruePositives)/(gt.DurationS/60)*100) / 100
	}
	return m, nil
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return math.Round(float64(a)/float64(b)*1000) / 1000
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
	SideFlips     int     `json:"side_flips"`    // predicted the OPPOSITE flank (the dangerous error)
	EndFrames     int     `json:"end_frames"`    // GT FRONT/REAR seconds
	EndAccuracy   float64 `json:"end_accuracy"`  // FRONT vs REAR correct (corners of the same end count)
}

// EvaluateViews compares a track with the 1 Hz labels.
func EvaluateViews(l *ViewLabels, tr *ViewTrack) *ViewMetrics {
	m := &ViewMetrics{Video: l.Video, DirectionGT: l.WalkDirection, DirectionPred: tr.Direction}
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
		pv, ok := tr.ViewAt(t)
		if !ok {
			continue
		}
		m.Frames++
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

package intake

// Offline L5 evaluation against testdata/l5/*.gt.json (LEVEL-BRIEFS L5).
//
// A prediction p matches a GT item g when ALL hold:
//   - side:  p.side == g.side, or g.side == BOTH (any side counts)
//   - part:  p.part ∈ {g.part} ∪ g.alt_parts
//   - time:  [p.t_start, p.t_end] overlaps some g.t_range widened by ±TimeTolS
// `type` is ignored (the GT itself says "picotazos o rayadas").
//
// Assignment is one-to-one, greedy by prediction confidence (ties: earlier n).
// A prediction that matches an already-taken GT item is a DUPLICATE: it is not
// a TP and not an FP, but it costs the receptionist a tap, so it is reported.
// precision = TP / (predicted - duplicates). Side accuracy is measured on
// predictions that match some GT item when side is ignored.
// A BOTH prediction is side-correct only against a BOTH GT item.

import (
	"fmt"
	"math"
	"sort"

	"github.com/marcel/rodi-vision/internal/schema"
)

const TimeTolS = 2.0

type Metrics struct {
	Video           string   `json:"video"`
	GTItems         int      `json:"gt_items"`
	GTConfirmed     int      `json:"gt_confirmed"` // pdf_status == CONFIRMED
	Predicted       int      `json:"predicted"`
	Matched         int      `json:"matched"` // TP (GT items found)
	MatchedConfirm  int      `json:"matched_confirmed"`
	Duplicates      int      `json:"duplicates"`
	FalsePositives  int      `json:"false_positives"`
	Recall          float64  `json:"recall"`
	RecallConfirmed float64  `json:"recall_confirmed"`
	Precision       float64  `json:"precision"`
	SideCorrect     int      `json:"side_correct"`
	SideChecked     int      `json:"side_checked"`
	SideAccuracy    *float64 `json:"side_accuracy"`
	DurationS       float64  `json:"duration_s"`
	FPPerMin        float64  `json:"fp_per_min"`
	Missed          []string `json:"missed,omitempty"`
	Pairs           []Pair   `json:"pairs,omitempty"`
}

type Pair struct {
	PredN int `json:"pred_n"`
	GTN   int `json:"gt_n_txt"`
}

func partOK(p string, g GTItem) bool {
	if p == g.Part {
		return true
	}
	for _, a := range g.AltParts {
		if p == a {
			return true
		}
	}
	return false
}

func sideOK(p schema.Side, g GTItem) bool { return g.Side == schema.Both || p == g.Side }

func timeOK(d schema.Damage, g GTItem) bool {
	for _, r := range g.TRanges {
		if d.TStartS <= r[1]+TimeTolS && d.TEndS >= r[0]-TimeTolS {
			return true
		}
	}
	return false
}

// Evaluate scores one video.
func Evaluate(gt *GroundTruth, pred *schema.Intake) (*Metrics, error) {
	if gt == nil || pred == nil {
		return nil, fmt.Errorf("nil gt/pred")
	}
	m := &Metrics{Video: gt.Video, GTItems: len(gt.Items), Predicted: len(pred.Damages), DurationS: gt.DurationS}
	for _, g := range gt.Items {
		if g.PDFStatus != nil && *g.PDFStatus == "CONFIRMED" {
			m.GTConfirmed++
		}
	}
	order := make([]int, len(pred.Damages))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return pred.Damages[order[a]].Confidence > pred.Damages[order[b]].Confidence
	})
	taken := make([]bool, len(gt.Items))
	for _, pi := range order {
		d := pred.Damages[pi]
		if d.Status == schema.Rejected {
			m.Predicted--
			continue
		}
		best, anyMatch := -1, false
		for gi, g := range gt.Items {
			if !partOK(d.Part, g) || !sideOK(d.Side, g) || !timeOK(d, g) {
				continue
			}
			anyMatch = true
			if !taken[gi] && (best < 0 || g.GTConfidence > gt.Items[best].GTConfidence) {
				best = gi
			}
		}
		// side accuracy: among GT items matching part+time (side ignored), is
		// there one whose side agrees? Only counted when such items exist.
		pt, ptSide := false, false
		for _, g := range gt.Items {
			if partOK(d.Part, g) && timeOK(d, g) {
				pt = true
				if sideOK(d.Side, g) {
					ptSide = true
				}
			}
		}
		if pt {
			m.SideChecked++
			if ptSide {
				m.SideCorrect++
			}
		}
		switch {
		case best >= 0:
			taken[best] = true
			m.Matched++
			m.Pairs = append(m.Pairs, Pair{PredN: d.N, GTN: gt.Items[best].NTxt})
			if s := gt.Items[best].PDFStatus; s != nil && *s == "CONFIRMED" {
				m.MatchedConfirm++
			}
		case anyMatch:
			m.Duplicates++
		default:
			m.FalsePositives++
		}
	}
	for gi, g := range gt.Items {
		if !taken[gi] {
			m.Missed = append(m.Missed, fmt.Sprintf("#%d %s/%s", g.NTxt, g.Part, g.Side))
		}
	}
	m.finish()
	return m, nil
}

func (m *Metrics) finish() {
	m.Recall = ratio(m.Matched, m.GTItems)
	m.RecallConfirmed = ratio(m.MatchedConfirm, m.GTConfirmed)
	m.Precision = ratio(m.Matched, m.Matched+m.FalsePositives)
	if m.SideChecked > 0 {
		m.SideAccuracy = schema.Ptr(round3(float64(m.SideCorrect) / float64(m.SideChecked)))
	} else {
		m.SideAccuracy = nil
	}
	if m.DurationS > 0 {
		m.FPPerMin = round3(float64(m.FalsePositives) / (m.DurationS / 60))
	}
}

// Aggregate micro-averages over videos.
func Aggregate(ms []*Metrics) *Metrics {
	a := &Metrics{Video: "ALL"}
	for _, m := range ms {
		a.GTItems += m.GTItems
		a.GTConfirmed += m.GTConfirmed
		a.Predicted += m.Predicted
		a.Matched += m.Matched
		a.MatchedConfirm += m.MatchedConfirm
		a.Duplicates += m.Duplicates
		a.FalsePositives += m.FalsePositives
		a.SideCorrect += m.SideCorrect
		a.SideChecked += m.SideChecked
		a.DurationS += m.DurationS
	}
	a.finish()
	return a
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return round3(float64(a) / float64(b))
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// ViewAccuracy samples the labelled stretches every 0.5 s and compares the
// predicted sector view. exact = same view; adjacent = within one ring step
// (corner vs side boundaries are fuzzy); sideOK = same vehicle side or both
// without side (the property that matters for damage localisation).
type ViewAcc struct {
	Samples  int     `json:"samples"`
	Exact    float64 `json:"exact"`
	Adjacent float64 `json:"adjacent"`
	SideOK   float64 `json:"side_ok"`
}

func ViewAccuracy(sectors []schema.Sector, labels []ViewLabel) ViewAcc {
	var n, ex, adj, sd int
	for _, l := range labels {
		for t := l.TStart; t <= l.TEnd+1e-9; t += 0.5 {
			pv := ViewUnknown
			for _, s := range sectors {
				if t >= s.TStart && t <= s.TEnd {
					pv = s.View
					break
				}
			}
			n++
			pi, li := viewIndex(pv), viewIndex(l.View)
			if pi < 0 {
				continue
			}
			if pi == li {
				ex++
			}
			if d := ringDist(li, pi); d >= -1 && d <= 1 {
				adj++
			}
			if viewSide(pv) == viewSide(l.View) {
				sd++
			}
		}
	}
	if n == 0 {
		return ViewAcc{}
	}
	return ViewAcc{Samples: n, Exact: ratio(ex, n), Adjacent: ratio(adj, n), SideOK: ratio(sd, n)}
}

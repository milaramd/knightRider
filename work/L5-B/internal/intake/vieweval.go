package intake

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/marcel/rodi-vision/internal/schema"
)

// ViewLabels is testdata/l5/views.labels.json: per video, [view, t0, t1] runs.
type ViewLabels struct {
	Comment string                          `json:"comment"`
	Videos  map[string][][3]json.RawMessage `json:"videos"`
}

type viewRun struct {
	View   View
	T0, T1 float64
}

// LoadViewLabels reads the hand-labelled viewpoint runs.
func LoadViewLabels(path string) (map[string][]viewRun, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw ViewLabels
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	out := map[string][]viewRun{}
	for vid, runs := range raw.Videos {
		for _, r := range runs {
			var name string
			var t0, t1 float64
			if err := json.Unmarshal(r[0], &name); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(r[1], &t0); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(r[2], &t1); err != nil {
				return nil, err
			}
			v, err := ParseView(name)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", vid, err)
			}
			out[vid] = append(out[vid], viewRun{v, t0, t1})
		}
	}
	return out, nil
}

func labelAt(runs []viewRun, t float64) (View, bool) {
	for _, r := range runs {
		if t >= r.T0 && t < r.T1 {
			return r.View, true
		}
	}
	return 0, false
}

// ViewMetrics compares predicted walk sectors with labels, sampled every 0.25 s.
type ViewMetrics struct {
	Video      string  `json:"video"`
	Samples    int     `json:"samples"`
	Exact      float64 `json:"exact"`           // same view
	WithinOne  float64 `json:"within_one"`      // same or adjacent view (labels are ±1 s)
	FlankN     int     `json:"flank_samples"`   // labelled samples that see a flank (not FRONT/REAR)
	FlankSide  float64 `json:"flank_side"`      // of those, predicted LEFT/RIGHT agrees (CENTER counts wrong)
	FlankSwaps float64 `json:"flank_swaps"`     // of those, predicted the OPPOSITE flank (the costly L/R error)
	Direction  string  `json:"direction"`       // predicted
	LabelDir   string  `json:"label_direction"` // from the labelled runs
}

// EvaluateViews scores predicted sectors (rodi.intake.v1 walk.sectors).
func EvaluateViews(video string, labels []viewRun, walk schema.Walk) ViewMetrics {
	m := ViewMetrics{Video: video, Direction: walk.Direction}
	seq := make([]View, len(labels))
	for i, r := range labels {
		seq[i] = r.View
	}
	m.LabelDir = WalkDirection(seq)
	var exact, within, side, swap int
	end := 0.0
	for _, r := range labels {
		if r.T1 > end {
			end = r.T1
		}
	}
	for t := 0.0; t < end; t += 0.25 {
		lv, ok := labelAt(labels, t)
		if !ok {
			continue
		}
		var pv View = -1
		for _, s := range walk.Sectors {
			if t >= s.TStart-0.125 && t <= s.TEnd+0.125 {
				if v, err := ParseView(s.View); err == nil {
					pv = v
				}
				break
			}
		}
		m.Samples++
		if pv < 0 {
			continue
		}
		d := ringDist(lv, pv)
		if d == 0 {
			exact++
		}
		if d >= -1 && d <= 1 {
			within++
		}
		if ls := viewSide(lv); ls != schema.Center {
			m.FlankN++
			ps := viewSide(pv)
			if ps == ls {
				side++
			} else if ps != schema.Center {
				swap++
			}
		}
	}
	m.Exact = ratio(exact, m.Samples)
	m.WithinOne = ratio(within, m.Samples)
	m.FlankSide = ratio(side, m.FlankN)
	m.FlankSwaps = ratio(swap, m.FlankN)
	return m
}

package intake

import (
	"math"

	"github.com/marcel/rodi-vision/internal/schema"
)

// EvalTolS is the time tolerance of the matching rule (LEVEL-BRIEFS L5).
const EvalTolS = 2.0

func partOK(it GTItem, part string) bool {
	if it.Part == part {
		return true
	}
	for _, a := range it.AltParts {
		if a == part {
			return true
		}
	}
	return false
}

func sideOK(it GTItem, s schema.Side) bool {
	if it.Side == schema.Both {
		return s == schema.Left || s == schema.Right || s == schema.Both
	}
	return it.Side == s
}

func timeOK(it GTItem, d schema.Damage) bool {
	for _, r := range it.TRanges {
		if d.TStartS <= r[1]+EvalTolS && d.TEndS >= r[0]-EvalTolS {
			return true
		}
	}
	return false
}

// Evaluate scores a prediction against ground truth with the brief's rule:
// side equal (BOTH accepts either side), part ∈ {part} ∪ alt_parts, time
// overlap ±2 s; type ignored. Matching is one-to-one (maximum bipartite
// matching), so duplicate predictions count as false positives.
// REJECTED predictions are ignored.
func Evaluate(gt *GroundTruth, pred *schema.Intake) (*Metrics, error) {
	var ds []schema.Damage
	for _, d := range pred.Damages {
		if d.Status != schema.Rejected {
			ds = append(ds, d)
		}
	}
	m := &Metrics{Video: gt.Video, GTItems: len(gt.Items), Predicted: len(ds), TimeOverlapS: EvalTolS}
	adj := make([][]int, len(gt.Items))
	for i, it := range gt.Items {
		if it.PDFStatus != nil && *it.PDFStatus == "CONFIRMED" {
			m.GTConfirmed++
		}
		anySide := false
		for j, d := range ds {
			if partOK(it, d.Part) && timeOK(it, d) {
				anySide = true
				if sideOK(it, d.Side) {
					adj[i] = append(adj[i], j)
				}
			}
		}
		if anySide {
			m.PartTimeMatched++
		}
	}
	match := bipartite(adj, len(ds))
	for i, it := range gt.Items {
		if match[i] < 0 {
			continue
		}
		m.Matched++
		if it.PDFStatus != nil && *it.PDFStatus == "CONFIRMED" {
			m.MatchedConfirm++
		}
	}
	// Side accuracy counts GT items whose part+time is found on any side and
	// that have at least one candidate on the correct side.
	for i := range gt.Items {
		if len(adj[i]) > 0 {
			m.SideCorrect++
		}
	}
	m.Recall = ratio(m.Matched, m.GTItems)
	m.RecallConfirmed = ratio(m.MatchedConfirm, m.GTConfirmed)
	m.Precision = ratio(m.Matched, m.Predicted)
	m.SideAccuracy = ratio(m.SideCorrect, m.PartTimeMatched)
	if gt.DurationS > 0 {
		m.FPPerMin = math.Round(float64(m.Predicted-m.Matched)/gt.DurationS*60*100) / 100
	}
	return m, nil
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

package intake

// Parameter sweep for the YOLO proposer's fusion, with leave-one-video-out
// (LOVO) selection so a choice is always scored on a video it was not picked
// on. Inputs are YOLOCache files (yolo_cache.go); `rodi-l5 sweep` drives it.

import (
	"fmt"
	"math"
	"runtime"
	"sync"

	"github.com/marcel/rodi-vision/internal/schema"
)

// SweepParams is one point of the grid.
type SweepParams struct {
	Fuse  FuseParams       `json:"fuse"`
	Dedup TrackDedupParams `json:"dedup"`
}

// SweepGrid lists the values tried per field; an empty list keeps the base value.
type SweepGrid struct {
	MinScore    []float64 `json:"min_score"`
	MinFrames   []int     `json:"min_frames"`
	SoloScore   []float64 `json:"solo_score"`
	LinkIoU     []float64 `json:"link_iou"`
	LinkMaxGapF []int     `json:"link_max_gap_f"`
	MinBoxArea  []float64 `json:"min_box_area"`
	MaxDamages  []int     `json:"max_damages"`
}

// DefaultSweepGrid brackets the production defaults. SoloScore 1.01 = no solo
// exception; MaxDamages caps proposals per video (one reject tap each).
var DefaultSweepGrid = SweepGrid{
	MinScore:    []float64{0.1, 0.15, 0.2, 0.25, 0.3, 0.35, 0.4, 0.5},
	MinFrames:   []int{1, 2, 3, 4},
	SoloScore:   []float64{0.5, 0.6, 0.75, 0.9, 1.01},
	LinkIoU:     []float64{0.1, 0.2, 0.3, 0.5},
	LinkMaxGapF: []int{1, 2, 3, 4},
	MinBoxArea:  []float64{0, 0.001, 0.003, 0.01},
	MaxDamages:  []int{6, 10, 20},
}

// Configs expands the grid around base (base itself is always included first).
func (g SweepGrid) Configs(base SweepParams) []SweepParams {
	out := []SweepParams{base}
	f64 := func(v []float64, d float64) []float64 {
		if len(v) == 0 {
			return []float64{d}
		}
		return v
	}
	i64 := func(v []int, d int) []int {
		if len(v) == 0 {
			return []int{d}
		}
		return v
	}
	for _, ms := range f64(g.MinScore, base.Fuse.MinScore) {
		for _, mf := range i64(g.MinFrames, base.Fuse.MinFrames) {
			for _, ss := range f64(g.SoloScore, base.Fuse.SoloScore) {
				for _, li := range f64(g.LinkIoU, base.Fuse.LinkIoU) {
					for _, lg := range i64(g.LinkMaxGapF, base.Fuse.LinkMaxGapF) {
						for _, ba := range f64(g.MinBoxArea, base.Fuse.MinBoxArea) {
							for _, md := range i64(g.MaxDamages, base.Dedup.MaxDamages) {
								p := base
								p.Fuse = FuseParams{MinFrames: mf, SoloScore: ss, MinScore: ms, LinkIoU: li, LinkMaxGapF: lg, MinBoxArea: ba}
								p.Dedup.MaxDamages = md
								if p != base {
									out = append(out, p)
								}
							}
						}
					}
				}
			}
		}
	}
	return out
}

// SweepVideo is one cached video with its ground truth.
type SweepVideo struct {
	Name  string
	Cache *YOLOCache
	GT    *GroundTruth
}

// floorEps absorbs float noise between a grid MinScore and a recorded floor.
const floorEps = 1e-9

// ApplyFloors checks the grid against each cache's DetectFloor. A cache holds
// no detection below its floor, so a MinScore below it would score the same as
// the floor itself: such configs are invalid for that cache. Every config is
// scored on every video (aggregates and LOVO folds span all of them), so a
// config invalid for any cache is dropped. Order is kept, so cfgs[0] (the
// reference) stays first; if the reference itself is below a floor the sweep
// cannot compare against it and an error is returned. Warnings are meant for
// stderr: one per cache whose floor is above the lowest grid MinScore, and one
// per cache that does not record its floor (dumps written before it was).
func ApplyFloors(vids []SweepVideo, cfgs []SweepParams) ([]SweepParams, []string, error) {
	if len(cfgs) == 0 {
		return cfgs, nil, nil
	}
	lowest := cfgs[0].Fuse.MinScore
	for _, c := range cfgs {
		lowest = math.Min(lowest, c.Fuse.MinScore)
	}
	var warns []string
	floor := math.Inf(-1)
	for _, v := range vids {
		if v.Cache.DetectFloor == nil {
			warns = append(warns, fmt.Sprintf("%s: cache does not record its detection floor (old dump); MinScore values below the floor it was queried with score like the floor itself. Re-dump to be sure", v.Name))
			continue
		}
		f := *v.Cache.DetectFloor
		if f > lowest+floorEps {
			warns = append(warns, fmt.Sprintf("%s: detection floor %g is above the lowest grid MinScore %g; MinScore < %g is invalid for this cache and those configs are dropped (re-dump with a lower RODI_HACK26_DAMAGE_MIN to measure them)", v.Name, f, lowest, f))
		}
		floor = math.Max(floor, f)
	}
	if cfgs[0].Fuse.MinScore < floor-floorEps {
		return nil, warns, fmt.Errorf("reference MinScore %g is below the caches' detection floor %g: re-dump with a lower RODI_HACK26_DAMAGE_MIN", cfgs[0].Fuse.MinScore, floor)
	}
	kept := make([]SweepParams, 0, len(cfgs))
	for _, c := range cfgs {
		if c.Fuse.MinScore >= floor-floorEps {
			kept = append(kept, c)
		}
	}
	if d := len(cfgs) - len(kept); d > 0 {
		warns = append(warns, fmt.Sprintf("dropped %d of %d configs with MinScore below the detection floor %g", d, len(cfgs), floor))
	}
	return kept, warns, nil
}

// RunSweep evaluates every config on every video: res[config][video].
func RunSweep(z *schema.ZoneCatalog, vids []SweepVideo, cfgs []SweepParams) [][]*Metrics {
	ins := make([]FuseInput, len(vids))
	for v, sv := range vids {
		ins[v] = sv.Cache.FuseInput()
	}
	res := make([][]*Metrics, len(cfgs))
	var wg sync.WaitGroup
	next := make(chan int)
	for w := 0; w < runtime.NumCPU(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				row := make([]*Metrics, len(vids))
				for v, sv := range vids {
					ds := sv.Cache.Damages(z, ins[v], cfgs[i].Fuse, cfgs[i].Dedup)
					row[v], _ = Evaluate(sv.GT, &schema.Intake{Damages: ds})
				}
				res[i] = row
			}
		}()
	}
	for i := range cfgs {
		next <- i
	}
	close(next)
	wg.Wait()
	return res
}

// Objective: maximise matches (recall) subject to aggregate precision and
// FP/min limits. Mode "f1" maximises F1 under the same limits instead. Ties go
// to fewer predictions, then to the config closest to the reference (the
// current defaults), which keeps the choice conservative on a small set.
type Objective struct {
	Mode         string  `json:"mode"` // "recall" (default) | "f1"
	MinPrecision float64 `json:"min_precision"`
	MaxFPPerMin  float64 `json:"max_fp_per_min"`
}

// F1 of an (aggregate) metric row, from the counts.
func F1(m *Metrics) float64 {
	if m == nil || m.GTItems+m.Predicted == 0 {
		return 0
	}
	return math.Round(2*float64(m.Matched)/float64(m.GTItems+m.Predicted)*1000) / 1000
}

// AggregateOver sums row over the videos with use[v] (dur[v] seconds each).
func AggregateOver(row []*Metrics, dur []float64, use []bool) *Metrics {
	var ms []*Metrics
	tot := 0.0
	for v, m := range row {
		if use[v] {
			ms = append(ms, m)
			tot += dur[v]
		}
	}
	return Aggregate(ms, tot)
}

func (o Objective) feasible(m *Metrics) bool {
	return m.Precision >= o.MinPrecision && (o.MaxFPPerMin <= 0 || m.FPPerMin <= o.MaxFPPerMin)
}

// better reports whether a beats b (both aggregates) under o.
func (o Objective) better(a, b *Metrics, da, db float64) bool {
	if fa, fb := o.feasible(a), o.feasible(b); fa != fb {
		return fa
	}
	if o.Mode == "f1" || !o.feasible(a) { // infeasible on both: best F1
		if F1(a) != F1(b) {
			return F1(a) > F1(b)
		}
	}
	if a.Matched != b.Matched {
		return a.Matched > b.Matched
	}
	if a.Predicted != b.Predicted {
		return a.Predicted < b.Predicted
	}
	return da < db
}

// ParamDistance is a coarse grid distance between two configs (one unit per
// typical grid step), used only to break ties toward the reference.
func ParamDistance(a, b SweepParams) float64 {
	abs := math.Abs
	return abs(a.Fuse.MinScore-b.Fuse.MinScore)/0.05 + abs(float64(a.Fuse.MinFrames-b.Fuse.MinFrames)) +
		abs(math.Min(a.Fuse.SoloScore, 1)-math.Min(b.Fuse.SoloScore, 1))/0.15 + abs(a.Fuse.LinkIoU-b.Fuse.LinkIoU)/0.1 +
		abs(float64(a.Fuse.LinkMaxGapF-b.Fuse.LinkMaxGapF)) + abs(a.Fuse.MinBoxArea-b.Fuse.MinBoxArea)/0.002 +
		abs(float64(a.Dedup.MaxDamages-b.Dedup.MaxDamages))/5
}

// Select returns the index of the best config on the videos with use[v].
func Select(cfgs []SweepParams, res [][]*Metrics, dur []float64, use []bool, o Objective, ref SweepParams) int {
	best, bestM, bestD := -1, (*Metrics)(nil), 0.0
	for i := range cfgs {
		m := AggregateOver(res[i], dur, use)
		d := ParamDistance(cfgs[i], ref)
		if best < 0 || o.better(m, bestM, d, bestD) {
			best, bestM, bestD = i, m, d
		}
	}
	return best
}

// LOVOFold is one held-out video: params picked on the others, scored on it.
type LOVOFold struct {
	HeldOut string      `json:"held_out"`
	Chosen  SweepParams `json:"chosen"`
	Train   *Metrics    `json:"train"`
	Test    *Metrics    `json:"test"`
	RefTest *Metrics    `json:"ref_test"` // the reference config on the same held-out video
}

// LOVO runs leave-one-video-out selection and returns the folds plus the
// micro-aggregate of the held-out scores for the chosen configs and for ref.
func LOVO(names []string, cfgs []SweepParams, res [][]*Metrics, dur []float64, o Objective, ref SweepParams, refIdx int) ([]LOVOFold, *Metrics, *Metrics) {
	var folds []LOVOFold
	var tests, refs []*Metrics
	tot := 0.0
	for h := range names {
		use := make([]bool, len(names))
		for v := range use {
			use[v] = v != h
		}
		i := Select(cfgs, res, dur, use, o, ref)
		f := LOVOFold{HeldOut: names[h], Chosen: cfgs[i], Train: AggregateOver(res[i], dur, use),
			Test: res[i][h], RefTest: res[refIdx][h]}
		folds = append(folds, f)
		tests, refs = append(tests, f.Test), append(refs, f.RefTest)
		tot += dur[h]
	}
	return folds, Aggregate(tests, tot), Aggregate(refs, tot)
}

package intake

import (
	"strings"
	"testing"
)

func floorVid(name string, floor *float64) SweepVideo {
	return SweepVideo{Name: name, Cache: &YOLOCache{DetectFloor: floor}}
}

func TestApplyFloorsDropsConfigsBelowAHighFloorCache(t *testing.T) {
	ref := SweepParams{Fuse: DefaultFuse, Dedup: DefaultTrackDedup} // MinScore 0.25
	cfgs := SweepGrid{MinScore: []float64{0.1, 0.15, 0.2, 0.25, 0.3}}.Configs(ref)
	low, high := 0.0, 0.25
	vids := []SweepVideo{floorVid("fresh", &low), floorVid("stale", &high)}
	kept, warns, err := ApplyFloors(vids, cfgs)
	if err != nil {
		t.Fatal(err)
	}
	if kept[0] != ref {
		t.Fatalf("reference must stay first: %+v", kept[0])
	}
	for _, c := range kept {
		if c.Fuse.MinScore < 0.25 {
			t.Fatalf("config below the 0.25 floor kept: %+v", c.Fuse)
		}
	}
	if len(kept) != 2 { // ref (0.25) + 0.3
		t.Fatalf("kept %d configs, want 2", len(kept))
	}
	if len(warns) != 2 || !strings.Contains(warns[0], "stale") || !strings.Contains(warns[0], "0.25") {
		t.Fatalf("warnings: %q", warns)
	}

	// All floors at or below the lowest grid value: nothing dropped, no warning.
	if kept, warns, err := ApplyFloors([]SweepVideo{floorVid("a", &low), floorVid("b", &low)}, cfgs); err != nil || len(kept) != len(cfgs) || len(warns) != 0 {
		t.Fatalf("low floors: %d/%d kept, %q, %v", len(kept), len(cfgs), warns, err)
	}

	// Old dump without a recorded floor: kept, but warned about.
	if kept, warns, err := ApplyFloors([]SweepVideo{floorVid("old", nil), floorVid("b", &low)}, cfgs); err != nil || len(kept) != len(cfgs) || len(warns) != 1 || !strings.Contains(warns[0], "old") {
		t.Fatalf("unrecorded floor: %d kept, %q, %v", len(kept), warns, err)
	}

	// A floor above the reference makes the comparison meaningless.
	hot := 0.4
	if _, _, err := ApplyFloors([]SweepVideo{floorVid("hot", &hot)}, cfgs); err == nil {
		t.Fatal("floor above the reference MinScore must be an error")
	}
}

func met(gt, pred, matched int) *Metrics {
	return &Metrics{GTItems: gt, Predicted: pred, Matched: matched}
}

func agg(t *testing.T, ms ...*Metrics) []*Metrics { t.Helper(); return ms }

func TestSelectRecallUnderLimits(t *testing.T) {
	ref := SweepParams{Fuse: DefaultFuse, Dedup: DefaultTrackDedup}
	loose := ref
	loose.Fuse.MinScore = 0.1
	mid := ref
	mid.Fuse.MinScore = 0.2
	cfgs := []SweepParams{ref, loose, mid}
	dur := []float64{60, 60}
	res := [][]*Metrics{
		agg(t, met(10, 4, 2), met(10, 4, 2)),   // 4/8 matched, P 0.5
		agg(t, met(10, 40, 6), met(10, 40, 6)), // most matches but P 0.15 and 34 FP/min
		agg(t, met(10, 10, 4), met(10, 10, 3)), // 7 matched, P 0.35, 6.5 FP/min
	}
	all := []bool{true, true}
	o := Objective{MinPrecision: 0.24, MaxFPPerMin: 7}
	if i := Select(cfgs, res, dur, all, o, ref); i != 2 {
		t.Fatalf("recall under limits: got %d, want 2", i)
	}
	o.MaxFPPerMin = 6 // mid now breaks the FP budget
	if i := Select(cfgs, res, dur, all, o, ref); i != 0 {
		t.Fatalf("FP budget: got %d, want 0", i)
	}
	// Nothing feasible: best F1 wins (mid: 14/40 vs ref 8/28 vs loose 24/100).
	o = Objective{MinPrecision: 0.9}
	if i := Select(cfgs, res, dur, all, o, ref); i != 2 {
		t.Fatalf("infeasible fallback: got %d, want 2", i)
	}
}

func TestSelectTiesGoToFewerPredictionsThenReference(t *testing.T) {
	ref := SweepParams{Fuse: DefaultFuse, Dedup: DefaultTrackDedup}
	far, near, lean := ref, ref, ref
	far.Fuse.MinScore, far.Fuse.LinkIoU = 0.5, 0.1
	near.Fuse.LinkMaxGapF = 3
	lean.Fuse.MinFrames = 4
	cfgs := []SweepParams{far, near, lean}
	dur := []float64{60}
	all := []bool{true}
	o := Objective{MinPrecision: 0.2}
	res := [][]*Metrics{{met(10, 8, 3)}, {met(10, 8, 3)}, {met(10, 9, 3)}}
	if i := Select(cfgs, res, dur, all, o, ref); i != 1 {
		t.Fatalf("tie: got %d, want the config nearest the reference (1)", i)
	}
	res[2] = []*Metrics{met(10, 6, 3)}
	if i := Select(cfgs, res, dur, all, o, ref); i != 2 {
		t.Fatalf("tie on matches: got %d, want fewer predictions (2)", i)
	}
	res[2] = []*Metrics{met(10, 20, 4)} // most matches, F1 8/30
	res[0] = []*Metrics{met(10, 6, 3)}  // F1 6/16
	if i := Select(cfgs, res, dur, all, o, ref); i != 2 {
		t.Fatalf("recall mode: got %d, want 2", i)
	}
	o.Mode = "f1"
	if i := Select(cfgs, res, dur, all, o, ref); i != 0 {
		t.Fatalf("f1 mode: got %d, want 0", i)
	}
}

func TestLOVONeverScoresOnTheTrainingVideos(t *testing.T) {
	ref := SweepParams{Fuse: DefaultFuse, Dedup: DefaultTrackDedup}
	alt := ref
	alt.Fuse.MinScore = 0.15
	cfgs := []SweepParams{ref, alt}
	names := []string{"a", "b", "c"}
	dur := []float64{60, 60, 60}
	// alt is great on a and b, useless on c; ref is flat.
	res := [][]*Metrics{
		{met(5, 2, 1), met(5, 2, 1), met(5, 2, 1)},
		{met(5, 3, 3), met(5, 3, 3), met(5, 6, 0)},
	}
	o := Objective{MinPrecision: 0.24, MaxFPPerMin: 6}
	folds, chosen, refAgg := LOVO(names, cfgs, res, dur, o, ref, 0)
	if len(folds) != 3 {
		t.Fatalf("folds %d", len(folds))
	}
	// Holding out a: train on b,c -> alt 3/9 (P .33) beats ref 2/4; test on a = 3.
	// Holding out c: train on a,b -> alt; test on c = 0 matched, 6 predicted.
	if folds[0].Chosen != alt || folds[0].Test.Matched != 3 || folds[2].Chosen != alt || folds[2].Test.Matched != 0 {
		t.Fatalf("folds %+v", folds)
	}
	if chosen.Matched != 6 || chosen.Predicted != 12 || chosen.GTItems != 15 {
		t.Fatalf("chosen aggregate %+v", chosen)
	}
	if refAgg.Matched != 3 || refAgg.Predicted != 6 {
		t.Fatalf("reference aggregate %+v", refAgg)
	}
	if F1(chosen) != 0.444 {
		t.Fatalf("F1 %v", F1(chosen))
	}
}

func TestSweepGridKeepsBaseFirstAndUnique(t *testing.T) {
	ref := SweepParams{Fuse: DefaultFuse, Dedup: DefaultTrackDedup}
	g := SweepGrid{MinScore: []float64{0.2, 0.25}, MinFrames: []int{2, 3}}
	cs := g.Configs(ref)
	if cs[0] != ref || len(cs) != 4 {
		t.Fatalf("configs %d: %+v", len(cs), cs)
	}
	seen := map[SweepParams]bool{}
	for _, c := range cs {
		if seen[c] {
			t.Fatalf("duplicate %+v", c)
		}
		seen[c] = true
	}
}

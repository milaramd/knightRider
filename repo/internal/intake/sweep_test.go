package intake

import "testing"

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

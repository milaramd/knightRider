package intake

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

func frameTimes(n int, fps float64) []float64 {
	t := make([]float64, n)
	for i := range t {
		t[i] = float64(i) / fps
	}
	return t
}

func TestFusePersistenceAndVote(t *testing.T) {
	n := 20
	parts := map[int][]infer.PartSeg{}
	geom := make([]FrameGeom, n)
	path := make([]View, n)
	for i := 0; i < n; i++ {
		parts[i] = leftFlank
		geom[i] = AnalyzeFrame(leftFlank)
		path[i] = ViewLeft
	}
	dets := []infer.Detection{
		// Track 7: a scratch on the front door, seen in 3 frames.
		{Frame: 4, BBox: []float64{0.40, 0.45, 0.05, 0.05}, Class: "scratch", Score: 0.6, TrackID: 7},
		{Frame: 5, BBox: []float64{0.41, 0.45, 0.05, 0.05}, Class: "scratch", Score: 0.7, TrackID: 7},
		{Frame: 6, BBox: []float64{0.42, 0.45, 0.05, 0.05}, Class: "scratch", Score: 0.5, TrackID: 7},
		// Track 8: one-frame flicker (reflection) -> dropped by persistence.
		{Frame: 9, BBox: []float64{0.60, 0.45, 0.05, 0.05}, Class: "dent", Score: 0.5, TrackID: 8},
		// Untracked pair linked by IoU -> kept.
		{Frame: 12, BBox: []float64{0.58, 0.45, 0.06, 0.06}, Class: "dent", Score: 0.5},
		{Frame: 13, BBox: []float64{0.585, 0.45, 0.06, 0.06}, Class: "dent", Score: 0.55},
		// Below MinScore -> ignored.
		{Frame: 14, BBox: []float64{0.1, 0.1, 0.05, 0.05}, Class: "crack", Score: 0.1},
	}
	cs := Fuse(FuseInput{Detections: dets, Parts: parts, Geom: geom, Path: path, FrameT: frameTimes(n, 4)}, DefaultFuse)
	if len(cs) != 2 {
		t.Fatalf("want 2 candidates, got %d: %+v", len(cs), cs)
	}
	a, b := cs[0], cs[1]
	if a.Part != "DOOR_FRONT" || a.Side != schema.Left || a.Type != schema.Scratch || a.NFrames != 3 || a.TStart != 1 || a.TEnd != 1.5 {
		t.Errorf("track 7: %+v", a)
	}
	if b.Part != "DOOR_REAR" || b.Type != schema.Dent || b.NFrames != 2 {
		t.Errorf("linked: %+v", b)
	}
	if c := a.Confidence(); c <= 0 || c > 0.95 {
		t.Errorf("confidence %v", c)
	}
}

func TestDedupAndGroups(t *testing.T) {
	cs := []Candidate{
		{Track: 1, Part: "BUMPER_REAR", Side: schema.Right, Type: schema.Dent, Score: 0.7, NFrames: 4, TStart: 22, TEnd: 24, BestT: 23},
		{Track: 2, Part: "BUMPER_REAR", Side: schema.Right, Type: schema.Dent, Score: 0.5, NFrames: 2, TStart: 25, TEnd: 26, BestT: 25}, // id switch, gap 1 s
		{Track: 3, Part: "BUMPER_REAR", Side: schema.Right, Type: schema.Crack, Score: 0.6, NFrames: 3, TStart: 23, TEnd: 25, BestT: 24},
		{Track: 4, Part: "QUARTER_REAR", Side: schema.Right, Type: schema.Dent, Score: 0.5, NFrames: 3, TStart: 25.5, TEnd: 27, BestT: 26},
		{Track: 5, Part: "BUMPER_FRONT", Side: schema.Left, Type: schema.Scratch, Score: 0.5, NFrames: 3, TStart: 2, TEnd: 3, BestT: 2, Embedding: []float32{1, 0, 0}},
		// Same front-left scratch seen again at the end of the walk: merged by embedding.
		{Track: 6, Part: "BUMPER_FRONT", Side: schema.Left, Type: schema.Scratch, Score: 0.6, NFrames: 3, TStart: 55, TEnd: 56, BestT: 55, Embedding: []float32{0.95, 0.1, 0}},
		// Different spot on the same part/side, visually different: kept apart.
		{Track: 7, Part: "BUMPER_FRONT", Side: schema.Left, Type: schema.Scratch, Score: 0.6, NFrames: 3, TStart: 40, TEnd: 41, BestT: 40, Embedding: []float32{0, 1, 0}},
	}
	out := Dedup(cs, DefaultDedup)
	if len(out) != 5 {
		t.Fatalf("want 5 damages, got %d: %+v", len(out), out)
	}
	if out[0].Part != "BUMPER_FRONT" || out[0].TStart != 2 || out[0].TEnd != 56 {
		t.Errorf("embedding merge: %+v", out[0])
	}
	var dent Candidate
	for _, c := range out {
		if c.Part == "BUMPER_REAR" && c.Type == schema.Dent {
			dent = c
		}
	}
	if dent.TStart != 22 || dent.TEnd != 26 || dent.NFrames != 6 {
		t.Errorf("time merge: %+v", dent)
	}
	g := GroupIDs(out, DefaultDedup.GroupGapS)
	grouped := 0
	for i, c := range out {
		if c.Side == schema.Right {
			if g[i] == nil || *g[i] != "G1" {
				t.Errorf("rear-right incident not grouped: %+v %v", c, g[i])
			}
			grouped++
		} else if g[i] != nil {
			t.Errorf("unexpected group on %+v", c)
		}
	}
	if grouped != 3 {
		t.Errorf("grouped %d", grouped)
	}
	cap := DefaultDedup
	cap.MaxDamages = 2
	if len(Dedup(cs, cap)) != 2 {
		t.Error("cap")
	}
}

func gtPath(name string) string { return filepath.Join("..", "..", "testdata", "l5", name+".gt.json") }

// A prediction built from the GT itself must score 100%; mirrored sides must
// score 0 recall but full part/time hits (side accuracy 0).
func TestEvaluateOnGT(t *testing.T) {
	for _, v := range []string{"angel", "bea", "elisenda", "jordi", "sergi"} {
		gt, err := LoadGT(gtPath(v))
		if err != nil {
			t.Fatal(err)
		}
		pred := schema.NewIntake(v, gt.Video)
		mir := schema.NewIntake(v, gt.Video)
		for i, it := range gt.Items {
			side := it.Side
			if side == schema.Both {
				side = schema.Left
			}
			d := schema.Damage{N: i + 1, Part: it.Part, Side: side, Status: schema.Pending, TStartS: it.TRanges[0][0], TEndS: it.TRanges[0][1]}
			pred.Damages = append(pred.Damages, d)
			switch side {
			case schema.Left:
				d.Side = schema.Right
			case schema.Right:
				d.Side = schema.Left
			}
			mir.Damages = append(mir.Damages, d)
		}
		m, _ := Evaluate(gt, pred)
		if m.Recall != 1 || m.Precision != 1 || m.SideAccuracy != 1 || m.FPPerMin != 0 {
			t.Errorf("%s self: %+v", v, m)
		}
		mm, _ := Evaluate(gt, mir)
		if mm.PartTimeMatched != len(gt.Items) {
			t.Errorf("%s mirrored part/time: %+v", v, mm)
		}
	}
	// Duplicates hurt precision, REJECTED is ignored, time tolerance is ±2 s.
	gt, _ := LoadGT(gtPath("angel"))
	pred := schema.NewIntake("angel", "angel.mp4")
	pred.Damages = []schema.Damage{
		{Part: "BUMPER_FRONT", Side: schema.Left, TStartS: 14.5, TEndS: 15, Status: schema.Pending}, // 1.5 s after [10,13]: ok
		{Part: "BUMPER_FRONT", Side: schema.Left, TStartS: 11, TEndS: 12, Status: schema.Pending},   // duplicate
		{Part: "BUMPER_REAR", Side: schema.Right, TStartS: 2, TEndS: 3, Status: schema.Pending},     // wrong time
		{Part: "BUMPER_REAR", Side: schema.Right, TStartS: 26, TEndS: 26, Status: schema.Rejected},  // rejected
	}
	m, _ := Evaluate(gt, pred)
	if m.Matched != 1 || m.Predicted != 3 || m.Precision != 0.333 || m.Recall != 0.5 {
		t.Errorf("angel mixed: %+v", m)
	}
}

func TestCompare(t *testing.T) {
	ci := schema.NewIntake("in", "in.mp4")
	co := schema.NewIntake("out", "out.mp4")
	ci.Damages = []schema.Damage{
		{N: 1, Part: "BUMPER_REAR", Side: schema.Right, Type: schema.Dent, Status: schema.Confirmed},
		{N: 2, Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch, Status: schema.Confirmed},
		{N: 3, Part: "MIRROR", Side: schema.Left, Type: schema.Scratch, Status: schema.Rejected},
	}
	co.Damages = []schema.Damage{
		{N: 1, Part: "BUMPER_REAR", Side: schema.Right, Type: schema.Dent, Status: schema.Pending},
		{N: 2, Part: "DOOR_REAR", Side: schema.Right, Type: schema.Dent, Status: schema.Pending},
	}
	r, err := NewComparer().Compare(context.Background(), ci, co)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Existing) != 1 || len(r.New) != 1 || len(r.NotSeen) != 1 {
		t.Fatalf("%+v", r)
	}
	if *r.Existing[0].CheckinN != 1 || r.New[0].Part != "DOOR_REAR" || r.NotSeen[0].Part != "DOOR_FRONT" {
		t.Fatalf("%+v", r)
	}
	// With embeddings, a visually different damage on the same part is "new".
	if s := PairScore(ci.Damages[0], co.Damages[0], 0.1, true); s >= 0.7 {
		t.Errorf("low cosine should not strongly match: %v", s)
	}
	if s := PairScore(ci.Damages[0], co.Damages[1], 1, true); s != 0 {
		t.Errorf("different side/part must not match: %v", s)
	}
}

func TestViewLabelsAndEval(t *testing.T) {
	labels, err := LoadViewLabels(filepath.Join("..", "..", "testdata", "l5", "views.labels.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(labels) != 5 {
		t.Fatalf("videos: %d", len(labels))
	}
	// Labels must agree with the GT sides: every sided GT item's time range
	// falls on a view of that flank (or a face view for bumpers/lights).
	for vid, runs := range labels {
		gt, err := LoadGT(gtPath(vid[:len(vid)-4]))
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range gt.Items {
			if it.Side != schema.Left && it.Side != schema.Right {
				continue
			}
			ok := false
			for _, r := range it.TRanges {
				for tt := r[0]; tt <= r[1]; tt += 0.5 {
					if v, found := labelAt(runs, tt); found && (viewSide(v) == it.Side || viewSide(v) == schema.Center) {
						ok = true
					}
				}
			}
			if !ok {
				t.Errorf("%s #%d %s %s: no matching labelled view", vid, it.NTxt, it.Part, it.Side)
			}
		}
	}
	// Perfect prediction scores 1; mirrored prediction swaps every flank sample.
	runs := labels["sergi.mp4"]
	var good, bad schema.Walk
	for _, r := range runs {
		good.Sectors = append(good.Sectors, schema.Sector{View: r.View.String(), TStart: r.T0, TEnd: r.T1 - 0.25})
		bad.Sectors = append(bad.Sectors, schema.Sector{View: mirror(r.View).String(), TStart: r.T0, TEnd: r.T1 - 0.25})
	}
	if m := EvaluateViews("sergi.mp4", runs, good); m.Exact != 1 || m.FlankSide != 1 {
		t.Errorf("perfect: %+v", m)
	}
	if m := EvaluateViews("sergi.mp4", runs, bad); m.FlankSwaps != 1 || m.FlankSide != 0 {
		t.Errorf("mirrored: %+v", m)
	}
}

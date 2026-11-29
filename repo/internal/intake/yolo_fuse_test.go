package intake

import (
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
		path[i] = LeftV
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
	cs := []TrackCandidate{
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
	out := DedupTracks(cs, DefaultTrackDedup)
	if len(out) != 5 {
		t.Fatalf("want 5 damages, got %d: %+v", len(out), out)
	}
	if out[0].Part != "BUMPER_FRONT" || out[0].TStart != 2 || out[0].TEnd != 56 {
		t.Errorf("embedding merge: %+v", out[0])
	}
	var dent TrackCandidate
	for _, c := range out {
		if c.Part == "BUMPER_REAR" && c.Type == schema.Dent {
			dent = c
		}
	}
	if dent.TStart != 22 || dent.TEnd != 26 || dent.NFrames != 6 {
		t.Errorf("time merge: %+v", dent)
	}
	g := GroupIDs(out, DefaultTrackDedup.GroupGapS)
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
	cap := DefaultTrackDedup
	cap.MaxDamages = 2
	if len(DedupTracks(cs, cap)) != 2 {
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

func TestReplayPathKeyedByBackend(t *testing.T) {
	t.Setenv("RODI_HACK26_URL", "")
	p := NewYOLOProposer("http://worker")
	p.ReplayDir = "r"
	if got := p.replayPath("/v/car1.mp4"); got != filepath.Join("r", "car1.l5b.4fps.json") {
		t.Errorf("worker path %s", got)
	}
	t.Setenv("RODI_HACK26_URL", "http://hack26")
	t.Setenv("RODI_HACK26_CAPS", "damage")
	p = NewYOLOProposer("http://worker")
	p.ReplayDir = "r"
	if got := p.replayPath("/v/car1.mp4"); got != filepath.Join("r", "car1.l5b.4fps.hack26.json") {
		t.Errorf("hack26 path %s", got)
	}
}

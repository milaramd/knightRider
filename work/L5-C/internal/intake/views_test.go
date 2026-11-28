package intake

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

var sampleVideos = []string{"angel", "bea", "elisenda", "jordi", "sergi"}

// TestViewsOnSampleVideos runs the classical sector mapping on the cached
// worker cues of RODI's 5 videos (testdata/l5/cues, produced by
// `python -m rodi_worker.frames`) and scores it against the hand labels.
// Floors are set just under the measured values so regressions show up.
func TestViewsOnSampleVideos(t *testing.T) {
	var sideFrames, sideOK, flips int
	for _, v := range sampleVideos {
		c, err := LoadCues(filepath.Join("../../testdata/l5/cues", v+".cues.json"))
		if err != nil {
			t.Fatal(err)
		}
		l, err := LoadViewLabels(filepath.Join("../../testdata/l5", v+".views.json"))
		if err != nil {
			t.Fatal(err)
		}
		tr := InferViews(c, DefaultViewParams())
		m := EvaluateViews(l, tr)
		b, _ := json.Marshal(m)
		t.Logf("%s", b)
		gt, err := LoadGT(filepath.Join("../../testdata/l5", v+".gt.json"))
		if err != nil {
			t.Fatal(err)
		}
		ic := CheckItemSides(gt, tr)
		b, _ = json.Marshal(ic)
		t.Logf("  items: %s", b)
		t.Logf("  sectors: %v", tr.Sectors)
		if m.DirectionPred != m.DirectionGT {
			t.Errorf("%s: direction %s, want %s", v, m.DirectionPred, m.DirectionGT)
		}
		sideFrames += m.SideFrames
		sideOK += int(m.SideAccuracy*float64(m.SideFrames) + 0.5)
		flips += m.SideFlips
	}
	acc := float64(sideOK) / float64(sideFrames)
	t.Logf("ALL: side accuracy %d/%d = %.3f, flips %d (measured 2026-11-28: 149/179 = 0.832, 0 flips)", sideOK, sideFrames, acc, flips)
	if acc < 0.80 {
		t.Errorf("side accuracy %.3f < 0.80 floor", acc)
	}
	if flips > 0 {
		t.Errorf("%d seconds labelled with the OPPOSITE flank; must be 0", flips)
	}
}

package intake

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

func TestYOLOCacheReplayMatchesFuseAndFilters(t *testing.T) {
	n := 20
	var parts []infer.PartSeg
	views := make([]View, n)
	for i := 0; i < n; i++ {
		for _, p := range leftFlank {
			p.Frame = i
			parts = append(parts, p)
		}
		views[i] = LeftV
	}
	dets := []infer.Detection{
		{Frame: 4, BBox: []float64{0.40, 0.45, 0.05, 0.05}, Class: "scratch", Score: 0.6},
		{Frame: 5, BBox: []float64{0.41, 0.45, 0.05, 0.05}, Class: "scratch", Score: 0.7},
		{Frame: 12, BBox: []float64{0.58, 0.45, 0.02, 0.02}, Class: "dent", Score: 0.3},
		{Frame: 13, BBox: []float64{0.585, 0.45, 0.02, 0.02}, Class: "dent", Score: 0.3},
	}
	c := &YOLOCache{Schema: yoloCacheSchema, Video: "x.mp4", FPS: 4, FrameT: frameTimes(n, 4), Views: views,
		Response: &infer.DamageResponse{Detections: dets, Parts: parts}}
	p := filepath.Join(t.TempDir(), "x.l5cache.json")
	b, _ := json.Marshal(c)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadYOLOCache(p)
	if err != nil {
		t.Fatal(err)
	}
	z, err := schema.Zones()
	if err != nil {
		t.Fatal(err)
	}
	in := c.FuseInput()
	ds := c.Damages(z, in, DefaultFuse, DefaultTrackDedup)
	if len(ds) != 2 || ds[0].Part != "DOOR_FRONT" || ds[0].Side != schema.Left || ds[0].Status != schema.Pending || ds[0].Source != "AI" {
		t.Fatalf("defaults: %+v", ds)
	}
	// Memoised Locate gives the same candidates as the plain path.
	plain := Fuse(NewFuseInput(c.Response, c.FrameT, c.Views), DefaultFuse)
	memo := Fuse(in, DefaultFuse)
	if len(plain) != len(memo) || plain[0].Part != memo[0].Part || plain[1].Side != memo[1].Side {
		t.Fatalf("memo differs: %+v vs %+v", plain, memo)
	}
	fp := DefaultFuse
	fp.MinBoxArea = 0.001 // the 0.02x0.02 dent boxes (0.0004) go
	if ds := c.Damages(z, in, fp, DefaultTrackDedup); len(ds) != 1 {
		t.Fatalf("min box area: %+v", ds)
	}
	dp := DefaultTrackDedup
	dp.MaxDamages = 1
	if ds := c.Damages(z, in, DefaultFuse, dp); len(ds) != 1 || ds[0].Part != "DOOR_FRONT" {
		t.Fatalf("max damages keeps the most confident: %+v", ds)
	}
}

package tread

import (
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func TestClassifyBriefThresholds(t *testing.T) {
	// Values from the brief's slide 8 plus the boundaries.
	cases := map[float64]schema.TreadStatus{
		1.2: schema.Illegal, 1.59: schema.Illegal, 1.6: schema.Change, 2.2: schema.Change,
		2.99: schema.Change, 3.0: schema.Plan, 4.0: schema.Plan, 4.01: schema.OK, 8: schema.OK,
	}
	for mm, want := range cases {
		if got := Classify(mm); got != want {
			t.Errorf("Classify(%v)=%s want %s", mm, got, want)
		}
	}
}

func TestFinalize(t *testing.T) {
	r := schema.NewTreadResult("x")
	r.InnerMM, r.CenterMM, r.OuterMM = schema.Ptr(2.74), schema.Ptr(3.1), nil
	Finalize(r)
	if *r.MinMM != 2.7 || *r.Status != schema.Change || *r.MeanMM != 2.9 {
		t.Fatalf("got min=%v mean=%v status=%v", *r.MinMM, *r.MeanMM, *r.Status)
	}
}

func TestZoneFromFilename(t *testing.T) {
	cases := map[string]schema.Zone{
		"tyre07_inner.jpg": schema.ZoneInner, "t7-int.JPG": schema.ZoneInner,
		"t7_c.jpg": schema.ZoneCenter, "t7_centre.png": schema.ZoneCenter,
		"t7_3.jpg": schema.ZoneOuter, "IMG_0412.jpg": "", "photo.jpg": "",
	}
	for name, want := range cases {
		if got := ZoneFromFilename(name); got != want {
			t.Errorf("%s: got %q want %q", name, got, want)
		}
	}
	if g := GroupKey("tyre07_inner.jpg"); g != "tyre07" {
		t.Errorf("GroupKey=%q", g)
	}
}

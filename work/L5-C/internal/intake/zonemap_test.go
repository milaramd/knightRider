package intake

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func TestZoneFromTapCases(t *testing.T) {
	b, err := os.ReadFile("../../testdata/l5/tapzone_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []struct {
			View       string
			X, Y       float64
			Part, Side string
		}
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Cases {
		v, ok := ParseView(c.View)
		if !ok {
			t.Fatalf("bad view %s", c.View)
		}
		z := ZoneFromTap(v, c.X, c.Y)
		if z.Part != c.Part || string(z.Side) != c.Side {
			t.Errorf("%s (%.2f,%.2f) = %s/%s, want %s/%s", c.View, c.X, c.Y, z.Part, z.Side, c.Part, c.Side)
		}
	}
}

// The side of a flank tap must equal the view's side for every tap position:
// that is the one thing the tap flow must never get wrong.
func TestZoneFromTapSideNeverFlips(t *testing.T) {
	for v := View(0); v < NViews; v++ {
		for x := 0.0; x <= 1; x += 0.05 {
			for y := 0.0; y <= 1; y += 0.05 {
				z := ZoneFromTap(v, x, y)
				if vs := v.Side(); vs != schema.Center && z.Side != vs && z.Side != schema.Center {
					t.Fatalf("%s (%.2f,%.2f): side %s", v, x, y, z.Side)
				}
			}
		}
	}
}

func TestZoneFromDiagram(t *testing.T) {
	z, err := schema.Zones()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		x, y       float64
		part, side string
	}{
		{0.22, 0.02, "BUMPER_FRONT", "LEFT"},
		{0.96, 0.6, "DOOR_REAR", "RIGHT"},
		{0.5, 0.52, "ROOF", "CENTER"},
		{0.8, 0.97, "BUMPER_REAR", "RIGHT"},
	} {
		got := ZoneFromDiagram(z, c.x, c.y)
		if got.Part != c.part || string(got.Side) != c.side {
			t.Errorf("(%.2f,%.2f) = %+v, want %s/%s", c.x, c.y, got, c.part, c.side)
		}
	}
}

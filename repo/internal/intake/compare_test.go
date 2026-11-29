package intake

import (
	"context"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

// The same-type bonus must not push the match score past 1 (the UI showed
// "coincidencia 110 %").
func TestCompareMatchScoreClamped(t *testing.T) {
	z, _ := schema.Zones()
	g := GeoComparer{MaxDist: 0.15}
	x := dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Confirmed)
	s, ok := g.match(z, x, x)
	if !ok || s != 1 {
		t.Errorf("identical damage: score %v ok %v, want 1", s, ok)
	}
	ci, co := schema.NewIntake("ci", "in.mp4"), schema.NewIntake("co", "out.mp4")
	ci.Damages = []schema.Damage{x}
	co.Damages = []schema.Damage{x}
	c, err := NewComparer().Compare(context.Background(), ci, co)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range c.Existing {
		if it.MatchScore == nil || *it.MatchScore < 0 || *it.MatchScore > 1 {
			t.Errorf("match score %v outside [0,1]", it.MatchScore)
		}
	}
}

// A proposal rejected at check-in that the analysis finds again at check-out
// (same car, same video) is not "Posible daño nuevo": it is existing, marked
// checkin_status REJECTED. Unmatched rejected proposals stay out of not_seen,
// a real check-in damage wins over a rejected one at the same spot, and an
// exact rejected match beats a weak proximity match with a real damage.
func TestCompareRejectedCheckin(t *testing.T) {
	ci, co := schema.NewIntake("ci", "in.mp4"), schema.NewIntake("co", "out.mp4")
	ci.Damages = []schema.Damage{
		dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Rejected),
		dmg(2, "ROOF", schema.Center, 20, schema.Rejected),
		dmg(3, "TAILGATE", schema.Center, 21, schema.Confirmed),
		dmg(4, "TAILGATE", schema.Center, 21, schema.Rejected),
		dmg(5, "BUMPER_REAR", schema.Center, 22, schema.Rejected),
		dmg(6, "ROOF", schema.Center, 30, schema.Confirmed),
	}
	co.Damages = []schema.Damage{
		dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Pending),
		dmg(2, "TAILGATE", schema.Center, 21, schema.Pending),
		dmg(3, "MIRROR", schema.Left, 10, schema.Pending),
		dmg(4, "BUMPER_REAR", schema.Center, 22, schema.Pending),
	}
	c, err := NewComparer().Compare(context.Background(), ci, co)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.New) != 1 || c.New[0].Part != "MIRROR" {
		t.Errorf("new %+v, want only the mirror", c.New)
	}
	if len(c.NotSeen) != 1 || c.NotSeen[0].Part != "ROOF" {
		t.Errorf("not_seen %+v, want only the roof (rejected proposals are not damage)", c.NotSeen)
	}
	got := map[string]schema.DamageStatus{}
	for _, it := range c.Existing {
		got[it.Part] = it.CheckinStatus
	}
	if len(c.Existing) != 3 || got["DOOR_FRONT"] != schema.Rejected || got["TAILGATE"] != "" || got["BUMPER_REAR"] != schema.Rejected {
		t.Errorf("existing %+v, want door + bumper (rejected at check-in) and tailgate (real)", c.Existing)
	}
}

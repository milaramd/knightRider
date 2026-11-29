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
// and a real check-in damage wins over a rejected one at the same spot.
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

func at(d schema.Damage, ty schema.DamageType, x, y float64) schema.Damage {
	d.Type, d.Diagram = ty, &schema.DiagramPoint{X: x, Y: y}
	return d
}

// A rejected proposal means nothing was there: a real damage elsewhere on the
// same panel, or of another type at the same spot, stays "Posible daño nuevo".
func TestCompareRejectedCheckinFarStaysNew(t *testing.T) {
	ci, co := schema.NewIntake("ci", "in.mp4"), schema.NewIntake("co", "out.mp4")
	ci.Damages = []schema.Damage{
		at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Rejected), schema.Scratch, 0.10, 0.40),
		at(dmg(2, "HOOD", schema.Center, 2, schema.Rejected), schema.Scratch, 0.50, 0.10),
	}
	co.Damages = []schema.Damage{
		at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Confirmed), schema.Dent, 0.30, 0.60),
		at(dmg(2, "HOOD", schema.Center, 2, schema.Pending), schema.Dent, 0.50, 0.10),
	}
	c, err := NewComparer().Compare(context.Background(), ci, co)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.New) != 2 || len(c.Existing) != 0 || len(c.NotSeen) != 0 {
		t.Errorf("new %d existing %+v not_seen %d, want 2 new", len(c.New), c.Existing, len(c.NotSeen))
	}
}

// A rejected proposal never takes a check-out damage from a real check-in
// damage on the same panel: the real one keeps its match, and the other
// check-out damage is new unless it sits right on the rejected proposal.
func TestCompareRejectedCheckinCannotSteal(t *testing.T) {
	run := func(second schema.Damage) *schema.Compare {
		ci, co := schema.NewIntake("ci", "in.mp4"), schema.NewIntake("co", "out.mp4")
		ci.Damages = []schema.Damage{
			at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Confirmed), schema.Dent, 0.10, 0.40),
			at(dmg(2, "DOOR_FRONT", schema.Left, 9, schema.Rejected), schema.Dent, 0.12, 0.42),
		}
		co.Damages = []schema.Damage{
			at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Pending), schema.Dent, 0.11, 0.41),
			second,
		}
		c, err := NewComparer().Compare(context.Background(), ci, co)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// Far from both: the real damage keeps the close one, the far one is new.
	c := run(at(dmg(2, "DOOR_FRONT", schema.Left, 12, schema.Pending), schema.Dent, 0.35, 0.65))
	if len(c.Existing) != 1 || *c.Existing[0].CheckinN != 1 || c.Existing[0].CheckinStatus != "" || *c.Existing[0].CheckoutN != 1 {
		t.Errorf("existing %+v, want only real #1 <-> check-out #1", c.Existing)
	}
	if len(c.New) != 1 || *c.New[0].CheckoutN != 2 || len(c.NotSeen) != 0 {
		t.Errorf("new %+v not_seen %+v, want check-out #2 new", c.New, c.NotSeen)
	}
	// Right on the rejected proposal: it goes to existing, marked REJECTED,
	// and the real damage still keeps its own match.
	c = run(at(dmg(2, "DOOR_FRONT", schema.Left, 9, schema.Pending), schema.Dent, 0.12, 0.42))
	if len(c.New) != 0 || len(c.Existing) != 2 || len(c.NotSeen) != 0 {
		t.Fatalf("new %+v existing %+v not_seen %+v, want 2 existing", c.New, c.Existing, c.NotSeen)
	}
	for _, it := range c.Existing {
		wantRej := *it.CheckinN == 2
		if (it.CheckinStatus == schema.Rejected) != wantRej || *it.CheckinN != *it.CheckoutN {
			t.Errorf("existing item %+v: real #1 must pair with #1, rejected #2 with #2", it)
		}
	}
}

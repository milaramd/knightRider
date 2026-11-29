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

// A proposal rejected at check-in never takes part in the matching: a
// check-out damage like it stays "Posible daño nuevo", annotated with
// similar_rejected. Rejected proposals never show in existing or not_seen,
// and a real check-in damage matches as usual.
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
	sim := map[string]int{}
	for _, it := range c.New {
		sim[it.Part] = 0
		if it.SimilarRejected != nil {
			sim[it.Part] = it.SimilarRejected.CheckinN
		}
	}
	if len(c.New) != 3 || sim["DOOR_FRONT"] != 1 || sim["BUMPER_REAR"] != 5 || sim["MIRROR"] != 0 {
		t.Errorf("new %+v, want door (like #1), bumper (like #5) and mirror (no hint)", c.New)
	}
	if len(c.NotSeen) != 1 || c.NotSeen[0].Part != "ROOF" || *c.NotSeen[0].CheckinN != 6 {
		t.Errorf("not_seen %+v, want only the real roof #6 (rejected proposals are not damage)", c.NotSeen)
	}
	if len(c.Existing) != 1 || c.Existing[0].Part != "TAILGATE" || *c.Existing[0].CheckinN != 3 {
		t.Errorf("existing %+v, want only the real tailgate #3", c.Existing)
	}
}

func at(d schema.Damage, ty schema.DamageType, x, y float64) schema.Damage {
	d.Type, d.Diagram = ty, &schema.DiagramPoint{X: x, Y: y}
	return d
}

func ai(d schema.Damage, ty schema.DamageType) schema.Damage {
	d.Type, d.Source = ty, "AI"
	return d
}

// Review scenarios: a rejected check-in proposal must never hide a real
// check-out damage.
func TestCompareRejectedNeverHidesNew(t *testing.T) {
	rejected := ai(dmg(7, "DOOR_FRONT", schema.Left, 8, schema.Rejected), schema.Scratch) // part anchor, no diagram point
	cases := []struct {
		name    string
		co      schema.Damage
		similar bool
	}{
		// A: same panel, AI proposal at check-out (both on the part anchor, distance 0).
		{"same panel AI", ai(dmg(1, "DOOR_FRONT", schema.Left, 9, schema.Pending), schema.Scratch), true},
		// B: confirmed by a human at check-out, tapped 0.10 away on the door.
		{"human confirmed", at(dmg(1, "DOOR_FRONT", schema.Left, 9, schema.Confirmed), schema.Scratch, 0.04, 0.32), true},
		// C: neighbouring panels whose anchors sit under MaxDist from the door.
		{"mirror", ai(dmg(1, "MIRROR", schema.Left, 9, schema.Pending), schema.Scratch), false},
		{"side window", ai(dmg(1, "SIDE_WINDOW", schema.Left, 9, schema.Pending), schema.Scratch), false},
		{"sill", ai(dmg(1, "SILL", schema.Left, 9, schema.Pending), schema.Scratch), false},
		// Same panel, another type or the other side: no hint.
		{"other type", ai(dmg(1, "DOOR_FRONT", schema.Left, 9, schema.Pending), schema.Dent), false},
		{"other side", ai(dmg(1, "DOOR_FRONT", schema.Right, 9, schema.Pending), schema.Scratch), false},
	}
	for _, tc := range cases {
		ci, co := schema.NewIntake("ci", "in.mp4"), schema.NewIntake("co", "out.mp4")
		ci.Damages = []schema.Damage{rejected}
		co.Damages = []schema.Damage{tc.co}
		c, err := NewComparer().Compare(context.Background(), ci, co)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.New) != 1 || len(c.Existing) != 0 || len(c.NotSeen) != 0 {
			t.Errorf("%s: new %+v existing %+v not_seen %+v, want 1 new", tc.name, c.New, c.Existing, c.NotSeen)
			continue
		}
		s := c.New[0].SimilarRejected
		if tc.similar && (s == nil || s.CheckinN != 7 || s.Part != "DOOR_FRONT" || s.Type != schema.Scratch) {
			t.Errorf("%s: similar_rejected %+v, want check-in #7 DOOR_FRONT SCRATCH", tc.name, s)
		}
		if !tc.similar && s != nil {
			t.Errorf("%s: similar_rejected %+v, want none", tc.name, s)
		}
	}
}

// With several similar rejected proposals the closest one on the diagram is
// named.
func TestCompareSimilarRejectedClosest(t *testing.T) {
	ci, co := schema.NewIntake("ci", "in.mp4"), schema.NewIntake("co", "out.mp4")
	ci.Damages = []schema.Damage{
		at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Rejected), schema.Scratch, 0.04, 0.30),
		at(dmg(2, "DOOR_FRONT", schema.Left, 9, schema.Rejected), schema.Scratch, 0.04, 0.45),
	}
	co.Damages = []schema.Damage{at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Pending), schema.Scratch, 0.04, 0.44)}
	c, err := NewComparer().Compare(context.Background(), ci, co)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.New) != 1 || c.New[0].SimilarRejected == nil || c.New[0].SimilarRejected.CheckinN != 2 {
		t.Errorf("new %+v, want a hint at the closer check-in #2", c.New)
	}
}

// A real damage of another type next to a rejected proposal stays new, with
// no hint.
func TestCompareRejectedCheckinOtherTypeNoHint(t *testing.T) {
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
	for _, it := range c.New {
		if it.SimilarRejected != nil {
			t.Errorf("new %+v: want no similar_rejected (type differs)", it)
		}
	}
}

// A real check-in damage keeps its match next to a rejected proposal; a
// second check-out damage on the rejected spot stays new, with the hint.
func TestCompareRejectedCheckinCannotSteal(t *testing.T) {
	ci, co := schema.NewIntake("ci", "in.mp4"), schema.NewIntake("co", "out.mp4")
	ci.Damages = []schema.Damage{
		at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Confirmed), schema.Dent, 0.10, 0.40),
		at(dmg(2, "DOOR_FRONT", schema.Left, 9, schema.Rejected), schema.Dent, 0.12, 0.42),
	}
	co.Damages = []schema.Damage{
		at(dmg(1, "DOOR_FRONT", schema.Left, 8, schema.Pending), schema.Dent, 0.11, 0.41),
		at(dmg(2, "DOOR_FRONT", schema.Left, 9, schema.Pending), schema.Dent, 0.12, 0.42),
	}
	c, err := NewComparer().Compare(context.Background(), ci, co)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Existing) != 1 || *c.Existing[0].CheckinN != 1 || *c.Existing[0].CheckoutN != 1 || len(c.NotSeen) != 0 {
		t.Errorf("existing %+v not_seen %+v, want only real #1 <-> check-out #1", c.Existing, c.NotSeen)
	}
	if len(c.New) != 1 || *c.New[0].CheckoutN != 2 || c.New[0].SimilarRejected == nil || c.New[0].SimilarRejected.CheckinN != 2 {
		t.Errorf("new %+v, want check-out #2 new, like rejected #2", c.New)
	}
}

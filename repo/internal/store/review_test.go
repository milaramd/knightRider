package store

import (
	"context"
	"os"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func testPG(t *testing.T) *PG {
	t.Helper()
	dsn := os.Getenv("RODI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("RODI_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pg, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Pool.Close)
	if err := pg.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return pg
}

// Integration test: the review's edits (position, label, photo, diagram,
// group) and the damage video are stored and read back.
func TestReviewEditsRoundTrip(t *testing.T) {
	pg := testPG(t)
	ctx := context.Background()
	in, err := pg.CreateInspection(ctx, NewInspection{Plate: "review test"})
	if err != nil {
		t.Fatal(err)
	}
	ai, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch,
		Source: "AI", Evidence: &schema.Evidence{FrameTS: 2, OverviewPath: "f.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	man, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "HOOD", Side: schema.Center, Type: schema.Dent,
		Source: "MANUAL", Status: schema.Confirmed, Confidence: 1,
		Evidence: &schema.Evidence{MediaURL: "/api/v1/blobs/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := pg.GetDamage(ctx, in.ID, man)
	if err != nil {
		t.Fatal(err)
	}
	if d.N != 2 || d.Source != "MANUAL" || d.Status != schema.Confirmed || d.Evidence == nil || d.Evidence.MediaURL != "/api/v1/blobs/a.jpg" {
		t.Errorf("manual damage: %+v", d)
	}

	part, side, pos, label, url, g := "FENDER_FRONT", schema.Right, "lower", "Aleta delantera dcha.", "/api/v1/blobs/b.jpg", "G1"
	if err := pg.PatchDamage(ctx, in.ID, ai, DamagePatch{Part: &part, Side: &side, Position: &pos, ZoneLabelES: &label,
		Evidence: &EvidencePatch{MediaURL: &url}, Diagram: &schema.DiagramPoint{X: .8, Y: .3}, GroupID: &g}); err != nil {
		t.Fatal(err)
	}
	d, err = pg.GetDamage(ctx, in.ID, ai)
	if err != nil {
		t.Fatal(err)
	}
	if d.Part != part || d.Side != side || d.Position == nil || *d.Position != pos || d.ZoneLabelES != label ||
		d.Evidence == nil || d.Evidence.MediaURL != url || d.Evidence.OverviewPath != "f.jpg" ||
		d.Diagram == nil || d.Diagram.X != .8 || d.GroupID == nil || *d.GroupID != "G1" || d.Status != schema.Pending {
		t.Errorf("patched: %+v %+v", d, d.Evidence)
	}
	// "" clears the group and the position; nil fields stay.
	empty := ""
	if err := pg.PatchDamage(ctx, in.ID, ai, DamagePatch{GroupID: &empty, Position: &empty}); err != nil {
		t.Fatal(err)
	}
	if d, _ = pg.GetDamage(ctx, in.ID, ai); d.GroupID != nil || d.Position != nil || d.Part != part {
		t.Errorf("cleared: %+v", d)
	}
	if _, err := pg.GetDamage(ctx, in.ID, "00000000-0000-0000-0000-000000000000"); err != ErrNotFound {
		t.Errorf("unknown damage: %v", err)
	}

	if err := pg.SetDamageVideo(ctx, in.ID, &schema.DamageVideo{MediaURL: "/api/v1/blobs/v.mp4", Name: "v.mp4"}); err != nil {
		t.Fatal(err)
	}
	agg, err := pg.GetAggregate(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if agg.DamageVideo == nil || agg.DamageVideo.MediaURL != "/api/v1/blobs/v.mp4" || len(agg.Damages) != 2 {
		t.Errorf("aggregate: %+v %d", agg.DamageVideo, len(agg.Damages))
	}
	if err := pg.SetDamageVideo(ctx, in.ID, nil); err != nil {
		t.Fatal(err)
	}
	if agg, _ = pg.GetAggregate(ctx, in.ID); agg.DamageVideo != nil {
		t.Error("damage video not removed")
	}
}

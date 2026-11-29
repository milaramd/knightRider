package store

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Integration test: RODI_TEST_DATABASE_URL=postgres://... go test ./internal/store
func TestResultsRoundTrip(t *testing.T) {
	dsn := os.Getenv("RODI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("RODI_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pg, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Pool.Close()
	if err := pg.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	in, err := pg.CreateInspection(ctx, NewInspection{Plate: "results test"})
	if err != nil {
		t.Fatal(err)
	}

	// Tyres: AUTO stored, MANUAL wins, later AUTO does not overwrite it.
	w := 205
	auto := schema.NewTyreResult(2, "x", "AUTO")
	auto.WidthMM = &w
	if err := pg.UpsertTyre(ctx, in.ID, schema.FL, auto, "AUTO"); err != nil {
		t.Fatal(err)
	}
	w2 := 225
	man := schema.NewTyreResult(1, "x", "MANUAL")
	man.WidthMM = &w2
	if err := pg.UpsertTyre(ctx, in.ID, schema.FL, man, "MANUAL"); err != nil {
		t.Fatal(err)
	}
	if err := pg.UpsertTyre(ctx, in.ID, schema.FL, auto, "AUTO"); err != nil {
		t.Fatal(err)
	}

	// Tread with an UNKNOWN status (column allows NULL only).
	tr := schema.NewTreadResult("x")
	v, st := 6.04, schema.Unknown
	tr.InnerMM, tr.Status = &v, &st
	if err := pg.UpsertTread(ctx, in.ID, schema.RR, tr, "AUTO"); err != nil {
		t.Fatal(err)
	}

	// Damages: sequential numbers, evidence and diagram round-trip, patch, AI replace.
	pos := "upper"
	d1, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "DOOR_FRONT", Side: schema.Left, Position: &pos,
		Type: schema.Scratch, Confidence: 0.7, Source: "AI", TStartS: 3.5, TEndS: 4,
		Evidence: &schema.Evidence{FrameTS: 3.6, OverviewPath: "x_frames/f.jpg", BBox: []float64{.1, .2, .3, .4}},
		Diagram:  &schema.DiagramPoint{X: .2, Y: .5}, ZoneLabelES: "Puerta delantera izq."})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "BUMPER_FRONT", Side: schema.Center, Type: schema.Dent, Source: "AI"})
	if err != nil {
		t.Fatal(err)
	}
	conf := schema.Confirmed
	if err := pg.PatchDamage(ctx, in.ID, d1, DamagePatch{Status: &conf}); err != nil {
		t.Fatal(err)
	}
	if err := pg.PatchDamage(ctx, in.ID, "00000000-0000-0000-0000-000000000000", DamagePatch{Status: &conf}); err != ErrNotFound {
		t.Fatalf("unknown damage: %v", err)
	}
	if err := pg.DeleteAIDamages(ctx, in.ID); err != nil { // drops d2 (PENDING), keeps d1 (CONFIRMED)
		t.Fatal(err)
	}

	agg, err := pg.GetAggregate(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ty schema.TyreResult
	_ = json.Unmarshal(agg.Tyres[schema.FL], &ty)
	if ty.WidthMM == nil || *ty.WidthMM != 225 || agg.TyreSource[schema.FL] != "MANUAL" {
		t.Errorf("manual tyre overwritten: %v %s", ty.WidthMM, agg.TyreSource[schema.FL])
	}
	if _, ok := agg.Tread[schema.RR]; !ok {
		t.Error("tread not stored")
	}
	if len(agg.Damages) != 1 {
		t.Fatalf("damages %d, want 1 (d2 %s replaced)", len(agg.Damages), d2)
	}
	var d schema.Damage
	if err := json.Unmarshal(agg.Damages[0], &d); err != nil {
		t.Fatal(err)
	}
	if d.ID != d1 || d.N != 1 || d.Status != schema.Confirmed || d.Side != schema.Left || d.TStartS != 3.5 ||
		d.Evidence == nil || d.Evidence.OverviewPath != "x_frames/f.jpg" || d.Diagram == nil || d.Diagram.X != .2 ||
		d.ZoneLabelES != "Puerta delantera izq." || d.Position == nil || *d.Position != "upper" {
		t.Errorf("damage round-trip: %+v", d)
	}
}

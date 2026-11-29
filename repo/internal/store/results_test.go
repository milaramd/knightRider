package store

import (
	"context"
	"encoding/json"
	"os"
	"strings"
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
	auto.WidthMM, auto.OK = &w, true
	wrote := func(ok bool, err error) bool {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !wrote(pg.UpsertTyre(ctx, in.ID, schema.FL, auto, "AUTO")) {
		t.Error("first AUTO not written")
	}
	w2 := 225
	man := schema.NewTyreResult(1, "x", "MANUAL")
	man.WidthMM, man.OK = &w2, true
	if !wrote(pg.UpsertTyre(ctx, in.ID, schema.FL, man, "MANUAL")) {
		t.Error("MANUAL not written")
	}
	if wrote(pg.UpsertTyre(ctx, in.ID, schema.FL, auto, "AUTO")) {
		t.Error("AUTO reported written over MANUAL")
	}
	// A failed AUTO read is stored when nothing better exists, never over a good one.
	bad := schema.NewTyreResult(2, "x", "AUTO")
	if !wrote(pg.UpsertTyre(ctx, in.ID, schema.FR, bad, "AUTO")) {
		t.Error("failed read not stored on an empty wheel")
	}
	if !wrote(pg.UpsertTyre(ctx, in.ID, schema.FR, auto, "AUTO")) {
		t.Error("good read did not replace a failed one")
	}
	if wrote(pg.UpsertTyre(ctx, in.ID, schema.FR, bad, "AUTO")) {
		t.Error("failed read overwrote a good one")
	}

	// Tread with an UNKNOWN status (column allows NULL only).
	tr := schema.NewTreadResult("x")
	v, st := 6.04, schema.Unknown
	tr.InnerMM, tr.Status, tr.OK = &v, &st, true
	if !wrote(pg.UpsertTread(ctx, in.ID, schema.RR, tr, "AUTO")) {
		t.Error("tread not written")
	}
	noZone := schema.NewTreadResult("x")
	noZone.OK = true
	if wrote(pg.UpsertTread(ctx, in.ID, schema.RR, noZone, "AUTO")) {
		t.Error("tread without a measured zone overwrote a good one")
	}

	// Damages: sequential numbers, evidence and diagram round-trip, patch, AI replace.
	pos := "upper"
	d1, _, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "DOOR_FRONT", Side: schema.Left, Position: &pos,
		Type: schema.Scratch, Confidence: 0.7, Source: "AI", TStartS: 3.5, TEndS: 4,
		Evidence: &schema.Evidence{FrameTS: 3.6, OverviewPath: "x_frames/f.jpg", BBox: []float64{.1, .2, .3, .4}},
		Diagram:  &schema.DiagramPoint{X: .2, Y: .5}, ZoneLabelES: "Puerta delantera izq."})
	if err != nil {
		t.Fatal(err)
	}
	d2, _, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "BUMPER_FRONT", Side: schema.Center, Type: schema.Dent, Source: "AI"})
	if err != nil {
		t.Fatal(err)
	}
	d3, _, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "HOOD", Side: schema.Center, Type: schema.Dent, Source: "AI", TStartS: 10, TEndS: 11})
	if err != nil {
		t.Fatal(err)
	}
	conf, rej := schema.Confirmed, schema.Rejected
	if err := pg.PatchDamage(ctx, in.ID, d1, DamagePatch{Status: &conf}); err != nil {
		t.Fatal(err)
	}
	if err := pg.PatchDamage(ctx, in.ID, d3, DamagePatch{Status: &rej}); err != nil {
		t.Fatal(err)
	}
	if err := pg.PatchDamage(ctx, in.ID, "00000000-0000-0000-0000-000000000000", DamagePatch{Status: &conf}); err != ErrNotFound {
		t.Fatalf("unknown damage: %v", err)
	}
	// Re-analysis: drops d2 (PENDING); the same scratch 1.5 s later and the
	// rejected hood dent are not proposed again; a new detection is.
	ids, err := pg.ReplaceAIDamages(ctx, in.ID, []schema.Damage{
		{Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch, Status: schema.Pending, Source: "AI", TStartS: 5.5, TEndS: 6},
		{Part: "HOOD", Side: schema.Center, Type: schema.Dent, Status: schema.Pending, Source: "AI", TStartS: 9, TEndS: 9.5},
		{Part: "BUMPER_REAR", Side: schema.Center, Type: schema.Dent, Status: schema.Pending, Source: "AI", TStartS: 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 || ids[0] != "" || ids[1] != "" || ids[2] == "" {
		t.Fatalf("replace ids %q", ids)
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
	if len(agg.Damages) != 3 {
		t.Fatalf("damages %d, want 3 (d1, d3, new; d2 %s replaced)", len(agg.Damages), d2)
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

// Integration test: a later job of the same kind for the same wheel supersedes.
func TestHasNewerJob(t *testing.T) {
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
	in, err := pg.CreateInspection(ctx, NewInspection{Plate: "newer job test"})
	if err != nil {
		t.Fatal(err)
	}
	job := func(wheel string, state string) int64 {
		t.Helper()
		m, err := pg.AddMedia(ctx, nil, Media{InspectionID: in.ID, Kind: "SIDEWALL", WheelPos: &wheel,
			SHA256: strings.Repeat("a", 64), Ext: "jpg"})
		if err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := pg.Pool.QueryRow(ctx, `INSERT INTO jobs (kind, inspection_id, payload, state)
			VALUES ('l2.sidewall', $1, jsonb_build_object('media_id', $2::text), $3) RETURNING id`,
			in.ID, m.ID, state).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	fl := "FL"
	first := job("FL", "running")
	job("FR", "queued")
	if newer, err := pg.HasNewerJob(ctx, in.ID, "l2.sidewall", first, &fl); err != nil || newer {
		t.Fatalf("other wheel counted as newer: %v %v", newer, err)
	}
	job("FL", "failed")
	if newer, _ := pg.HasNewerJob(ctx, in.ID, "l2.sidewall", first, &fl); newer {
		t.Error("failed job counted as newer")
	}
	job("FL", "queued")
	if newer, _ := pg.HasNewerJob(ctx, in.ID, "l2.sidewall", first, &fl); !newer {
		t.Error("queued job on the same wheel not seen")
	}
	if newer, _ := pg.HasNewerJob(ctx, in.ID, "l3.tread", first, &fl); newer {
		t.Error("other kind counted as newer")
	}
}

package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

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
	ai, _, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch,
		Source: "AI", Evidence: &schema.Evidence{FrameTS: 2, OverviewPath: "f.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	man, _, err := pg.AddDamage(ctx, in.ID, schema.Damage{Part: "HOOD", Side: schema.Center, Type: schema.Dent,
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

// Integration test: a hand-added damage POSTed twice with the same client_id
// is stored once, and every review write moves review_at past the frozen
// INTAKE's time.
func TestAddDamageClientIDAndReviewAt(t *testing.T) {
	pg := testPG(t)
	ctx := context.Background()
	in, err := pg.CreateInspection(ctx, NewInspection{Plate: "client id test"})
	if err != nil {
		t.Fatal(err)
	}
	d := schema.Damage{Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Dent, Source: "MANUAL",
		Status: schema.Confirmed, ClientID: "k-1"}
	id1, created1, err := pg.AddDamage(ctx, in.ID, d)
	if err != nil || !created1 {
		t.Fatalf("first: %v %v", created1, err)
	}
	id2, created2, err := pg.AddDamage(ctx, in.ID, d)
	if err != nil || created2 || id2 != id1 {
		t.Fatalf("retry: %s %v %v, want %s not created", id2, created2, err, id1)
	}
	// The same key on another inspection is another damage.
	other, err := pg.CreateInspection(ctx, NewInspection{Plate: "client id test 2"})
	if err != nil {
		t.Fatal(err)
	}
	if id3, created3, err := pg.AddDamage(ctx, other.ID, d); err != nil || !created3 || id3 == id1 {
		t.Errorf("other inspection: %s %v %v", id3, created3, err)
	}
	agg, err := pg.GetAggregate(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(agg.Damages) != 1 || agg.ReviewAt == nil || agg.IntakeAt != nil {
		t.Fatalf("aggregate: %d damages, review_at %v, intake_at %v", len(agg.Damages), agg.ReviewAt, agg.IntakeAt)
	}
	got, _ := pg.GetDamage(ctx, in.ID, id1)
	if got.ClientID != "k-1" {
		t.Errorf("client_id not read back: %+v", got)
	}

	if _, err := pg.SaveReport(ctx, in.ID, "INTAKE", map[string]any{"schema": "rodi.intake.v1"}); err != nil {
		t.Fatal(err)
	}
	agg, _ = pg.GetAggregate(ctx, in.ID)
	if agg.IntakeAt == nil || agg.IntakeAt.Before(*agg.ReviewAt) {
		t.Fatalf("frozen after the review: intake_at %v review_at %v", agg.IntakeAt, agg.ReviewAt)
	}
	rej := schema.Rejected
	if err := pg.PatchDamage(ctx, in.ID, id1, DamagePatch{Status: &rej}); err != nil {
		t.Fatal(err)
	}
	agg, _ = pg.GetAggregate(ctx, in.ID)
	if !agg.IntakeAt.Before(*agg.ReviewAt) {
		t.Errorf("an edit after freezing must move review_at past it: intake_at %v review_at %v", agg.IntakeAt, agg.ReviewAt)
	}
}

// Integration test: a check-out points at a check-in of the same car, the
// vehicle lookup lists both with their counts, and storing COMPARE ends it.
func TestCheckoutLookup(t *testing.T) {
	pg := testPG(t)
	ctx := context.Background()
	plate := "co " + time.Now().Format("150405.000000")
	ci, err := pg.CreateInspection(ctx, NewInspection{Plate: plate})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pg.AddDamage(ctx, ci.ID, schema.Damage{Part: "ROOF", Source: "MANUAL", Status: schema.Confirmed}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SaveReport(ctx, ci.ID, "ANALYSIS", map[string]any{"x": 1}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []NewInspection{
		{Plate: plate, Kind: "CHECKOUT"},
		{Plate: plate, Kind: "CHECKOUT", CheckinID: schema.Ptr("00000000-0000-0000-0000-000000000000")},
		{Plate: plate, Kind: "CHECKIN", CheckinID: &ci.ID},
	} {
		if _, err := pg.CreateInspection(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v, want ErrInvalid", bad, err)
		}
	}
	co, err := pg.CreateInspection(ctx, NewInspection{Kind: "CHECKOUT", CheckinID: &ci.ID}) // plate from the check-in
	if err != nil {
		t.Fatal(err)
	}
	if co.Plate != NormalizePlate(plate) || co.Kind != "CHECKOUT" || co.CheckinID == nil || *co.CheckinID != ci.ID {
		t.Errorf("check-out: %+v", co)
	}
	if _, err := pg.CreateInspection(ctx, NewInspection{Plate: plate, Kind: "CHECKOUT", CheckinID: &co.ID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("check-out of a check-out: %v", err)
	}
	rows, err := pg.ListVehicleInspections(ctx, " "+plate+" ")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != co.ID || rows[1].ID != ci.ID {
		t.Fatalf("rows %+v", rows)
	}
	if r := rows[1]; r.Kind != "CHECKIN" || !r.HasAnalysis || r.HasIntake || r.Damages.Total != 1 || r.Damages.Confirmed != 1 {
		t.Errorf("check-in row %+v", r)
	}
	if _, err := pg.SaveReport(ctx, co.ID, "COMPARE", map[string]any{"schema": "rodi.compare.v1"}); err != nil {
		t.Fatal(err)
	}
	rows, _ = pg.ListVehicleInspections(ctx, plate)
	if rows[0].Status != "DONE" || !rows[0].HasCompare || rows[0].FinishedAt == nil {
		t.Errorf("check-out after compare: %+v", rows[0])
	}
	if none, err := pg.ListVehicleInspections(ctx, "no such plate"); err != nil || len(none) != 0 {
		t.Errorf("unknown plate: %v %v", none, err)
	}
}

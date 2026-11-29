package store

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

// Integration test: RODI_TEST_DATABASE_URL=postgres://... go test ./internal/store
func TestAggregateSourcesAndReportVersions(t *testing.T) {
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
	in, err := pg.CreateInspection(ctx, NewInspection{Plate: "l4 test"})
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Pool.Exec(ctx, `DELETE FROM inspections WHERE id=$1`, in.ID)
	if len(in.PublicToken) != 26 {
		t.Errorf("token %q", in.PublicToken)
	}
	// UpsertTread belongs to L3; insert the row directly.
	if _, err := pg.Pool.Exec(ctx, `INSERT INTO tread_readings (inspection_id, wheel_pos, min_mm, source, result)
		VALUES ($1,'RL',2.7,'GAUGE','{"center_mm":2.7}')`, in.ID); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		v, err := pg.SaveReport(ctx, in.ID, "CUSTOMER", map[string]int{"n": i})
		if err != nil || v != i {
			t.Fatalf("save %d: v=%d err=%v", i, v, err)
		}
	}
	agg, err := pg.GetAggregate(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if agg.TreadSource["RL"] != "GAUGE" {
		t.Errorf("tread source %v", agg.TreadSource)
	}
	var latest map[string]int
	_ = json.Unmarshal(agg.Reports["CUSTOMER"], &latest)
	if latest["n"] != 2 {
		t.Errorf("latest report %s", agg.Reports["CUSTOMER"])
	}
	list, err := pg.ListReports(ctx, 500)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, x := range list {
		if x.InspectionID == in.ID {
			found++
			if x.Version != 2 || x.Plate != "L4 TEST" || x.PublicToken != in.PublicToken {
				t.Errorf("list row %+v", x)
			}
		}
	}
	if found != 1 {
		t.Errorf("inspection listed %d times, want 1 (latest version only)", found)
	}
	byTok, err := pg.InspectionByToken(ctx, in.PublicToken)
	if err != nil || byTok.ID != in.ID {
		t.Errorf("by token: %v %v", byTok, err)
	}
}

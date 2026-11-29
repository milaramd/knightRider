package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// Integration test (RODI_TEST_DATABASE_URL): the L4 wear history finds the
// same plate's latest earlier visit whose frozen CUSTOMER report has tread values.
func TestPreviousCustomerReport(t *testing.T) {
	pg := testPG(t)
	ctx := context.Background()
	plate := "L4H " + time.Now().Format("150405.000")
	now := time.Now().UTC()
	mk := func(p string, daysAgo int, reports ...string) string {
		t.Helper()
		in, err := pg.CreateInspection(ctx, NewInspection{Plate: p})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pg.Pool.Exec(context.Background(), `DELETE FROM inspections WHERE id=$1`, in.ID) })
		if _, err := pg.Pool.Exec(ctx, `UPDATE inspections SET started_at = $2 WHERE id = $1`, in.ID, now.AddDate(0, 0, -daysAgo)); err != nil {
			t.Fatal(err)
		}
		for _, r := range reports {
			if _, err := pg.SaveReport(ctx, in.ID, "CUSTOMER", json.RawMessage(r)); err != nil {
				t.Fatal(err)
			}
		}
		return in.ID
	}
	withTread := func(mm float64, n int) string {
		b, _ := json.Marshal(map[string]any{"n": n, "wheels": map[string]any{"FL": map[string]any{"min_mm": mm}, "FR": map[string]any{"min_mm": nil}}})
		return string(b)
	}
	noTread := `{"wheels":{"FL":{"min_mm":null},"RR":{"min_mm":null}}}`
	cur := mk(plate, 0)
	before := now.AddDate(0, 0, -14)

	if p, err := pg.PreviousCustomerReport(ctx, plate, cur, before); err != nil || p != nil {
		t.Fatalf("no earlier visit: %+v %v", p, err)
	}
	old := mk(plate, 200, withTread(6.1, 1), withTread(5.9, 2)) // two versions: the latest counts
	mk(plate, 300, withTread(7.5, 1))                           // older still
	mk(plate, 100, noTread)                                     // finalized without tread values: skipped
	mk(plate, 120)                                              // never finalized: skipped
	mk(plate, 5, withTread(5.0, 1))                             // same stay (after `before`): skipped
	mk("OTHER "+plate, 50, withTread(4.0, 1))                   // other car

	p, err := pg.PreviousCustomerReport(ctx, "  "+plate+" ", cur, before)
	if err != nil || p == nil {
		t.Fatalf("lookup: %+v %v", p, err)
	}
	var got struct {
		N int `json:"n"`
	}
	_ = json.Unmarshal(p.Data, &got)
	if p.InspectionID != old || got.N != 2 {
		t.Fatalf("got %s v%d, want %s v2", p.InspectionID, got.N, old)
	}
	if d := now.Sub(p.StartedAt).Hours() / 24; d < 199 || d > 201 {
		t.Errorf("started_at %v", p.StartedAt)
	}
	// The current inspection itself is never its own previous visit.
	if p, _ := pg.PreviousCustomerReport(ctx, plate, old, now); p == nil || p.InspectionID == old {
		t.Errorf("exclude: %+v", p)
	}
}

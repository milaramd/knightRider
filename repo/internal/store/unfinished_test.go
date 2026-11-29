package store

import (
	"context"
	"errors"
	"os"
	"testing"
)

// Integration test: RODI_TEST_DATABASE_URL=postgres://... go test ./internal/store
func TestUnfinishedAndDismiss(t *testing.T) {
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
	open, err := pg.CreateInspection(ctx, NewInspection{Plate: "unf open", CreatedBy: "  Ana "})
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Pool.Exec(ctx, `DELETE FROM inspections WHERE id=$1`, open.ID)
	done, err := pg.CreateInspection(ctx, NewInspection{Plate: "unf done"})
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Pool.Exec(ctx, `DELETE FROM inspections WHERE id=$1`, done.ID)
	if _, err := pg.SaveReport(ctx, done.ID, "CUSTOMER", map[string]any{"n": 1}); err != nil {
		t.Fatal(err)
	}

	listed := func() map[string]UnfinishedInspection {
		rows, err := pg.ListUnfinished(ctx, 1000)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]UnfinishedInspection{}
		for _, x := range rows {
			m[x.ID] = x
		}
		return m
	}
	m := listed()
	if x, ok := m[open.ID]; !ok || x.CreatedBy == nil || *x.CreatedBy != "Ana" || x.Plate != "UNF OPEN" || x.MediaCount != 0 {
		t.Errorf("open row: %+v (listed %v)", x, ok)
	}
	if _, ok := m[done.ID]; ok {
		t.Errorf("finalized inspection listed as unfinished")
	}
	var st string
	_ = pg.Pool.QueryRow(ctx, `SELECT status FROM inspections WHERE id=$1`, done.ID).Scan(&st)
	if st != "DONE" {
		t.Errorf("finalized status %q, want DONE", st)
	}

	if err := pg.DismissInspection(ctx, open.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := listed()[open.ID]; ok {
		t.Errorf("dismissed inspection still listed")
	}
	if err := pg.DismissInspection(ctx, open.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("dismiss twice: %v, want ErrNotFound", err)
	}
	if err := pg.DismissInspection(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Errorf("dismiss bad id: %v, want ErrNotFound", err)
	}
}

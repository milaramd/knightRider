package jobs

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/marcel/rodi-vision/internal/store"
)

// Integration test: RODI_TEST_DATABASE_URL=postgres://... go test ./internal/jobs
func TestQueueClaimFailComplete(t *testing.T) {
	dsn := os.Getenv("RODI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("RODI_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pg, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Pool.Close()
	if err := pg.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	q := &PGQueue{Pool: pg.Pool}
	kind := Kind("test.kind")
	cleanup(ctx, pg.Pool, kind)
	defer cleanup(ctx, pg.Pool, kind)

	id, err := q.Enqueue(ctx, nil, kind, "", map[string]int{"n": 1})
	if err != nil {
		t.Fatal(err)
	}
	j, err := q.Claim(ctx, []Kind{kind}, "t")
	if err != nil || j == nil || j.ID != id || j.Attempt != 1 {
		t.Fatalf("claim: %+v %v", j, err)
	}
	if j2, _ := q.Claim(ctx, []Kind{kind}, "t"); j2 != nil {
		t.Fatal("job claimed twice")
	}
	if err := q.Fail(ctx, j, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	var state string
	_ = pg.Pool.QueryRow(ctx, `SELECT state FROM jobs WHERE id=$1`, id).Scan(&state)
	if state != "queued" {
		t.Fatalf("after first failure state=%s, want queued (retry)", state)
	}
	_, _ = pg.Pool.Exec(ctx, `UPDATE jobs SET run_after=now() WHERE id=$1`, id)
	j, _ = q.Claim(ctx, []Kind{kind}, "t")
	if j == nil || j.Attempt != 2 {
		t.Fatalf("reclaim: %+v", j)
	}
	if err := q.Complete(ctx, j.ID, map[string]bool{"ok": true}); err != nil {
		t.Fatal(err)
	}
	_ = pg.Pool.QueryRow(ctx, `SELECT state FROM jobs WHERE id=$1`, id).Scan(&state)
	if state != "done" {
		t.Fatalf("state=%s", state)
	}
}

func cleanup(ctx context.Context, p *pgxpool.Pool, k Kind) {
	_, _ = p.Exec(ctx, `DELETE FROM jobs WHERE kind=$1`, string(k))
}

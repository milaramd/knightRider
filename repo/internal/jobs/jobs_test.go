package jobs

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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

// Integration test: a Permanent error fails the job at once; RequeueRunning
// recovers a job a restart left 'running'.
func TestQueuePermanentAndRequeue(t *testing.T) {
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
	kind := Kind("test.permanent")
	cleanup(ctx, pg.Pool, kind)
	defer cleanup(ctx, pg.Pool, kind)

	id, _ := q.Enqueue(ctx, nil, kind, "", nil)
	j, _ := q.Claim(ctx, []Kind{kind}, "t")
	if j == nil || j.ID != id {
		t.Fatalf("claim: %+v", j)
	}
	if err := q.Fail(ctx, j, Permanent(errors.New("bad payload"))); err != nil {
		t.Fatal(err)
	}
	var state string
	_ = pg.Pool.QueryRow(ctx, `SELECT state FROM jobs WHERE id=$1`, id).Scan(&state)
	if state != "failed" {
		t.Fatalf("permanent failure state=%s, want failed", state)
	}

	id, _ = q.Enqueue(ctx, nil, kind, "", nil)
	if j, _ = q.Claim(ctx, []Kind{kind}, "t"); j == nil || j.ID != id {
		t.Fatalf("claim: %+v", j)
	}
	if n, err := q.RequeueRunning(ctx); err != nil || n < 1 {
		t.Fatalf("requeue: %d %v", n, err)
	}
	if j, _ = q.Claim(ctx, []Kind{kind}, "t"); j == nil || j.ID != id || j.Attempt != 2 {
		t.Fatalf("reclaim after requeue: %+v", j)
	}
}

func TestPermanent(t *testing.T) {
	base := errors.New("x")
	if !IsPermanent(Permanent(base)) || !errors.Is(Permanent(base), base) {
		t.Error("Permanent does not wrap")
	}
	if IsPermanent(base) || Permanent(nil) != nil {
		t.Error("plain error reported permanent")
	}
}

// fakeQ hands out one job and records how it ended.
type fakeQ struct {
	job    *Job
	failed error
	done   chan struct{}
}

func (q *fakeQ) Enqueue(context.Context, pgx.Tx, Kind, string, any) (int64, error) { return 0, nil }
func (q *fakeQ) Claim(context.Context, []Kind, string) (*Job, error) {
	j := q.job
	q.job = nil
	return j, nil
}
func (q *fakeQ) Complete(context.Context, int64, any) error { close(q.done); return nil }
func (q *fakeQ) Fail(_ context.Context, _ *Job, cause error) error {
	q.failed = cause
	close(q.done)
	return nil
}

func TestRunnerTimeout(t *testing.T) {
	q := &fakeQ{job: &Job{ID: 1, Kind: "k"}, done: make(chan struct{})}
	r := &Runner{Q: q, Timeout: 20 * time.Millisecond, Poll: time.Millisecond, Handlers: map[Kind]Handler{
		"k": func(ctx context.Context, _ *Job) (any, error) {
			<-ctx.Done() // a hung worker call
			return nil, ctx.Err()
		}}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	select {
	case <-q.done:
	case <-ctx.Done():
		t.Fatal("handler not timed out")
	}
	if !errors.Is(q.failed, context.DeadlineExceeded) {
		t.Errorf("failed with %v", q.failed)
	}
}

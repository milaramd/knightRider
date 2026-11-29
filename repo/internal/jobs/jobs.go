// Package jobs is a minimal Postgres job queue (FOR UPDATE SKIP LOCKED) run
// in-process by rodi-api. Decision (ARCHITECTURE.md §4): ~150 lines of our
// own instead of River for the weekend — one fewer dependency/migration set,
// same semantics we need (transactional enqueue, retries with backoff).
// River (riverqueue.com) is the upgrade path if we need a UI/periodic jobs.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Kind string

const (
	KindMediaProbe  Kind = "media.probe"   // ffprobe, thumbnails, transcode webm->mp4
	KindL2Sidewall  Kind = "l2.sidewall"   // worker /ocr/sidewall + Go grammar
	KindL3Tread     Kind = "l3.tread"      // worker /tread/measure + calibration
	KindL5Frames    Kind = "l5.frames"     // keyframes + viewpoint/side
	KindL5Damage    Kind = "l5.damage"     // worker /damage/detect or VLM
	KindL4Report    Kind = "l4.report"     // rules + HTML/PDF
	KindL5IntakePDF Kind = "l5.intake_pdf" // intake sheet HTML/PDF
	KindL5Compare   Kind = "l5.compare"
	defaultMaxTries      = 3
)

type Job struct {
	ID           int64
	Kind         Kind
	InspectionID *string
	Payload      json.RawMessage
	Attempt      int
	MaxAttempts  int
}

type Queue interface {
	Enqueue(ctx context.Context, tx pgx.Tx, kind Kind, inspectionID string, payload any) (int64, error)
	Claim(ctx context.Context, kinds []Kind, worker string) (*Job, error) // nil,nil when empty
	Complete(ctx context.Context, id int64, result any) error
	Fail(ctx context.Context, j *Job, cause error) error
}

type PGQueue struct{ Pool *pgxpool.Pool }

func (q *PGQueue) Enqueue(ctx context.Context, tx pgx.Tx, kind Kind, inspectionID string, payload any) (int64, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	const sql = `INSERT INTO jobs (kind, inspection_id, payload, max_attempts)
	             VALUES ($1, NULLIF($2,'')::uuid, $3, $4) RETURNING id`
	var id int64
	if tx != nil {
		err = tx.QueryRow(ctx, sql, kind, inspectionID, b, defaultMaxTries).Scan(&id)
	} else {
		err = q.Pool.QueryRow(ctx, sql, kind, inspectionID, b, defaultMaxTries).Scan(&id)
	}
	return id, err
}

func (q *PGQueue) Claim(ctx context.Context, kinds []Kind, worker string) (*Job, error) {
	ks := make([]string, len(kinds))
	for i, k := range kinds {
		ks[i] = string(k)
	}
	row := q.Pool.QueryRow(ctx, `
		UPDATE jobs SET state='running', attempt=attempt+1, started_at=now(), locked_by=$2
		WHERE id = (
			SELECT id FROM jobs
			WHERE state='queued' AND run_after <= now() AND kind = ANY($1)
			ORDER BY priority DESC, id
			FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id, kind, inspection_id::text, payload, attempt, max_attempts`, ks, worker)
	var j Job
	err := row.Scan(&j.ID, &j.Kind, &j.InspectionID, &j.Payload, &j.Attempt, &j.MaxAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &j, err
}

func (q *PGQueue) Complete(ctx context.Context, id int64, result any) error {
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = q.Pool.Exec(ctx, `UPDATE jobs SET state='done', finished_at=now(), result=$2 WHERE id=$1`, id, b)
	return err
}

// Fail requeues the job with backoff, or marks it failed after the last
// attempt or at once when the cause is Permanent.
func (q *PGQueue) Fail(ctx context.Context, j *Job, cause error) error {
	backoff := time.Duration(1<<min(j.Attempt, 6)) * time.Second
	_, err := q.Pool.Exec(ctx, `
		UPDATE jobs SET
		  state = CASE WHEN $4 OR attempt >= max_attempts THEN 'failed' ELSE 'queued' END,
		  run_after = now() + $3::interval,
		  last_error = $2, locked_by = NULL
		WHERE id=$1`, j.ID, cause.Error(), fmt.Sprintf("%d seconds", int(backoff.Seconds())), IsPermanent(cause))
	return err
}

// RequeueRunning puts jobs left 'running' by a crashed or restarted process
// back in the queue (the interrupted attempt still counts). Call it once at
// start, before any Runner: it assumes a single rodi-api instance owns the
// queue, so every 'running' row is an orphan.
func (q *PGQueue) RequeueRunning(ctx context.Context) (int64, error) {
	tag, err := q.Pool.Exec(ctx, `
		UPDATE jobs SET state='queued', run_after=now(), locked_by=NULL,
		  last_error=coalesce(last_error, 'interrupted by restart')
		WHERE state='running'`)
	return tag.RowsAffected(), err
}

// permanentError marks a failure that a retry cannot fix (bad payload,
// missing media, ...): Fail marks the job failed at once.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent wraps err so the job is not retried.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// IsPermanent reports whether err (or anything it wraps) came from Permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// Handler processes one job. Return an error to retry (up to max_attempts),
// or Permanent(err) to fail it without retrying.
type Handler func(ctx context.Context, j *Job) (result any, err error)

// Runner polls the queue. Run N runners for concurrency; GPU-bound kinds
// should get exactly one runner so the worker never sees parallel CUDA jobs.
type Runner struct {
	Q        Queue
	Name     string
	Handlers map[Kind]Handler
	Poll     time.Duration
	Log      *slog.Logger
	// Timeout bounds one handler call (0 = none); a hung worker call then
	// fails the attempt instead of blocking the runner forever.
	Timeout time.Duration
}

func (r *Runner) Run(ctx context.Context) error {
	kinds := make([]Kind, 0, len(r.Handlers))
	for k := range r.Handlers {
		kinds = append(kinds, k)
	}
	if r.Poll == 0 {
		r.Poll = 500 * time.Millisecond
	}
	if r.Log == nil {
		r.Log = slog.Default()
	}
	t := time.NewTicker(r.Poll)
	defer t.Stop()
	for {
		j, err := r.Q.Claim(ctx, kinds, r.Name)
		if err != nil {
			r.Log.Error("claim", "err", err)
		}
		if j == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				continue
			}
		}
		res, herr := r.handle(ctx, j)
		if herr != nil {
			r.Log.Warn("job failed", "id", j.ID, "kind", j.Kind, "attempt", j.Attempt, "err", herr)
			if err := r.Q.Fail(ctx, j, herr); err != nil {
				r.Log.Error("fail", "err", err)
			}
			continue
		}
		if err := r.Q.Complete(ctx, j.ID, res); err != nil {
			r.Log.Error("complete", "err", err)
		}
	}
}

func (r *Runner) handle(ctx context.Context, j *Job) (any, error) {
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}
	return r.Handlers[j.Kind](ctx, j)
}

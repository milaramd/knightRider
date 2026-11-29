package store

// Level results written by the job handlers (L2 tyres, L3 tread, L5 damages)
// and by the manual-entry routes, plus their read-back for GetAggregate.

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/marcel/rodi-vision/internal/schema"
)

// UpsertTyre stores the L1/L2 result for one wheel and reports whether the
// row was written. An AUTO result never overwrites a MANUAL or CORRECTED one
// (the receptionist's entry wins), and a failed AUTO read (ok=false) never
// overwrites a successful one: it is stored only when nothing better exists.
func (s *PG) UpsertTyre(ctx context.Context, inspectionID string, pos schema.WheelPos, r *schema.TyreResult, source string) (bool, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO tyres (inspection_id, wheel_pos, raw_text, width_mm, aspect_pct, rim_in, load_index,
		                   speed_symbol, dot_week, dot_year, confidence, source, result, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13, now())
		ON CONFLICT (inspection_id, wheel_pos) DO UPDATE SET
		  raw_text=EXCLUDED.raw_text, width_mm=EXCLUDED.width_mm, aspect_pct=EXCLUDED.aspect_pct,
		  rim_in=EXCLUDED.rim_in, load_index=EXCLUDED.load_index, speed_symbol=EXCLUDED.speed_symbol,
		  dot_week=EXCLUDED.dot_week, dot_year=EXCLUDED.dot_year, confidence=EXCLUDED.confidence,
		  source=EXCLUDED.source, result=EXCLUDED.result, updated_at=now()
		WHERE EXCLUDED.source <> 'AUTO'
		   OR (tyres.source = 'AUTO' AND (coalesce((EXCLUDED.result->>'ok')::boolean, false)
		                                  OR NOT coalesce((tyres.result->>'ok')::boolean, false)))`,
		inspectionID, string(pos), r.RawText, r.WidthMM, r.AspectPct, r.RimIn, r.LoadIndex,
		r.SpeedSymbol, r.DOTWeek, r.DOTYear, r.Confidence, source, b)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// UpsertTread stores the L3 result for one wheel with the same rules as
// UpsertTyre; a reading counts as successful when ok and at least one zone
// has a depth.
func (s *PG) UpsertTread(ctx context.Context, inspectionID string, pos schema.WheelPos, r *schema.TreadResult, source string) (bool, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	var status *string
	if r.Status != nil && *r.Status != schema.Unknown {
		v := string(*r.Status)
		status = &v
	}
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO tread_readings (inspection_id, wheel_pos, inner_mm, center_mm, outer_mm, min_mm,
		                            status, method, confidence, source, result, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11, now())
		ON CONFLICT (inspection_id, wheel_pos) DO UPDATE SET
		  inner_mm=EXCLUDED.inner_mm, center_mm=EXCLUDED.center_mm, outer_mm=EXCLUDED.outer_mm,
		  min_mm=EXCLUDED.min_mm, status=EXCLUDED.status, method=EXCLUDED.method,
		  confidence=EXCLUDED.confidence, source=EXCLUDED.source, result=EXCLUDED.result, updated_at=now()
		WHERE EXCLUDED.source <> 'AUTO'
		   OR (tread_readings.source = 'AUTO' AND (
		        (coalesce((EXCLUDED.result->>'ok')::boolean, false)
		         AND coalesce(EXCLUDED.inner_mm, EXCLUDED.center_mm, EXCLUDED.outer_mm) IS NOT NULL)
		     OR NOT (coalesce((tread_readings.result->>'ok')::boolean, false)
		         AND coalesce(tread_readings.inner_mm, tread_readings.center_mm, tread_readings.outer_mm) IS NOT NULL)))`,
		inspectionID, string(pos), mm1(r.InnerMM), mm1(r.CenterMM), mm1(r.OuterMM), mm1(r.MinMM),
		status, r.Method, r.Confidence, source, b)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// mm1 rounds to the numeric(3,1) columns (the full value stays in result).
func mm1(v *float64) *float64 {
	if v == nil || math.IsNaN(*v) {
		return nil
	}
	x := math.Round(math.Min(*v, 99.9)*10) / 10
	return &x
}

// AddDamage appends one damage with the next sheet number and returns its id.
// A damage whose client_id is already stored for the inspection is not inserted
// again: the stored row's id comes back with created false (idempotent retry).
func (s *PG) AddDamage(ctx context.Context, inspectionID string, d schema.Damage) (string, bool, error) {
	tx, err := s.lockDamages(ctx, inspectionID)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback(ctx)
	if d.ClientID != "" {
		var id string
		err := tx.QueryRow(ctx, `SELECT id::text FROM damages WHERE inspection_id=$1 AND client_id=$2`,
			inspectionID, d.ClientID).Scan(&id)
		if err == nil {
			return id, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", false, err
		}
	}
	id, err := insertDamage(ctx, tx, inspectionID, d)
	if err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(ctx, touchReview, inspectionID); err != nil {
		return "", false, err
	}
	return id, true, tx.Commit(ctx)
}

// touchReview records a change of the stored review (inspections.review_at):
// a frozen INTAKE older than it no longer is the review.
const touchReview = `UPDATE inspections SET review_at = clock_timestamp() WHERE id::text = $1`

// lockDamages opens a transaction holding the inspection's damage-number lock.
func (s *PG) lockDamages(ctx context.Context, inspectionID string) (pgx.Tx, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, inspectionID+"/damages"); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

// damageKey is the column values a damage is stored with (defaults applied).
func damageKey(d schema.Damage) (part, side, typ string) {
	part, side, typ = d.Part, string(d.Side), string(d.Type)
	if part == "" {
		part = "OTHER"
	}
	if side == "" {
		side = string(schema.Center)
	}
	if typ == "" {
		typ = string(schema.Other)
	}
	return part, side, typ
}

func insertDamage(ctx context.Context, tx pgx.Tx, inspectionID string, d schema.Damage) (string, error) {
	var ev []byte
	var bbox []byte
	if d.Evidence != nil {
		ev, _ = json.Marshal(d.Evidence)
		if len(d.Evidence.BBox) == 4 {
			bbox, _ = json.Marshal(d.Evidence.BBox)
		}
	}
	var dx, dy *float64
	if d.Diagram != nil {
		dx, dy = &d.Diagram.X, &d.Diagram.Y
	}
	part, side, typ := damageKey(d)
	status, src := string(d.Status), d.Source
	if status == "" {
		status = string(schema.Pending)
	}
	if src == "" {
		src = "AI"
	}
	var id string
	err := tx.QueryRow(ctx, `
		INSERT INTO damages (inspection_id, seq, part, side, position, type, description_es, severity,
		                     confidence, status, source, t_start_ms, t_end_ms, bbox, diag_x, diag_y,
		                     group_id, evidence, zone_label_es, updated_by, client_id)
		VALUES ($1, coalesce((SELECT max(seq) FROM damages WHERE inspection_id=$1), 0) + 1,
		        $2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,
		        CASE WHEN $10 = 'MANUAL' THEN 'receptionist' ELSE 'system' END, nullif($19, ''))
		RETURNING id::text`,
		inspectionID, part, side, d.Position, typ, d.DescriptionES, d.Severity, d.Confidence, status, src,
		ms(d.TStartS), ms(d.TEndS), nullJSON(bbox), dx, dy, d.GroupID, nullJSON(ev), d.ZoneLabelES, d.ClientID).Scan(&id)
	return id, err
}

// sameIncidentMS: a new AI detection within this many ms of a kept damage on
// the same part, side and type is the same damage seen again.
const sameIncidentMS = 2000

// ReplaceAIDamages swaps the inspection's PENDING AI proposals for a new
// walk-around analysis in one transaction. Damages the receptionist already
// reviewed (CONFIRMED/REJECTED) or added stay, and a new detection matching
// one of them (same part+side+type, time overlapping within 2 s) is not
// inserted again, so a re-analysis neither duplicates nor revives them.
// The returned ids line up with ds; "" marks a skipped detection.
func (s *PG) ReplaceAIDamages(ctx context.Context, inspectionID string, ds []schema.Damage) ([]string, error) {
	tx, err := s.lockDamages(ctx, inspectionID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM damages WHERE inspection_id=$1 AND source='AI' AND status='PENDING'`, inspectionID); err != nil {
		return nil, err
	}
	type kept struct {
		part, side, typ string
		t0, t1          int
	}
	rows, err := tx.Query(ctx, `
		SELECT part, side, type, coalesce(t_start_ms, 0), coalesce(t_end_ms, t_start_ms, 0)
		FROM damages WHERE inspection_id=$1`, inspectionID)
	if err != nil {
		return nil, err
	}
	keep, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (kept, error) {
		var k kept
		err := r.Scan(&k.part, &k.side, &k.typ, &k.t0, &k.t1)
		return k, err
	})
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(ds))
next:
	for i, d := range ds {
		part, side, typ := damageKey(d)
		t0 := int(math.Round(d.TStartS * 1000))
		t1 := max(t0, int(math.Round(d.TEndS*1000)))
		for _, k := range keep {
			if k.part == part && k.side == side && k.typ == typ &&
				t0-sameIncidentMS <= max(k.t0, k.t1) && k.t0 <= t1+sameIncidentMS {
				continue next
			}
		}
		if ids[i], err = insertDamage(ctx, tx, inspectionID, d); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, touchReview, inspectionID); err != nil {
		return nil, err
	}
	return ids, tx.Commit(ctx)
}

// HasNewerJob reports whether a later job of the same kind for the same
// inspection and wheel (wheelPos nil = no wheel, e.g. the walk-around) is
// queued, running or done: that job reads the newer photos, so this one is
// superseded.
func (s *PG) HasNewerJob(ctx context.Context, inspectionID, kind string, jobID int64, wheelPos *string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM jobs n LEFT JOIN media m ON m.id::text = n.payload->>'media_id'
		  WHERE n.inspection_id=$1 AND n.kind=$2 AND n.id > $3 AND n.state <> 'failed'
		    AND m.wheel_pos IS NOT DISTINCT FROM $4)`,
		inspectionID, kind, jobID, wheelPos).Scan(&ok)
	return ok, err
}

// PatchDamage applies a review edit; nil fields are left as they are.
// merge_into marks the damage REJECTED and groups it with the target (same
// incident seen twice). group_id sets the incident group directly ("" clears
// it), evidence.media_url attaches the receptionist's photo/video (other
// evidence keys are kept) and position "" clears the position.
func (s *PG) PatchDamage(ctx context.Context, inspectionID, damageID string, p DamagePatch) error {
	status := p.Status
	group, setGroup := p.GroupID, p.GroupID != nil
	if p.MergeInto != nil {
		r := schema.Rejected
		status, group, setGroup = &r, p.MergeInto, true
	}
	if group != nil && *group == "" {
		group = nil // clear
	}
	var mediaURL *string
	if p.Evidence != nil {
		mediaURL = p.Evidence.MediaURL
	}
	var dx, dy *float64
	if p.Diagram != nil {
		dx, dy = &p.Diagram.X, &p.Diagram.Y
	}
	actor := p.Actor
	if actor == "" {
		actor = "api"
	}
	tag, err := s.Pool.Exec(ctx, `
		UPDATE damages SET
		  status         = coalesce($3, status),
		  part           = coalesce($4, part),
		  side           = coalesce($5, side),
		  type           = coalesce($6, type),
		  description_es = coalesce($7, description_es),
		  group_id       = CASE WHEN $8 THEN $9 ELSE group_id END,
		  position       = CASE WHEN $10::text IS NULL THEN position ELSE nullif($10, '') END,
		  zone_label_es  = coalesce($11, zone_label_es),
		  evidence       = CASE WHEN $12::text IS NULL THEN evidence
		                        ELSE coalesce(evidence, '{}'::jsonb) || jsonb_build_object('media_url', $12::text) END,
		  diag_x         = coalesce($13, diag_x),
		  diag_y         = coalesce($14, diag_y),
		  updated_by = $15, updated_at = now()
		WHERE inspection_id=$1 AND id::text=$2`,
		inspectionID, damageID, strPtr(status), p.Part, strPtr(p.Side), strPtr(p.Type), p.DescriptionES,
		setGroup, group, p.Position, p.ZoneLabelES, mediaURL, dx, dy, actor)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	_, err = s.Pool.Exec(ctx, touchReview, inspectionID)
	return err
}

// GetDamage reads one damage back as a rodi.intake.v1 damage (ErrNotFound if
// it is not one of the inspection's).
func (s *PG) GetDamage(ctx context.Context, inspectionID, damageID string) (*schema.Damage, error) {
	ds, err := s.queryDamages(ctx, `inspection_id=$1 AND id::text=$2`, inspectionID, damageID)
	if err != nil {
		return nil, err
	}
	if len(ds) == 0 {
		return nil, ErrNotFound
	}
	return &ds[0], nil
}

// damagesOf reads the damages back as rodi.intake.v1 damage objects.
func (s *PG) damagesOf(ctx context.Context, inspectionID string) ([]json.RawMessage, error) {
	ds, err := s.queryDamages(ctx, `inspection_id=$1`, inspectionID)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(ds))
	for _, d := range ds {
		b, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func (s *PG) queryDamages(ctx context.Context, where string, args ...any) ([]schema.Damage, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT seq, id::text, part, side, position, zone_label_es, type, description_es, severity,
		       confidence, status, source, t_start_ms, t_end_ms, evidence, diag_x, diag_y, group_id,
		       coalesce(client_id, '')
		FROM damages WHERE `+where+` ORDER BY seq`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (schema.Damage, error) {
		var d schema.Damage
		var side, typ, status string
		var t0, t1 *int
		var ev []byte
		var dx, dy *float64
		if err := r.Scan(&d.N, &d.ID, &d.Part, &side, &d.Position, &d.ZoneLabelES, &typ, &d.DescriptionES,
			&d.Severity, &d.Confidence, &status, &d.Source, &t0, &t1, &ev, &dx, &dy, &d.GroupID, &d.ClientID); err != nil {
			return d, err
		}
		d.Side, d.Type, d.Status = schema.Side(side), schema.DamageType(typ), schema.DamageStatus(status)
		d.Confidence = round(d.Confidence, 3) // real (float32) column
		if t0 != nil {
			d.TStartS = float64(*t0) / 1000
		}
		if t1 != nil {
			d.TEndS = float64(*t1) / 1000
		}
		if len(ev) > 0 {
			var e schema.Evidence
			if json.Unmarshal(ev, &e) == nil {
				d.Evidence = &e
			}
		}
		if dx != nil && dy != nil {
			d.Diagram = &schema.DiagramPoint{X: round(*dx, 4), Y: round(*dy, 4)}
		}
		return d, nil
	})
}

// SetDamageVideo stores (nil: removes) the inspection's single-take video of
// all the damage.
func (s *PG) SetDamageVideo(ctx context.Context, inspectionID string, v *schema.DamageVideo) error {
	var b []byte
	if v != nil {
		var err error
		if b, err = json.Marshal(v); err != nil {
			return err
		}
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE inspections SET damage_video=$2, review_at=clock_timestamp() WHERE id::text=$1`, inspectionID, nullJSON(b))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// jobsOf lists the inspection's jobs (newest last) for the UI and debugging.
func (s *PG) jobsOf(ctx context.Context, inspectionID string) ([]map[string]any, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, kind, state, attempt, max_attempts, coalesce(last_error,''), payload->>'media_id', created_at
		FROM jobs WHERE inspection_id=$1 ORDER BY id`, inspectionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (map[string]any, error) {
		var id int64
		var kind, state, lastErr string
		var attempt, maxAttempts int
		var mediaID *string
		var created time.Time
		if err := r.Scan(&id, &kind, &state, &attempt, &maxAttempts, &lastErr, &mediaID, &created); err != nil {
			return nil, err
		}
		j := map[string]any{"id": id, "kind": kind, "state": state, "attempt": attempt,
			"max_attempts": maxAttempts, "media_id": mediaID, "created_at": created}
		if lastErr != "" {
			j["last_error"] = lastErr
		}
		return j, nil
	})
}

func round(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}

func ms(s float64) *int {
	if s <= 0 || math.IsNaN(s) {
		return nil
	}
	v := int(math.Round(s * 1000))
	return &v
}

func strPtr[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	s := string(*v)
	return &s
}

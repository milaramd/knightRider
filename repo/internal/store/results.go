package store

// Level results written by the job handlers (L2 tyres, L3 tread, L5 damages)
// and by the manual-entry routes, plus their read-back for GetAggregate.

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/marcel/rodi-vision/internal/schema"
)

// UpsertTyre stores the L1/L2 result for one wheel. An AUTO result never
// overwrites a MANUAL or CORRECTED one (the receptionist's entry wins).
func (s *PG) UpsertTyre(ctx context.Context, inspectionID string, pos schema.WheelPos, r *schema.TyreResult, source string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO tyres (inspection_id, wheel_pos, raw_text, width_mm, aspect_pct, rim_in, load_index,
		                   speed_symbol, dot_week, dot_year, confidence, source, result, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13, now())
		ON CONFLICT (inspection_id, wheel_pos) DO UPDATE SET
		  raw_text=EXCLUDED.raw_text, width_mm=EXCLUDED.width_mm, aspect_pct=EXCLUDED.aspect_pct,
		  rim_in=EXCLUDED.rim_in, load_index=EXCLUDED.load_index, speed_symbol=EXCLUDED.speed_symbol,
		  dot_week=EXCLUDED.dot_week, dot_year=EXCLUDED.dot_year, confidence=EXCLUDED.confidence,
		  source=EXCLUDED.source, result=EXCLUDED.result, updated_at=now()
		WHERE tyres.source = 'AUTO' OR EXCLUDED.source <> 'AUTO'`,
		inspectionID, string(pos), r.RawText, r.WidthMM, r.AspectPct, r.RimIn, r.LoadIndex,
		r.SpeedSymbol, r.DOTWeek, r.DOTYear, r.Confidence, source, b)
	return err
}

// UpsertTread stores the L3 result for one wheel, with the same AUTO rule.
func (s *PG) UpsertTread(ctx context.Context, inspectionID string, pos schema.WheelPos, r *schema.TreadResult, source string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	var status *string
	if r.Status != nil && *r.Status != schema.Unknown {
		v := string(*r.Status)
		status = &v
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO tread_readings (inspection_id, wheel_pos, inner_mm, center_mm, outer_mm, min_mm,
		                            status, method, confidence, source, result, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11, now())
		ON CONFLICT (inspection_id, wheel_pos) DO UPDATE SET
		  inner_mm=EXCLUDED.inner_mm, center_mm=EXCLUDED.center_mm, outer_mm=EXCLUDED.outer_mm,
		  min_mm=EXCLUDED.min_mm, status=EXCLUDED.status, method=EXCLUDED.method,
		  confidence=EXCLUDED.confidence, source=EXCLUDED.source, result=EXCLUDED.result, updated_at=now()
		WHERE tread_readings.source = 'AUTO' OR EXCLUDED.source <> 'AUTO'`,
		inspectionID, string(pos), mm1(r.InnerMM), mm1(r.CenterMM), mm1(r.OuterMM), mm1(r.MinMM),
		status, r.Method, r.Confidence, source, b)
	return err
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
func (s *PG) AddDamage(ctx context.Context, inspectionID string, d schema.Damage) (string, error) {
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
	part, side, typ, status, src := d.Part, string(d.Side), string(d.Type), string(d.Status), d.Source
	if part == "" {
		part = "OTHER"
	}
	if side == "" {
		side = string(schema.Center)
	}
	if typ == "" {
		typ = string(schema.Other)
	}
	if status == "" {
		status = string(schema.Pending)
	}
	if src == "" {
		src = "AI"
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, inspectionID+"/damages"); err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO damages (inspection_id, seq, part, side, position, type, description_es, severity,
		                     confidence, status, source, t_start_ms, t_end_ms, bbox, diag_x, diag_y,
		                     group_id, evidence, zone_label_es, updated_by)
		VALUES ($1, coalesce((SELECT max(seq) FROM damages WHERE inspection_id=$1), 0) + 1,
		        $2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,'system')
		RETURNING id::text`,
		inspectionID, part, side, d.Position, typ, d.DescriptionES, d.Severity, d.Confidence, status, src,
		ms(d.TStartS), ms(d.TEndS), nullJSON(bbox), dx, dy, d.GroupID, nullJSON(ev), d.ZoneLabelES).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// DeleteAIDamages drops the PENDING AI proposals of an inspection, so a new
// walk-around analysis replaces them; reviewed and hand-added damages stay.
func (s *PG) DeleteAIDamages(ctx context.Context, inspectionID string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM damages WHERE inspection_id=$1 AND source='AI' AND status='PENDING'`, inspectionID)
	return err
}

// PatchDamage applies a review edit. merge_into marks the damage REJECTED and
// groups it with the target (same incident seen twice).
func (s *PG) PatchDamage(ctx context.Context, inspectionID, damageID string, p DamagePatch) error {
	status := p.Status
	var group *string
	if p.MergeInto != nil {
		r := schema.Rejected
		status, group = &r, p.MergeInto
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
		  group_id       = coalesce($8, group_id),
		  updated_by = $9, updated_at = now()
		WHERE inspection_id=$1 AND id::text=$2`,
		inspectionID, damageID, strPtr(status), p.Part, strPtr(p.Side), strPtr(p.Type), p.DescriptionES, group, actor)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// damagesOf reads the damages back as rodi.intake.v1 damage objects.
func (s *PG) damagesOf(ctx context.Context, inspectionID string) ([]json.RawMessage, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT seq, id::text, part, side, position, zone_label_es, type, description_es, severity,
		       confidence, status, source, t_start_ms, t_end_ms, evidence, diag_x, diag_y, group_id
		FROM damages WHERE inspection_id=$1 ORDER BY seq`, inspectionID)
	if err != nil {
		return nil, err
	}
	out := []json.RawMessage{}
	for rows.Next() {
		var d schema.Damage
		var side, typ, status string
		var t0, t1 *int
		var ev []byte
		var dx, dy *float64
		if err := rows.Scan(&d.N, &d.ID, &d.Part, &side, &d.Position, &d.ZoneLabelES, &typ, &d.DescriptionES,
			&d.Severity, &d.Confidence, &status, &d.Source, &t0, &t1, &ev, &dx, &dy, &d.GroupID); err != nil {
			rows.Close()
			return nil, err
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
		b, err := json.Marshal(d)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, b)
	}
	rows.Close()
	return out, rows.Err()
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

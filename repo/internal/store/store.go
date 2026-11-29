// Package store is the Postgres persistence layer (pgx v5). The scaffold
// implements the inspection/media/event paths the API needs; level results
// are stored by the level work packages.
package store

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/marcel/rodi-vision/db"
	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/schema"
)

type Inspection struct {
	ID          string    `json:"id"`
	Plate       string    `json:"plate"`
	Kind        string    `json:"kind"`
	CheckinID   *string   `json:"checkin_id"`
	Status      string    `json:"status"`
	PublicToken string    `json:"public_token"`
	StartedAt   time.Time `json:"started_at"`
}

type NewInspection struct {
	Plate     string  `json:"plate"`
	Kind      string  `json:"kind"` // CHECKIN | CHECKOUT
	CheckinID *string `json:"checkin_id"`
	OrderNo   *string `json:"order_no"`
	// CreatedBy is the receptionist name the device sends (no accounts); trimmed, "" = unknown.
	CreatedBy string `json:"created_by"`
}

type Media struct {
	ID           string          `json:"id"`
	InspectionID string          `json:"inspection_id"`
	Kind         string          `json:"kind"`
	WheelPos     *string         `json:"wheel_pos"`
	ZoneHint     *string         `json:"zone_hint"`
	SHA256       string          `json:"sha256"`
	Ext          string          `json:"ext"`
	MIME         string          `json:"mime"`
	Bytes        int64           `json:"bytes"`
	OriginalName string          `json:"original_name"`
	Quality      json.RawMessage `json:"quality"`
}

// Aggregate is GET /api/v1/inspections/{id}.
type Aggregate struct {
	Inspection
	Media []Media                             `json:"media"`
	Tyres map[schema.WheelPos]json.RawMessage `json:"tyres"`
	Tread map[schema.WheelPos]json.RawMessage `json:"tread"`
	// Row-level source (AUTO|CORRECTED|MANUAL|GAUGE) per wheel; rodi.tread.v1
	// itself has no source key. Read by the L4 report builder.
	TyreSource  map[schema.WheelPos]string `json:"tyre_source"`
	TreadSource map[schema.WheelPos]string `json:"tread_source"`
	Damages     []json.RawMessage          `json:"damages"`
	// DamageVideo is the review's single-take video of all the damage (null if none).
	DamageVideo *schema.DamageVideo        `json:"damage_video"`
	Reports     map[string]json.RawMessage `json:"reports"`
	Jobs        []map[string]any           `json:"jobs"`
	// ReviewAt is the last change of the stored review (damages, damage video);
	// IntakeAt when the latest INTAKE was frozen. nil: never / unknown.
	ReviewAt *time.Time `json:"review_at,omitempty"`
	IntakeAt *time.Time `json:"intake_at,omitempty"`
}

// ReportSummary is one row of GET /api/v1/reports (TS: ReportSummary).
// OverallStatus and SummaryES are read straight from the stored rodi.report.v1
// JSON (empty when absent); CreatedBy is the inspection's creator, if known.
type ReportSummary struct {
	InspectionID  string    `json:"inspection_id"`
	Kind          string    `json:"kind"` // CHECKIN | CHECKOUT
	Plate         string    `json:"plate"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
	PublicToken   string    `json:"public_token"`
	OverallStatus string    `json:"overall_status"`
	SummaryES     string    `json:"summary_es"`
	CreatedBy     *string   `json:"created_by"`
}

// UnfinishedInspection is one row of GET /api/v1/inspections?unfinished=1
// (TS: UnfinishedInspection): not DONE, no finalized CUSTOMER report, not dismissed.
type UnfinishedInspection struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"` // CHECKIN | CHECKOUT
	Plate         string    `json:"plate"`
	Status        string    `json:"status"`
	CreatedBy     *string   `json:"created_by"`
	StartedAt     time.Time `json:"started_at"`
	MediaCount    int       `json:"media_count"`
	HasWalkaround bool      `json:"has_walkaround"`
}

// VehicleInspection is one row of GET /api/v1/vehicles/{plate}/inspections
// (TS: VehicleInspection): what exists for a check-out lookup.
type VehicleInspection struct {
	ID          string       `json:"id"`
	Kind        string       `json:"kind"` // CHECKIN | CHECKOUT
	CheckinID   *string      `json:"checkin_id"`
	Status      string       `json:"status"`
	CreatedBy   *string      `json:"created_by"`
	StartedAt   time.Time    `json:"started_at"`
	FinishedAt  *time.Time   `json:"finished_at"`
	PublicToken string       `json:"public_token"`
	HasAnalysis bool         `json:"has_analysis"` // walk-around analysed (report ANALYSIS)
	HasIntake   bool         `json:"has_intake"`   // reviewed intake sheet frozen (report INTAKE)
	HasCompare  bool         `json:"has_compare"`  // check-out compared with its check-in (report COMPARE)
	Damages     DamageCounts `json:"damages"`
}

// PreviousReport is an earlier visit's frozen CUSTOMER report (rodi.report.v1 JSON).
type PreviousReport struct {
	InspectionID string
	StartedAt    time.Time
	Data         json.RawMessage
}

// DamageCounts by review status.
type DamageCounts struct {
	Total     int `json:"total"`
	Pending   int `json:"pending"`
	Confirmed int `json:"confirmed"`
	Rejected  int `json:"rejected"`
}

// ErrInvalid: the request breaks a rule of the data (API answers 422).
var ErrInvalid = errors.New("invalid")

// ErrNotFound: no such row (or nothing left to change).
var ErrNotFound = errors.New("not found")

// DamagePatch is PATCH /inspections/{id}/damages/{did}: nil = unchanged.
type DamagePatch struct {
	Status        *schema.DamageStatus `json:"status,omitempty"`
	Part          *string              `json:"part,omitempty"`
	Side          *schema.Side         `json:"side,omitempty"`
	Position      *string              `json:"position,omitempty"` // "" clears
	ZoneLabelES   *string              `json:"zone_label_es,omitempty"`
	Type          *schema.DamageType   `json:"type,omitempty"`
	DescriptionES *string              `json:"description_es,omitempty"`
	GroupID       *string              `json:"group_id,omitempty"` // same incident; "" clears
	MergeInto     *string              `json:"merge_into,omitempty"`
	Evidence      *EvidencePatch       `json:"evidence,omitempty"`
	Diagram       *schema.DiagramPoint `json:"diagram,omitempty"`
	Actor         string               `json:"-"`
}

// EvidencePatch: the receptionist's photo/video of the damage (DAMAGE media URL).
type EvidencePatch struct {
	MediaURL *string `json:"media_url,omitempty"`
}

// Store is what the API and job handlers depend on.
type Store interface {
	Ping(ctx context.Context) error
	CreateInspection(ctx context.Context, in NewInspection) (*Inspection, error)
	// SetPlate re-points an inspection at another plate (receptionist went back and fixed a typo).
	SetPlate(ctx context.Context, id, plate string) (*Inspection, error)
	GetAggregate(ctx context.Context, id string) (*Aggregate, error)
	InspectionByToken(ctx context.Context, token string) (*Inspection, error)
	AddMedia(ctx context.Context, tx pgx.Tx, m Media) (*Media, error)
	// UpsertTyre/UpsertTread report whether the row was written (false: a
	// manual entry or a better AUTO result was kept).
	UpsertTyre(ctx context.Context, inspectionID string, pos schema.WheelPos, r *schema.TyreResult, source string) (bool, error)
	UpsertTread(ctx context.Context, inspectionID string, pos schema.WheelPos, r *schema.TreadResult, source string) (bool, error)
	// AddDamage stores one damage; with a client_id already stored for the
	// inspection it returns that row's id and created=false instead (idempotent POST).
	AddDamage(ctx context.Context, inspectionID string, d schema.Damage) (id string, created bool, err error)
	// SaveReport stores a new version of a rendered report (kind CUSTOMER|INTAKE|COMPARE|ANALYSIS;
	// ANALYSIS is the raw walk-around result, INTAKE only the reviewed/finalized sheet)
	// and returns its version number. Old versions are kept (audit).
	SaveReport(ctx context.Context, inspectionID, kind string, data any) (int, error)
	// ListReports returns finalized CUSTOMER reports (latest version per
	// inspection), newest first, at most limit rows. Staff "Informes" log.
	ListReports(ctx context.Context, limit int) ([]ReportSummary, error)
	// ListUnfinished returns inspections still in progress (newest first, at most
	// limit rows) for the Home "Recepciones sin terminar" section.
	ListUnfinished(ctx context.Context, limit int) ([]UnfinishedInspection, error)
	// ListVehicleInspections returns a vehicle's inspections (plate normalized), newest first.
	ListVehicleInspections(ctx context.Context, plate string) ([]VehicleInspection, error)
	// PreviousCustomerReport returns the same vehicle's (plate normalized) most
	// recent other inspection started at or before `before` whose latest frozen
	// CUSTOMER report holds at least one tread value (L4 wear history).
	// nil, nil when there is none.
	PreviousCustomerReport(ctx context.Context, plate, excludeID string, before time.Time) (*PreviousReport, error)
	// DismissInspection soft-hides an inspection from ListUnfinished (sets
	// dismissed_at; data is kept). ErrNotFound if unknown or already dismissed.
	DismissInspection(ctx context.Context, id string) error
	PatchDamage(ctx context.Context, inspectionID, damageID string, p DamagePatch) error
	// GetDamage reads one stored damage back (ErrNotFound if not the inspection's).
	GetDamage(ctx context.Context, inspectionID, damageID string) (*schema.Damage, error)
	// SetDamageVideo stores (nil removes) the review's single-take video of all the damage.
	SetDamageVideo(ctx context.Context, inspectionID string, v *schema.DamageVideo) error
	// ReplaceAIDamages swaps PENDING AI proposals for a new walk-around analysis
	// (one transaction, reviewed damages kept and not duplicated); ids align with ds, "" = skipped.
	ReplaceAIDamages(ctx context.Context, inspectionID string, ds []schema.Damage) ([]string, error)
	// HasNewerJob: a later job of the same kind for the same inspection+wheel exists (not failed).
	HasNewerJob(ctx context.Context, inspectionID, kind string, jobID int64, wheelPos *string) (bool, error)
	AppendEvent(ctx context.Context, e events.Event, actor string) (int64, error)
	EventsSince(ctx context.Context, inspectionID string, afterID int64) ([]events.Event, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

type PG struct{ Pool *pgxpool.Pool }

var _ Store = (*PG)(nil)

func Open(ctx context.Context, dsn string) (*PG, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	return &PG{Pool: pool}, nil
}

// Migrate applies every embedded migration in order. Files are idempotent
// (IF NOT EXISTS), so this is safe on each start for the weekend.
func (s *PG) Migrate(ctx context.Context) error {
	names, err := fs.Glob(db.Migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, n := range names {
		b, err := db.Migrations.ReadFile(n)
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, string(b)); err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
	}
	return nil
}

func (s *PG) Ping(ctx context.Context) error            { return s.Pool.Ping(ctx) }
func (s *PG) Begin(ctx context.Context) (pgx.Tx, error) { return s.Pool.Begin(ctx) }

func NormalizePlate(p string) string {
	return strings.Join(strings.Fields(strings.ToUpper(p)), " ")
}

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

func (s *PG) CreateInspection(ctx context.Context, in NewInspection) (*Inspection, error) {
	kind := in.Kind
	if kind == "" {
		kind = "CHECKIN"
	}
	if kind == "CHECKOUT" && in.CheckinID == nil {
		return nil, fmt.Errorf("%w: a check-out needs checkin_id", ErrInvalid)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if in.CheckinID != nil {
		// The check-in must exist and be one; the check-out is of the same car unless a plate is given.
		var ciKind, ciPlate string
		err := tx.QueryRow(ctx, `SELECT i.kind, v.plate FROM inspections i JOIN vehicles v ON v.id = i.vehicle_id
			WHERE i.id::text = $1`, *in.CheckinID).Scan(&ciKind, &ciPlate)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: check-in %s not found", ErrInvalid, *in.CheckinID)
		}
		if err != nil {
			return nil, err
		}
		if ciKind != "CHECKIN" || kind != "CHECKOUT" {
			return nil, fmt.Errorf("%w: checkin_id must point a CHECKOUT at a CHECKIN", ErrInvalid)
		}
		if NormalizePlate(in.Plate) == "" {
			in.Plate = ciPlate
		}
	}
	plate := NormalizePlate(in.Plate)
	if plate == "" {
		return nil, fmt.Errorf("plate required")
	}
	var vid string
	if err := tx.QueryRow(ctx, `
		INSERT INTO vehicles (plate) VALUES ($1)
		ON CONFLICT (plate) DO UPDATE SET plate = EXCLUDED.plate
		RETURNING id`, plate).Scan(&vid); err != nil {
		return nil, err
	}
	out := Inspection{Plate: plate, Kind: kind, CheckinID: in.CheckinID}
	if err := tx.QueryRow(ctx, `
		INSERT INTO inspections (vehicle_id, kind, checkin_id, order_no, created_by, public_token)
		VALUES ($1, $2, $3, $4, nullif($5, ''), $6)
		RETURNING id, status, public_token, started_at`,
		vid, kind, in.CheckinID, in.OrderNo, strings.TrimSpace(in.CreatedBy), newToken()).
		Scan(&out.ID, &out.Status, &out.PublicToken, &out.StartedAt); err != nil {
		return nil, err
	}
	return &out, tx.Commit(ctx)
}

func (s *PG) SetPlate(ctx context.Context, id, plate string) (*Inspection, error) {
	plate = NormalizePlate(plate)
	if plate == "" {
		return nil, fmt.Errorf("plate required")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var vid string
	if err := tx.QueryRow(ctx, `
		INSERT INTO vehicles (plate) VALUES ($1)
		ON CONFLICT (plate) DO UPDATE SET plate = EXCLUDED.plate
		RETURNING id`, plate).Scan(&vid); err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `UPDATE inspections SET vehicle_id = $1 WHERE id = $2`, vid, id)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("inspection %s not found", id)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.getInspection(ctx, "i.id = $1", id)
}

func (s *PG) getInspection(ctx context.Context, where string, arg any) (*Inspection, error) {
	var in Inspection
	err := s.Pool.QueryRow(ctx, `
		SELECT i.id, v.plate, i.kind, i.checkin_id::text, i.status, i.public_token, i.started_at
		FROM inspections i JOIN vehicles v ON v.id = i.vehicle_id WHERE `+where, arg).
		Scan(&in.ID, &in.Plate, &in.Kind, &in.CheckinID, &in.Status, &in.PublicToken, &in.StartedAt)
	if err != nil {
		return nil, err
	}
	return &in, nil
}

func (s *PG) InspectionByToken(ctx context.Context, token string) (*Inspection, error) {
	return s.getInspection(ctx, "i.public_token = $1", token)
}

func (s *PG) GetAggregate(ctx context.Context, id string) (*Aggregate, error) {
	in, err := s.getInspection(ctx, "i.id = $1", id)
	if err != nil {
		return nil, err
	}
	agg := &Aggregate{Inspection: *in, Media: []Media{},
		Tyres: map[schema.WheelPos]json.RawMessage{}, Tread: map[schema.WheelPos]json.RawMessage{},
		TyreSource: map[schema.WheelPos]string{}, TreadSource: map[schema.WheelPos]string{},
		Damages: []json.RawMessage{}, Reports: map[string]json.RawMessage{}, Jobs: []map[string]any{}}

	rows, err := s.Pool.Query(ctx, `
		SELECT id, inspection_id, kind, wheel_pos, zone_hint, sha256, ext, coalesce(mime,''),
		       coalesce(bytes,0), coalesce(original_name,''), quality
		FROM media WHERE inspection_id = $1 ORDER BY created_at`, id)
	if err != nil {
		return nil, err
	}
	agg.Media, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Media, error) {
		var m Media
		err := r.Scan(&m.ID, &m.InspectionID, &m.Kind, &m.WheelPos, &m.ZoneHint, &m.SHA256, &m.Ext,
			&m.MIME, &m.Bytes, &m.OriginalName, &m.Quality)
		return m, err
	})
	if err != nil {
		return nil, err
	}
	type wheelTable struct {
		dst map[schema.WheelPos]json.RawMessage
		src map[schema.WheelPos]string
	}
	for table, t := range map[string]wheelTable{"tyres": {agg.Tyres, agg.TyreSource}, "tread_readings": {agg.Tread, agg.TreadSource}} {
		rows, err := s.Pool.Query(ctx, `SELECT wheel_pos, result, source FROM `+table+` WHERE inspection_id = $1`, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var pos, src string
			var res json.RawMessage
			if err := rows.Scan(&pos, &res, &src); err != nil {
				rows.Close()
				return nil, err
			}
			t.dst[schema.WheelPos(pos)] = res
			t.src[schema.WheelPos(pos)] = src
		}
		rows.Close()
	}
	// Latest version of each report kind (L4 CUSTOMER, L5 ANALYSIS/INTAKE/COMPARE).
	rows, err = s.Pool.Query(ctx, `SELECT DISTINCT ON (kind) kind, data, created_at FROM reports
		WHERE inspection_id = $1 ORDER BY kind, version DESC`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var kind string
		var data json.RawMessage
		var at time.Time
		if err := rows.Scan(&kind, &data, &at); err != nil {
			rows.Close()
			return nil, err
		}
		agg.Reports[kind] = data
		if kind == "INTAKE" {
			agg.IntakeAt = &at
		}
	}
	rows.Close()
	var dv []byte
	if err := s.Pool.QueryRow(ctx, `SELECT damage_video, review_at FROM inspections WHERE id = $1`, id).Scan(&dv, &agg.ReviewAt); err != nil {
		return nil, err
	}
	if len(dv) > 0 {
		var v schema.DamageVideo
		if json.Unmarshal(dv, &v) == nil && v.MediaURL != "" {
			agg.DamageVideo = &v
		}
	}
	if agg.Damages, err = s.damagesOf(ctx, id); err != nil {
		return nil, err
	}
	if agg.Jobs, err = s.jobsOf(ctx, id); err != nil {
		return nil, err
	}
	return agg, nil
}

func (s *PG) AddMedia(ctx context.Context, tx pgx.Tx, m Media) (*Media, error) {
	q := `INSERT INTO media (inspection_id, kind, wheel_pos, zone_hint, sha256, ext, mime, bytes, original_name, quality)
	      VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,coalesce($10::jsonb,'{}'::jsonb)) RETURNING id`
	args := []any{m.InspectionID, m.Kind, m.WheelPos, m.ZoneHint, m.SHA256, m.Ext, m.MIME, m.Bytes, m.OriginalName, nullJSON(m.Quality)}
	var err error
	if tx != nil {
		err = tx.QueryRow(ctx, q, args...).Scan(&m.ID)
	} else {
		err = s.Pool.QueryRow(ctx, q, args...).Scan(&m.ID)
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

func (s *PG) SaveReport(ctx context.Context, inspectionID, kind string, data any) (int, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	var v int
	// Serialise concurrent finalize calls per inspection with an advisory xact lock.
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, inspectionID+"/"+kind); err != nil {
		return 0, err
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO reports (inspection_id, kind, version, data)
		VALUES ($1, $2, coalesce((SELECT max(version) FROM reports WHERE inspection_id=$1 AND kind=$2), 0) + 1, $3)
		RETURNING version`, inspectionID, kind, b).Scan(&v); err != nil {
		return 0, err
	}
	// Freezing the customer report is what ends an inspection; for a check-out,
	// storing its comparison with the check-in does too.
	if kind == "CUSTOMER" || kind == "COMPARE" {
		if _, err := tx.Exec(ctx, `
			UPDATE inspections SET status = 'DONE', finished_at = coalesce(finished_at, now())
			WHERE id = $1`, inspectionID); err != nil {
			return 0, err
		}
	}
	return v, tx.Commit(ctx)
}

func (s *PG) ListUnfinished(ctx context.Context, limit int) ([]UnfinishedInspection, error) {
	// The NOT EXISTS also covers inspections finalized before SaveReport set DONE.
	rows, err := s.Pool.Query(ctx, `
		SELECT i.id::text, i.kind, v.plate, i.status, nullif(i.created_by, ''), i.started_at,
		       (SELECT count(*) FROM media m WHERE m.inspection_id = i.id AND m.parent_media_id IS NULL),
		       EXISTS (SELECT 1 FROM media m WHERE m.inspection_id = i.id AND m.kind = 'WALKAROUND')
		FROM inspections i
		JOIN vehicles v ON v.id = i.vehicle_id
		WHERE i.status <> 'DONE' AND i.dismissed_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM reports r WHERE r.inspection_id = i.id AND r.kind = 'CUSTOMER')
		ORDER BY i.started_at DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UnfinishedInspection, error) {
		var x UnfinishedInspection
		err := r.Scan(&x.ID, &x.Kind, &x.Plate, &x.Status, &x.CreatedBy, &x.StartedAt, &x.MediaCount, &x.HasWalkaround)
		return x, err
	})
}

func (s *PG) ListVehicleInspections(ctx context.Context, plate string) ([]VehicleInspection, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT i.id::text, i.kind, i.checkin_id::text, i.status, nullif(i.created_by, ''), i.started_at,
		       i.finished_at, i.public_token,
		       EXISTS (SELECT 1 FROM reports r WHERE r.inspection_id = i.id AND r.kind = 'ANALYSIS'),
		       EXISTS (SELECT 1 FROM reports r WHERE r.inspection_id = i.id AND r.kind = 'INTAKE'),
		       EXISTS (SELECT 1 FROM reports r WHERE r.inspection_id = i.id AND r.kind = 'COMPARE'),
		       count(d.id), count(d.id) FILTER (WHERE d.status = 'PENDING'),
		       count(d.id) FILTER (WHERE d.status = 'CONFIRMED'), count(d.id) FILTER (WHERE d.status = 'REJECTED')
		FROM inspections i
		JOIN vehicles v ON v.id = i.vehicle_id
		LEFT JOIN damages d ON d.inspection_id = i.id
		WHERE v.plate = $1
		GROUP BY i.id
		ORDER BY i.started_at DESC`, NormalizePlate(plate))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (VehicleInspection, error) {
		var x VehicleInspection
		err := r.Scan(&x.ID, &x.Kind, &x.CheckinID, &x.Status, &x.CreatedBy, &x.StartedAt, &x.FinishedAt,
			&x.PublicToken, &x.HasAnalysis, &x.HasIntake, &x.HasCompare,
			&x.Damages.Total, &x.Damages.Pending, &x.Damages.Confirmed, &x.Damages.Rejected)
		return x, err
	})
}

func (s *PG) PreviousCustomerReport(ctx context.Context, plate, excludeID string, before time.Time) (*PreviousReport, error) {
	var p PreviousReport
	err := s.Pool.QueryRow(ctx, `
		SELECT i.id::text, i.started_at, r.data
		FROM inspections i
		JOIN vehicles v ON v.id = i.vehicle_id
		JOIN LATERAL (SELECT data FROM reports
		              WHERE inspection_id = i.id AND kind = 'CUSTOMER'
		              ORDER BY version DESC LIMIT 1) r ON true
		WHERE v.plate = $1 AND i.id::text <> $2 AND i.started_at <= $3
		  AND EXISTS (SELECT 1 FROM jsonb_each(CASE WHEN jsonb_typeof(r.data->'wheels') = 'object'
		                                            THEN r.data->'wheels' ELSE '{}'::jsonb END) w
		              WHERE jsonb_typeof(w.value->'min_mm') = 'number')
		ORDER BY i.started_at DESC
		LIMIT 1`, NormalizePlate(plate), excludeID, before).Scan(&p.InspectionID, &p.StartedAt, &p.Data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *PG) DismissInspection(ctx context.Context, id string) error {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE inspections SET dismissed_at = now()
		WHERE id::text = $1 AND dismissed_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PG) ListReports(ctx context.Context, limit int) ([]ReportSummary, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT r.inspection_id::text, i.kind, v.plate, r.version, r.created_at, i.public_token,
		       coalesce(r.data->>'overall_status', ''), coalesce(r.data->>'summary_es', ''),
		       nullif(i.created_by, '')
		FROM (SELECT DISTINCT ON (inspection_id) inspection_id, version, created_at, data
		      FROM reports WHERE kind = 'CUSTOMER'
		      ORDER BY inspection_id, version DESC) r
		JOIN inspections i ON i.id = r.inspection_id
		JOIN vehicles v ON v.id = i.vehicle_id
		ORDER BY r.created_at DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ReportSummary, error) {
		var x ReportSummary
		err := r.Scan(&x.InspectionID, &x.Kind, &x.Plate, &x.Version, &x.CreatedAt, &x.PublicToken,
			&x.OverallStatus, &x.SummaryES, &x.CreatedBy)
		return x, err
	})
}

func (s *PG) AppendEvent(ctx context.Context, e events.Event, actor string) (int64, error) {
	var id int64
	data := e.Data
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	err := s.Pool.QueryRow(ctx, `INSERT INTO events (inspection_id, type, actor, data) VALUES ($1,$2,$3,$4) RETURNING id`,
		e.InspectionID, e.Type, actor, []byte(data)).Scan(&id)
	return id, err
}

func (s *PG) EventsSince(ctx context.Context, inspectionID string, afterID int64) ([]events.Event, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, type, at, data FROM events WHERE inspection_id=$1 AND id > $2 ORDER BY id`, inspectionID, afterID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (events.Event, error) {
		e := events.Event{InspectionID: inspectionID}
		var data []byte
		err := r.Scan(&e.ID, &e.Type, &e.At, &data)
		e.Data = data
		return e, err
	})
}

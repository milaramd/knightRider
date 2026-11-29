// Package schema holds the Go mirror of the JSON output contract in /schemas
// plus the shared enums. Every level package returns these types; the grading
// CLI and the API serialise them unchanged. Change a field here => change the
// JSON Schema file in the same commit.
package schema

import "errors"

// ErrNotImplemented is returned by scaffold stubs. The grading CLI turns it
// into {"ok":false,"error":"not implemented"} for that element.
var ErrNotImplemented = errors.New("not implemented")

const (
	TyreV1        = "rodi.tyre.v1"
	TreadV1       = "rodi.tread.v1"
	ReportV1      = "rodi.report.v1"
	ReportInputV1 = "rodi.report-input.v1"
	IntakeV1      = "rodi.intake.v1"
	CompareV1     = "rodi.compare.v1"

	// SideConvention: LEFT/RIGHT are the vehicle's own sides as seen from the
	// driver's seat. Never the camera's or the annotator's.
	SideConvention = "VEHICLE_DRIVER_SEAT"
)

type WheelPos string

const (
	FL WheelPos = "FL"
	FR WheelPos = "FR"
	RL WheelPos = "RL"
	RR WheelPos = "RR"
)

var WheelPositions = []WheelPos{FL, FR, RL, RR}

type Side string

const (
	Left   Side = "LEFT"
	Right  Side = "RIGHT"
	Center Side = "CENTER"
	Both   Side = "BOTH"
)

type TreadStatus string

const (
	Illegal TreadStatus = "ILLEGAL" // < 1.6 mm
	Change  TreadStatus = "CHANGE"  // [1.6, 3.0)
	Plan    TreadStatus = "PLAN"    // [3.0, 4.0]
	OK      TreadStatus = "OK"      // > 4.0
	Unknown TreadStatus = "UNKNOWN"
)

type DamageType string

const (
	Scratch DamageType = "SCRATCH"
	Scuff   DamageType = "SCUFF"
	Dent    DamageType = "DENT"
	Chip    DamageType = "CHIP"
	Crack   DamageType = "CRACK"
	Missing DamageType = "MISSING"
	Faded   DamageType = "FADED"
	Other   DamageType = "OTHER"
)

type DamageStatus string

const (
	Pending   DamageStatus = "PENDING"   // "Pendiente de verificar"
	Confirmed DamageStatus = "CONFIRMED" // "Confirmado" — only a human sets it
	Rejected  DamageStatus = "REJECTED"
)

// Envelope is embedded in every per-element output file.
type Envelope struct {
	Schema    string `json:"schema"`
	Level     int    `json:"level"`
	Element   string `json:"element"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

// Fail fills the envelope for a failed element.
func (e *Envelope) Fail(err error) {
	e.OK = false
	if err != nil {
		e.Error = err.Error()
	}
}

// ---------- L1 / L2 ----------

type OCRCandidate struct {
	Text    string  `json:"text"`
	Score   float64 `json:"score"`
	Variant string  `json:"variant,omitempty"`
	Image   string  `json:"image,omitempty"`
}

// TyreResult is rodi.tyre.v1. Pointer fields serialise as null when unknown;
// the contract says every numeric key is always present.
type TyreResult struct {
	Envelope
	Source           string             `json:"source"`
	Images           []string           `json:"images,omitempty"`
	RawText          *string            `json:"raw_text"`
	Normalized       *string            `json:"normalized"`
	TyreClass        *string            `json:"tyre_class"`
	WidthMM          *int               `json:"width_mm"`
	AspectPct        *int               `json:"aspect_pct"`
	Construction     *string            `json:"construction"`
	ZR               bool               `json:"zr"`
	RimIn            *float64           `json:"rim_in"`
	LoadIndex        *int               `json:"load_index"`
	LoadIndexDual    *int               `json:"load_index_dual"`
	LoadKG           *int               `json:"load_kg"`
	LoadKGDual       *int               `json:"load_kg_dual"`
	SpeedSymbol      *string            `json:"speed_symbol"`
	SpeedKMH         *int               `json:"speed_kmh"`
	SpeedOpenEnded   bool               `json:"speed_open_ended"`
	DOTRaw           *string            `json:"dot_raw"`
	DOTWeek          *int               `json:"dot_week"`
	DOTYear          *int               `json:"dot_year"`
	ManufacturedOn   *string            `json:"manufactured_on"`
	AgeYears         *int               `json:"age_years"`
	AgeMonths        *int               `json:"age_months"`
	Flags            []string           `json:"flags"`
	Warnings         []string           `json:"warnings"`
	Confidence       *float64           `json:"confidence"`
	FieldsConfidence map[string]float64 `json:"fields_confidence,omitempty"`
	Candidates       []OCRCandidate     `json:"candidates,omitempty"`
}

func NewTyreResult(level int, element, source string) *TyreResult {
	return &TyreResult{
		Envelope: Envelope{Schema: TyreV1, Level: level, Element: element},
		Source:   source, Flags: []string{}, Warnings: []string{},
	}
}

// ---------- L3 ----------

type Zone string

const (
	ZoneInner  Zone = "INNER"
	ZoneCenter Zone = "CENTER"
	ZoneOuter  Zone = "OUTER"
)

type ZoneReading struct {
	Zone           Zone     `json:"zone"`
	MM             *float64 `json:"mm"`
	Confidence     *float64 `json:"confidence,omitempty"`
	Image          string   `json:"image,omitempty"`
	NReadings      int      `json:"n_readings,omitempty"`
	ZoneAssignedBy string   `json:"zone_assigned_by,omitempty"`
}

// TreadResult is rodi.tread.v1.
type TreadResult struct {
	Envelope
	WheelPos    *WheelPos     `json:"wheel_pos,omitempty"`
	Images      []string      `json:"images"`
	InnerMM     *float64      `json:"inner_mm"`
	CenterMM    *float64      `json:"center_mm"`
	OuterMM     *float64      `json:"outer_mm"`
	MeanMM      *float64      `json:"mean_mm"`
	MinMM       *float64      `json:"min_mm"`
	Status      *TreadStatus  `json:"status"`
	Method      string        `json:"method"`
	Reference   *string       `json:"reference"`
	Confidence  *float64      `json:"confidence"`
	Zones       []ZoneReading `json:"zones"`
	Warnings    []string      `json:"warnings"`
	DebugImages []string      `json:"debug_images,omitempty"`
}

func NewTreadResult(element string) *TreadResult {
	return &TreadResult{
		Envelope: Envelope{Schema: TreadV1, Level: 3, Element: element},
		Images:   []string{}, Zones: []ZoneReading{}, Warnings: []string{},
	}
}

// ---------- L4 ----------

type Vehicle struct {
	Plate      *string `json:"plate"`
	MakeModel  *string `json:"make_model"`
	Color      *string `json:"color"`
	OdometerKM *int    `json:"odometer_km,omitempty"`
	OrderNo    *string `json:"order_no,omitempty"`
	Centre     *string `json:"centre,omitempty"`
}

type TyreSummary struct {
	Size        *string `json:"size"`
	LoadIndex   *int    `json:"load_index"`
	SpeedSymbol *string `json:"speed_symbol"`
	DOTWeek     *int    `json:"dot_week"`
	DOTYear     *int    `json:"dot_year"`
	AgeYears    *int    `json:"age_years"`
	Source      string  `json:"source"`
}

type WheelReport struct {
	WheelPos        WheelPos     `json:"wheel_pos"`
	InnerMM         *float64     `json:"inner_mm"`
	CenterMM        *float64     `json:"center_mm"`
	OuterMM         *float64     `json:"outer_mm"`
	MinMM           *float64     `json:"min_mm"`
	Status          TreadStatus  `json:"status"`
	TreadSource     string       `json:"tread_source"`
	TreadConfidence *float64     `json:"tread_confidence"`
	WearPattern     string       `json:"wear_pattern"`
	Tyre            *TyreSummary `json:"tyre"`
}

type AxleReport struct {
	Status TreadStatus `json:"status"`
	Action string      `json:"action"` // NONE | PLAN | REPLACE | REPLACE_NOW
	DiffMM *float64    `json:"diff_mm"`
}

type Recommendation struct {
	Code     string `json:"code"`
	Priority string `json:"priority"` // URGENT | ACTION | ADVICE | INFO
	Scope    string `json:"scope"`    // VEHICLE | AXLE_FRONT | AXLE_REAR | FL..RR
	TextES   string `json:"text_es"`
	TextCA   string `json:"text_ca,omitempty"`
	Estimate bool   `json:"estimate,omitempty"`
}

// WearHistory is the tread change since the vehicle's previous visit (L4).
type WearHistory struct {
	PreviousDate string                 `json:"previous_date"` // YYYY-MM-DD of the earlier visit
	Days         int                    `json:"days"`          // from previous_date to the current inspection day
	TextES       string                 `json:"text_es"`
	TextCA       string                 `json:"text_ca,omitempty"`
	Wheels       map[WheelPos]WheelWear `json:"wheels"` // only wheels measured on both visits
}

// WheelWear is one wheel's change since the previous visit. The month
// figures are estimates from the measured wear rate: [lo, hi] months.
type WheelWear struct {
	PreviousMM  float64  `json:"previous_mm"`
	MinMM       float64  `json:"min_mm"`
	DeltaMM     float64  `json:"delta_mm"`               // min_mm - previous_mm (negative = worn)
	MMPerMonth  *float64 `json:"mm_per_month"`           // measured wear rate; null when not usable
	MonthsTo3   *[2]int  `json:"months_to_3mm"`          // estimate; null when not computable
	MonthsTo16  *[2]int  `json:"months_to_1_6mm"`        // estimate; null when not computable
	TyreChanged bool     `json:"tyre_changed,omitempty"` // other tyre than at the previous visit (DOT differs or tread grew)
	TextES      string   `json:"text_es"`
	TextCA      string   `json:"text_ca,omitempty"`
}

// Report is rodi.report.v1.
type Report struct {
	Envelope
	GeneratedAt     string                   `json:"generated_at"`
	RefDate         string                   `json:"ref_date"`
	Lang            string                   `json:"lang"`
	Vehicle         Vehicle                  `json:"vehicle"`
	Wheels          map[WheelPos]WheelReport `json:"wheels"`
	Axles           map[string]AxleReport    `json:"axles"` // "front", "rear"
	OverallStatus   TreadStatus              `json:"overall_status"`
	Recommendations []Recommendation         `json:"recommendations"`
	SummaryES       string                   `json:"summary_es,omitempty"`
	// History compares with the same vehicle's previous finalized visit;
	// absent when there is none (never invented).
	History  *WearHistory `json:"history,omitempty"`
	HTMLPath *string      `json:"html_path,omitempty"`
	PDFPath  *string      `json:"pdf_path,omitempty"`
}

// ---------- L5 ----------

type VideoMeta struct {
	File      string   `json:"file"`
	DurationS *float64 `json:"duration_s"`
	FPS       *float64 `json:"fps"`
	Width     *int     `json:"width"`
	Height    *int     `json:"height"`
}

type Sector struct {
	View   string  `json:"view"` // FRONT, FRONT_LEFT, LEFT, ... (vehicle frame)
	TStart float64 `json:"t_start_s"`
	TEnd   float64 `json:"t_end_s"`
}

type Walk struct {
	Direction string     `json:"direction"` // CW | CCW | UNKNOWN (seen from above)
	Sectors   []Sector   `json:"sectors,omitempty"`
	Method    string     `json:"method,omitempty"`
	Keyframes []Keyframe `json:"keyframes,omitempty"` // evidence strip for the review UI
}

// Keyframe is one evidence frame of the walk-around (L5).
type Keyframe struct {
	T         float64 `json:"t_s"`
	View      string  `json:"view"`
	Path      string  `json:"path,omitempty"`
	Sharpness float64 `json:"sharpness,omitempty"`
}

type Evidence struct {
	FrameTS      float64   `json:"frame_t_s"`
	OverviewPath string    `json:"overview_path,omitempty"`
	CropPath     string    `json:"crop_path,omitempty"`
	BBox         []float64 `json:"bbox,omitempty"`
	MediaURL     string    `json:"media_url,omitempty"` // receptionist photo/video of a hand-added damage
}

type DiagramPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Damage struct {
	N             int           `json:"n"`
	ID            string        `json:"id,omitempty"`
	Part          string        `json:"part"`
	Side          Side          `json:"side"`
	Position      *string       `json:"position"`
	ZoneLabelES   string        `json:"zone_label_es"`
	Type          DamageType    `json:"type"`
	DescriptionES string        `json:"description_es"`
	Severity      *string       `json:"severity"`
	Confidence    float64       `json:"confidence"`
	Status        DamageStatus  `json:"status"`
	Source        string        `json:"source"` // AI | MANUAL
	TStartS       float64       `json:"t_start_s"`
	TEndS         float64       `json:"t_end_s"`
	Evidence      *Evidence     `json:"evidence,omitempty"`
	Diagram       *DiagramPoint `json:"diagram,omitempty"`
	GroupID       *string       `json:"group_id"`
	// ClientID is the idempotency key of a damage added by hand on the device
	// (generated there, sent with the POST): a retried POST returns the stored row.
	ClientID string `json:"client_id,omitempty"`
}

// Intake is rodi.intake.v1.
type Intake struct {
	Envelope
	SideConvention string    `json:"side_convention"`
	Vehicle        Vehicle   `json:"vehicle"`
	Video          VideoMeta `json:"video"`
	Walk           Walk      `json:"walk"`
	Damages        []Damage  `json:"damages"`
	NoDamageParts  []string  `json:"no_damage_parts"`
	SummaryES      string    `json:"summary_es,omitempty"`
	Notes          []string  `json:"notes,omitempty"`
	// DamageVideo is one take showing all the damage, recorded at review time.
	// When present it stands in for a per-damage photo.
	DamageVideo *DamageVideo `json:"damage_video,omitempty"`
}

// DamageVideo is the receptionist's single-take video of all the damage.
type DamageVideo struct {
	MediaURL string `json:"media_url"`
	Name     string `json:"name,omitempty"`
}

func NewIntake(element, file string) *Intake {
	return &Intake{
		Envelope:       Envelope{Schema: IntakeV1, Level: 5, Element: element},
		SideConvention: SideConvention,
		Video:          VideoMeta{File: file},
		Walk:           Walk{Direction: "UNKNOWN"},
		Damages:        []Damage{}, NoDamageParts: []string{},
	}
}

type CompareItem struct {
	CheckoutN     *int         `json:"checkout_n"`
	CheckinN      *int         `json:"checkin_n"`
	Part          string       `json:"part"`
	Side          Side         `json:"side"`
	Type          DamageType   `json:"type,omitempty"`
	MatchScore    *float64     `json:"match_score"`
	CheckinFrame  *string      `json:"checkin_frame"`
	CheckoutFrame *string      `json:"checkout_frame"`
	Status        DamageStatus `json:"status,omitempty"`
	// SimilarRejected is set only on a "new" item that looks like a proposal
	// the receptionist rejected at check-in (same part, side and type). It is
	// a hint that this may be a false alarm; the item stays new.
	SimilarRejected *SimilarRejected `json:"similar_rejected,omitempty"`
}

// SimilarRejected points at the check-in proposal a new check-out damage
// resembles.
type SimilarRejected struct {
	CheckinN int        `json:"checkin_n"`
	Part     string     `json:"part"`
	Type     DamageType `json:"type,omitempty"`
}

// Compare is rodi.compare.v1.
type Compare struct {
	Schema   string        `json:"schema"`
	OK       bool          `json:"ok"`
	Error    string        `json:"error,omitempty"`
	Checkin  string        `json:"checkin"`
	Checkout string        `json:"checkout"`
	New      []CompareItem `json:"new"`
	Existing []CompareItem `json:"existing"`
	NotSeen  []CompareItem `json:"not_seen"`
}

// Ptr is a helper for building results with optional fields.
func Ptr[T any](v T) *T { return &v }

// Package report implements L4: deterministic recommendation rules over the
// per-wheel tread/tyre data (rules.go), and rendering (render.go: html/template
// mirroring RODI's own PDF layout; pdf.go: Gotenberg or local headless Chrome).
// No LLM decides content; at most it rephrases (see LEVEL-BRIEFS).
package report

import (
	"context"
	"io"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// WheelInput is what we know about one wheel when the report is built.
type WheelInput struct {
	Tread       *schema.TreadResult
	Tyre        *schema.TyreResult
	TreadSource string // AUTO | CORRECTED | MANUAL | GAUGE | MISSING
	TyreSource  string
}

type Input struct {
	Element string
	Vehicle schema.Vehicle
	Wheels  map[schema.WheelPos]WheelInput
	RefDate time.Time
	Lang    string // "es" (default) | "ca"
	// Previous is the same vehicle's last finalized report, if any: the
	// engine then adds Report.History (wear since that visit). nil => none.
	Previous *PreviousVisit
	// InspectedAt is the day the current tread values were measured (the
	// inspection's start). The wear interval runs from Previous.Date to it,
	// not to RefDate: a report finalized or viewed later than the visit must
	// not stretch the interval. Zero => RefDate.
	InspectedAt time.Time
}

// PreviousVisit is what the wear history needs from an earlier visit.
type PreviousVisit struct {
	Date   time.Time // day of the earlier visit
	Wheels map[schema.WheelPos]PreviousWheel
}

// PreviousWheel is one wheel's tread minimum (and tyre DOT, to notice a
// tyre that was changed in between) at the earlier visit.
type PreviousWheel struct {
	MinMM   float64
	DOTWeek *int
	DOTYear *int
}

// Engine is L4 content: rules -> rodi.report.v1. Must be pure and unit-tested.
type Engine interface {
	Build(ctx context.Context, in Input) (*schema.Report, error)
}

// Renderer turns a report into customer HTML (mobile page /r/{token}) and PDF.
type Renderer interface {
	HTML(ctx context.Context, w io.Writer, r *schema.Report) error
	PDF(ctx context.Context, w io.Writer, r *schema.Report) error
}

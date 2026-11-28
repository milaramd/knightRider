// Package report implements L4 (option C, "explainer with constrained
// language"): deterministic recommendation rules over the per-wheel tread/tyre
// data (rules.go), bilingual es/ca templated sentences (text.go), an optional
// LLM rephrase behind the Rephraser interface whose output is accepted only if
// the post-filter (guard.go) finds no new/changed number, claim, position or
// brand, a wear-pattern diagram and a labelled months-to-change estimate
// (estimate.go), and rendering (render.go, pdf.go). Everything works with the
// LLM disabled; that is the default and what rodi-grade uses.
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
	TyreRaw     string // raw tyre code (grading input); decoded via Options.Decoder when Tyre is nil
}

type Input struct {
	Element string
	Vehicle schema.Vehicle
	Wheels  map[schema.WheelPos]WheelInput
	RefDate time.Time
	Lang    string // "es" (default) | "ca"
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

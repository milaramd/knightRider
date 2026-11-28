// Package report implements L4: deterministic recommendation rules over the
// per-wheel tread/tyre data, and rendering (HTML via html/template, PDF via
// Gotenberg). No LLM decides content; at most it rephrases (see LEVEL-BRIEFS).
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

type stubEngine struct{}

func NewEngine() Engine { return stubEngine{} }

func (stubEngine) Build(ctx context.Context, in Input) (*schema.Report, error) {
	return nil, schema.ErrNotImplemented
}

type stubRenderer struct{}

// NewRenderer: gotenbergURL "" disables PDF (HTML + browser print only).
func NewRenderer(gotenbergURL string) Renderer { return stubRenderer{} }

func (stubRenderer) HTML(ctx context.Context, w io.Writer, r *schema.Report) error {
	return schema.ErrNotImplemented
}

func (stubRenderer) PDF(ctx context.Context, w io.Writer, r *schema.Report) error {
	return schema.ErrNotImplemented
}

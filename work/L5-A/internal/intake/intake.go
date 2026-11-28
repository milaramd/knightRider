// Package intake implements L5: 360° walk-around video -> located damage list
// (rodi.intake.v1), the intake sheet rendering, and check-in/check-out compare.
// Frame decoding/ML runs in the worker; orchestration, localisation rules,
// dedup and the human-confirmation state machine live here.
package intake

import (
	"context"
	"io"

	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

type AnalyzeOptions struct {
	Element  string
	Plate    string
	FramesTo string // directory for keyframes/crops (evidence paths)
	UseCloud bool   // RODI_USE_CLOUD=1: hosted VLM allowed (declared in README)
}

// Analyzer is L5 core. Every AI damage it returns MUST have Status=PENDING.
type Analyzer interface {
	Analyze(ctx context.Context, v media.Video, opt AnalyzeOptions) (*schema.Intake, error)
}

// Comparer is the L5 extra: check-in vs check-out.
type Comparer interface {
	Compare(ctx context.Context, checkin, checkout *schema.Intake) (*schema.Compare, error)
}

// SheetRenderer renders the RODI-style intake sheet (HTML/PDF).
type SheetRenderer interface {
	HTML(ctx context.Context, w io.Writer, in *schema.Intake) error
	PDF(ctx context.Context, w io.Writer, in *schema.Intake) error
}

type stubComparer struct{}

func NewComparer() Comparer { return stubComparer{} }

func (stubComparer) Compare(ctx context.Context, a, b *schema.Intake) (*schema.Compare, error) {
	return nil, schema.ErrNotImplemented
}

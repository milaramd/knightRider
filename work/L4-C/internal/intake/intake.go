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

type stubAnalyzer struct{}

func NewAnalyzer(workerURL string) Analyzer { return stubAnalyzer{} }

func (stubAnalyzer) Analyze(ctx context.Context, v media.Video, opt AnalyzeOptions) (*schema.Intake, error) {
	return nil, schema.ErrNotImplemented
}

type stubComparer struct{}

func NewComparer() Comparer { return stubComparer{} }

func (stubComparer) Compare(ctx context.Context, a, b *schema.Intake) (*schema.Compare, error) {
	return nil, schema.ErrNotImplemented
}

// Metrics is the offline L5 evaluation against testdata/l5/*.gt.json.
type Metrics struct {
	Video        string  `json:"video"`
	GTItems      int     `json:"gt_items"`
	Predicted    int     `json:"predicted"`
	Matched      int     `json:"matched"`      // same side + (part or alt_part)
	SideCorrect  int     `json:"side_correct"` // matched part, correct side
	Recall       float64 `json:"recall"`
	Precision    float64 `json:"precision"`
	TimeOverlapS float64 `json:"time_overlap_s"`
}

// Evaluate scores a prediction against ground truth (to be implemented by the
// L5 work package; matching rule is documented in LEVEL-BRIEFS.md).
func Evaluate(gt *GroundTruth, pred *schema.Intake) (*Metrics, error) {
	return nil, schema.ErrNotImplemented
}

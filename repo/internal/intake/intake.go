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
	// Progress, when set, is told each stage as it starts (StageCues,
	// StageKeyframes, StageProposals) with the overall fraction done (0..1).
	Progress func(stage string, done float64)
}

// Analysis stages reported through AnalyzeOptions.Progress.
const (
	StageCues      = "cues"      // decoding the video: motion and sharpness per sample
	StageKeyframes = "keyframes" // picking and extracting the sharpest frame of each view
	StageProposals = "proposals" // damage detectors on the frames
)

func (o AnalyzeOptions) report(stage string, done float64) {
	if o.Progress != nil {
		o.Progress(stage, done)
	}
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

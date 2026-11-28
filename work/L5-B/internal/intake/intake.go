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

// NewAnalyzer returns the option-B analyzer (local YOLO models in the worker,
// fusion/HMM/dedup in Go). See analyze.go.
func NewAnalyzer(workerURL string) Analyzer { return NewLocalModelAnalyzer(workerURL) }

// NewComparer returns the check-in/check-out comparer without embeddings
// (part/side/type/time only). Use NewEmbeddingComparer for crop similarity.
func NewComparer() Comparer { return &EmbeddingComparer{} }

// Metrics is the offline L5 evaluation against testdata/l5/*.gt.json.
type Metrics struct {
	Video           string  `json:"video"`
	GTItems         int     `json:"gt_items"`
	GTConfirmed     int     `json:"gt_confirmed"` // pdf_status=CONFIRMED
	Predicted       int     `json:"predicted"`
	Matched         int     `json:"matched"`           // one-to-one: side + (part or alt_part) + time ±2 s
	MatchedConfirm  int     `json:"matched_confirmed"` // of GTConfirmed
	PartTimeMatched int     `json:"part_time_matched"` // GT items with a part+time match on any side
	SideCorrect     int     `json:"side_correct"`      // of PartTimeMatched, also on the right side
	Recall          float64 `json:"recall"`
	RecallConfirmed float64 `json:"recall_confirmed"`
	Precision       float64 `json:"precision"`
	SideAccuracy    float64 `json:"side_accuracy"`
	FPPerMin        float64 `json:"fp_per_min"`
	TimeOverlapS    float64 `json:"time_overlap_s"` // tolerance used
}

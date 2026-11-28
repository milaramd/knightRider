// Package tyrecode implements L1 (decode transcribed sidewall text) and the
// Go side of L2 (turn OCR candidates from the worker into a validated
// rodi.tyre.v1). The L1 grammar is the L2 validator: build it first.
package tyrecode

import (
	"context"
	"time"

	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// Decoder is L1. Must be pure, deterministic and offline. `ref` is the
// reference date for age (CLI --ref-date). Return a result with OK=false and
// Warnings rather than an error for malformed input; reserve error for bugs.
type Decoder interface {
	Decode(ctx context.Context, element, raw string, ref time.Time) (*schema.TyreResult, error)
}

// Scorer is the L1 grammar exposed to L2: it parses a (possibly noisy) OCR
// string and returns the partial result plus a plausibility score in [0,1]
// (all fields valid and mutually consistent => close to 1). L2 ranks OCR
// candidates with it, so L1 implementations must provide it.
type Scorer interface {
	Score(text string, ref time.Time) (*schema.TyreResult, float64)
}

// SidewallReader is L2: 1..n photos of one tyre sidewall -> rodi.tyre.v1.
// Implementations call the inference worker (/ocr/sidewall) and validate
// candidates with a Decoder.
type SidewallReader interface {
	Read(ctx context.Context, element string, images []media.Image, ref time.Time) (*schema.TyreResult, error)
}

// NewDecoder returns the L1 implementation: the hand-written tokenizer +
// field state machine in decoder.go (review: option B). age_years follows
// $RODI_AGE_MODE (completed|calendar, default completed).
func NewDecoder() Decoder { return &Parser{AgeMode: AgeModeFromEnv()} }

// NewDecoderWithAge is NewDecoder with an explicit age policy (rodi-grade --age-mode).
func NewDecoderWithAge(m AgeMode) Decoder { return &Parser{AgeMode: m} }

// NewScorer returns the L1 grammar as an L2 plausibility scorer. Candidates
// (candidates.go) enumerates bounded repairs of an OCR string; every
// candidate it returns has been re-decoded by this same parser.
func NewScorer() Scorer { return &Parser{AgeMode: AgeModeFromEnv()} }

type stubSidewall struct{}

// NewSidewallReader returns the current L2 implementation (stub until merged).
func NewSidewallReader(workerURL string, dec Decoder) SidewallReader { return stubSidewall{} }

func (stubSidewall) Read(ctx context.Context, element string, images []media.Image, ref time.Time) (*schema.TyreResult, error) {
	return nil, schema.ErrNotImplemented
}

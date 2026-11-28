package tyrecode

// Scorer side of option B. The plausibility itself is computed in build()
// (decoder.go) from the same per-field scores the decoder uses, so L1 and L2
// can never drift apart:
//
//	score = 0.5*size + 0.3*load_speed + (0.2 if DOT valid else 0.05)*dot
//	        +0.03 if load index plausible for the width, -0.10 if not
//	        x (1 - 0.5 * junk_alnum_runes / all_alnum_runes)
//
// where each field score is 1 - 0.1*OCR repairs - structural penalties
// (unusual width/aspect/rim, LI not in table, missing separators, ...).

import (
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Score implements Scorer: same parse, plus a plausibility in [0,1].
func (p Parser) Score(text string, ref time.Time) (*schema.TyreResult, float64) {
	if strings.TrimSpace(text) == "" {
		return nil, 0
	}
	_, pr := parse(text)
	return build(text, pr, ref, p.AgeMode, 2, "", "ocr")
}

// loadPlausible: a deliberately wide band (about ±25 LI around a linear fit
// of passenger/LCV sizes). Used only for warnings and L2 ranking, never to
// change a value.
func loadPlausible(li, width int) bool {
	lo := 0.30*float64(width) + 10
	hi := 0.30*float64(width) + 60
	return float64(li) >= lo && float64(li) <= hi
}

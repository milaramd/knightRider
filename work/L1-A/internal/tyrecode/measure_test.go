package tyrecode

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestMeasureOCRConfusion (L1_MEASURE=1) corrupts ONE digit of each repo case
// into its usual OCR look-alike letter and counts how often size + service
// description still decode exactly. Measurement only; never fails.
func TestMeasureOCRConfusion(t *testing.T) {
	if os.Getenv("L1_MEASURE") == "" {
		t.Skip("set L1_MEASURE=1")
	}
	inv := map[byte]byte{'0': 'O', '1': 'I', '5': 'S', '8': 'B', '2': 'Z', '6': 'G', '7': 'T'}
	b, _ := os.ReadFile("../../testdata/l1/cases.json")
	var cs l1Cases
	_ = json.Unmarshal(b, &cs)
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	dec := NewScorer()
	key := func(text string) string {
		r, _ := dec.Score(text, ref)
		p := func(v *int) string {
			if v == nil {
				return "-"
			}
			return fmt.Sprint(*v)
		}
		sym := "-"
		if r.SpeedSymbol != nil {
			sym = *r.SpeedSymbol
		}
		rim := "-"
		if r.RimIn != nil {
			rim = fmt.Sprint(*r.RimIn)
		}
		return p(r.WidthMM) + p(r.AspectPct) + rim + p(r.LoadIndex) + p(r.LoadIndexDual) + sym + p(r.DOTWeek) + p(r.DOTYear)
	}
	total, exact, wrongNotFlagged := 0, 0, 0
	for _, c := range cs.Cases {
		want := key(c.Input)
		for i := 0; i < len(c.Input); i++ {
			l, ok := inv[c.Input[i]]
			if !ok {
				continue
			}
			mut := c.Input[:i] + string(l) + c.Input[i+1:]
			total++
			got := key(mut)
			r, _ := dec.Score(mut, ref)
			if got == want {
				exact++
			} else {
				if os.Getenv("L1_MEASURE") == "v" {
					t.Logf("miss %q -> %s want %s", mut, got, want)
				}
				if *r.Confidence != 1 {
					continue
				}
				wrongNotFlagged++
				t.Logf("silent miss: %q -> %s (want %s)", mut, got, want)
			}
		}
	}
	t.Logf("single-digit OCR confusions: %d variants, %d exact (%.1f%%), %d wrong with confidence 1.0",
		total, exact, 100*float64(exact)/float64(total), wrongNotFlagged)
}

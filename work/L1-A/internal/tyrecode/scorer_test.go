package tyrecode

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

var _ Scorer = NewScorer()

func TestScorerOrdering(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	sc := NewScorer()
	// Each string must score strictly lower than the one before it.
	ladder := []string{
		"205/55 R16 91V DOT 3423", // complete, clean
		"205/55 R16 91V",          // no DOT
		"2O5/55 R16 91V",          // needed OCR repair
		"205/55 R16",              // size only
		"205 55 16",               // size only, construction assumed
		"DOT 3423",                // DOT only
		"hello world",             // nothing
	}
	prev := 2.0
	for _, s := range ladder {
		_, v := sc.Score(s, ref)
		if v >= prev || v < 0 || v > 1 {
			t.Errorf("%q scored %.2f, want < %.2f and in [0,1]", s, v, prev)
		}
		prev = v
	}
	// L2 use: the true reading must beat typical OCR near-misses.
	_, good := sc.Score("225/45 R17 94W XL", ref)
	for _, bad := range []string{"225/45 R17 94", "225/4 R17 94W", "22/45 R17 94W", "225/45 R1 94W"} {
		if _, v := sc.Score(bad, ref); v >= good {
			t.Errorf("near-miss %q scored %.2f >= true %.2f", bad, v, good)
		}
	}
}

func TestDecodeDeterministic(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	d := NewDecoder()
	a, _ := d.Decode(context.Background(), "x", "2O5/5S R1G 9IV DOT 34Z3", ref)
	b, _ := d.Decode(context.Background(), "x", "2O5/5S R1G 9IV DOT 34Z3", ref)
	a.ElapsedMS, b.ElapsedMS = 0, 0
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatalf("non-deterministic:\n%s\n%s", ja, jb)
	}
}

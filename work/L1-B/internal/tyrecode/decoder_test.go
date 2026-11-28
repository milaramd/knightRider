package tyrecode

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

func runCaseFile(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cs l1Cases
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	ref, _ := time.Parse("2006-01-02", cs.RefDate)
	dec := NewDecoder()
	for _, c := range cs.Cases {
		t.Run(c.ID, func(t *testing.T) {
			res, err := dec.Decode(context.Background(), c.ID, c.Input, ref)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(res)
			var got map[string]any
			_ = json.Unmarshal(raw, &got)
			for k, want := range c.Expect {
				if fmt.Sprint(got[k]) != fmt.Sprint(want) {
					t.Errorf("%s: got %v want %v  (%s)", k, got[k], want, raw)
				}
			}
			for _, f := range c.FlagsInclude {
				if !slices.Contains(res.Flags, f) {
					t.Errorf("flags %v missing %s", res.Flags, f)
				}
			}
			for _, w := range c.WarningsInclude {
				if !slices.Contains(res.Warnings, w) {
					t.Errorf("warnings %v missing %s", res.Warnings, w)
				}
			}
		})
	}
}

func TestL1Adversarial(t *testing.T) { runCaseFile(t, "../../testdata/l1/adversarial.json") }

// Clean, well-formed input must report confidence 1.0 and no OCR repair.
func TestCleanConfidence(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	for _, in := range []string{"205/55 R16 91V DOT XXXX XXXX 3423", "225/45 ZR17 94W XL", "215/65 R16C 109/107R"} {
		r, _ := NewDecoder().Decode(context.Background(), "x", in, ref)
		if *r.Confidence != 1 || slices.Contains(r.Warnings, "OCR_REPAIRED") {
			t.Errorf("%q: conf %v warnings %v", in, *r.Confidence, r.Warnings)
		}
	}
}

// Determinism: same input, same bytes.
func TestDeterministic(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	in := "MICHELIN 2O5/55R1691VXL D0T EX2X 34Z3 junk"
	a, _ := NewDecoder().Decode(context.Background(), "x", in, ref)
	b, _ := NewDecoder().Decode(context.Background(), "x", in, ref)
	a.ElapsedMS, b.ElapsedMS = 0, 0
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatalf("non-deterministic:\n%s\n%s", ja, jb)
	}
}

// Scorer contract: full valid > partial > garbage; junk and repairs lower it.
func TestScorerOrdering(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	sc := NewScorer()
	score := func(s string) float64 { _, v := sc.Score(s, ref); return v }
	full := score("205/55 R16 91V DOT 3423")
	noDot := score("205/55 R16 91V")
	repaired := score("2O5/55 RI6 9IV DOT 3423")
	sizeOnly := score("205/55 R16")
	dotOnly := score("DOT 3423")
	junky := score("XQ7 KK 205/55 R16 91V DOT 3423 ZZZZZZZ")
	implausible := score("205/55 R16 19V DOT 3423") // 91 read as 19
	garbage := score("HELLO WORLD")
	t.Logf("full=%.2f noDot=%.2f repaired=%.2f sizeOnly=%.2f dotOnly=%.2f junky=%.2f implausibleLI=%.2f garbage=%.2f",
		full, noDot, repaired, sizeOnly, dotOnly, junky, implausible, garbage)
	if !(full >= 0.95 && full > noDot && noDot > sizeOnly && sizeOnly > dotOnly && dotOnly > garbage) {
		t.Error("partial-credit ordering broken")
	}
	if !(repaired < full && junky < full && implausible < full) {
		t.Error("repairs/junk/implausible LI must lower the score")
	}
	if garbage != 0 {
		t.Errorf("garbage score %v", garbage)
	}
}

func BenchmarkDecode(b *testing.B) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	d := NewDecoder()
	for i := 0; i < b.N; i++ {
		_, _ = d.Decode(context.Background(), "x", "MICHELIN 2O5/55R1691VXL D0T EX2X 34Z3", ref)
	}
}

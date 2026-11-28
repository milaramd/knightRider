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

// TestL1CaseFiles runs every merged case set in testdata/l1 (cases.json is
// run by TestL1Cases). Same expect format; see REVIEW.md for provenance.
func TestL1CaseFiles(t *testing.T) {
	for _, f := range []string{"hard_cases.json", "adversarial.json", "c_adversarial.json"} {
		t.Run(f, func(t *testing.T) { runCaseFile(t, "../../testdata/l1/"+f) })
	}
}

// Age policy (ARCHITECTURE §10 Q4): both modes reproduce the brief example
// at the hackathon date; they differ for a tyre made late in the year.
func TestAgeModes(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		in                  string
		completed, calendar int
		months              int
	}{
		{"205/55 R16 91V DOT XXXX XXXX 3423", 3, 3, 39}, // "setmana 34 de 2023: 3 anys"
		{"205/55 R16 91V DOT 5023", 2, 3, 35},           // made 2023-12-11
		{"205/55 R16 91V DOT 0120", 6, 6, 82},           // ISO week 1 of 2020 starts 2019-12-30
	}
	for _, c := range cases {
		for _, m := range []AgeMode{AgeCompleted, AgeCalendar} {
			r, _ := NewDecoderWithAge(m).Decode(context.Background(), "x", c.in, ref)
			want := c.completed
			if m == AgeCalendar {
				want = c.calendar
			}
			if r.AgeYears == nil || *r.AgeYears != want || *r.AgeMonths != c.months {
				t.Errorf("%s %q: age %v/%v want %d/%d", m, c.in, r.AgeYears, r.AgeMonths, want, c.months)
			}
		}
	}
	if m, err := ParseAgeMode("yeardiff"); err != nil || m != AgeCalendar {
		t.Error("yeardiff alias")
	}
	if _, err := ParseAgeMode("bogus"); err == nil {
		t.Error("bogus mode accepted")
	}
}

func TestNeverGuessLoadOrSpeed(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	r, _ := NewDecoder().Decode(context.Background(), "t", "205/55 R16 59V", ref)
	if r.LoadKG != nil || r.LoadIndex == nil || *r.LoadIndex != 59 {
		t.Fatalf("LI 59 is not in the table: load_kg must be null, got %v", r.LoadKG)
	}
	r, _ = NewDecoder().Decode(context.Background(), "t", "195/65 R15 91B", ref)
	if r.SpeedKMH != nil || r.SpeedSymbol == nil || *r.SpeedSymbol != "B" || !slices.Contains(r.Warnings, "SPEED_SYMBOL_UNKNOWN") {
		t.Fatalf("speed B is not in the table: want symbol B, km/h null, warning; got %v %v %v", r.SpeedSymbol, r.SpeedKMH, r.Warnings)
	}
}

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

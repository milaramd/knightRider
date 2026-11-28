package tyrecode

import (
	"context"
	"slices"
	"testing"
	"time"
)

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

// Adversarial L1 inputs (brief list + OCR-ish noise). want = canonical form.
var adversarial = []struct {
	in, want string
	warn     string // must be present ("" = none required)
	repaired bool
}{
	{"205/55R1691V", "205/55 R16 91V", "", false},
	{"205 55 16", "205/55 R16", WConstrAssumed, false},
	{"205/55 16 91V", "205/55 R16 91V", WConstrAssumed, false},
	{"DOT3423", "DOT 3423", "", false},
	{"R16C", "", WNothingDecoded, false},
	{"215/65R16C 109/107R", "215/65 R16C 109/107R", "", false},
	{"LT245/75R16 120/116S", "LT245/75 R16 120/116S", "", false},
	{"205/55 R16 91 V", "205/55 R16 91V", "", false},
	{"205/55 r16 91v xl dot 4521", "205/55 R16 91V XL DOT 4521", "", false},
	{"2O5/55 R16 91V", "205/55 R16 91V", WRepaired, true},
	{"205/55 R16 9IV", "205/55 R16 91V", WRepaired, true},
	{"205/S5 R16 91V", "205/55 R16 91V", WRepaired, true},
	{"205/55 R16 91V DOT 34Z3", "205/55 R16 91V DOT 3423", WRepaired, true},
	{"205/55 R16 91V ### ZZZ", "205/55 R16 91V", WJunkIgnored, false},
	{"MICHELIN PRIMACY 4 205/55 R16 91V DOT 3423", "205/55 R16 91V DOT 3423", WJunkIgnored, false},
	{"205/55 R16 91V TUBELESS", "205/55 R16 91V", "", false},
	{"20555R16 91V", "205/55 R16 91V", WSizeSepMissing, false},
	{"205 55 R16 91V", "205/55 R16 91V", WSizeSepMissing, false},
	{"225/45ZR17 94W", "225/45 ZR17 94W", "", false},
	{"225/45 ZR17", "225/45 ZR17", WZRWithoutSpeed, false},
	{"235/40 ZR18 95(Y)", "235/40 ZR18 (95Y)", "", false},
	{"205/55 R16 91V M+S 3PMSF", "205/55 R16 91V M+S 3PMSF", "", false},
	{"205/55 R16 91V M/S", "205/55 R16 91V M+S", "", false},
	{"225/50 R17 98W EXTRA LOAD", "225/50 R17 98W XL", "", false},
	{"225/50 R17 94W RUNFLAT", "225/50 R17 94W RFT", "", false},
	{"205/55 R16 91V 3423", "205/55 R16 91V DOT 3423", WDOTPrefixMissing, false},
	{"DOT 3423 205/55 R16 91V", "205/55 R16 91V DOT 3423", WOutOfOrder, false},
	{"205/55 R16 99V", "205/55 R16 99V", "", false},
	{"205/55 R16 59V", "205/55 R16 59V", WLoadIndexUnknown, false},
	{"205/55 R16 91V DOT 0023", "205/55 R16 91V DOT 0023", WDOTWeekInvalid, false},
	{"205/55 R16 91V DOT 3427", "205/55 R16 91V DOT 3427", WDOTInFuture, false},
	{"205/55 R16 91V DOT EJ 3H 8C9X 3423", "205/55 R16 91V DOT 3423", "", false},
	{"  205／55   R16\t91V  ", "205/55 R16 91V", "", false},
	{"P215/65R15 95H", "P215/65 R15 95H", "", false},
	{"6.00-16", "", WNothingDecoded, false},
	{"91V", "91V", WSizeUnparsed, false},
	{"hello world", "", WNothingDecoded, false},
	{"", "", WNothingDecoded, false},
	{"185/65R15 88T XL RF", "185/65 R15 88T XL RF", "", false},
	{"195/75R16C 107/105R", "195/75 R16C 107/105R", "", false},
}

func TestAdversarialDecode(t *testing.T) {
	dec := NewDecoder()
	for _, c := range adversarial {
		r, err := dec.Decode(context.Background(), "t", c.in, ref)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		got := ""
		if r.Normalized != nil {
			got = *r.Normalized
		}
		if got != c.want {
			t.Errorf("%q: normalized %q want %q (warnings %v)", c.in, got, c.want, r.Warnings)
		}
		if c.warn != "" && !slices.Contains(r.Warnings, c.warn) {
			t.Errorf("%q: warnings %v missing %s", c.in, r.Warnings, c.warn)
		}
		if rep := slices.Contains(r.Warnings, WRepaired); rep != c.repaired {
			t.Errorf("%q: repaired=%v want %v", c.in, rep, c.repaired)
		}
		if r.Confidence == nil {
			t.Errorf("%q: confidence nil", c.in)
		} else if !c.repaired && c.warn == "" && *r.Confidence != 1 {
			t.Errorf("%q: clean parse confidence %v want 1", c.in, *r.Confidence)
		} else if c.repaired && *r.Confidence >= 1 {
			t.Errorf("%q: repaired confidence %v must be < 1", c.in, *r.Confidence)
		}
	}
	if len(adversarial) < 30 {
		t.Fatal("brief asks for 30+ adversarial strings")
	}
}

func TestNeverGuessLoadOrSpeed(t *testing.T) {
	r, _ := NewDecoder().Decode(context.Background(), "t", "205/55 R16 59V", ref)
	if r.LoadKG != nil || r.LoadIndex == nil || *r.LoadIndex != 59 {
		t.Fatalf("LI 59 is not in the table: load_kg must be null, got %v", r.LoadKG)
	}
}

func TestScorerOrdersClean(t *testing.T) {
	s := NewScorer()
	_, full := s.Score("205/55 R16 91V DOT 3423", ref)
	_, sizeOnly := s.Score("205/55 R16", ref)
	_, dotOnly := s.Score("DOT 3423", ref)
	_, repaired := s.Score("2O5/55 R16 91V DOT 3423", ref)
	_, bad := s.Score("205/55 R16 59V", ref)
	_, garbage := s.Score("lorem ipsum", ref)
	if !(full > repaired && repaired > sizeOnly && sizeOnly > dotOnly && dotOnly > garbage) {
		t.Errorf("ordering broken: full %.3f repaired %.3f size %.3f dot %.3f garbage %.3f", full, repaired, sizeOnly, dotOnly, garbage)
	}
	if full < 0.95 {
		t.Errorf("clean full code should score ~1, got %.3f", full)
	}
	if bad >= full {
		t.Errorf("unknown LI must be penalised: %.3f vs %.3f", bad, full)
	}
	for _, v := range []float64{full, sizeOnly, dotOnly, repaired, bad, garbage} {
		if v < 0 || v > 1 {
			t.Errorf("score out of [0,1]: %v", v)
		}
	}
}

func TestCandidatesTop(t *testing.T) {
	cases := []struct{ in, want string }{
		{"2OS/SS R16 9IV", "205/55 R16 91V"},
		{"205155 R16 91V", "205/55 R16 91V"},
		{"205/55 R16 91V D0T 3423", "205/55 R16 91V DOT 3423"},
		{"205/55 R1 6 91V", "205/55 R16 91V"},
		{"205/55 R16 9 1V", "205/55 R16 91V"},
		{"2O5/55 R16 91V", "205/55 R16 91V"},
	}
	for _, c := range cases {
		cs := Candidates(c.in, ref)
		if len(cs) == 0 || cs[0].Normalized != c.want {
			var got []string
			for _, x := range cs {
				got = append(got, x.Normalized)
			}
			t.Errorf("%q: top %v want %q", c.in, got, c.want)
		}
	}
}

func TestDeterministic(t *testing.T) {
	a := Candidates("2O5/S5 R1G 9lV D0T 34Z3", ref)
	for i := 0; i < 5; i++ {
		b := Candidates("2O5/S5 R1G 9lV D0T 34Z3", ref)
		if len(a) != len(b) {
			t.Fatal("non-deterministic length")
		}
		for j := range a {
			if a[j].Normalized != b[j].Normalized || a[j].Score != b[j].Score {
				t.Fatalf("non-deterministic at %d: %v vs %v", j, a[j], b[j])
			}
		}
	}
}

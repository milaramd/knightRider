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

var candRef = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

func TestCandidatesTop(t *testing.T) {
	cases := []struct{ in, want string }{
		{"205/55 R16 91V DOT 3423", "205/55 R16 91V DOT 3423"}, // clean: literal wins
		{"2OS/SS R16 9IV", "205/55 R16 91V"},
		{"205155 R16 91V", "205/55 R16 91V"},
		{"205/55 R16 91V D0T 3423", "205/55 R16 91V DOT 3423"},
		{"205/55 R1 6 91V", "205/55 R16 91V"},
		{"2O5/55 R16 91V", "205/55 R16 91V"},
		{"205/55 R16 91VV", "205/55 R16 91W"},
	}
	for _, c := range cases {
		cs := Candidates(c.in, candRef)
		if len(cs) == 0 || cs[0].Normalized != c.want {
			var got []string
			for _, x := range cs {
				got = append(got, x.Normalized)
			}
			t.Errorf("%q: top %v want %q", c.in, got, c.want)
		}
	}
	if cs := Candidates("205/55 R16 91V", candRef); cs[0].Cost != 0 || cs[0].Normalized != "205/55 R16 91V" {
		t.Errorf("clean literal must rank first at cost 0, got %+v", cs[0])
	}
}

// Every candidate's Result is what the L1 decoder says about its Text: L1
// and L2 share one grammar for values.
func TestCandidatesAgreeWithDecoder(t *testing.T) {
	dec := NewDecoderWithAge(AgeCompleted)
	for _, in := range []string{"2O5/S5 R1G 9lV D0T 34Z3", "205/55 R16 9 1V XL", "LT245/75R16 120I116S"} {
		for _, c := range CandidatesWith(in, Options{Ref: candRef, SemanticRepairs: true}) {
			r, _ := dec.Decode(context.Background(), "x", c.Text, candRef)
			a, b := fieldMap(r), fieldMap(c.Result)
			if fmt.Sprint(a) != fmt.Sprint(b) {
				t.Errorf("%q -> %q: candidate result %v != decoder %v", in, c.Text, b, a)
			}
			if c.Score < 0 || c.Score > 1 {
				t.Errorf("score out of range %v", c.Score)
			}
		}
	}
}

func TestCandidatesDeterministic(t *testing.T) {
	a := Candidates("2O5/S5 R1G 9lV D0T 34Z3", candRef)
	for i := 0; i < 3; i++ {
		b := Candidates("2O5/S5 R1G 9lV D0T 34Z3", candRef)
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

// TestCandidatesRanking: top-1/top-3 of Candidates on the frozen noise
// corpora. Default: a small fixed slice as a regression floor. With
// RODI_L1_EVAL=1 the whole corpus runs (minutes) and the table is logged.
func TestCandidatesRanking(t *testing.T) {
	lines := loadNoise(t)
	full := os.Getenv("RODI_L1_EVAL") != ""
	if !full {
		var sub []noiseLine // every 20th C-noise line: mixed in/out-of-model, N1-N4
		k := 0
		for _, n := range lines {
			if n.Set == "C-noise" {
				if k%20 == 0 {
					sub = append(sub, n)
				}
				k++
			}
		}
		lines = sub
	}
	dec := NewDecoderWithAge(AgeCompleted)
	type agg struct{ n, lit, top1, top3 int }
	stats := map[string]*agg{}
	truth := map[string]string{}
	for _, n := range lines {
		if _, ok := truth[n.Truth]; !ok {
			r, _ := dec.Decode(context.Background(), "t", n.Truth, candRef)
			b, _ := json.Marshal(fieldMap(r))
			truth[n.Truth] = string(b)
		}
		want := truth[n.Truth]
		r, _ := dec.Decode(context.Background(), "x", n.Text, candRef)
		lb, _ := json.Marshal(fieldMap(r))
		cs := Candidates(n.Text, candRef)
		hit := func(k int) bool {
			for i := 0; i < min(k, len(cs)); i++ {
				b, _ := json.Marshal(fieldMap(cs[i].Result))
				if string(b) == want {
					return true
				}
			}
			return false
		}
		grp := n.Set + map[bool]string{true: " in-model", false: " out-of-model"}[n.InModel]
		for _, g := range []string{grp, "ALL"} {
			a := stats[g]
			if a == nil {
				a = &agg{}
				stats[g] = a
			}
			a.n++
			if string(lb) == want {
				a.lit++
			}
			if hit(1) {
				a.top1++
			}
			if hit(3) {
				a.top3++
			}
		}
	}
	var keys []string
	for k := range stats {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		a := stats[k]
		t.Logf("%-26s n=%4d  Decode %.1f%%  Candidates top-1 %.1f%%  top-3 %.1f%%", k, a.n,
			100*float64(a.lit)/float64(a.n), 100*float64(a.top1)/float64(a.n), 100*float64(a.top3)/float64(a.n))
	}
	// Floors a few points under the review measurement on this slice
	// (126 strings: Decode 36.5%, top-1 50.0%, top-3 61.1%).
	if a := stats["ALL"]; !full && (a.top1 < a.n*45/100 || a.top3 < a.n*56/100 || a.top1 <= a.lit) {
		t.Errorf("ranking regressed: top1 %d/%d top3 %d/%d (Decode %d)", a.top1, a.n, a.top3, a.n, a.lit)
	}
}

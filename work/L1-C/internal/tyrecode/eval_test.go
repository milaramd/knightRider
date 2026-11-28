package tyrecode

// Candidate-ranking evaluation on synthetic OCR noise.
//
//	RODI_L1_EVAL=1 go test ./internal/tyrecode -run TestCandidateRankingEval -v
//
// Ground truth = testdata/l1/cases.json inputs + gtExtra (common EU sizes with
// their usual LI/speed, seeded DOT dates and flags). Each truth string gets
// noisy variants from a seeded noise model. Ops are tagged in-model (the
// enumerator has a matching repair: confusions, separators, case) or
// out-of-model (random digit substitution, random deletion, duplicated byte,
// random letter insertion) so the report does not just measure the repair
// table against itself. Without the env var a small fixed-seed subset runs as
// a regression floor.

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var gtExtra = []string{
	"205/55 R16 91V", "195/65 R15 91H", "225/45 R17 94W XL", "185/65 R15 88T", "175/65 R14 82T",
	"215/55 R17 94V", "225/40 R18 92Y XL", "235/45 R18 98Y XL", "205/60 R16 92H", "195/55 R16 87V",
	"215/60 R16 99H XL", "225/55 R17 101W XL", "235/55 R19 105V XL", "255/35 R19 96Y XL", "245/40 R18 97Y XL",
	"185/60 R14 82H", "165/70 R14 81T", "155/65 R14 75T", "215/65 R16C 109/107R", "195/75 R16C 107/105R",
	"225/65 R16C 112/110R", "235/65 R16C 115/113R", "205/65 R16C 107/105T", "LT245/75 R16 120/116S", "265/70 R17 115T",
	"225/65 R17 102H", "235/60 R18 107V XL", "255/55 R18 109V XL", "215/45 R17 91W XL", "195/50 R15 82V",
	"205/45 R17 88W XL", "225/50 R17 98W XL", "175/70 R13 82T", "185/55 R15 82V", "195/60 R15 88H",
	"205/50 R17 93W XL", "215/50 R17 95W XL", "225/45 R18 95Y XL", "245/45 R19 102Y XL", "275/40 R20 106Y XL",
	"225/45 ZR17 94W XL", "235/35 ZR19 91Y XL", "205/55 R16 91H M+S", "215/65 R16 98H M+S 3PMSF", "225/50 R17 94W RFT",
}

type noisyCase struct {
	Truth, Noisy string
	Ops          []string
	InModel      bool
}

func evalTruths(t *testing.T) []string {
	b, err := os.ReadFile("../../testdata/l1/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cs l1Cases
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(7))
	var out []string
	for _, c := range cs.Cases {
		// Cases that are semantically invalid on purpose (future DOT, week 53
		// in a 52-week year) test warnings, not readings: not ranking truths.
		if slices.Contains(c.WarningsInclude, WDOTInFuture) || slices.Contains(c.WarningsInclude, WDOTWeekInvalid) {
			continue
		}
		out = append(out, c.Input)
	}
	for _, g := range gtExtra {
		if rng.Intn(2) == 0 { // half get a DOT date 2016..2025
			g += fmt.Sprintf(" DOT %02d%02d", 1+rng.Intn(52), 16+rng.Intn(10))
		}
		out = append(out, g)
	}
	return out
}

var (
	ocrDigitToLetter = map[byte]string{'0': "OD", '1': "Il", '5': "S", '8': "B", '2': "Z", '6': "G", '7': "T"}
	ocrLetterToDigit = map[byte]string{'O': "0", 'S': "5", 'I': "1", 'B': "8", 'Z': "2", 'D': "0"}
)

// noisy applies n random ops. in-model iff every op is in-model.
func noisy(rng *rand.Rand, s string, n int) (string, []string, bool) {
	b := []byte(s)
	var ops []string
	in := true
	pick := func(pred func(byte) bool) int {
		var idx []int
		for i, c := range b {
			if pred(c) {
				idx = append(idx, i)
			}
		}
		if len(idx) == 0 {
			return -1
		}
		return idx[rng.Intn(len(idx))]
	}
	for k := 0; k < n; k++ {
		switch op := rng.Intn(10); op {
		case 0, 1: // OCR confusion (weighted x2: the dominant real error)
			i := pick(func(c byte) bool { _, a := ocrDigitToLetter[c]; _, b := ocrLetterToDigit[c]; return a || b })
			if i < 0 {
				continue
			}
			alts := ocrDigitToLetter[b[i]] + ocrLetterToDigit[b[i]]
			b[i] = alts[rng.Intn(len(alts))]
			ops = append(ops, "confusion")
		case 2: // drop a space
			if i := pick(func(c byte) bool { return c == ' ' }); i >= 0 {
				b = slices.Delete(b, i, i+1)
				ops = append(ops, "drop-space")
			}
		case 3: // slash misread
			if i := pick(func(c byte) bool { return c == '/' }); i >= 0 {
				b[i] = "1I|"[rng.Intn(3)]
				ops = append(ops, "slash-misread")
			}
		case 4: // split a token with a space
			if i := pick(func(c byte) bool { return c != ' ' }); i > 0 {
				b = slices.Insert(b, i, ' ')
				ops = append(ops, "split-token")
			}
		case 5: // lowercase + punctuation noise (normaliser territory)
			b = []byte(strings.ToLower(string(b)))
			i := rng.Intn(len(b) + 1)
			b = slices.Insert(b, i, ".,'*"[rng.Intn(4)])
			ops = append(ops, "case+punct")
		case 6: // OUT: random digit substitution
			if i := pick(func(c byte) bool { return c >= '0' && c <= '9' }); i >= 0 {
				b[i] = byte('0' + rng.Intn(10))
				ops = append(ops, "OUT:digit-sub")
				in = false
			}
		case 7: // OUT: random deletion
			if len(b) > 1 {
				i := rng.Intn(len(b))
				b = slices.Delete(b, i, i+1)
				ops = append(ops, "OUT:delete")
				in = false
			}
		case 8: // OUT: duplicated byte (OCR double-read)
			if i := pick(func(c byte) bool { return c != ' ' }); i >= 0 {
				b = slices.Insert(b, i, b[i])
				ops = append(ops, "OUT:dup")
				in = false
			}
		case 9: // OUT: random letter insertion
			i := rng.Intn(len(b) + 1)
			b = slices.Insert(b, i, byte('A'+rng.Intn(26)))
			ops = append(ops, "OUT:letter-ins")
			in = false
		}
	}
	return string(b), ops, in
}

type evalStats struct {
	n, top1, top3, exact1, dec1 int
	durs                        []time.Duration
}

func (s *evalStats) pct(v int) float64 { return 100 * float64(v) / float64(max(1, s.n)) }

func runEval(t *testing.T, truths []string, levels []int, perLevel int, seed int64) (map[string]*evalStats, map[string]*evalStats) {
	canon := map[string]string{}
	dec := NewDecoder()
	for _, tr := range truths {
		r, _ := dec.Decode(context.Background(), "gt", tr, ref)
		if r.Normalized == nil {
			t.Fatalf("truth %q does not decode", tr)
		}
		canon[tr] = *r.Normalized
	}
	rng := rand.New(rand.NewSource(seed))
	byLevel := map[string]*evalStats{}
	byOp := map[string]*evalStats{}
	get := func(m map[string]*evalStats, k string) *evalStats {
		if m[k] == nil {
			m[k] = &evalStats{}
		}
		return m[k]
	}
	for _, lv := range levels {
		for _, tr := range truths {
			for v := 0; v < perLevel; v++ {
				nz, ops, in := noisy(rng, tr, lv)
				want := canon[tr]
				st := time.Now()
				cs := Candidates(nz, ref)
				d := time.Since(st)
				ex, _ := ScoreExact(nz, ref)
				dr, _ := dec.Decode(context.Background(), "e", nz, ref)
				hit1 := len(cs) > 0 && cs[0].Normalized == want
				hit3 := false
				for i := 0; i < min(3, len(cs)); i++ {
					hit3 = hit3 || cs[i].Normalized == want
				}
				exHit := ex.Normalized != nil && *ex.Normalized == want
				decHit := dr.Normalized != nil && *dr.Normalized == want
				tag := "in-model"
				if !in {
					tag = "out-of-model"
				}
				keys := []string{fmt.Sprintf("N%d all", lv), fmt.Sprintf("N%d %s", lv, tag), "ALL"}
				for _, k := range keys {
					s := get(byLevel, k)
					s.n++
					s.durs = append(s.durs, d)
					if hit1 {
						s.top1++
					}
					if hit3 {
						s.top3++
					}
					if exHit {
						s.exact1++
					}
					if decHit {
						s.dec1++
					}
				}
				if lv == 1 && len(ops) == 1 {
					s := get(byOp, ops[0])
					s.n++
					if hit1 {
						s.top1++
					}
					if hit3 {
						s.top3++
					}
					if exHit {
						s.exact1++
					}
					if decHit {
						s.dec1++
					}
				}
				if os.Getenv("RODI_L1_EVAL_MISSES") != "" && !hit3 {
					var got []string
					for _, c := range cs[:min(3, len(cs))] {
						got = append(got, c.Normalized)
					}
					t.Logf("MISS N%d %v %q -> %q want %q", lv, ops, nz, got, want)
				}
			}
		}
	}
	return byLevel, byOp
}

func pctl(ds []time.Duration, p float64) float64 {
	s := slices.Clone(ds)
	slices.Sort(s)
	if len(s) == 0 {
		return 0
	}
	return float64(s[int(p*float64(len(s)-1))].Microseconds()) / 1000
}

func mean(ds []time.Duration) float64 {
	var t time.Duration
	for _, d := range ds {
		t += d
	}
	return float64(t.Microseconds()) / 1000 / float64(max(1, len(ds)))
}

func TestCandidateRankingEval(t *testing.T) {
	truths := evalTruths(t)
	if os.Getenv("RODI_L1_EVAL") == "" {
		// Regression floor: light noise, fixed seed, small.
		byLevel, _ := runEval(t, truths, []int{1}, 2, 1)
		s := byLevel["N1 all"]
		if s.pct(s.top1) < 75 || s.pct(s.top3) < 85 {
			t.Fatalf("ranking regressed: top1 %.1f%% top3 %.1f%% (n=%d)", s.pct(s.top1), s.pct(s.top3), s.n)
		}
		return
	}
	levels, per := []int{1, 2, 3, 4}, 10
	if v := os.Getenv("RODI_L1_EVAL_LEVELS"); v != "" {
		levels = nil
		for _, f := range strings.Split(v, ",") {
			var n int
			fmt.Sscan(f, &n)
			levels = append(levels, n)
		}
	}
	if v := os.Getenv("RODI_L1_EVAL_PER"); v != "" {
		fmt.Sscan(v, &per)
	}
	byLevel, byOp := runEval(t, truths, levels, per, 42)
	var keys []string
	for k := range byLevel {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	fmt.Printf("truths=%d\n", len(truths))
	fmt.Printf("| set | n | exact-parse top-1 | L1 Decode top-1 | Candidates top-1 | Candidates top-3 | mean ms | p50 ms | p95 ms | max ms |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, k := range keys {
		s := byLevel[k]
		fmt.Printf("| %s | %d | %.1f%% | %.1f%% | %.1f%% | %.1f%% | %.2f | %.2f | %.2f | %.2f |\n", k, s.n,
			s.pct(s.exact1), s.pct(s.dec1), s.pct(s.top1), s.pct(s.top3), mean(s.durs), pctl(s.durs, .5), pctl(s.durs, .95), pctl(s.durs, 1))
	}
	var ops []string
	for k := range byOp {
		ops = append(ops, k)
	}
	slices.Sort(ops)
	fmt.Printf("\n| single op (N1) | n | exact-parse top-1 | L1 Decode top-1 | Candidates top-1 | Candidates top-3 |\n|---|---|---|---|---|---|\n")
	for _, k := range ops {
		s := byOp[k]
		fmt.Printf("| %s | %d | %.1f%% | %.1f%% | %.1f%% | %.1f%% |\n", k, s.n, s.pct(s.exact1), s.pct(s.dec1), s.pct(s.top1), s.pct(s.top3))
	}
}

func benchNoisy(b *testing.B, n int) {
	rng := rand.New(rand.NewSource(99))
	var in []string
	for _, g := range gtExtra {
		s, _, _ := noisy(rng, g+" DOT 3423", n)
		in = append(in, s)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Candidates(in[i%len(in)], ref)
	}
}

func BenchmarkDecodeClean(b *testing.B) {
	d := NewDecoder()
	for i := 0; i < b.N; i++ {
		_, _ = d.Decode(context.Background(), "b", "205/55 R16 91V DOT XXXX XXXX 3423", ref)
	}
}
func BenchmarkCandidatesClean(b *testing.B) {
	for i := 0; i < b.N; i++ {
		Candidates("205/55 R16 91V DOT 3423", ref)
	}
}
func BenchmarkCandidatesNoise1(b *testing.B) { benchNoisy(b, 1) }
func BenchmarkCandidatesNoise2(b *testing.B) { benchNoisy(b, 2) }
func BenchmarkCandidatesNoise4(b *testing.B) { benchNoisy(b, 4) }

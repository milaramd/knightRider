package tyrecode

// Noisy-variant robustness harness for L1 option B.
//
// Takes clean codes (cases.json inputs + extra clean strings), generates
// OCR-like variants with a fixed seed, and compares the decoded fields with
// the decode of the clean string. Run with -v to see the table:
//
//	go test ./internal/tyrecode -run TestNoisyVariants -v
//
// RODI_WRITE_NOISY=path.csv also writes the variants as an id,text CSV that
// `rodi-grade l1 --in path.csv` accepts.

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

var extraClean = []string{
	"225/40 R18 92Y XL DOT 1222",
	"185/65 R15 88T DOT 0620",
	"215/55 R17 98W XL M+S",
	"195/55 R16 87V RFT DOT 2724",
	"235/65 R17 108V XL 3PMSF",
	"165/70 R14 81T DOT 5119",
	"205/60 R16 96H XL DOT 1826",
	"255/35 ZR19 96Y XL",
	"175/70 R13 82T",
	"245/40 R18 97Y XL DOT 3022",
}

type gtFields struct {
	Size, Service, DOT, Flags string
}

func ps(p *string) string {
	if p == nil {
		return "-"
	}
	return *p
}
func pi(p *int) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprint(*p)
}
func pf(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprint(*p)
}

func fieldsOf(r *schema.TyreResult) gtFields {
	fl := append([]string(nil), r.Flags...)
	sort.Strings(fl)
	return gtFields{
		Size:    strings.Join([]string{ps(r.TyreClass), pi(r.WidthMM), pi(r.AspectPct), ps(r.Construction), fmt.Sprint(r.ZR), pf(r.RimIn)}, "|"),
		Service: strings.Join([]string{pi(r.LoadIndex), pi(r.LoadIndexDual), pi(r.LoadKG), ps(r.SpeedSymbol), pi(r.SpeedKMH), fmt.Sprint(r.SpeedOpenEnded)}, "|"),
		DOT:     strings.Join([]string{pi(r.DOTWeek), pi(r.DOTYear), pi(r.AgeYears)}, "|"),
		Flags:   strings.Join(fl, ","),
	}
}

func isNullish(field string) bool {
	for _, p := range strings.Split(field, "|") {
		if p != "-" && p != "false" && p != "" {
			return false
		}
	}
	return true
}

var d2l = map[byte][]string{
	'0': {"O", "D", "Q"}, '1': {"I", "l", "|"}, '2': {"Z"}, '4': {"A"},
	'5': {"S"}, '6': {"G"}, '7': {"T"}, '8': {"B"},
}
var l2d = map[byte]string{'O': "0", 'S': "5", 'B': "8", 'Z': "2", 'I': "1", 'T': "7", 'L': "1", 'G': "6"}

var junkWords = []string{"MICHELIN", "PRIMACY 4", "TUBELESS", "~#", "K9X", "E4", "MADE IN SPAIN", "*", "ZZ", "ENERGY SAVER+", "..."}

func confuse(rng *rand.Rand, s string, table func(byte) []string) string {
	var idx []int
	for i := 0; i < len(s); i++ {
		if len(table(s[i])) > 0 {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return s
	}
	i := idx[rng.Intn(len(idx))]
	opts := table(s[i])
	return s[:i] + opts[rng.Intn(len(opts))] + s[i+1:]
}

func digitConf(b byte) []string { return d2l[b] }
func letterConf(b byte) []string {
	if v, ok := l2d[b]; ok {
		return []string{v}
	}
	return nil
}

func dropOneSpace(rng *rand.Rand, s string) string {
	var idx []int
	for i := range s {
		if s[i] == ' ' {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return s
	}
	i := idx[rng.Intn(len(idx))]
	return s[:i] + s[i+1:]
}

func addJunkEnds(rng *rand.Rand, s string) string {
	j := junkWords[rng.Intn(len(junkWords))]
	if rng.Intn(2) == 0 {
		return j + " " + s
	}
	return s + " " + j
}

func addJunkMid(rng *rand.Rand, s string) string {
	w := strings.Fields(s)
	k := 1 + rng.Intn(len(w))
	j := junkWords[rng.Intn(len(junkWords))]
	return strings.Join(append(append(append([]string{}, w[:k]...), j), w[k:]...), " ")
}

func slashNoise(rng *rand.Rand, s string) string {
	repl := []string{"1", "I", "|", " ", ""}
	return strings.Replace(s, "/", repl[rng.Intn(len(repl))], 1)
}

func randCase(rng *rand.Rand, s string) string {
	b := []byte(s)
	for i := range b {
		if rng.Intn(2) == 0 {
			b[i] = byte(strings.ToLower(string(b[i]))[0])
		}
	}
	return string(b)
}

func splitNumber(rng *rand.Rand, s string) string {
	var idx []int
	for i := 1; i < len(s); i++ {
		if isDigit(rune(s[i-1])) && isDigit(rune(s[i])) {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return s
	}
	i := idx[rng.Intn(len(idx))]
	return s[:i] + " " + s[i:]
}

type transform struct {
	name string
	fn   func(*rand.Rand, string) string
}

var transforms = []transform{
	{"digit->letter x1", func(r *rand.Rand, s string) string { return confuse(r, s, digitConf) }},
	{"digit->letter x2", func(r *rand.Rand, s string) string { return confuse(r, confuse(r, s, digitConf), digitConf) }},
	{"letter->digit x1", func(r *rand.Rand, s string) string { return confuse(r, s, letterConf) }},
	{"drop one space", dropOneSpace},
	{"drop all spaces", func(r *rand.Rand, s string) string { return strings.ReplaceAll(s, " ", "") }},
	{"junk at ends", addJunkEnds},
	{"junk between fields", addJunkMid},
	{"slash misread/dropped", slashNoise},
	{"random case", randCase},
	{"space inside number", splitNumber},
	{"combo: conf+dropspace+junk", func(r *rand.Rand, s string) string {
		return addJunkEnds(r, dropOneSpace(r, confuse(r, s, digitConf)))
	}},
	{"combo-hard: conf x2+nospace+junk+case", func(r *rand.Rand, s string) string {
		s = confuse(r, confuse(r, s, digitConf), digitConf)
		s = strings.ReplaceAll(s, " ", "")
		return randCase(r, addJunkEnds(r, s))
	}},
}

// Out-of-model noise: confusions the repair tables do NOT know about. These
// measure honesty (how often a wrong value comes out with high confidence),
// not accuracy; they have no accuracy floor.
var d2d = map[byte][]string{'3': {"8"}, '8': {"3", "6"}, '1': {"7"}, '7': {"1"}, '5': {"6"}, '6': {"5", "8"}, '0': {"8", "9"}, '9': {"0"}}

var oomTransforms = []transform{
	{"OOM digit<->digit (3/8,1/7,5/6,0/8)", func(r *rand.Rand, s string) string { return confuse(r, s, func(b byte) []string { return d2d[b] }) }},
	{"OOM delete one char", func(r *rand.Rand, s string) string {
		i := r.Intn(len(s))
		return s[:i] + s[i+1:]
	}},
	{"OOM duplicate one char", func(r *rand.Rand, s string) string {
		i := r.Intn(len(s))
		return s[:i+1] + s[i:]
	}},
}

type noisyCase struct{ id, base, text, tf string }

func noisyCorpus(t *testing.T) (map[string]gtFields, []noisyCase) {
	b, err := os.ReadFile("../../testdata/l1/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cs l1Cases
	_ = json.Unmarshal(b, &cs)
	var bases []string
	for _, c := range cs.Cases {
		bases = append(bases, c.Input)
	}
	bases = append(bases, extraClean...)
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	gt := map[string]gtFields{}
	for _, s := range bases {
		r, _ := NewDecoder().Decode(context.Background(), "", s, ref)
		gt[s] = fieldsOf(r)
	}
	rng := rand.New(rand.NewSource(20261128))
	var out []noisyCase
	for ti, tf := range append(append([]transform{}, transforms...), oomTransforms...) {
		for bi, s := range bases {
			seen := map[string]bool{}
			for k := 0; k < 5; k++ {
				v := tf.fn(rng, s)
				if v == s || seen[v] {
					continue
				}
				seen[v] = true
				out = append(out, noisyCase{fmt.Sprintf("n%02d-b%02d-%d", ti, bi, k), s, v, tf.name})
			}
		}
	}
	return gt, out
}

func TestNoisyVariants(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	gt, corpus := noisyCorpus(t)
	type agg struct{ n, exact, size, svc, dot, flags, wrong, confWrong, null int }
	_ = isNullish
	stats := map[string]*agg{}
	var total agg
	var failures []string
	for _, c := range corpus {
		r, _ := NewDecoder().Decode(context.Background(), c.id, c.text, ref)
		got, want := fieldsOf(r), gt[c.base]
		a := stats[c.tf]
		if a == nil {
			a = &agg{}
			stats[c.tf] = a
		}
		for _, x := range []*agg{a, &total} {
			x.n++
			eq := got == want
			if eq {
				x.exact++
			}
			wrongHere := false
			for _, f := range [][2]string{{got.Size, want.Size}, {got.Service, want.Service}, {got.DOT, want.DOT}} {
				g, w := strings.Split(f[0], "|"), strings.Split(f[1], "|")
				for k := range g {
					if g[k] == w[k] {
						continue
					}
					if g[k] == "-" || g[k] == "false" {
						x.null++ // abstained (null) instead of the true value
					} else {
						wrongHere = true // a non-null value that differs
					}
				}
			}
			if got.Size == want.Size {
				x.size++
			}
			if got.Service == want.Service {
				x.svc++
			}
			if got.DOT == want.DOT {
				x.dot++
			}
			if got.Flags == want.Flags {
				x.flags++
			}
			if wrongHere {
				x.wrong++
				if *r.Confidence >= 0.9 {
					x.confWrong++
				}
			}
		}
		if got != want && len(failures) < 400 {
			failures = append(failures, fmt.Sprintf("%-38s %-42q got %v want %v conf %.2f", c.tf, c.text, got, want, *r.Confidence))
		}
	}
	pct := func(a, n int) string { return fmt.Sprintf("%5.1f%%", 100*float64(a)/float64(n)) }
	var lines []string
	lines = append(lines, "| transform | n | all fields exact | size | load+speed | DOT | flags | wrong value (not null) | wrong with conf>=0.9 |")
	lines = append(lines, "|---|---|---|---|---|---|---|---|---|")
	row := func(name string, a *agg) {
		lines = append(lines, fmt.Sprintf("| %s | %d | %s | %s | %s | %s | %s | %d | %d |", name, a.n,
			pct(a.exact, a.n), pct(a.size, a.n), pct(a.svc, a.n), pct(a.dot, a.n), pct(a.flags, a.n), a.wrong, a.confWrong))
	}
	var inModel agg
	for _, tf := range transforms {
		a := stats[tf.name]
		row(tf.name, a)
		inModel.n += a.n
		inModel.exact += a.exact
		inModel.size += a.size
		inModel.svc += a.svc
		inModel.dot += a.dot
		inModel.flags += a.flags
		inModel.wrong += a.wrong
		inModel.confWrong += a.confWrong
	}
	row("**in-model total**", &inModel)
	for _, tf := range oomTransforms {
		row(tf.name, stats[tf.name])
	}
	t.Log("\n" + strings.Join(lines, "\n"))
	if os.Getenv("RODI_NOISY_FAILURES") != "" {
		t.Log("\n" + strings.Join(failures, "\n"))
	}

	if p := os.Getenv("RODI_WRITE_NOISY"); p != "" {
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		w := csv.NewWriter(f)
		_ = w.Write([]string{"id", "text"})
		for _, c := range corpus {
			_ = w.Write([]string{c.id, c.text})
		}
		w.Flush()
		f.Close()
	}

	// Regression floors (set a few points under the measured values).
	floors := map[string]float64{
		"digit->letter x1": 0.90, "drop one space": 0.95, "drop all spaces": 0.90,
		"junk at ends": 0.95, "random case": 0.99, "slash misread/dropped": 0.85,
	}
	for name, fl := range floors {
		a := stats[name]
		if got := float64(a.exact) / float64(a.n); got < fl {
			t.Errorf("%s: exact %.3f below floor %.2f", name, got, fl)
		}
	}
	if inModel.confWrong > 0 {
		t.Errorf("in-model noise produced %d confidently-wrong outputs", inModel.confWrong)
	}
}

// l1x: cross-test harness for the L1 options. Every decoder sees the identical
// input strings and is judged by the same field comparator.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/l1x/a"
	"github.com/marcel/rodi-vision/internal/l1x/b"
	"github.com/marcel/rodi-vision/internal/l1x/c"
	"github.com/marcel/rodi-vision/internal/l1x/m"
	"github.com/marcel/rodi-vision/internal/schema"
)

type dec interface {
	Decode(ctx context.Context, element, raw string, ref time.Time) (*schema.TyreResult, error)
}

var decs = []struct {
	name string
	d    dec
}{{"A", a.NewDecoder()}, {"B", b.NewDecoder()}, {"C", c.NewDecoder()}, {"M", m.NewDecoder()}}

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

// graded fields (schema keys) compared on noise sets
var fields = []string{"tyre_class", "width_mm", "aspect_pct", "construction", "zr", "rim_in", "load_index", "load_index_dual",
	"load_kg", "load_kg_dual", "speed_symbol", "speed_kmh", "speed_open_ended", "dot_week", "dot_year", "manufactured_on",
	"age_years", "age_months", "flags"}

func asMap(r *schema.TyreResult) map[string]any {
	raw, _ := json.Marshal(r)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if fl, ok := m["flags"].([]any); ok {
		var s []string
		for _, f := range fl {
			s = append(s, fmt.Sprint(f))
		}
		sort.Strings(s)
		m["flags"] = strings.Join(s, ",")
	} else {
		m["flags"] = ""
	}
	return m
}

func str(v any) string { return fmt.Sprint(v) }
func isNull(v any) bool {
	return v == nil || v == false || v == ""
}

type caseT struct {
	Set, ID, Input  string
	Expect          map[string]any
	FlagsInclude    []string `json:"flags_include"`
	WarningsInclude []string `json:"warnings_include"`
}

func loadCases(path, set string) []caseT {
	bs, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	var f struct {
		Cases []caseT `json:"cases"`
	}
	if err := json.Unmarshal(bs, &f); err != nil {
		panic(fmt.Sprint(path, err))
	}
	for i := range f.Cases {
		if f.Cases[i].Set == "" {
			f.Cases[i].Set = set
		}
	}
	return f.Cases
}

type noiseT struct {
	Set, ID, Truth, Text, Tag string
	InModel                   bool `json:"in_model"`
}

func loadNoise(path string) []noiseT {
	fh, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer fh.Close()
	var out []noiseT
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		var n noiseT
		_ = json.Unmarshal(sc.Bytes(), &n)
		out = append(out, n)
	}
	return out
}

type agg struct {
	n, exact, fOK, fN, hcWrong, wrong int
	dur                               time.Duration
	nd                                int
}

func conf(r *schema.TyreResult) float64 {
	if r.Confidence == nil {
		return 0
	}
	return *r.Confidence
}

func main() {
	casesFlag := flag.String("cases", "", "comma list set=path of expect-format case files")
	noiseFlag := flag.String("noise", "", "comma list of noise jsonl files")
	consensus := flag.Bool("consensus", false, "print truth decodes of noise truths per decoder and disagreements")
	verbose := flag.Bool("v", false, "print case failures")
	miss := flag.String("miss", "", "print noise misses for this option (in-model only)")
	bench := flag.Bool("bench", false, "timing only: 3 passes over all inputs per option, report best pass and p50/p99 per decode")
	flag.Parse()

	var cases []caseT
	for _, kv := range strings.Split(*casesFlag, ",") {
		if kv == "" {
			continue
		}
		p := strings.SplitN(kv, "=", 2)
		cases = append(cases, loadCases(p[1], p[0])...)
	}
	var noise []noiseT
	for _, p := range strings.Split(*noiseFlag, ",") {
		if p != "" {
			noise = append(noise, loadNoise(p)...)
		}
	}

	if *bench {
		var inputs []string
		for _, c := range cases {
			inputs = append(inputs, c.Input)
		}
		for _, n := range noise {
			inputs = append(inputs, n.Text)
		}
		fmt.Println("| option | inputs | best-pass mean µs/decode | p50 µs | p99 µs | max ms |")
		fmt.Println("|---|---|---|---|---|---|")
		for _, d := range decs {
			best := time.Duration(1 << 62)
			var per []time.Duration
			for pass := 0; pass < 3; pass++ {
				var tot time.Duration
				cur := make([]time.Duration, 0, len(inputs))
				for _, in := range inputs {
					st := time.Now()
					_, _ = d.d.Decode(context.Background(), "b", in, ref)
					el := time.Since(st)
					tot += el
					cur = append(cur, el)
				}
				if tot < best {
					best, per = tot, cur
				}
			}
			slices.Sort(per)
			fmt.Printf("| %s | %d | %.1f | %.1f | %.1f | %.1f |\n", d.name, len(inputs), float64(best.Microseconds())/float64(len(inputs)),
				float64(per[len(per)/2].Nanoseconds())/1e3, float64(per[len(per)*99/100].Nanoseconds())/1e3, float64(per[len(per)-1].Microseconds())/1e3)
		}
		return
	}
	// truth per clean string = unanimous decode of the 3 decoders, field by field
	truthSet := map[string]bool{}
	for _, n := range noise {
		truthSet[n.Truth] = true
	}
	truth := map[string]map[string]any{}
	disputed := map[string][]string{}
	var tkeys []string
	for t := range truthSet {
		tkeys = append(tkeys, t)
	}
	sort.Strings(tkeys)
	for _, t := range tkeys {
		var ms []map[string]any
		for _, d := range decs[:3] {
			r, _ := d.d.Decode(context.Background(), "t", t, ref)
			ms = append(ms, asMap(r))
		}
		tm := map[string]any{}
		for _, f := range fields {
			v0 := str(ms[0][f])
			same := true
			for _, m := range ms[1:] {
				if str(m[f]) != v0 {
					same = false
				}
			}
			if !same {
				disputed[t] = append(disputed[t], fmt.Sprintf("%s A=%v B=%v C=%v", f, ms[0][f], ms[1][f], ms[2][f]))
				// majority
				cnt := map[string]int{}
				for _, m := range ms {
					cnt[str(m[f])]++
				}
				for _, m := range ms {
					if cnt[str(m[f])] >= 2 {
						tm[f] = m[f]
					}
				}
				if _, ok := tm[f]; !ok {
					tm[f] = ms[1][f]
				}
			} else {
				tm[f] = ms[0][f]
			}
		}
		truth[t] = tm
	}
	if *consensus {
		for _, t := range tkeys {
			if d := disputed[t]; d != nil {
				fmt.Printf("DISPUTED %q\n   %s\n", t, strings.Join(d, "\n   "))
			}
		}
		fmt.Printf("%d truths, %d disputed\n", len(tkeys), len(disputed))
	}

	// ---- case sets
	type key struct{ set, dec string }
	caseAgg := map[key]*agg{}
	var sets []string
	for _, c := range cases {
		if !slices.Contains(sets, c.Set) {
			sets = append(sets, c.Set)
		}
	}
	for _, d := range decs {
		for _, c := range cases {
			st := time.Now()
			r, err := d.d.Decode(context.Background(), c.ID, c.Input, ref)
			el := time.Since(st)
			if err != nil {
				panic(err)
			}
			m := asMap(r)
			for _, k := range []key{{c.Set, d.name}, {"ALL-CASES", d.name}} {
				a := caseAgg[k]
				if a == nil {
					a = &agg{}
					caseAgg[k] = a
				}
				a.n++
				a.dur += el
				a.nd++
				ok := true
				hc := false
				var fails []string
				for f, want := range c.Expect {
					got := m[f]
					if f == "flags" {
						got = r.Flags
					}
					a.fN++
					if str(got) == str(want) {
						a.fOK++
					} else {
						ok = false
						fails = append(fails, fmt.Sprintf("%s=%v want %v", f, got, want))
						if !isNull(got) && conf(r) >= 0.9 {
							hc = true
						}
					}
				}
				for _, fl := range c.FlagsInclude {
					a.fN++
					if slices.Contains(r.Flags, fl) {
						a.fOK++
					} else {
						ok = false
						fails = append(fails, "missing flag "+fl)
					}
				}
				if ok {
					a.exact++
				}
				if hc {
					a.hcWrong++
				}
				if !ok && *verbose && k.set != "ALL-CASES" {
					fmt.Printf("FAIL %s %s/%s %q: %s (conf %.2f warn %v)\n", d.name, c.Set, c.ID, c.Input, strings.Join(fails, "; "), conf(r), r.Warnings)
				}
			}
		}
	}
	if len(cases) > 0 {
		fmt.Println("\n| set | option | cases | exact-case % | field % | high-conf wrong | µs/decode |")
		fmt.Println("|---|---|---|---|---|---|---|")
		for _, s := range append(sets, "ALL-CASES") {
			for _, d := range decs {
				a := caseAgg[key{s, d.name}]
				fmt.Printf("| %s | %s | %d | %.1f%% (%d) | %.1f%% (%d/%d) | %d | %.1f |\n", s, d.name, a.n, 100*float64(a.exact)/float64(a.n), a.exact,
					100*float64(a.fOK)/float64(a.fN), a.fOK, a.fN, a.hcWrong, float64(a.dur.Microseconds())/float64(a.nd))
			}
		}
	}

	// ---- noise sets
	if len(noise) == 0 {
		return
	}
	nAgg := map[key]*agg{}
	var groups []string
	for _, d := range decs {
		for _, n := range noise {
			st := time.Now()
			r, _ := d.d.Decode(context.Background(), n.ID, n.Text, ref)
			el := time.Since(st)
			m := asMap(r)
			want := truth[n.Truth]
			grp := n.Set + " " + map[bool]string{true: "in-model", false: "out-of-model"}[n.InModel]
			gs := []string{grp, n.Set + " all", "ALL-NOISE"}
			if n.InModel {
				gs = append(gs, "ALL-NOISE in-model")
			} else {
				gs = append(gs, "ALL-NOISE out-of-model")
			}
			for _, g := range gs {
				if !slices.Contains(groups, g) {
					groups = append(groups, g)
				}
				k := key{g, d.name}
				a := nAgg[k]
				if a == nil {
					a = &agg{}
					nAgg[k] = a
				}
				a.n++
				a.nd++
				a.dur += el
				ok, wrong := true, false
				for _, f := range fields {
					a.fN++
					if str(m[f]) == str(want[f]) {
						a.fOK++
						continue
					}
					ok = false
					if !isNull(m[f]) {
						wrong = true
					}
				}
				if ok {
					a.exact++
				}
				if !ok && g == "ALL-NOISE" && d.name == *miss && n.InModel {
					var diffs []string
					for _, f := range fields {
						if str(m[f]) != str(want[f]) {
							diffs = append(diffs, fmt.Sprintf("%s=%v want %v", f, m[f], want[f]))
						}
					}
					fmt.Printf("MISS %s %s %q (truth %q): %s conf %.2f\n", n.Set, n.Tag, n.Text, n.Truth, strings.Join(diffs, "; "), conf(r))
				}
				if wrong {
					a.wrong++
					if conf(r) >= 0.9 {
						a.hcWrong++
					}
				}
			}
		}
	}
	sort.Strings(groups)
	fmt.Println("\n| noise group | option | n | exact % | field % | wrong (non-null) | high-conf wrong (≥0.9) | µs/decode |")
	fmt.Println("|---|---|---|---|---|---|---|---|")
	for _, g := range groups {
		for _, d := range decs {
			a := nAgg[key{g, d.name}]
			fmt.Printf("| %s | %s | %d | %.1f%% | %.2f%% | %d | %d | %.1f |\n", g, d.name, a.n, 100*float64(a.exact)/float64(a.n),
				100*float64(a.fOK)/float64(a.fN), a.wrong, a.hcWrong, float64(a.dur.Microseconds())/float64(a.nd))
		}
	}
}

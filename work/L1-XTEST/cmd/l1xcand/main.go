// l1xcand: L2-style candidate ranking on the noise corpora.
//   C      = c.Candidates (C's grammar enumerates and judges)
//   C+B    = c.Candidates enumerates; every candidate text is re-judged by B's
//            Score (score = B plausibility * 0.8^cost), deduped on B's fields
//   B      = B.Score on the literal string (top-1 only)
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/l1x/b"
	"github.com/marcel/rodi-vision/internal/l1x/c"
	"github.com/marcel/rodi-vision/internal/schema"
)

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

func key(r *schema.TyreResult) string {
	raw, _ := json.Marshal(r)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	fl := append([]string{}, r.Flags...)
	sort.Strings(fl)
	var parts []string
	for _, f := range []string{"tyre_class", "width_mm", "aspect_pct", "construction", "zr", "rim_in", "load_index", "load_index_dual", "speed_symbol", "speed_open_ended", "dot_week", "dot_year"} {
		parts = append(parts, fmt.Sprint(m[f]))
	}
	return strings.Join(parts, "|") + "|" + strings.Join(fl, ",")
}

type st struct{ n, c1, c3, cb1, cb3, b1 int; dC, dCB time.Duration }

func main() {
	bd := b.NewDecoder()
	bs := b.NewScorer()
	stats := map[string]*st{}
	for _, p := range os.Args[1:] {
		f, _ := os.Open(p)
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var n struct {
				Set, Truth, Text string
				InModel          bool `json:"in_model"`
			}
			_ = json.Unmarshal(sc.Bytes(), &n)
			tr, _ := bd.Decode(context.Background(), "t", n.Truth, ref)
			want := key(tr)
			t0 := time.Now()
			cs := c.Candidates(n.Text, ref)
			dC := time.Since(t0)
			hitC1, hitC3 := false, false
			for i, x := range cs {
				if i < 3 && key(x.Result) == want {
					hitC3 = true
					if i == 0 {
						hitC1 = true
					}
				}
			}
			// re-judge with B
			t1 := time.Now()
			type cand struct {
				k     string
				score float64
				cost  float64
			}
			best := map[string]cand{}
			all := c.CandidatesWith(c.Normalize(n.Text), c.Options{Ref: ref, SemanticRepairs: true, Max: 1000})
			lit := c.Scored{Text: n.Text}
			all = append([]c.Scored{lit}, all...)
			for _, x := range all {
				r, s := bs.Score(x.Text, ref)
				s *= math.Pow(0.8, x.Cost)
				k := key(r)
				if o, ok := best[k]; !ok || s > o.score || (s == o.score && x.Cost < o.cost) {
					best[k] = cand{k, s, x.Cost}
				}
			}
			var cl []cand
			for _, v := range best {
				cl = append(cl, v)
			}
			sort.Slice(cl, func(i, j int) bool {
				if cl[i].score != cl[j].score {
					return cl[i].score > cl[j].score
				}
				if cl[i].cost != cl[j].cost {
					return cl[i].cost < cl[j].cost
				}
				return cl[i].k < cl[j].k
			})
			dCB := time.Since(t1) + dC
			hitB1, hitB3 := false, false
			for i, x := range cl {
				if i < 3 && x.k == want {
					hitB3 = true
					if i == 0 {
						hitB1 = true
					}
				}
			}
			r, _ := bs.Score(n.Text, ref)
			litB := key(r) == want
			g := n.Set + map[bool]string{true: " in-model", false: " out-of-model"}[n.InModel]
			for _, gg := range []string{g, "ALL"} {
				s := stats[gg]
				if s == nil {
					s = &st{}
					stats[gg] = s
				}
				s.n++
				s.dC += dC
				s.dCB += dCB
				if hitC1 {
					s.c1++
				}
				if hitC3 {
					s.c3++
				}
				if hitB1 {
					s.cb1++
				}
				if hitB3 {
					s.cb3++
				}
				if litB {
					s.b1++
				}
			}
		}
	}
	var ks []string
	for k := range stats {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	fmt.Println("| group | n | B literal top-1 | C Candidates top-1 | C top-3 | C-enum+B-judge top-1 | C+B top-3 | ms C | ms C+B |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|")
	p := func(a, n int) string { return fmt.Sprintf("%.1f%%", 100*float64(a)/float64(n)) }
	for _, k := range ks {
		s := stats[k]
		fmt.Printf("| %s | %d | %s | %s | %s | %s | %s | %.1f | %.1f |\n", k, s.n, p(s.b1, s.n), p(s.c1, s.n), p(s.c3, s.n), p(s.cb1, s.n), p(s.cb3, s.n),
			float64(s.dC.Milliseconds())/float64(s.n), float64(s.dCB.Milliseconds())/float64(s.n))
	}
}

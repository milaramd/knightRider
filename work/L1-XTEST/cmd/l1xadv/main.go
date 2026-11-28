// l1xadv converts C's adversarial (input -> canonical string) list into the
// cases.json expect format: expected fields = unanimous decode of the canonical
// string by A, B and C. Disagreements are printed and the field omitted.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/marcel/rodi-vision/internal/l1x/a"
	"github.com/marcel/rodi-vision/internal/l1x/b"
	"github.com/marcel/rodi-vision/internal/l1x/c"
	"github.com/marcel/rodi-vision/internal/schema"
)

type dec interface {
	Decode(ctx context.Context, element, raw string, ref time.Time) (*schema.TyreResult, error)
}

func main() {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	ds := []dec{a.NewDecoder(), b.NewDecoder(), c.NewDecoder()}
	keys := []string{"tyre_class", "width_mm", "aspect_pct", "construction", "zr", "rim_in", "load_index", "load_index_dual",
		"load_kg", "load_kg_dual", "speed_symbol", "speed_kmh", "speed_open_ended", "dot_week", "dot_year", "manufactured_on", "age_years"}
	f, _ := os.Open(os.Args[1])
	sc := bufio.NewScanner(f)
	type cs struct {
		ID           string         `json:"id"`
		Input        string         `json:"input"`
		Expect       map[string]any `json:"expect"`
		FlagsInclude []string       `json:"flags_include,omitempty"`
	}
	var out []cs
	i := 0
	for sc.Scan() {
		i++
		var r struct{ Input, Canonical string }
		_ = json.Unmarshal(sc.Bytes(), &r)
		e := map[string]any{}
		var flags []string
		if r.Canonical == "" {
			e["width_mm"], e["load_index"], e["dot_year"] = nil, nil, nil
		} else {
			var ms []map[string]any
			for k, d := range ds {
				res, _ := d.Decode(context.Background(), "x", r.Canonical, ref)
				raw, _ := json.Marshal(res)
				var m map[string]any
				_ = json.Unmarshal(raw, &m)
				ms = append(ms, m)
				if k == 2 {
					flags = res.Flags
				}
			}
			for _, k := range keys {
				v := fmt.Sprint(ms[0][k])
				if fmt.Sprint(ms[1][k]) != v || fmt.Sprint(ms[2][k]) != v {
					fmt.Fprintf(os.Stderr, "disagree %q %s: %v %v %v\n", r.Canonical, k, ms[0][k], ms[1][k], ms[2][k])
					continue
				}
				e[k] = ms[0][k]
			}
		}
		out = append(out, cs{ID: fmt.Sprintf("c-adv-%02d", i), Input: r.Input, Expect: e, FlagsInclude: flags})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", " ")
	_ = enc.Encode(map[string]any{"description": "C's 40 adversarial strings; expect = unanimous A/B/C decode of C's canonical form", "ref_date": "2026-11-28", "cases": out})
}

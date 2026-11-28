package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/l1x/b"
	"github.com/marcel/rodi-vision/internal/l1x/m"
	"github.com/marcel/rodi-vision/internal/schema"
)

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
var fields = []string{"tyre_class", "width_mm", "aspect_pct", "construction", "zr", "rim_in", "load_index", "load_index_dual", "load_kg", "load_kg_dual", "speed_symbol", "speed_kmh", "speed_open_ended", "dot_week", "dot_year", "flags"}

func mp(r *schema.TyreResult) map[string]string {
	raw, _ := json.Marshal(r)
	var x map[string]any
	_ = json.Unmarshal(raw, &x)
	o := map[string]string{}
	for _, f := range fields {
		o[f] = fmt.Sprint(x[f])
	}
	fl := append([]string{}, r.Flags...)
	sort.Strings(fl)
	o["flags"] = strings.Join(fl, ",")
	return o
}
func hcw(r *schema.TyreResult, t map[string]string) (bool, string) {
	g := mp(r)
	var d []string
	for _, f := range fields {
		if g[f] != t[f] && g[f] != "<nil>" && g[f] != "false" && g[f] != "" {
			d = append(d, f+"="+g[f]+"/"+t[f])
		}
	}
	return len(d) > 0 && *r.Confidence >= 0.9, strings.Join(d, " ")
}
func main() {
	bd, md := b.NewDecoder(), m.NewDecoder()
	f, _ := os.Open(os.Args[1])
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var n struct{ Truth, Text string }
		_ = json.Unmarshal(sc.Bytes(), &n)
		tr, _ := bd.Decode(context.Background(), "", n.Truth, ref)
		t := mp(tr)
		rb, _ := bd.Decode(context.Background(), "", n.Text, ref)
		rm, _ := md.Decode(context.Background(), "", n.Text, ref)
		hb, _ := hcw(rb, t)
		hm, dm := hcw(rm, t)
		if hm && !hb {
			fmt.Printf("M-only %q (truth %q): %s conf %.2f\n", n.Text, n.Truth, dm, *rm.Confidence)
		}
		if hb && !hm {
			fmt.Printf("B-only %q\n", n.Text)
		}
	}
}

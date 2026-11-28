// rodi-l5eval scores rodi-grade l5 output against testdata/l5 ground truth:
// damage recall/precision/side accuracy (LEVEL-BRIEFS L5 rule) and viewpoint
// accuracy against hand-labelled sectors.
//
//	rodi-grade l5 --in ../_input/videos-360 --out out/l5
//	rodi-l5eval --out out/l5 [--gt testdata/l5] [--views testdata/l5/views.labels.json]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/schema"
)

func main() {
	out := flag.String("out", "out/l5", "rodi-grade l5 output dir")
	gtDir := flag.String("gt", "testdata/l5", "ground-truth dir (*.gt.json)")
	views := flag.String("views", "testdata/l5/views.labels.json", "viewpoint labels")
	flag.Parse()
	labels, err := intake.LoadViewLabels(*views)
	if err != nil {
		fmt.Fprintln(os.Stderr, "views:", err)
	}
	gts, _ := filepath.Glob(filepath.Join(*gtDir, "*.gt.json"))
	type row struct {
		Damage *intake.Metrics     `json:"damage,omitempty"`
		View   *intake.ViewMetrics `json:"view,omitempty"`
		Error  string              `json:"error,omitempty"`
	}
	res := map[string]row{}
	for _, g := range gts {
		gt, err := intake.LoadGT(g)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		stem := strings.TrimSuffix(gt.Video, filepath.Ext(gt.Video))
		b, err := os.ReadFile(filepath.Join(*out, stem+".json"))
		if err != nil {
			res[stem] = row{Error: err.Error()}
			continue
		}
		var in schema.Intake
		if err := json.Unmarshal(b, &in); err != nil {
			res[stem] = row{Error: err.Error()}
			continue
		}
		var r row
		if !in.OK {
			r.Error = in.Error
		}
		r.Damage, _ = intake.Evaluate(gt, &in)
		if l, ok := labels[gt.Video]; ok {
			vm := intake.EvaluateViews(gt.Video, l, in.Walk)
			r.View = &vm
		}
		res[stem] = r
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}

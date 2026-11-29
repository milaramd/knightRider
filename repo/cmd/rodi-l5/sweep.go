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

// cmdSweep re-runs the YOLO proposer's fusion offline on cached backend
// answers (RODI_YOLO_DUMP_DIR=DIR during one `rodi-l5 run --proposer yolo`),
// over a parameter grid, and picks parameters with leave-one-video-out
// selection. No service is called. Prints JSON; a markdown summary goes to stderr.
func cmdSweep(args []string) error {
	fs := flag.NewFlagSet("sweep", flag.ExitOnError)
	cacheDir := fs.String("cache", "", "dir with <video>.l5cache.json (RODI_YOLO_DUMP_DIR)")
	gtDir := fs.String("gt", "testdata/l5", "dir with <video>.gt.json")
	mode := fs.String("objective", "recall", "recall (max matches under the limits) | f1")
	minP := fs.Float64("min-precision", 0.24, "aggregate precision floor")
	maxFPM := fs.Float64("max-fpm", 6, "aggregate false proposals per minute ceiling (0 = none)")
	top := fs.Int("top", 10, "also list the best N configs on all videos")
	gridFile := fs.String("grid", "", "JSON intake.SweepGrid (fields left out keep the default value); default: intake.DefaultSweepGrid")
	_ = fs.Parse(args)
	if *cacheDir == "" {
		return fmt.Errorf("--cache is required")
	}
	files, _ := filepath.Glob(filepath.Join(*cacheDir, "*.l5cache.json"))
	var vids []intake.SweepVideo
	var names []string
	var dur []float64
	for _, f := range files {
		stem := strings.TrimSuffix(filepath.Base(f), ".l5cache.json")
		gt, err := intake.LoadGT(filepath.Join(*gtDir, stem+".gt.json"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "sweep: skip %s: %v\n", stem, err)
			continue
		}
		c, err := intake.LoadYOLOCache(f)
		if err != nil {
			return err
		}
		vids = append(vids, intake.SweepVideo{Name: stem, Cache: c, GT: gt})
		names = append(names, stem)
		dur = append(dur, gt.DurationS)
	}
	if len(vids) < 2 {
		return fmt.Errorf("need >= 2 cached videos with GT in %s, found %d", *cacheDir, len(vids))
	}
	z, err := schema.Zones()
	if err != nil {
		return err
	}
	ref := intake.SweepParams{Fuse: intake.DefaultFuse, Dedup: intake.DefaultTrackDedup}
	grid := intake.DefaultSweepGrid
	if *gridFile != "" {
		b, err := os.ReadFile(*gridFile)
		if err != nil {
			return err
		}
		grid = intake.SweepGrid{}
		if err := json.Unmarshal(b, &grid); err != nil {
			return fmt.Errorf("%s: %w", *gridFile, err)
		}
	}
	cfgs, warns, err := intake.ApplyFloors(vids, grid.Configs(ref)) // cfgs[0] == ref
	for _, w := range warns {
		fmt.Fprintln(os.Stderr, "sweep: warning:", w)
	}
	if err != nil {
		return err
	}
	obj := intake.Objective{Mode: *mode, MinPrecision: *minP, MaxFPPerMin: *maxFPM}
	res := intake.RunSweep(z, vids, cfgs)
	all := make([]bool, len(vids))
	for i := range all {
		all[i] = true
	}
	folds, lovo, lovoRef := intake.LOVO(names, cfgs, res, dur, obj, ref, 0)
	best := intake.Select(cfgs, res, dur, all, obj, ref)

	type entry struct {
		Params   intake.SweepParams `json:"params"`
		All      *intake.Metrics    `json:"all"`
		F1       float64            `json:"f1"`
		PerVideo []*intake.Metrics  `json:"per_video,omitempty"`
	}
	mk := func(i int, per bool) entry {
		a := intake.AggregateOver(res[i], dur, all)
		e := entry{Params: cfgs[i], All: a, F1: intake.F1(a)}
		if per {
			e.PerVideo = res[i]
		}
		return e
	}
	// Top N on all videos under the same objective (selection sort, N small).
	var tops []entry
	taken := make([]bool, len(cfgs))
	for k := 0; k < *top && k < len(cfgs); k++ {
		sub := make([]intake.SweepParams, 0, len(cfgs))
		subRes := make([][]*intake.Metrics, 0, len(cfgs))
		idx := []int{}
		for i := range cfgs {
			if !taken[i] {
				sub, subRes, idx = append(sub, cfgs[i]), append(subRes, res[i]), append(idx, i)
			}
		}
		j := idx[intake.Select(sub, subRes, dur, all, obj, ref)]
		taken[j] = true
		tops = append(tops, mk(j, false))
	}
	printJSON(map[string]any{
		"videos": names, "configs": len(cfgs), "objective": obj,
		"reference":     mk(0, true),
		"lovo":          map[string]any{"folds": folds, "chosen": lovo, "chosen_f1": intake.F1(lovo), "reference": lovoRef, "reference_f1": intake.F1(lovoRef)},
		"chosen_on_all": mk(best, true),
		"top_on_all":    tops,
	})
	row := func(label string, m *intake.Metrics) {
		fmt.Fprintf(os.Stderr, "| %s | %d | %d | %d | %.2f | %.2f | %.2f | %.2f |\n", label, m.GTItems, m.Predicted, m.Matched,
			m.Recall, m.Precision, intake.F1(m), m.FPPerMin)
	}
	fmt.Fprintf(os.Stderr, "| LOVO held-out (%d videos) | GT | predicted | matched | recall | precision | F1 | FP/min |\n|---|---|---|---|---|---|---|---|\n", len(names))
	row("current defaults", lovoRef)
	row("chosen per fold", lovo)
	for _, f := range folds {
		fmt.Fprintf(os.Stderr, "fold %s: %+v %+v\n", f.HeldOut, f.Chosen.Fuse, f.Chosen.Dedup.MaxDamages)
	}
	fmt.Fprintf(os.Stderr, "chosen on all: %+v max_damages=%d\n", cfgs[best].Fuse, cfgs[best].Dedup.MaxDamages)
	return nil
}

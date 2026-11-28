// rodi-l5 is the L5 developer tool (option A):
//
//	rodi-l5 frames --in VIDEO_OR_DIR --out DIR      keyframes + batches + contact sheet, timings
//	rodi-l5 run    --in DIR --out DIR --vlm env|oracle|none   full pipeline, intake JSON per video
//	rodi-l5 eval   --gt testdata/l5 --pred DIR       score rodi.intake.v1 files against GT
//
// The full pipeline (frames -> VLM -> intake JSON) runs through
// `rodi-grade l5`, which uses the same package.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "frames":
		frames(os.Args[2:])
	case "eval":
		evalCmd(os.Args[2:])
	case "run":
		runCmd(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: rodi-l5 frames --in VIDEO|DIR --out DIR | rodi-l5 run --in DIR --out DIR --vlm env|oracle|none | rodi-l5 eval --gt DIR --pred DIR [--json FILE]")
	os.Exit(2)
}

func videos(in string) []string {
	st, err := os.Stat(in)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if !st.IsDir() {
		return []string{in}
	}
	ents, _ := os.ReadDir(in)
	var out []string
	for _, e := range ents {
		if !e.IsDir() && media.IsVideo(e.Name()) {
			out = append(out, filepath.Join(in, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func frames(args []string) {
	fs := flag.NewFlagSet("frames", flag.ExitOnError)
	in := fs.String("in", "", "video or directory")
	out := fs.String("out", "out/l5-frames", "output dir")
	fps := fs.Float64("fps", 6, "analysis fps")
	fs.Parse(args)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "video\tdur_s\tsize\tanalysed\tkeyframes\tgroups\tpan_px\tpass1_ms\tpass2_ms\ttotal_ms")
	for _, v := range videos(*in) {
		id := strings.TrimSuffix(filepath.Base(v), filepath.Ext(v))
		dir := filepath.Join(*out, id)
		t0 := time.Now()
		run, err := intake.SampleVideo(context.Background(), v, intake.SampleOptions{AnalysisFPS: *fps, OutDir: dir}, intake.GroupOptions{})
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", id, err)
			continue
		}
		total := time.Since(t0).Milliseconds()
		run.TimingsMS["total"] = total
		b, _ := json.MarshalIndent(run, "", " ")
		os.WriteFile(filepath.Join(dir, "keyframes.json"), b, 0o644)
		var paths, labels []string
		for i, k := range run.Keyframes {
			paths = append(paths, k.Path)
			labels = append(labels, fmt.Sprintf("%d %.1f", i, k.T))
		}
		if err := intake.ContactSheet(paths, labels, filepath.Join(*out, id+"_sheet.jpg"), 8, 200); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		fmt.Fprintf(tw, "%s\t%.1f\t%dx%d\t%d\t%d\t%d\t%.0f\t%d\t%d\t%d\n", id, *run.Video.DurationS, *run.Video.Width, *run.Video.Height,
			run.Analysed, len(run.Keyframes), len(run.Groups), run.PanTotal, run.TimingsMS["pass1_analyse"], run.TimingsMS["pass2_extract"], total)
	}
	tw.Flush()
}

func evalCmd(args []string) {
	fs := flag.NewFlagSet("eval", flag.ExitOnError)
	gtDir := fs.String("gt", "testdata/l5", "dir with <video>.gt.json")
	predDir := fs.String("pred", "out/l5", "dir with <video>.json (rodi.intake.v1)")
	jsonOut := fs.String("json", "", "also write metrics JSON here")
	minConf := fs.Float64("min-conf", 0, "ignore predictions below this confidence")
	fs.Parse(args)
	gts, _ := filepath.Glob(filepath.Join(*gtDir, "*.gt.json"))
	sort.Strings(gts)
	var all []*intake.Metrics
	for _, g := range gts {
		gt, err := intake.LoadGT(g)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		id := strings.TrimSuffix(filepath.Base(g), ".gt.json")
		b, err := os.ReadFile(filepath.Join(*predDir, id+".json"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: no prediction (%v)\n", id, err)
			continue
		}
		var pred schema.Intake
		if err := json.Unmarshal(b, &pred); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", id, err)
			continue
		}
		if *minConf > 0 {
			keep := pred.Damages[:0]
			for _, d := range pred.Damages {
				if d.Confidence >= *minConf {
					keep = append(keep, d)
				}
			}
			pred.Damages = keep
		}
		m, err := intake.Evaluate(gt, &pred)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			continue
		}
		all = append(all, m)
	}
	agg := intake.Aggregate(all)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "video\tgt\tpred\tTP\trecall\trecall_conf\tprecision\tside_acc\tdup\tfp/min")
	for _, m := range append(all, agg) {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%.2f\t%s\t%.2f\t%s\t%d\t%.2f\n", m.Video, m.GTItems, m.Predicted, m.Matched,
			m.Recall, recallConf(m), m.Precision, fmtPtr(m.SideAccuracy), m.Duplicates, m.FPPerMin)
	}
	tw.Flush()
	for _, m := range all {
		if len(m.Missed) > 0 {
			fmt.Printf("%s missed: %s\n", m.Video, strings.Join(m.Missed, "; "))
		}
	}
	if *jsonOut != "" {
		b, _ := json.MarshalIndent(map[string]any{"videos": all, "aggregate": agg}, "", " ")
		os.WriteFile(*jsonOut, b, 0o644)
	}
}

func fmtPtr(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.2f", *p)
}

func runCmd(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	in := fs.String("in", "", "video or directory")
	out := fs.String("out", "out/l5", "output dir (one <video>.json each)")
	vlmMode := fs.String("vlm", "env", "env (RODI_USE_CLOUD/RODI_REPLAY) | oracle (GT-driven mock, plumbing test) | none")
	gtDir := fs.String("gt", "testdata/l5", "GT + views.labels.json (oracle mode and view accuracy)")
	fs.Parse(args)
	labels, _ := intake.LoadViewLabels(filepath.Join(*gtDir, "views.labels.json"))
	os.MkdirAll(*out, 0o755)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "video	keyframes	vlm_calls	damages	direction	view_exact	view_adj	view_side_ok	ms")
	for _, v := range videos(*in) {
		id := strings.TrimSuffix(filepath.Base(v), filepath.Ext(v))
		a := &intake.VLMAnalyzer{}
		var mock *intake.MockCaller
		switch *vlmMode {
		case "oracle":
			gt, err := intake.LoadGT(filepath.Join(*gtDir, id+".gt.json"))
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			mock = intake.NewOracleCaller(gt, labels[id])
			a.VLM = &intake.ClaudeVLM{Caller: mock}
		case "none":
			os.Unsetenv("RODI_USE_CLOUD")
			os.Unsetenv("RODI_REPLAY")
		}
		t0 := time.Now()
		res, err := a.Analyze(context.Background(), media.Video{Path: v, Name: filepath.Base(v)},
			intake.AnalyzeOptions{Element: id, FramesTo: filepath.Join(*out, id+"_frames"), UseCloud: os.Getenv("RODI_USE_CLOUD") == "1"})
		ms := time.Since(t0).Milliseconds()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", id, err)
			continue
		}
		res.ElapsedMS = ms
		b, _ := json.MarshalIndent(res, "", "  ")
		os.WriteFile(filepath.Join(*out, id+".json"), b, 0o644)
		calls := 0
		if mock != nil {
			calls = len(mock.Calls)
		}
		va := intake.ViewAccuracy(res.Walk.Sectors, labels[id])
		kf := 0
		if fi, err := os.ReadDir(filepath.Join(*out, id+"_frames", "keyframes")); err == nil {
			kf = len(fi)
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%.2f\t%.2f\t%.2f\t%d\n", id, kf, calls, len(res.Damages), res.Walk.Direction, va.Exact, va.Adjacent, va.SideOK, ms)
	}
	tw.Flush()
}

func recallConf(m *intake.Metrics) string {
	if m.GTConfirmed == 0 {
		return "-"
	}
	return fmt.Sprintf("%.2f (%d/%d)", m.RecallConfirmed, m.MatchedConfirm, m.GTConfirmed)
}

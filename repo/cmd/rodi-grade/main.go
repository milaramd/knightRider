// rodi-grade is the correction script: receives images (or text/videos),
// returns one JSON per element. No DB, no API; L2/L3/L5 call the inference
// worker at --worker (default $RODI_WORKER_URL or http://127.0.0.1:8090).
//
//	rodi-grade l1 --in codes.txt  --out out/l1 [--ref-date 2026-11-28]
//	rodi-grade l2 --in photos/    --out out/l2
//	rodi-grade l3 --in tyres/     --out out/l3   # subdir or <id>_inner|_center|_outer.jpg = one tyre
//	rodi-grade l4 --in vehicles/  --out out/l4   # rodi.report-input.v1 JSON files
//	rodi-grade l5 --in videos/    --out out/l5
//
// Exit code: 0 when the run completed (even if elements failed: see
// _summary.json and ok:false documents), 2 on usage/IO errors.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/tread"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

var version = "dev"

func usage() {
	fmt.Fprintf(os.Stderr, `usage: rodi-grade <l1|l2|l3|l4|l5> --in PATH --out DIR [--ref-date YYYY-MM-DD] [--age-mode completed|calendar] [--worker URL] [--jsonl]
       L3: [--calib calib/l3.json] [--l3-fill-missing]   L4: RODI_L4_RENDER=0 for JSON only
`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	level := os.Args[1]
	switch level {
	case "l1", "l2", "l3", "l4", "l5":
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown level %q\n", level)
		usage()
	}
	fs := flag.NewFlagSet(level, flag.ExitOnError)
	in := fs.String("in", "", "input file or directory")
	out := fs.String("out", "out/"+level, "output directory (one JSON per element)")
	refDate := fs.String("ref-date", "", "reference date for tyre age, YYYY-MM-DD (default: today)")
	defWorker := os.Getenv("RODI_WORKER_URL")
	if defWorker == "" {
		defWorker = "http://127.0.0.1:8090"
	}
	worker := fs.String("worker", defWorker, "inference worker base URL")
	jsonl := fs.Bool("jsonl", false, "also print one JSON per line to stdout")
	debug := fs.Bool("debug", false, "write debug overlays next to outputs")
	ageMode := fs.String("age-mode", os.Getenv("RODI_AGE_MODE"), "L1/L2 age_years: completed (default) | calendar (ref year - DOT year)")
	calibPath := fs.String("calib", envOr("RODI_L3_CALIB", tread.DefaultCalibPath), "L3 calibration ([]tread.Calibration); missing file = raw values")
	l3Fill := fs.Bool("l3-fill-missing", false, "L3: fill un-photographed zones with the tyre mean (flagged \"filled\"; only if RODI scores 3 zones)")
	_ = fs.Parse(os.Args[2:])
	if *in == "" {
		usage()
	}
	ref := time.Now().UTC().Truncate(24 * time.Hour)
	if *refDate != "" {
		t, err := time.Parse("2006-01-02", *refDate)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bad --ref-date:", err)
			os.Exit(2)
		}
		ref = t
	}

	am, err := tyrecode.ParseAgeMode(*ageMode)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bad --age-mode:", err)
		os.Exit(2)
	}
	dec := tyrecode.NewDecoderWithAge(am)
	cal, err := tread.LoadCalibration(*calibPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rodi-grade:", err)
		os.Exit(2)
	}
	if level == "l3" && cal == nil {
		fmt.Fprintf(os.Stderr, "rodi-grade: WARNING no %s, L3 values are uncalibrated\n", *calibPath)
	}
	// L3 overlays are always written (the jury trusts a visible line); cloud is never on this path.
	l3 := tread.NewMeasurerWith(infer.New(*worker), cal, tread.Options{DebugDir: filepath.Join(*out, "debug"), FillMissingZones: *l3Fill})
	deps := grade.Deps{
		Decoder:  dec,
		Sidewall: tyrecode.NewSidewallReader(*worker, dec),
		Tread:    l3,
		Report:   report.NewEngine(),
		Intake:   intake.NewAnalyzer(*worker),
	}
	if level == "l4" && os.Getenv("RODI_L4_RENDER") != "0" {
		// <element>.html always; <element>.pdf via Gotenberg (RODI_GOTENBERG_URL) or local Chrome.
		deps.ReportRenderer = report.NewRenderer(os.Getenv("RODI_GOTENBERG_URL"))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	sum, err := grade.Run(ctx, level, grade.Options{In: *in, Out: *out, RefDate: ref, JSONL: *jsonl, Debug: *debug}, deps, version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rodi-grade:", err)
		os.Exit(2)
	}
	fmt.Fprintf(os.Stderr, "rodi-grade %s: %d elements, %d ok, %d failed -> %s (%d ms)\n",
		level, sum.Total, sum.OK, sum.Failed, *out, sum.ElapsedMS)
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

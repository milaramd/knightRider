// Command rodi-l5 holds the L5 tools that are not the grading run itself
// (that is `rodi-grade l5`, which writes out/l5/<video>.json + frames):
//
//	rodi-l5 run     --in VIDEOS --out out/l5 [--proposer none|vlm|yolo|oracle] [--replay]
//	                                                     analyzer + per-stage timings (oracle = GT-driven fake VLM)
//	rodi-l5 eval    --pred out/l5 --gt testdata/l5 [--min-conf X]
//	                                                     view/side accuracy (from walk.sectors of ANY intake)
//	                                                     + damage recall/precision (one-to-one) per video and ALL
//	rodi-l5 sheet   out/l5/elisenda.json > sheet.html     RODI-style intake sheet (HTML)
//	rodi-l5 sheet   --pdf out/l5/elisenda.json > s.pdf    via Gotenberg (RODI_GOTENBERG_URL)
//	rodi-l5 compare out/l5/a.json out/l5/b.json           rodi.compare.v1
//	rodi-l5 finalize out/l5/a.json [b.json...]            renumber + labels + summary, rewritten in place
//	rodi-l5 views   testdata/l5/cues/jordi.cues.json      print the sector track
//	rodi-l5 simulate --pred out/l5 --gt testdata/l5       simulated tap-review from GT (see below)
//	rodi-l5 sweep   --cache DIR --gt testdata/l5 [--objective recall|f1] [--min-precision 0.24] [--max-fpm 6]
//	                                                     offline YOLO fusion grid + leave-one-video-out selection
//	                                                     (DIR from RODI_YOLO_DUMP_DIR=DIR rodi-l5 run --proposer yolo)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: rodi-l5 <run|eval|sheet|compare|finalize|views|simulate|sweep> ... (see source header)")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "eval":
		err = cmdEval(os.Args[2:])
	case "sheet":
		err = cmdSheet(os.Args[2:])
	case "compare":
		err = cmdCompare(os.Args[2:])
	case "finalize":
		err = cmdFinalize(os.Args[2:])
	case "views":
		err = cmdViews(os.Args[2:])
	case "simulate":
		err = cmdSimulate(os.Args[2:])
	case "sweep":
		err = cmdSweep(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "rodi-l5:", err)
		os.Exit(1)
	}
}

func loadIntake(p string) (*schema.Intake, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var in schema.Intake
	return &in, json.Unmarshal(b, &in)
}

func printJSON(v any) {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	_ = e.Encode(v)
}

func cmdEval(args []string) error {
	fs := flag.NewFlagSet("eval", flag.ExitOnError)
	pred := fs.String("pred", "out/l5", "dir with <video>.json")
	gtDir := fs.String("gt", "testdata/l5", "dir with <video>.gt.json and <video>.views.json")
	minConf := fs.Float64("min-conf", 0, "ignore AI predictions below this confidence (threshold sweep)")
	_ = fs.Parse(args)
	files, _ := filepath.Glob(filepath.Join(*gtDir, "*.gt.json"))
	type row struct {
		Views  *intake.ViewMetrics   `json:"views,omitempty"`
		Items  *intake.ItemSideCheck `json:"item_sides,omitempty"`
		Damage *intake.Metrics       `json:"damages,omitempty"`
		Error  string                `json:"error,omitempty"`
	}
	out := map[string]row{}
	var sf, sok, flips int
	var ms []*intake.Metrics
	var dur float64
	for _, f := range files {
		stem := strings.TrimSuffix(filepath.Base(f), ".gt.json")
		gt, err := intake.LoadGT(f)
		if err != nil {
			return err
		}
		r := row{}
		in, err := loadIntake(filepath.Join(*pred, stem+".json"))
		if err != nil {
			r.Error = err.Error()
			out[stem] = r
			continue
		}
		if l, err := intake.LoadViewLabels(filepath.Join(*gtDir, stem+".views.json")); err == nil {
			r.Views = intake.EvaluateSectors(l, in.Walk)
			sf += r.Views.SideFrames
			sok += int(r.Views.SideAccuracy*float64(r.Views.SideFrames) + 0.5)
			flips += r.Views.SideFlips
		}
		r.Items = intake.CheckItemSides(gt, intake.TrackFromSectors(in.Walk))
		if *minConf > 0 {
			kept := in.Damages[:0]
			for _, d := range in.Damages {
				if d.Source != "AI" || d.Confidence >= *minConf {
					kept = append(kept, d)
				}
			}
			in.Damages = kept
		}
		r.Damage, _ = intake.Evaluate(gt, in)
		ms = append(ms, r.Damage)
		dur += gt.DurationS
		out[stem] = r
	}
	printJSON(map[string]any{"videos": out, "side_accuracy_all": ratio(sok, sf),
		"side_frames_all": sf, "side_flips_all": flips, "damages_all": intake.Aggregate(ms, dur)})
	return nil
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(int(float64(a)/float64(b)*1000+0.5)) / 1000
}

// cmdRun runs the analyzer on every video of --in, like `rodi-grade l5`, but
// with an explicit proposer and per-stage timings. --proposer oracle answers
// the VLM calls from testdata/l5/<v>.gt.json + <v>.views.json (plumbing and
// side-engine ceiling, NOT a model result).
func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	inDir := fs.String("in", "../_input/videos-360", "dir with walk-around videos")
	outDir := fs.String("out", "out/l5", "output dir (<v>.json, <v>_frames/, <v>.timings.json)")
	prop := fs.String("proposer", "none", "none | vlm | yolo | vlm,yolo | oracle")
	worker := fs.String("worker", envOr("RODI_WORKER_URL", "http://127.0.0.1:8090"), "worker URL (cues, yolo)")
	gtDir := fs.String("gt", "testdata/l5", "GT + view labels (oracle only)")
	_ = fs.Parse(args)
	vids, _ := filepath.Glob(filepath.Join(*inDir, "*.mp4"))
	if len(vids) == 0 {
		return fmt.Errorf("no .mp4 in %s", *inDir)
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	type trow struct {
		Video   string           `json:"video"`
		WallMS  int64            `json:"wall_ms"`
		Stages  map[string]int64 `json:"stages_ms"`
		Damages int              `json:"damages"`
		Calls   int              `json:"oracle_calls,omitempty"`
		Error   string           `json:"error,omitempty"`
	}
	var rows []trow
	for _, vp := range vids {
		stem := strings.TrimSuffix(filepath.Base(vp), filepath.Ext(vp))
		a := intake.NewAnalyzer(*worker).(*intake.WalkAnalyzer)
		var oracle *intake.OracleVLM
		switch *prop {
		case "oracle":
			gt, err := intake.LoadGT(filepath.Join(*gtDir, stem+".gt.json"))
			if err != nil {
				return err
			}
			l, err := intake.LoadViewLabels(filepath.Join(*gtDir, stem+".views.json"))
			if err != nil {
				return err
			}
			oracle = &intake.OracleVLM{GT: gt, Labels: l}
			a.Proposers = []intake.Proposer{&intake.VLMProposer{Provider: oracle}}
		case "none":
			a.Proposers = nil
		default:
			os.Setenv("RODI_L5_PROPOSER", *prop)
			a.Proposers = intake.ProposersFromEnv(*worker)
		}
		t0 := time.Now()
		in, err := a.Analyze(context.Background(), media.Video{Path: vp, Name: filepath.Base(vp)},
			intake.AnalyzeOptions{Element: stem, FramesTo: filepath.Join(*outDir, stem+"_frames"), UseCloud: os.Getenv("RODI_USE_CLOUD") == "1"})
		r := trow{Video: stem, WallMS: time.Since(t0).Milliseconds(), Stages: map[string]int64{}}
		if oracle != nil {
			r.Calls = oracle.Calls
		}
		if err != nil {
			r.Error = err.Error()
			rows = append(rows, r)
			continue
		}
		r.Damages = len(in.Damages)
		if b, err := os.ReadFile(filepath.Join(*outDir, stem+".timings.json")); err == nil {
			var kv []struct {
				Stage string `json:"stage"`
				MS    int64  `json:"ms"`
			}
			if json.Unmarshal(b, &kv) == nil {
				for _, x := range kv {
					r.Stages[x.Stage] = x.MS
				}
			}
		}
		b, _ := json.MarshalIndent(in, "", "  ")
		if err := os.WriteFile(filepath.Join(*outDir, stem+".json"), b, 0o644); err != nil {
			return err
		}
		rows = append(rows, r)
	}
	printJSON(rows)
	return nil
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func cmdSheet(args []string) error {
	fs := flag.NewFlagSet("sheet", flag.ExitOnError)
	pdf := fs.Bool("pdf", false, "render PDF through Gotenberg")
	fin := fs.Bool("finalize", true, "renumber + summary + no_damage_parts before rendering")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	in, err := loadIntake(fs.Arg(0))
	if err != nil {
		return err
	}
	z, err := schema.Zones()
	if err != nil {
		return err
	}
	if *fin {
		intake.Finalize(z, in)
	}
	sh := intake.NewSheet(filepath.Dir(fs.Arg(0)))
	if *pdf {
		return sh.PDF(context.Background(), os.Stdout, in)
	}
	return sh.HTML(context.Background(), os.Stdout, in)
}

// cmdFinalize applies intake.Finalize (the same pass /api/v1/l5/finalize runs)
// to each file and rewrites it in place. Used to build testdata/reportes.
// Every file is checked first: if any is not a rodi.intake.v1 document
// (a report shares the *.json glob), nothing is written.
func cmdFinalize(args []string) error {
	if len(args) == 0 {
		usage()
	}
	z, err := schema.Zones()
	if err != nil {
		return err
	}
	return finalizeFiles(z, args)
}

func finalizeFiles(z *schema.ZoneCatalog, paths []string) error {
	ins := make([]*schema.Intake, len(paths))
	for i, p := range paths {
		in, err := loadIntake(p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if in.Schema != schema.IntakeV1 {
			return fmt.Errorf("%s: schema %q is not %s, nothing written", p, in.Schema, schema.IntakeV1)
		}
		ins[i] = in
	}
	for i, p := range paths {
		intake.Finalize(z, ins[i])
		b, err := json.MarshalIndent(ins[i], "", "  ")
		if err != nil {
			return err
		}
		if err := replaceFile(p, append(b, '\n')); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	return nil
}

// replaceFile writes a sibling temp file and renames it over p, so an
// interrupted or failed write never leaves p truncated.
func replaceFile(p string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func cmdCompare(args []string) error {
	if len(args) != 2 {
		usage()
	}
	a, err := loadIntake(args[0])
	if err != nil {
		return err
	}
	b, err := loadIntake(args[1])
	if err != nil {
		return err
	}
	c, err := intake.NewComparer().Compare(context.Background(), a, b)
	if err != nil {
		return err
	}
	printJSON(c)
	return nil
}

func cmdViews(args []string) error {
	if len(args) != 1 {
		usage()
	}
	c, err := intake.LoadCues(args[0])
	if err != nil {
		return err
	}
	tr := intake.InferViews(c, intake.DefaultViewParams())
	printJSON(map[string]any{"direction": tr.Direction, "direction_score": tr.DirectionScore,
		"theta0_deg": tr.Theta0, "k_deg_per_unit": tr.KDegPerUnit, "sectors": tr.Sectors})
	return nil
}

// cmdSimulate replays RODI's ground truth through the option-C tap flow: for
// every GT item the "receptionist" taps the keyframe strip at the item's time
// and picks the GT part/type chip; the SIDE is auto-filled from the sector of
// that moment (only on FRONT/REAR sectors does the tap position choose it,
// assumed correct). Writes <pred>/<video>.review-sim.json and prints metrics.
// This measures the assisted flow's side auto-fill, NOT damage detection.
func cmdSimulate(args []string) error {
	fs := flag.NewFlagSet("simulate", flag.ExitOnError)
	pred := fs.String("pred", "out/l5", "dir with <video>.json from rodi-grade l5")
	gtDir := fs.String("gt", "testdata/l5", "dir with <video>.gt.json")
	_ = fs.Parse(args)
	z, err := schema.Zones()
	if err != nil {
		return err
	}
	files, _ := filepath.Glob(filepath.Join(*gtDir, "*.gt.json"))
	res := map[string]any{}
	for _, f := range files {
		stem := strings.TrimSuffix(filepath.Base(f), ".gt.json")
		gt, err := intake.LoadGT(f)
		if err != nil {
			return err
		}
		in, err := loadIntake(filepath.Join(*pred, stem+".json"))
		if err != nil {
			return err
		}
		in.Vehicle.Plate, in.Vehicle.MakeModel, in.Vehicle.Color = &gt.Plate, &gt.Vehicle, &gt.Color
		tr := intake.TrackFromSectors(in.Walk)
		in.Damages = nil
		for _, it := range gt.Items {
			mid := (it.TRanges[0][0] + it.TRanges[0][1]) / 2
			v, _ := tr.ViewAt(mid)
			side := it.Side
			if (it.Side == schema.Left || it.Side == schema.Right) && v.Side() != schema.Center {
				side = v.Side()
			}
			d := schema.Damage{Part: it.Part, Side: side, Position: it.Position, Type: schema.DamageType(it.Type),
				DescriptionES: it.DescriptionES, Confidence: it.GTConfidence, Status: schema.Pending, Source: "MANUAL",
				TStartS: it.TRanges[0][0], TEndS: it.TRanges[0][1], GroupID: it.GroupID}
			if it.PDFStatus != nil && *it.PDFStatus == "CONFIRMED" {
				d.Status = schema.Confirmed
			}
			if kf := nearestKeyframe(in, mid, v.String()); kf != nil {
				d.Evidence = &schema.Evidence{FrameTS: kf.T, OverviewPath: kf.Path}
			}
			intake.FillDerived(z, &d)
			in.Damages = append(in.Damages, d)
		}
		intake.Finalize(z, in)
		in.Notes = append(in.Notes, "SIMULACIÓN: daños tomados de la ficha de RODI (GT); lado rellenado por el sector del vídeo.")
		b, _ := json.MarshalIndent(in, "", "  ")
		if err := os.WriteFile(filepath.Join(*pred, stem+".review-sim.json"), b, 0o644); err != nil {
			return err
		}
		m, _ := intake.Evaluate(gt, in)
		res[stem] = m
	}
	printJSON(res)
	return nil
}

func nearestKeyframe(in *schema.Intake, t float64, view string) *schema.Keyframe {
	var best *schema.Keyframe
	bd := 1e9
	for i, k := range in.Walk.Keyframes {
		d := k.T - t
		if d < 0 {
			d = -d
		}
		if k.View != view {
			d += 5 // prefer the same sector
		}
		if d < bd && k.Path != "" {
			bd, best = d, &in.Walk.Keyframes[i]
		}
	}
	return best
}

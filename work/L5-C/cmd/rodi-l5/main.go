// Command rodi-l5 holds the L5 tools that are not the grading run itself
// (that is `rodi-grade l5`, which writes out/l5/<video>.json + frames):
//
//	rodi-l5 eval    --pred out/l5 --gt testdata/l5        side/view accuracy + GT matching
//	rodi-l5 sheet   out/l5/elisenda.json > sheet.html     RODI-style intake sheet (HTML)
//	rodi-l5 sheet   --pdf out/l5/elisenda.json > s.pdf    via Gotenberg (RODI_GOTENBERG_URL)
//	rodi-l5 compare out/l5/a.json out/l5/b.json           rodi.compare.v1
//	rodi-l5 views   testdata/l5/cues/jordi.cues.json      print the sector track
//	rodi-l5 simulate --pred out/l5 --gt testdata/l5       simulated tap-review from GT (see below)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/schema"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: rodi-l5 <eval|sheet|compare|views> ... (see source header)")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "eval":
		err = cmdEval(os.Args[2:])
	case "sheet":
		err = cmdSheet(os.Args[2:])
	case "compare":
		err = cmdCompare(os.Args[2:])
	case "views":
		err = cmdViews(os.Args[2:])
	case "simulate":
		err = cmdSimulate(os.Args[2:])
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
	pred := fs.String("pred", "out/l5", "dir with <video>.json (+ <video>.cues.json)")
	gtDir := fs.String("gt", "testdata/l5", "dir with <video>.gt.json and <video>.views.json")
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
	for _, f := range files {
		stem := strings.TrimSuffix(filepath.Base(f), ".gt.json")
		gt, err := intake.LoadGT(f)
		if err != nil {
			return err
		}
		r := row{}
		cuesPath := filepath.Join(*pred, stem+".cues.json")
		if _, err := os.Stat(cuesPath); err != nil {
			cuesPath = filepath.Join(*gtDir, "cues", stem+".cues.json")
		}
		if c, err := intake.LoadCues(cuesPath); err == nil {
			tr := intake.InferViews(c, intake.DefaultViewParams())
			if l, err := intake.LoadViewLabels(filepath.Join(*gtDir, stem+".views.json")); err == nil {
				r.Views = intake.EvaluateViews(l, tr)
				sf += r.Views.SideFrames
				sok += int(r.Views.SideAccuracy*float64(r.Views.SideFrames) + 0.5)
				flips += r.Views.SideFlips
			}
			r.Items = intake.CheckItemSides(gt, tr)
		} else {
			r.Error = err.Error()
		}
		if in, err := loadIntake(filepath.Join(*pred, stem+".json")); err == nil {
			r.Damage, _ = intake.Evaluate(gt, in)
		}
		out[stem] = r
	}
	printJSON(map[string]any{"videos": out, "side_accuracy_all": float64(sok) / float64(max(sf, 1)),
		"side_frames_all": sf, "side_flips_all": flips})
	return nil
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
		tr := &intake.ViewTrack{}
		for _, s := range in.Walk.Sectors { // sector lookup from the intake itself
			v, _ := intake.ParseView(s.View)
			for t := s.TStart; t < s.TEnd; t += 0.25 {
				tr.T = append(tr.T, t)
				tr.Views = append(tr.Views, v)
			}
		}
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

// Command rodi-l3-calib runs the L3 venue bake-off/calibration:
// worker raw readings on calib-data/ + gauge labels -> per-method gain/bias
// chosen by leave-one-tyre-out CV -> calib/l3.json (+ report).
//
//	rodi-l3-calib --data calib-data --worker http://127.0.0.1:8090 --out calib/l3.json
//	rodi-l3-calib --data calib-data --raw calib-data/raw.csv --out calib/l3.json   # no worker
//
// Layout (docs/03-levels/L3/A.md §Bake-off):
//
//	calib-data/labels.csv
//	calib-data/<tyre_id>/<method>/<operator>/<pass>_<zone>.jpg   e.g. t07/card/marcel/p1_inner.jpg
//
// <method> is the object used (card, stick, coin): it is sent to the worker as the
// forced method (the router still requires the object to be detected), and the fit is
// grouped by the method the worker reports. timing.csv (optional) feeds the tie-break.
// The bake-off decision (order of methods, primary, fallback) is printed and written
// to <out>.report.json -> "decision" (docs/03-levels/L3/REVIEW.md, bake-off rule).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tread"
)

var sizeRe = regexp.MustCompile(`(\d{3})\s*/\s*(\d{2})\s*Z?R?F?\s*(\d{2})`)

// radiusFromSize: rim/2 + section height (unloaded), mm. 0 if unknown.
func radiusFromSize(s string) float64 {
	m := sizeRe.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	w, _ := strconv.ParseFloat(m[1], 64)
	a, _ := strconv.ParseFloat(m[2], 64)
	r, _ := strconv.ParseFloat(m[3], 64)
	return r*25.4/2 + w*a/100
}

func isImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".heic":
		return true
	}
	return false
}

func main() {
	data := flag.String("data", "calib-data", "bench folder")
	labelsPath := flag.String("labels", "", "labels.csv (default <data>/labels.csv)")
	worker := flag.String("worker", envOr("RODI_WORKER_URL", "http://127.0.0.1:8090"), "worker URL")
	rawIn := flag.String("raw", "", "use this raw.csv instead of calling the worker")
	rawOut := flag.String("raw-out", "", "write raw readings here (default <data>/raw.csv)")
	out := flag.String("out", tread.DefaultCalibPath, "calibration output ([]tread.Calibration)")
	timingPath := flag.String("timing", "", "timing.csv (default <data>/timing.csv if present)")
	mountedOnly := flag.Bool("mounted-only", false, "RODI tests mounted wheels: the card is not eligible")
	flag.Parse()
	if *labelsPath == "" {
		*labelsPath = filepath.Join(*data, "labels.csv")
	}
	lf, err := os.Open(*labelsPath)
	die(err)
	labels, err := tread.ParseLabels(lf)
	lf.Close()
	die(err)
	sizes := map[string]string{}
	for _, l := range labels {
		if l.Size != "" {
			sizes[l.Tyre] = l.Size
		}
	}

	var raw []tread.RawRow
	expected := map[string]int{} // labelled grooves x operator sessions, per method
	if *rawIn != "" {
		f, err := os.Open(*rawIn)
		die(err)
		raw, err = tread.ParseRaw(f)
		f.Close()
		die(err)
	} else {
		raw = measureAll(*data, *worker, sizes, labels, expected)
		if *rawOut == "" {
			*rawOut = filepath.Join(*data, "raw.csv")
		}
		f, err := os.Create(*rawOut)
		die(err)
		die(tread.WriteRaw(f, raw))
		f.Close()
		fmt.Fprintf(os.Stderr, "raw readings -> %s (%d rows)\n", *rawOut, len(raw))
	}

	methods := map[string]bool{}
	for _, r := range raw {
		methods[r.Method] = true
	}
	var ms []string
	for m := range methods {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	var cals []tread.Calibration
	var reps []tread.FitReport
	for _, m := range ms {
		ps := tread.Join(raw, labels, m)
		if len(ps) == 0 {
			continue
		}
		cal, rep := tread.FitLOTO(m, ps)
		cals = append(cals, cal)
		reps = append(reps, rep)
		printReport(rep)
	}
	if len(cals) == 0 {
		die(fmt.Errorf("no raw readings matched labels"))
	}
	if *timingPath == "" {
		if _, err := os.Stat(filepath.Join(*data, "timing.csv")); err == nil {
			*timingPath = filepath.Join(*data, "timing.csv")
		}
	}
	timing := map[string]tread.Timing{}
	if *timingPath != "" {
		f, err := os.Open(*timingPath)
		die(err)
		timing, err = tread.ParseTiming(f)
		f.Close()
		die(err)
	}
	dec := tread.Decide(reps, expected, timing, *mountedOnly)
	printDecision(dec)
	die(os.MkdirAll(filepath.Dir(*out), 0o755))
	b, _ := json.MarshalIndent(cals, "", "  ")
	die(os.WriteFile(*out, append(b, '\n'), 0o644))
	rp := strings.TrimSuffix(*out, filepath.Ext(*out)) + ".report.json"
	b, _ = json.MarshalIndent(map[string]any{"methods": reps, "decision": dec}, "", "  ")
	die(os.WriteFile(rp, append(b, '\n'), 0o644))
	fmt.Fprintf(os.Stderr, "calibration -> %s, report -> %s\n", *out, rp)
}

func measureAll(root, workerURL string, sizes map[string]string, labels []tread.Label, expected map[string]int) []tread.RawRow {
	nLab := map[string]int{}
	for _, l := range labels {
		nLab[l.Tyre]++
	}
	cl := infer.New(workerURL)
	var rows []tread.RawRow
	tyres, err := os.ReadDir(root)
	die(err)
	for _, t := range tyres {
		if !t.IsDir() {
			continue
		}
		mdirs, _ := os.ReadDir(filepath.Join(root, t.Name()))
		for _, md := range mdirs {
			if !md.IsDir() {
				continue
			}
			odirs, _ := os.ReadDir(filepath.Join(root, t.Name(), md.Name()))
			for _, od := range odirs {
				if !od.IsDir() {
					continue
				}
				dir := filepath.Join(root, t.Name(), md.Name(), od.Name())
				files, _ := os.ReadDir(dir)
				var imgs []media.Image
				var names []string
				hints := map[string]tread.Hint{}
				meth := tread.MethodFromLabel(md.Name())
				expected[meth] += nLab[t.Name()]
				wm := meth
				if wm != tread.MethodCard && wm != tread.MethodStick && wm != tread.MethodCoin {
					wm = "auto"
				}
				meta := infer.TreadMeta{Method: wm, Debug: false, TyreRadiusMM: radiusFromSize(sizes[t.Name()])}
				for _, f := range files {
					if f.IsDir() || !isImage(f.Name()) {
						continue
					}
					z := tread.ZoneFromFilename(f.Name())
					im := media.Image{Path: filepath.Join(dir, f.Name()), Name: f.Name(), ZoneHint: string(z)}
					imgs = append(imgs, im)
					names = append(names, f.Name())
					hints[f.Name()] = tread.HintOf(im)
					meta.Zones = append(meta.Zones, string(z))
				}
				if len(imgs) == 0 {
					continue
				}
				resp, err := cl.TreadMeasure(context.Background(), imgs, meta)
				if err != nil {
					fmt.Fprintf(os.Stderr, "%s: %v\n", dir, err)
					continue
				}
				asm := tread.Assemble(resp, names, hints)
				for _, w := range asm.Warnings {
					fmt.Fprintf(os.Stderr, "%s: %s\n", dir, w)
				}
				for _, z := range []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter} {
					zr, ok := asm.Zones[z]
					if !ok {
						continue
					}
					rows = append(rows, tread.RawRow{Tyre: t.Name(), Zone: z, Method: zr.Method, Operator: od.Name(),
						RawMM: zr.MM, Confidence: zr.Confidence, N: zr.N, Images: strings.Join(zr.Images, ";")})
				}
			}
		}
	}
	return rows
}

func printReport(r tread.FitReport) {
	fmt.Printf("\n== %s: %d pairs, %d tyres ==\n", r.Method, r.Raw.N, r.NTyres)
	fmt.Printf("%-10s %7s %7s | %-38s | %s\n", "model", "gain", "bias", "LOTO: MAE  <=0.5  <=1.0  BA bias  LoA  <3mm", "in-sample MAE")
	fmt.Printf("%-10s %7s %7s | %5.3f  %4.0f%%  %4.0f%%  %+5.2f  %4.2f  %4.2f(n=%d) |\n", "raw", "-", "-",
		r.Raw.MAE, r.Raw.Within05, r.Raw.Within10, r.Raw.BABias, r.Raw.BALoA, r.Raw.MAELow3, r.Raw.NLow3)
	for _, m := range r.Models {
		mark := " "
		if m.Model == r.Chosen {
			mark = "*"
		}
		fmt.Printf("%-9s%s %7.4f %+7.3f | %5.3f  %4.0f%%  %4.0f%%  %+5.2f  %4.2f  %4.2f(n=%d) | %5.3f\n", m.Model, mark, m.Gain, m.Bias,
			m.LOTO.MAE, m.LOTO.Within05, m.LOTO.Within10, m.LOTO.BABias, m.LOTO.BALoA, m.LOTO.MAELow3, m.LOTO.NLow3, m.InSample.MAE)
	}
	for _, w := range r.Warning {
		fmt.Println("WARNING:", w)
	}
}

func printDecision(d tread.Decision) {
	fmt.Printf("\n== bake-off decision (%s) ==\n", d.Rule)
	for i, c := range d.Candidates {
		el := "eligible"
		if !c.Eligible {
			el = "NOT eligible: " + c.Rejection
		}
		fmt.Printf("%d. %-13s LOTO MAE %.3f  <=0.5 %3.0f%%  <3mm %.2f  coverage %3.0f%%  tyres %2d  %4.1f s/tyre  %s\n",
			i+1, c.Method, c.LOTOMAE, c.Within05, c.MAELow3, 100*c.Coverage, c.NTyres, c.Seconds, el)
	}
	fmt.Printf("primary: %s  fallback: %s  meets 0.5 mm band: %v\n", d.Primary, d.Fallback, d.MeetsBrief)
	fmt.Printf("set on the laptop: RODI_L3_ORDER=%s  (worker) and the capture screen default = %s\n", strings.Join(d.Order, ","), d.Primary)
	for _, n := range d.Notes {
		fmt.Println("NOTE:", n)
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "rodi-l3-calib:", err)
		os.Exit(2)
	}
}

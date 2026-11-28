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
// <method> is a free label (card, stick, coin ...); the worker decides the
// measured method, which is what the fit is grouped by.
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
	out := flag.String("out", "calib/l3.json", "calibration output ([]tread.Calibration)")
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
	if *rawIn != "" {
		f, err := os.Open(*rawIn)
		die(err)
		raw, err = tread.ParseRaw(f)
		f.Close()
		die(err)
	} else {
		raw = measureAll(*data, *worker, sizes)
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
	die(os.MkdirAll(filepath.Dir(*out), 0o755))
	b, _ := json.MarshalIndent(cals, "", "  ")
	die(os.WriteFile(*out, append(b, '\n'), 0o644))
	rp := strings.TrimSuffix(*out, filepath.Ext(*out)) + ".report.json"
	b, _ = json.MarshalIndent(reps, "", "  ")
	die(os.WriteFile(rp, append(b, '\n'), 0o644))
	fmt.Fprintf(os.Stderr, "calibration -> %s, report -> %s\n", *out, rp)
}

func measureAll(root, workerURL string, sizes map[string]string) []tread.RawRow {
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
				hints := map[string]schema.Zone{}
				meta := infer.TreadMeta{Method: "auto", TyreRadiusMM: radiusFromSize(sizes[t.Name()])}
				for _, f := range files {
					if f.IsDir() || !isImage(f.Name()) {
						continue
					}
					z := tread.ZoneFromFilename(f.Name())
					imgs = append(imgs, media.Image{Path: filepath.Join(dir, f.Name()), Name: f.Name(), ZoneHint: string(z)})
					names = append(names, f.Name())
					hints[f.Name()] = z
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

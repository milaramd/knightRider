// Command rodi-l3cal fits the L3 gain/bias from gauge-labelled bench photos (Saturday 09:00-15:00).
//
//	rodi-l3cal --labels calib-data/labels.csv --worker http://127.0.0.1:8090 --out calib/l3.json
//
// labels.csv (header required): tyre,zone,file,gauge_mm
//
//	t01,INNER,t01/inner_a.jpg,6.1
//
// file is relative to the CSV's directory. Each photo is measured raw (no calibration) by the
// worker, then gauge ≈ gain*raw + bias is fitted; the printed report carries the
// leave-one-tyre-out MAE, % within 0.5/1.0 mm, Bland-Altman bias and the MAE below 3 mm.
// The fitted row is merged into --out (other methods' rows are kept).
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/tread"
)

func main() {
	labels := flag.String("labels", "", "labels.csv (tyre,zone,file,gauge_mm)")
	worker := flag.String("worker", "http://127.0.0.1:8090", "inference worker URL")
	method := flag.String("method", "eur1_coin", "worker method to calibrate")
	out := flag.String("out", "calib/l3.json", "calibration table to update")
	rows := flag.String("rows", "", "optional CSV of per-photo raw readings (for plots)")
	flag.Parse()
	if *labels == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*labels, *worker, *method, *out, *rows); err != nil {
		fmt.Fprintln(os.Stderr, "rodi-l3cal:", err)
		os.Exit(1)
	}
}

func run(labels, workerURL, method, out, rowsOut string) error {
	f, err := os.Open(labels)
	if err != nil {
		return err
	}
	defer f.Close()
	r := csv.NewReader(f)
	hdr, err := r.Read()
	if err != nil {
		return err
	}
	col := map[string]int{}
	for i, h := range hdr {
		col[strings.TrimSpace(strings.ToLower(h))] = i
	}
	for _, k := range []string{"tyre", "zone", "file", "gauge_mm"} {
		if _, ok := col[k]; !ok {
			return fmt.Errorf("labels.csv: missing column %q", k)
		}
	}
	base := filepath.Dir(labels)
	c := infer.New(workerURL)
	var samples []tread.Sample
	var w *csv.Writer
	if rowsOut != "" {
		rf, err := os.Create(rowsOut)
		if err != nil {
			return err
		}
		defer rf.Close()
		w = csv.NewWriter(rf)
		defer w.Flush()
		_ = w.Write([]string{"tyre", "zone", "file", "gauge_mm", "raw_mm", "confidence", "warnings"})
	}
	skipped := 0
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		g, err := strconv.ParseFloat(strings.TrimSpace(rec[col["gauge_mm"]]), 64)
		if err != nil {
			return fmt.Errorf("gauge_mm %q: %w", rec[col["gauge_mm"]], err)
		}
		p := filepath.Join(base, rec[col["file"]])
		zone := strings.ToUpper(strings.TrimSpace(rec[col["zone"]]))
		resp, err := c.TreadMeasure(context.Background(), []media.Image{{Path: p, Name: filepath.Base(p), ZoneHint: zone}},
			infer.TreadMeta{Method: method, Zones: []string{zone}})
		if err != nil {
			return err
		}
		if len(resp.Zones) == 0 || resp.Zones[0].MM == nil {
			skipped++
			fmt.Fprintf(os.Stderr, "no reading: %s\n", p)
			continue
		}
		z := resp.Zones[0]
		samples = append(samples, tread.Sample{Tyre: rec[col["tyre"]], RawMM: *z.MM, Gauge: g})
		if w != nil {
			_ = w.Write([]string{rec[col["tyre"]], zone, rec[col["file"]], fmt.Sprint(g), fmt.Sprintf("%.3f", *z.MM),
				fmt.Sprintf("%.3f", z.Confidence), strings.Join(z.Warnings, ";")})
		}
	}
	if len(samples) < 4 {
		return fmt.Errorf("only %d usable photos (skipped %d): need more gauge-labelled grooves", len(samples), skipped)
	}
	rep := tread.FitLOTO(method, samples)
	cal, err := tread.LoadCalibration(out)
	if err != nil {
		return err
	}
	merged := []tread.Calibration{}
	for _, x := range cal {
		if x.Method != method {
			merged = append(merged, x)
		}
	}
	merged = append(merged, rep.Calibration)
	b, _ := json.MarshalIndent(merged, "", "  ")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	rb, _ := json.MarshalIndent(map[string]any{"report": rep, "skipped_no_reading": skipped}, "", "  ")
	fmt.Println(string(rb))
	return nil
}

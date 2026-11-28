// Command rodi-report renders one rodi.report-input.v1 file to the L4 outputs:
// report JSON, customer HTML (with wear diagrams), optional PDF (Gotenberg),
// and the rephrase audit when an LLM is configured.
//
//	rodi-report --in testdata/l4/inputs/brief_example.json --out out/l4demo [--lang ca] [--ref-date 2026-11-28]
//	RODI_LLM_URL=http://127.0.0.1:11434/v1 RODI_LLM_MODEL=qwen2.5:7b-instruct rodi-report ...   # optional rephrase
//	GOTENBERG_URL=http://127.0.0.1:3000 rodi-report ...                                         # optional PDF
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

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

func main() {
	in := flag.String("in", "", "rodi.report-input.v1 JSON file")
	out := flag.String("out", "out/l4demo", "output directory")
	lang := flag.String("lang", "es", "es | ca")
	refDate := flag.String("ref-date", "", "YYYY-MM-DD (default today)")
	flag.Parse()
	if *in == "" {
		flag.Usage()
		os.Exit(2)
	}
	ref := time.Now().UTC().Truncate(24 * time.Hour)
	if *refDate != "" {
		t, err := time.Parse("2006-01-02", *refDate)
		if err != nil {
			fail(err)
		}
		ref = t
	}
	ri, err := grade.LoadReportInput(*in, ref)
	if err != nil {
		fail(err)
	}
	name := strings.TrimSuffix(filepath.Base(*in), filepath.Ext(*in))
	ri.Element, ri.Lang = name, *lang
	eng := report.NewEngineWith(report.Options{Rephraser: report.RephraserFromEnv(), Decoder: tyrecode.NewDecoder()})
	rep, audit, err := eng.(report.Audited).BuildAudited(context.Background(), *ri)
	if err != nil {
		fail(err)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fail(err)
	}
	write := func(fn string, v any) {
		b, _ := json.MarshalIndent(v, "", "  ")
		if err := os.WriteFile(filepath.Join(*out, fn), append(b, '\n'), 0o644); err != nil {
			fail(err)
		}
	}
	write(name+".json", rep)
	if audit != nil {
		write(name+".rephrase-audit.json", audit)
	}
	rnd := report.NewRenderer(os.Getenv("GOTENBERG_URL"))
	hf, err := os.Create(filepath.Join(*out, name+"."+*lang+".html"))
	if err != nil {
		fail(err)
	}
	if err := rnd.HTML(context.Background(), hf, rep); err != nil {
		fail(err)
	}
	hf.Close()
	if os.Getenv("GOTENBERG_URL") != "" {
		pf, _ := os.Create(filepath.Join(*out, name+"."+*lang+".pdf"))
		if err := rnd.PDF(context.Background(), pf, rep); err != nil {
			fmt.Fprintln(os.Stderr, "pdf:", err)
		}
		pf.Close()
	}
	fmt.Fprintf(os.Stderr, "rodi-report: %s overall=%s recs=%d -> %s\n", name, rep.OverallStatus, len(rep.Recommendations), *out)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "rodi-report:", err)
	os.Exit(2)
}

// rodi-l2eval measures L2 accuracy and the VLM hallucination ("invention") rate.
//
//	rodi-l2eval score --out out/l2 --labels labels.csv [--json report.json]
//	rodi-l2eval probe --in photos/ --labels labels.csv --out probes/ [--worker URL]
//
// Typical venue run (see docs/03-levels/L2/C.md, "Hallucination measurement"):
//
//	rodi-l2eval probe --in l2-local --labels l2-local/labels.csv --out l2-probes
//	RODI_USE_CLOUD=1 RODI_VLM_RECORD=vlm-fx rodi-grade l2 --in l2-local  --out out/l2
//	RODI_USE_CLOUD=1 RODI_VLM_RECORD=vlm-fx rodi-grade l2 --in l2-probes --out out/l2-probes
//	rodi-l2eval score --out out/l2        --labels l2-local/labels.csv
//	rodi-l2eval score --out out/l2-probes --labels l2-probes/labels.csv
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/l2eval"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: rodi-l2eval score --out DIR --labels CSV [--json FILE]\n       rodi-l2eval probe --in DIR --labels CSV --out DIR [--worker URL]")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	out := fs.String("out", "", "rodi-grade l2 output dir (score) / probe output dir (probe)")
	in := fs.String("in", "", "photos dir (probe)")
	labelsPath := fs.String("labels", "", "labels.csv")
	jsonOut := fs.String("json", "", "also write the report as JSON")
	defWorker := os.Getenv("RODI_WORKER_URL")
	if defWorker == "" {
		defWorker = "http://127.0.0.1:8090"
	}
	worker := fs.String("worker", defWorker, "inference worker URL (probe)")
	_ = fs.Parse(os.Args[2:])
	if *out == "" {
		usage()
	}
	labels := map[string]l2eval.Label{}
	if *labelsPath != "" {
		var err error
		if labels, err = l2eval.ReadLabels(*labelsPath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	switch os.Args[1] {
	case "score":
		if *labelsPath == "" {
			usage()
		}
		rep, err := l2eval.Score(*out, labels)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Print(rep.Text())
		if *jsonOut != "" {
			b, _ := json.MarshalIndent(rep, "", "  ")
			if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
		}
	case "probe":
		if *in == "" {
			usage()
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		n, err := l2eval.Probe(ctx, *in, *out, labels, infer.New(*worker))
		if err != nil {
			fmt.Fprintln(os.Stderr, "probe:", err)
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "wrote %d probe images + labels.csv to %s\n", n, *out)
	default:
		usage()
	}
}

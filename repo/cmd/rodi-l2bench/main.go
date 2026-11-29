// Command rodi-l2bench measures L2 (sidewall reading) on labelled photos: accuracy per field,
// confident-wrong count, invention rate, seconds per image, per-group tables and variant
// ablations re-voted from the SAME worker response (one OCR call per tyre, cached).
//
//	rodi-l2bench run   --in photos [--labels photos/labels.csv] --out out/l2bench [--worker URL] [--ref-date D]
//	rodi-l2bench score --out out/l2 --labels labels.csv [--json report.json]      (any rodi-grade l2 output)
//	rodi-l2bench probe --in photos --labels labels.csv --out probes [--worker URL] (VLM invention probes)
//
// labels.csv: element,size,load_speed,dot[,difficulty][,notes]   (aliases: dot_date, id, group,
// dot_week+dot_year). Cells: value = truth readable from THESE photos; "-" = not in the photos
// (null is the right answer, anything else is an invention); "?" = in the photo but illegible;
// empty = not scored. One sub-directory (or one image) per tyre, as for rodi-grade l2.
//
// run caches the raw worker response per tyre in <out>/raw/<dir>_<file>[+<dir>_<file>...].json
// (+ .wall = seconds; see CacheKey);
// delete raw/ after changing worker variants. It writes one rodi.tyre.v1 per tyre (the offline
// OCR path, exactly what rodi-grade l2 returns with no VLM configured), report.json, and prints
// the report plus the ablation table. The VLM path is measured with `score` on rodi-grade
// output (RODI_USE_CLOUD=1 / RODI_VLM_REPLAY) because it needs the images, not just OCR lines.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/l2eval"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  rodi-l2bench run   --in DIR [--labels CSV] [--out DIR] [--worker URL] [--ref-date YYYY-MM-DD] [--no-ablations]
  rodi-l2bench score --out DIR --labels CSV [--json FILE]
  rodi-l2bench probe --in DIR --labels CSV --out DIR [--worker URL]`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	in := fs.String("in", "", "photos: one sub-directory (or image) per tyre")
	out := fs.String("out", "", "output directory (run, probe) / rodi-grade output (score)")
	labelsPath := fs.String("labels", "", "labels CSV (run: default <in>/labels.csv)")
	jsonOut := fs.String("json", "", "score: also write the report as JSON")
	refDate := fs.String("ref-date", time.Now().Format("2006-01-02"), "reference date for DOT age / future check")
	noAbl := fs.Bool("no-ablations", false, "run: skip the ablation table")
	defWorker := os.Getenv("RODI_WORKER_URL")
	if defWorker == "" {
		defWorker = "http://127.0.0.1:8090"
	}
	worker := fs.String("worker", defWorker, "inference worker URL")
	_ = fs.Parse(os.Args[2:])
	ref, err := time.Parse("2006-01-02", *refDate)
	must(err)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	switch cmd {
	case "run":
		if *in == "" {
			usage()
		}
		if *out == "" {
			*out = "out/l2bench"
		}
		if *labelsPath == "" {
			*labelsPath = filepath.Join(*in, "labels.csv")
		}
		labels, err := l2eval.ReadLabels(*labelsPath)
		must(err)
		run(ctx, *in, *out, labels, infer.New(*worker), ref, !*noAbl)
	case "score":
		if *out == "" || *labelsPath == "" {
			usage()
		}
		labels, err := l2eval.ReadLabels(*labelsPath)
		must(err)
		rep, err := l2eval.Score(*out, labels)
		must(err)
		fmt.Print(rep.Text())
		if *jsonOut != "" {
			b, _ := json.MarshalIndent(rep, "", "  ")
			must(os.WriteFile(*jsonOut, b, 0o644))
		}
	case "probe":
		if *in == "" || *out == "" {
			usage()
		}
		labels := map[string]l2eval.Label{}
		if *labelsPath != "" {
			labels, err = l2eval.ReadLabels(*labelsPath)
			must(err)
		}
		n, err := l2eval.Probe(ctx, *in, *out, labels, infer.New(*worker))
		must(err)
		fmt.Fprintf(os.Stderr, "wrote %d probe images + labels.csv to %s\n", n, *out)
	default:
		usage()
	}
}

// ---------- cached worker client ----------

var reKey = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// CacheKey names a worker response by the sorted upload file names, each prefixed with its
// parent directory: with one sub-directory per tyre the file names repeat ("size.jpg",
// "dot.jpg"), and a name-only key served every tyre the first tyre's response.
func CacheKey(images []media.Image) string {
	var names []string
	for _, im := range images {
		n := im.Name
		if n == "" {
			n = filepath.Base(im.Path)
		}
		if im.Path != "" {
			n = filepath.Base(filepath.Dir(im.Path)) + "/" + n
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return reKey.ReplaceAllString(strings.Join(names, "+"), "_")
}

type cachedOCR struct {
	dir  string
	live *infer.Client
	wall map[string]float64 // key -> seconds (worker wall time incl. upload)
}

// key is CacheKey plus the backend when it is not our worker. Caches written before CacheKey
// took the tyre directory (name-only keys, where every tyre got the first tyre's response) no
// longer match and are re-read from the worker: delete those raw/ files.
func (c *cachedOCR) key(images []media.Image) string {
	k := CacheKey(images)
	if b := c.live.Backend(infer.CapOCR); b != "worker" {
		k += "." + b
	}
	return k
}

func (c *cachedOCR) OCRSidewall(ctx context.Context, images []media.Image) (*infer.OCRResponse, error) {
	k := c.key(images)
	p := filepath.Join(c.dir, k+".json")
	if b, err := os.ReadFile(p); err == nil {
		var r infer.OCRResponse
		if err := json.Unmarshal(b, &r); err == nil {
			if w, err := os.ReadFile(filepath.Join(c.dir, k+".wall")); err == nil {
				f := strings.Fields(string(w))
				if len(f) > 0 {
					c.wall[k], _ = strconv.ParseFloat(f[0], 64)
				}
			}
			return &r, nil
		}
	}
	if c.live == nil {
		return nil, errors.New("cache miss " + k)
	}
	t0 := time.Now()
	r, err := c.live.OCRSidewall(ctx, images)
	if err != nil {
		return nil, err
	}
	sec := time.Since(t0).Seconds()
	c.wall[k] = sec
	b, _ := json.Marshal(r)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		return nil, err
	}
	_ = os.WriteFile(filepath.Join(c.dir, k+".wall"), []byte(fmt.Sprintf("%.3f %d\n", sec, len(images))), 0o644)
	return r, nil
}

// ---------- run ----------

type ablation struct {
	Name string
	Keep func(infer.OCRLine) bool
	Opt  func(*tyrecode.VoteOptions)
}

func isUnwrap(l infer.OCRLine) bool { return strings.HasPrefix(l.Variant, "unwrap:") }

func ablations() []ablation {
	all := func(infer.OCRLine) bool { return true }
	ab := []ablation{
		{"shipped (default)", all, nil},
		{"+ L1 Candidates repairs (RODI_L2_REPAIR=1)", all, func(o *tyrecode.VoteOptions) { o.Repair = true }},
		{"no line joins", all, func(o *tyrecode.VoteOptions) { o.MaxJoin = 1 }},
		{"no unwrap lines (option A alone)", func(l infer.OCRLine) bool { return !isUnwrap(l) }, nil},
		{"unwrap + flat@0 only (option B alone)", func(l infer.OCRLine) bool {
			return isUnwrap(l) || l.Variant == "flat@0" || l.Variant == "flat@0+row"
		}, nil},
		{"no tiles", func(l infer.OCRLine) bool { return !strings.Contains(l.Variant, "#t") }, nil},
		{"no +row joins", func(l infer.OCRLine) bool { return !strings.HasSuffix(l.Variant, "+row") }, nil},
		// a no-op on the worker's default (0° only) output. On a cache made with RODI_OCR_ROTATIONS=-4,0,4 it
		// simulates the 0° default, whose full-frame groups the vote weights x3 (tyrecode.rotationWeight)
		{"0 deg only (no-op unless RODI_OCR_ROTATIONS adds angles)", func(l infer.OCRLine) bool { return isUnwrap(l) || strings.Contains(l.Variant, "@0") }, nil},
		{"no emboss", func(l infer.OCRLine) bool { return !strings.HasPrefix(l.Variant, "emboss@") }, nil},
		{"no unwrap:inv", func(l infer.OCRLine) bool { return !strings.HasPrefix(l.Variant, "unwrap:inv") }, nil},
	}
	for _, k := range []string{"gray", "flat", "inv", "tophat", "emboss"} {
		k := k
		ab = append(ab, ablation{"only " + k + " (+unwrap)", func(l infer.OCRLine) bool { return isUnwrap(l) || strings.HasPrefix(l.Variant, k+"@") }, nil})
	}
	return ab
}

func run(ctx context.Context, in, out string, labels map[string]l2eval.Label, cl *infer.Client, ref time.Time, doAbl bool) {
	els, err := grade.DiscoverImages(in, false)
	must(err)
	raw := filepath.Join(out, "raw")
	must(os.MkdirAll(raw, 0o755))
	oc := &cachedOCR{dir: raw, live: cl, wall: map[string]float64{}}
	dec := tyrecode.NewDecoder()
	opt := tyrecode.DefaultVoteOptions()

	type el struct {
		id    string
		lines []infer.OCRLine
		n     int
		wall  float64
	}
	var all []el
	var results []*schema.TyreResult
	for _, e := range els {
		if _, ok := labels[e.ID]; !ok {
			fmt.Fprintf(os.Stderr, "skip %s: no label\n", e.ID)
			continue
		}
		r, err := oc.OCRSidewall(ctx, e.Images)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", e.ID, err)
			r = &infer.OCRResponse{}
		}
		t0 := time.Now()
		res := tyrecode.ResultFromVote(ctx, e.ID, tyrecode.VoteOCR(r.Lines, ref, opt), dec, ref)
		vote := time.Since(t0).Seconds()
		k := oc.key(e.Images)
		res.ElapsedMS = int64((oc.wall[k] + vote) * 1000)
		res.Warnings = append(res.Warnings, r.Warnings...)
		for _, im := range e.Images {
			res.Images = append(res.Images, im.Name)
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		must(os.WriteFile(filepath.Join(out, e.ID+".json"), b, 0o644))
		results = append(results, res)
		all = append(all, el{e.ID, r.Lines, len(e.Images), oc.wall[k] + vote})
		fmt.Fprintf(os.Stderr, "%-34s %-40s conf %.2f  %.1fs (vote %.2fs)\n", e.ID, short(res), deref(res.Confidence), oc.wall[k]+vote, vote)
	}
	rep := l2eval.ScoreResults(results, labels)
	fmt.Printf("\nL2 bench (offline OCR path): %d tyres from %s\n", rep.N, in)
	fmt.Print(rep.Text())
	type abRow struct {
		Name   string         `json:"name"`
		Report *l2eval.Report `json:"report"`
	}
	var rows []abRow
	if doAbl {
		fmt.Println("\n| ablation (same worker output, re-voted) | size | load/speed | DOT | all fields | confident-wrong | invented |")
		fmt.Println("|---|---|---|---|---|---|---|")
		for _, a := range ablations() {
			o := opt
			if a.Opt != nil {
				a.Opt(&o)
			}
			var rs []*schema.TyreResult
			for _, e := range all {
				var keep []infer.OCRLine
				for _, l := range e.lines {
					if a.Keep(l) {
						keep = append(keep, l)
					}
				}
				rs = append(rs, tyrecode.ResultFromVote(ctx, e.id, tyrecode.VoteOCR(keep, ref, o), dec, ref))
			}
			r := l2eval.ScoreResults(rs, labels)
			rows = append(rows, abRow{a.Name, r})
			f := r.Stages["final"]
			inv := f["size"].Invented + f["load_speed"].Invented + f["dot"].Invented
			fmt.Printf("| %s | %s | %s | %s | %s | %d | %d |\n", a.Name, cell(f["size"]), cell(f["load_speed"]), cell(f["dot"]), pct(r.AllExact), r.ConfidentWrong(), inv)
		}
	}
	b, _ := json.MarshalIndent(map[string]any{"in": in, "ref_date": ref.Format("2006-01-02"), "report": rep, "ablations": rows}, "", "  ")
	must(os.WriteFile(filepath.Join(out, "report.json"), b, 0o644))
}

func cell(c *l2eval.Counts) string {
	return fmt.Sprintf("%d/%d", c.Correct, c.Readable)
}

func pct(n l2eval.Num) string {
	if n != n { // NaN
		return "n/a"
	}
	return fmt.Sprintf("%.0f%%", float64(n)*100)
}

func short(r *schema.TyreResult) string {
	var s string
	for _, c := range r.Candidates {
		if c.Variant == "stage:final" {
			s = c.Text
		}
	}
	return s
}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

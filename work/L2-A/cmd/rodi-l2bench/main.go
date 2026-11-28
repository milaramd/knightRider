// Command rodi-l2bench measures L2 (sidewall OCR) accuracy on labelled photos and runs
// variant ablations from the SAME worker response (one OCR call per tyre).
//
// Venue use (real tyres in the room):
//
//	photos/<tyre-id>/{size.jpg,dot.jpg,...}   one sub-directory per tyre (or one image per tyre)
//	photos/labels.csv                          element,size,load_speed,dot_date[,difficulty]
//	                                           e.g. t01,205/55R16,91V,3423,flash
//	go run ./cmd/rodi-l2bench --in photos --out out/l2bench --ref-date 2026-11-28
//
// Empty label cells are "not scored" for that field (e.g. a tyre whose DOT is on the
// other side). Run the worker with RODI_OCR_VARIANTS=gray,flat,emboss,inv,tophat to also
// get the raw-grayscale baseline in the ablation table.
//
// Output: per-tyre rodi.tyre.v1 JSON (same as rodi-grade), bench.json, and a markdown
// table on stdout.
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
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

type label struct {
	Size, LS, DOT, Group string
}

type fieldAcc struct {
	N, OK int
}

func (f *fieldAcc) add(want, got string) {
	if want == "" {
		return
	}
	f.N++
	if norm(want) == norm(got) {
		f.OK++
	}
}

func (f fieldAcc) String() string {
	if f.N == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.0f%% (%d/%d)", 100*float64(f.OK)/float64(f.N), f.OK, f.N)
}

type stats struct {
	Size, LS, DOT, All fieldAcc
	// calibration of the amber flag: accuracy of size when conf >= 0.5 vs < 0.5
	SizeHi, SizeLo fieldAcc
	SizeNull       int
}

func norm(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
}

func val(g *tyrecode.GroupVote) string {
	if g == nil {
		return ""
	}
	return g.Value
}

func conf(g *tyrecode.GroupVote) float64 {
	if g == nil {
		return 0
	}
	return g.Confidence
}

func (s *stats) add(l label, d *tyrecode.VoteDebug) {
	s.Size.add(l.Size, val(d.Size))
	s.LS.add(l.LS, val(d.LoadSpeed))
	s.DOT.add(l.DOT, val(d.DOT))
	if l.Size != "" && l.LS != "" && l.DOT != "" {
		all := norm(l.Size) == norm(val(d.Size)) && norm(l.LS) == norm(val(d.LoadSpeed)) && norm(l.DOT) == norm(val(d.DOT))
		s.All.N++
		if all {
			s.All.OK++
		}
	}
	if l.Size != "" {
		switch {
		case d.Size == nil:
			s.SizeNull++
		case conf(d.Size) >= tyrecode.LowConfidence:
			s.SizeHi.add(l.Size, val(d.Size))
		default:
			s.SizeLo.add(l.Size, val(d.Size))
		}
	}
}

func readLabels(path string) (map[string]label, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	hdr, err := r.Read()
	if err != nil {
		return nil, err
	}
	idx := map[string]int{}
	for i, h := range hdr {
		idx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	get := func(rec []string, k string) string {
		if i, ok := idx[k]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	if _, ok := idx["element"]; !ok {
		return nil, fmt.Errorf("%s: need an 'element' column", path)
	}
	out := map[string]label{}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		g := get(rec, "difficulty")
		if g == "" {
			g = get(rec, "group")
		}
		out[grade.SafeID(get(rec, "element"))] = label{Size: get(rec, "size"), LS: get(rec, "load_speed"), DOT: get(rec, "dot_date"), Group: g}
	}
	return out, nil
}

type ablation struct {
	Name string
	Keep func(infer.OCRLine) bool
}

func ablations(kinds []string) []ablation {
	ab := []ablation{{"ALL (shipped ensemble)", func(infer.OCRLine) bool { return true }}}
	ab = append(ab, ablation{"no +row joins", func(l infer.OCRLine) bool { return !strings.HasSuffix(l.Variant, "+row") }})
	ab = append(ab, ablation{"no tiles", func(l infer.OCRLine) bool { return !strings.Contains(l.Variant, "#t") }})
	ab = append(ab, ablation{"0 deg only", func(l infer.OCRLine) bool {
		return strings.Contains(l.Variant, "@0") && !strings.Contains(l.Variant, "@0.")
	}})
	for _, k := range kinds {
		k := k
		ab = append(ab, ablation{"only " + k, func(l infer.OCRLine) bool { return strings.HasPrefix(l.Variant, k+"@") }})
		ab = append(ab, ablation{"only " + k + "@0", func(l infer.OCRLine) bool {
			return strings.HasPrefix(l.Variant, k+"@0") && !strings.HasPrefix(l.Variant, k+"@0.")
		}})
	}
	ab = append(ab, ablation{"all but gray", func(l infer.OCRLine) bool { return !strings.HasPrefix(l.Variant, "gray@") }})
	return ab
}

func main() {
	in := flag.String("in", "", "directory: one sub-directory (or image) per tyre + labels.csv")
	labelsPath := flag.String("labels", "", "labels CSV (default <in>/labels.csv)")
	out := flag.String("out", "out/l2bench", "output directory")
	refDate := flag.String("ref-date", time.Now().Format("2006-01-02"), "reference date for DOT age")
	defWorker := os.Getenv("RODI_WORKER_URL")
	if defWorker == "" {
		defWorker = "http://127.0.0.1:8090"
	}
	worker := flag.String("worker", defWorker, "inference worker URL")
	reuse := flag.Bool("reuse", true, "reuse cached raw worker responses in <out>/raw/ (delete them after changing worker variants)")
	flag.Parse()
	if *in == "" {
		flag.Usage()
		os.Exit(2)
	}
	if *labelsPath == "" {
		*labelsPath = filepath.Join(*in, "labels.csv")
	}
	ref, err := time.Parse("2006-01-02", *refDate)
	must(err)
	labels, err := readLabels(*labelsPath)
	must(err)
	els, err := grade.DiscoverImages(*in, false)
	must(err)
	must(os.MkdirAll(filepath.Join(*out, "raw"), 0o755))

	ctx := context.Background()
	cl := infer.New(*worker)
	dec := tyrecode.NewDecoder()
	sc := tyrecode.ScorerFor(dec)

	type perEl struct {
		Element  string              `json:"element"`
		Group    string              `json:"group"`
		Want     label               `json:"want"`
		Got      *tyrecode.VoteDebug `json:"got"`
		Images   int                 `json:"images"`
		OCRMS    float64             `json:"ocr_ms"`
		WallMS   int64               `json:"wall_ms"`
		NLines   int                 `json:"n_lines"`
		Warnings []string            `json:"worker_warnings"`
	}
	var rows []perEl
	type resp struct {
		lines []infer.OCRLine
		lab   label
	}
	var resps []resp
	kindsSeen := map[string]bool{}
	nImg := 0
	var wallTotal int64
	for _, el := range els {
		lab, ok := labels[el.ID]
		if !ok {
			fmt.Fprintf(os.Stderr, "skip %s: no label\n", el.ID)
			continue
		}
		rawPath := filepath.Join(*out, "raw", el.ID+".json")
		var r *infer.OCRResponse
		var wall int64
		if b, err := os.ReadFile(rawPath); err == nil && *reuse {
			var c struct {
				Resp   infer.OCRResponse `json:"resp"`
				WallMS int64             `json:"wall_ms"`
			}
			if json.Unmarshal(b, &c) == nil {
				r, wall = &c.Resp, c.WallMS
			}
		}
		if r == nil {
			t0 := time.Now()
			var err error
			r, err = cl.OCRSidewall(ctx, el.Images)
			wall = time.Since(t0).Milliseconds()
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", el.ID, err)
				r = &infer.OCRResponse{}
			} else {
				b, _ := json.Marshal(map[string]any{"resp": r, "wall_ms": wall})
				must(os.WriteFile(rawPath, b, 0o644))
			}
		}
		res, dbg := tyrecode.VoteSidewall(ctx, el.ID, r.Lines, sc, dec, ref)
		for _, im := range el.Images {
			res.Images = append(res.Images, im.Name)
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		must(os.WriteFile(filepath.Join(*out, el.ID+".json"), b, 0o644))
		for _, l := range r.Lines {
			if i := strings.Index(l.Variant, "@"); i > 0 {
				kindsSeen[l.Variant[:i]] = true
			}
		}
		rows = append(rows, perEl{el.ID, lab.Group, lab, dbg, len(el.Images), r.Timings["total"], wall, len(r.Lines), r.Warnings})
		resps = append(resps, resp{r.Lines, lab})
		nImg += len(el.Images)
		wallTotal += wall
		fmt.Fprintf(os.Stderr, "%-24s want %-12s %-6s %-5s got %-12s %-6s %-5s (%d ms)\n", el.ID, lab.Size, lab.LS, lab.DOT, val(dbg.Size), val(dbg.LoadSpeed), val(dbg.DOT), wall)
	}
	var kinds []string
	for k := range kindsSeen {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)

	type abRow struct {
		Name  string `json:"name"`
		Stats stats  `json:"stats"`
	}
	var abRows []abRow
	for _, a := range ablations(kinds) {
		var s stats
		for _, r := range resps {
			var keep []infer.OCRLine
			for _, l := range r.lines {
				if a.Keep(l) {
					keep = append(keep, l)
				}
			}
			_, d := tyrecode.VoteSidewall(ctx, "", keep, sc, dec, ref)
			s.add(r.lab, d)
		}
		abRows = append(abRows, abRow{a.Name, s})
	}
	groups := map[string]*stats{}
	for _, r := range rows {
		if groups[r.Group] == nil {
			groups[r.Group] = &stats{}
		}
		groups[r.Group].add(r.Want, r.Got)
	}

	secPerImg := 0.0
	if nImg > 0 {
		secPerImg = float64(wallTotal) / 1000 / float64(nImg)
	}
	report := map[string]any{
		"in": *in, "ref_date": *refDate, "worker": *worker, "n_elements": len(rows), "n_images": nImg,
		"seconds_per_image": secPerImg, "ablations": abRows, "groups": groups, "elements": rows,
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	must(os.WriteFile(filepath.Join(*out, "bench.json"), b, 0o644))

	fmt.Printf("\nL2 bench: %d tyres, %d images, %.1f s/image wall (worker on %s)\n\n", len(rows), nImg, secPerImg, *worker)
	fmt.Println("| variant set | size | load/speed | DOT date | all 3 | size acc conf>=0.5 | size acc conf<0.5 | size null |")
	fmt.Println("|---|---|---|---|---|---|---|---|")
	for _, a := range abRows {
		s := a.Stats
		fmt.Printf("| %s | %s | %s | %s | %s | %s | %s | %d |\n", a.Name, s.Size, s.LS, s.DOT, s.All, s.SizeHi, s.SizeLo, s.SizeNull)
	}
	var gk []string
	for k := range groups {
		gk = append(gk, k)
	}
	sort.Strings(gk)
	fmt.Println("\n| group | size | load/speed | DOT date | all 3 |")
	fmt.Println("|---|---|---|---|---|")
	for _, k := range gk {
		s := groups[k]
		fmt.Printf("| %s | %s | %s | %s | %s |\n", k, s.Size, s.LS, s.DOT, s.All)
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

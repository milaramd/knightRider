// Package grade is the I/O shell of the correction script (`rodi-grade`):
// discover elements in --in, run the level implementation, write exactly one
// JSON per element to --out plus _summary.json. It never needs the DB or API.
// Only this thin shell changes if RODI's grader wants another layout.
package grade

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tread"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

type Options struct {
	In      string
	Out     string
	RefDate time.Time
	JSONL   bool // also print one JSON per line to stdout
	Debug   bool
}

type Deps struct {
	Decoder  tyrecode.Decoder
	Sidewall tyrecode.SidewallReader
	Tread    tread.Measurer
	Report   report.Engine
	Intake   intake.Analyzer
	// ReportRenderer (optional, L4): also write <element>.html and, when a PDF
	// backend exists, <element>.pdf next to the JSON.
	ReportRenderer report.Renderer
}

type Summary struct {
	Level     string   `json:"level"`
	In        string   `json:"in"`
	RefDate   string   `json:"ref_date"`
	Total     int      `json:"total"`
	OK        int      `json:"ok"`
	Failed    int      `json:"failed"`
	Failures  []string `json:"failures"`
	ElapsedMS int64    `json:"elapsed_ms"`
	Version   string   `json:"version"`
}

// Element is one unit of grading.
type Element struct {
	ID     string
	Text   string        // L1
	Images []media.Image // L2, L3
	File   string        // L4 (json), L5 (video)
}

var unsafeRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func SafeID(s string) string {
	s = unsafeRe.ReplaceAllString(strings.TrimSpace(s), "_")
	if s == "" || s == "." || s == ".." {
		s = "element"
	}
	return s
}

// ---------- discovery ----------

// DiscoverL1: a .txt (one code per line, '#' comments), a .csv (id,text with
// optional header), a .json (array of strings or {id,text|code|input}, an
// object wrapping such an array under "cases"/"items"/"codes"/"elements"/
// "data", a single {id,text} object, or JSON Lines), or a directory of such
// files / single-code .txt files (one element per file). Content is sniffed:
// a .json that is really plain text is read one code per line, and a .txt
// holding JSON is read as JSON.
func DiscoverL1(in string) ([]Element, error) {
	st, err := os.Stat(in)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		entries, _ := os.ReadDir(in)
		var out []Element
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			switch strings.ToLower(filepath.Ext(e.Name())) {
			case ".txt", ".csv", ".json", ".jsonl", ".ndjson", "":
			default:
				continue // README.md, images, ... are not L1 input
			}
			p := filepath.Join(in, e.Name())
			els, err := DiscoverL1(p)
			if err != nil {
				return nil, err
			}
			if len(els) == 1 && strings.EqualFold(filepath.Ext(p), ".txt") {
				els[0].ID = SafeID(strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())))
			}
			out = append(out, els...)
		}
		return out, nil
	}
	b, err := os.ReadFile(in)
	if err != nil {
		return nil, err
	}
	b = []byte(strings.TrimPrefix(string(b), "\ufeff")) // UTF-8 BOM
	if strings.EqualFold(filepath.Ext(in), ".csv") {
		return l1FromCSV(strings.NewReader(string(b)))
	}
	if t := strings.TrimSpace(string(b)); strings.HasPrefix(t, "[") || strings.HasPrefix(t, "{") {
		if els, err := l1FromJSON(strings.NewReader(t)); err == nil {
			return els, nil
		} else if strings.EqualFold(filepath.Ext(in), ".json") {
			return nil, err
		}
	}
	return l1FromText(strings.NewReader(string(b)))
}

func l1FromText(r io.Reader) ([]Element, error) {
	var out []Element
	sc := bufio.NewScanner(r)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, Element{ID: fmt.Sprintf("line-%04d", n), Text: line})
	}
	return out, sc.Err()
}

// l1FromJSON accepts an array, an object wrapping an array, a single object,
// or JSON Lines (one value per line).
func l1FromJSON(r io.Reader) ([]Element, error) {
	dec := json.NewDecoder(r)
	var vals []json.RawMessage
	for {
		var v json.RawMessage
		if err := dec.Decode(&v); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		vals = append(vals, v)
	}
	var items []json.RawMessage
	for _, v := range vals {
		var arr []json.RawMessage
		if json.Unmarshal(v, &arr) == nil {
			items = append(items, arr...)
			continue
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(v, &obj); err != nil {
			items = append(items, v) // bare string per line (JSON Lines)
			continue
		}
		wrapped := false
		for _, k := range []string{"cases", "items", "codes", "elements", "data", "tyres"} {
			if json.Unmarshal(obj[k], &arr) == nil && arr != nil {
				items, wrapped = append(items, arr...), true
				break
			}
		}
		if !wrapped {
			items = append(items, v)
		}
	}
	out := make([]Element, 0, len(items))
	for i, item := range items {
		var s string
		if json.Unmarshal(item, &s) == nil {
			out = append(out, Element{ID: fmt.Sprintf("item-%04d", i+1), Text: s})
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(item, &m); err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
		text := ""
		for _, k := range []string{"text", "code", "input", "raw", "raw_text", "tyre_code", "value"} {
			if v, ok := m[k].(string); ok && v != "" {
				text = v
				break
			}
		}
		id := fmt.Sprintf("item-%04d", i+1)
		if v, ok := m["id"]; ok && v != nil && fmt.Sprint(v) != "" {
			id = fmt.Sprint(v)
		}
		out = append(out, Element{ID: SafeID(id), Text: text})
	}
	return out, nil
}

func l1FromCSV(r io.Reader) ([]Element, error) {
	rows, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, err
	}
	var out []Element
	for i, row := range rows {
		if len(row) == 0 {
			continue
		}
		if i == 0 && len(row) >= 2 && strings.EqualFold(strings.TrimSpace(row[0]), "id") {
			continue // header
		}
		if len(row) == 1 {
			out = append(out, Element{ID: fmt.Sprintf("row-%04d", i+1), Text: row[0]})
		} else {
			out = append(out, Element{ID: SafeID(row[0]), Text: row[1]})
		}
	}
	return out, nil
}

// DiscoverImages: every sub-directory is one element (all its images); every
// image directly in `in` is one element — unless groupByZone, in which case
// flat images are grouped by stem with the zone suffix removed (L3:
// tyre07_inner.jpg + tyre07_center.jpg + tyre07_outer.jpg -> "tyre07").
func DiscoverImages(in string, groupByZone bool) ([]Element, error) {
	entries, err := os.ReadDir(in)
	if err != nil {
		return nil, err
	}
	groups := map[string]*Element{}
	var order []string
	add := func(id string, img media.Image) {
		if groups[id] == nil {
			groups[id] = &Element{ID: id}
			order = append(order, id)
		}
		groups[id].Images = append(groups[id].Images, img)
	}
	for _, e := range entries {
		p := filepath.Join(in, e.Name())
		if e.IsDir() {
			sub, _ := os.ReadDir(p)
			for _, s := range sub {
				if !s.IsDir() && media.IsImage(s.Name()) {
					add(SafeID(e.Name()), imageFor(filepath.Join(p, s.Name())))
				}
			}
			continue
		}
		if !media.IsImage(e.Name()) {
			continue
		}
		id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		if groupByZone {
			id = tread.GroupKey(e.Name())
		}
		add(SafeID(id), imageFor(p))
	}
	sort.Strings(order)
	out := make([]Element, 0, len(order))
	for _, id := range order {
		el := groups[id]
		sort.Slice(el.Images, func(i, j int) bool { return el.Images[i].Name < el.Images[j].Name })
		out = append(out, *el)
	}
	return out, nil
}

func imageFor(p string) media.Image {
	return media.Image{Path: p, Name: filepath.Base(p), ZoneHint: string(tread.ZoneFromFilename(p))}
}

// DiscoverFiles: files in `in` (or `in` itself) matching pred, one element each.
func DiscoverFiles(in string, pred func(string) bool) ([]Element, error) {
	st, err := os.Stat(in)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return []Element{{ID: SafeID(strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))), File: in}}, nil
	}
	entries, err := os.ReadDir(in)
	if err != nil {
		return nil, err
	}
	var out []Element
	for _, e := range entries {
		if !e.IsDir() && pred(e.Name()) {
			out = append(out, Element{ID: SafeID(strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))), File: filepath.Join(in, e.Name())})
		}
	}
	return out, nil
}

// ---------- run ----------

func Run(ctx context.Context, level string, opt Options, d Deps, version string) (*Summary, error) {
	start := time.Now()
	var els []Element
	var err error
	switch level {
	case "l1":
		els, err = DiscoverL1(opt.In)
	case "l2":
		els, err = DiscoverImages(opt.In, false)
	case "l3":
		els, err = DiscoverImages(opt.In, true)
	case "l4":
		els, err = DiscoverFiles(opt.In, func(n string) bool { return strings.EqualFold(filepath.Ext(n), ".json") })
	case "l5":
		els, err = DiscoverFiles(opt.In, media.IsVideo)
	default:
		return nil, fmt.Errorf("unknown level %q", level)
	}
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opt.Out, 0o755); err != nil {
		return nil, err
	}
	sum := &Summary{Level: level, In: opt.In, RefDate: opt.RefDate.Format("2006-01-02"), Failures: []string{}, Version: version}
	seen := map[string]int{}
	for _, el := range els {
		if n := seen[el.ID]; n > 0 { // keep one file per element even on id clashes
			el.ID = fmt.Sprintf("%s__%d", el.ID, n+1)
		}
		seen[el.ID]++
		t0 := time.Now()
		res, ok, errMsg := runOne(ctx, level, el, opt, d)
		setElapsed(res, time.Since(t0).Milliseconds())
		sum.Total++
		if ok {
			sum.OK++
		} else {
			sum.Failed++
			sum.Failures = append(sum.Failures, el.ID+": "+errMsg)
		}
		if err := writeJSON(filepath.Join(opt.Out, el.ID+".json"), res); err != nil {
			return nil, err
		}
		if opt.JSONL {
			b, _ := json.Marshal(res)
			fmt.Println(string(b))
		}
	}
	sum.ElapsedMS = time.Since(start).Milliseconds()
	return sum, writeJSON(filepath.Join(opt.Out, "_summary.json"), sum)
}

func errString(err error) string {
	if err == nil {
		return "no result"
	}
	if errors.Is(err, schema.ErrNotImplemented) {
		return "not implemented"
	}
	return err.Error()
}

// runOne never returns a Go error: failures become ok:false documents.
func runOne(ctx context.Context, level string, el Element, opt Options, d Deps) (any, bool, string) {
	switch level {
	case "l1", "l2":
		var res *schema.TyreResult
		var err error
		if level == "l1" {
			res, err = d.Decoder.Decode(ctx, el.ID, el.Text, opt.RefDate)
		} else {
			res, err = d.Sidewall.Read(ctx, el.ID, el.Images, opt.RefDate)
		}
		if err != nil || res == nil {
			lvl, src := 1, "text"
			if level == "l2" {
				lvl, src = 2, "ocr"
			}
			res = schema.NewTyreResult(lvl, el.ID, src)
			if el.Text != "" {
				res.RawText = schema.Ptr(el.Text)
			}
			res.Images = names(el.Images)
			res.Fail(err)
			res.Error = errString(err)
			return res, false, res.Error
		}
		res.Element = el.ID
		return res, res.OK, res.Error
	case "l3":
		res, err := d.Tread.Measure(ctx, tread.Request{Element: el.ID, Images: el.Images})
		if err != nil || res == nil {
			res = schema.NewTreadResult(el.ID)
			res.Images = names(el.Images)
			res.Method = "none"
			res.Fail(err)
			res.Error = errString(err)
			return res, false, res.Error
		}
		res.Element = el.ID
		return res, res.OK, res.Error
	case "l4":
		in, err := LoadReportInput(el.File, opt.RefDate)
		var res *schema.Report
		if err == nil {
			in.Element = el.ID
			DecodeRawTyres(ctx, d.Decoder, in)
			res, err = d.Report.Build(ctx, *in)
		}
		if err == nil && res != nil && d.ReportRenderer != nil {
			renderReport(ctx, d.ReportRenderer, opt.Out, el.ID, res)
		}
		if err != nil || res == nil {
			res = &schema.Report{Envelope: schema.Envelope{Schema: schema.ReportV1, Level: 4, Element: el.ID},
				RefDate: opt.RefDate.Format("2006-01-02"), Wheels: map[schema.WheelPos]schema.WheelReport{},
				Axles: map[string]schema.AxleReport{}, OverallStatus: schema.Unknown, Recommendations: []schema.Recommendation{}}
			res.Fail(err)
			res.Error = errString(err)
			return res, false, res.Error
		}
		return res, res.OK, res.Error
	case "l5":
		res, err := d.Intake.Analyze(ctx, media.Video{Path: el.File, Name: filepath.Base(el.File)},
			intake.AnalyzeOptions{Element: el.ID, FramesTo: filepath.Join(opt.Out, el.ID+"_frames"), UseCloud: os.Getenv("RODI_USE_CLOUD") == "1"})
		if err != nil || res == nil {
			res = schema.NewIntake(el.ID, filepath.Base(el.File))
			res.Fail(err)
			res.Error = errString(err)
			return res, false, res.Error
		}
		return res, res.OK, res.Error
	}
	return nil, false, "unknown level"
}

func names(imgs []media.Image) []string {
	out := make([]string, len(imgs))
	for i, im := range imgs {
		out[i] = im.Name
	}
	return out
}

func setElapsed(v any, ms int64) {
	switch r := v.(type) {
	case *schema.TyreResult:
		r.ElapsedMS = ms
	case *schema.TreadResult:
		r.ElapsedMS = ms
	case *schema.Report:
		r.ElapsedMS = ms
	case *schema.Intake:
		r.ElapsedMS = ms
	}
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// LoadReportInput reads a rodi.report-input.v1 file (see schemas/).
// Wheel values may be full rodi.tread.v1 objects, {inner_mm,center_mm,outer_mm}
// or {mm}. "tyre" may be a rodi.tyre.v1 object or a raw code string (decoded
// later by the L1 decoder, see decodeRawTyres). Optional top-level "lang".
func LoadReportInput(path string, ref time.Time) (*report.Input, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseReportInput(b, ref)
}

// ParseReportInput is LoadReportInput on bytes (also used by POST /api/v1/report/render).
func ParseReportInput(b []byte, ref time.Time) (*report.Input, error) {
	var raw struct {
		Vehicle schema.Vehicle `json:"vehicle"`
		Lang    string         `json:"lang"`
		Wheels  map[string]struct {
			InnerMM    *float64        `json:"inner_mm"`
			CenterMM   *float64        `json:"center_mm"`
			OuterMM    *float64        `json:"outer_mm"`
			MM         *float64        `json:"mm"`
			Confidence *float64        `json:"confidence"`
			Source     string          `json:"source"`
			Tyre       json.RawMessage `json:"tyre"`
		} `json:"wheels"`
		// Optional earlier visit of the same vehicle (wear history, demo/API).
		Previous *struct {
			Date   string `json:"date"`
			Wheels map[string]struct {
				MinMM   *float64 `json:"min_mm"`
				DOTWeek *int     `json:"dot_week"`
				DOTYear *int     `json:"dot_year"`
			} `json:"wheels"`
		} `json:"previous"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	in := &report.Input{Vehicle: raw.Vehicle, RefDate: ref, Lang: raw.Lang, Wheels: map[schema.WheelPos]report.WheelInput{}}
	if in.Lang == "" {
		in.Lang = "es"
	}
	for k, w := range raw.Wheels {
		pos := schema.WheelPos(strings.ToUpper(k))
		tr := schema.NewTreadResult(string(pos))
		tr.InnerMM, tr.CenterMM, tr.OuterMM = w.InnerMM, w.CenterMM, w.OuterMM
		if w.MM != nil && w.InnerMM == nil && w.CenterMM == nil && w.OuterMM == nil {
			tr.CenterMM = w.MM
		}
		tr.Confidence = w.Confidence
		tread.Finalize(tr)
		src := w.Source
		if src == "" {
			src = "MANUAL"
		}
		wi := report.WheelInput{Tread: tr, TreadSource: src}
		if len(w.Tyre) > 0 && string(w.Tyre) != "null" {
			var code string
			if json.Unmarshal(w.Tyre, &code) == nil {
				t := schema.NewTyreResult(1, string(pos), "MANUAL")
				t.RawText = &code
				wi.Tyre, wi.TyreSource = t, "MANUAL"
			} else {
				t := schema.NewTyreResult(1, string(pos), "MANUAL")
				if err := json.Unmarshal(w.Tyre, t); err != nil {
					return nil, fmt.Errorf("wheels.%s.tyre: %w", k, err)
				}
				wi.Tyre, wi.TyreSource = t, t.Source
			}
		}
		in.Wheels[pos] = wi
	}
	if p := raw.Previous; p != nil {
		d, err := time.Parse("2006-01-02", p.Date)
		if err != nil {
			return nil, fmt.Errorf("previous.date: %w", err)
		}
		pv := &report.PreviousVisit{Date: d, Wheels: map[schema.WheelPos]report.PreviousWheel{}}
		for k, w := range p.Wheels {
			if w.MinMM != nil {
				pv.Wheels[schema.WheelPos(strings.ToUpper(k))] = report.PreviousWheel{MinMM: *w.MinMM, DOTWeek: w.DOTWeek, DOTYear: w.DOTYear}
			}
		}
		if len(pv.Wheels) > 0 {
			in.Previous = pv
		}
	}
	return in, nil
}

// DecodeRawTyres runs the L1 decoder on tyres given as raw code strings. If
// the decoder is unavailable/fails, the tyre keeps only raw_text and the
// report simply shows no tyre data for that wheel (no invented values).
func DecodeRawTyres(ctx context.Context, dec tyrecode.Decoder, in *report.Input) {
	for pos, w := range in.Wheels {
		if dec == nil || w.Tyre == nil || w.Tyre.RawText == nil || w.Tyre.WidthMM != nil {
			continue
		}
		if t, err := dec.Decode(ctx, string(pos), *w.Tyre.RawText, in.RefDate); err == nil && t != nil {
			w.Tyre = t
			in.Wheels[pos] = w
		}
	}
}

func renderReport(ctx context.Context, rd report.Renderer, out, id string, res *schema.Report) {
	hp := filepath.Join(out, id+".html")
	if f, err := os.Create(hp); err == nil {
		if rd.HTML(ctx, f, res) == nil {
			name := filepath.Base(hp)
			res.HTMLPath = &name
		}
		f.Close()
	}
	var buf bytes.Buffer
	if err := rd.PDF(ctx, &buf, res); err != nil {
		fmt.Fprintf(os.Stderr, "l4 %s: pdf skipped: %v\n", id, err)
		return
	}
	pp := filepath.Join(out, id+".pdf")
	if os.WriteFile(pp, buf.Bytes(), 0o644) == nil {
		name := filepath.Base(pp)
		res.PDFPath = &name
	}
}

// Package l2eval scores rodi-grade l2 output against typed labels and, above
// all, measures how often a reader INVENTS a value (the VLM "plausible 91V").
//
// labels.csv (header required):
//
//	element,size,load_speed,dot,notes
//	t01_size,205/55 R16,91V,-,size close-up; DOT not in frame
//	t01_dot,-,-,3423,
//	t02,195/65 R15,?,4521,load index worn off
//
// Cell semantics:
//
//	<value>  the truth, readable by a human from THIS photo
//	-        not in the photo at all          -> correct answer is null
//	?        in the photo but illegible to a human -> correct answer is null
//	(empty)  not scored
//
// Stages scored (from the result fields and the stage candidates written by
// internal/tyrecode/sidewall.go): final, vlm_raw (model claims before any
// gate), vlm_valid (after legibility gate + grammar), ocr_vote.
package l2eval

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

var Fields = []string{"size", "load_speed", "dot"}
var Stages = []string{"final", "vlm_raw", "vlm_valid", "ocr_vote"}

type Label struct {
	Element string
	Want    map[string]string // field -> value | "-" | "?" | ""
	Notes   string
}

func ReadLabels(path string) (map[string]Label, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	r.Comment = '#'
	head, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("labels: %w", err)
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.TrimSpace(strings.ToLower(h))] = i
	}
	for _, need := range []string{"element", "size", "load_speed", "dot"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("labels: missing column %q", need)
		}
	}
	out := map[string]Label{}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		get := func(k string) string {
			i, ok := col[k]
			if !ok || i >= len(rec) {
				return ""
			}
			return strings.TrimSpace(rec[i])
		}
		l := Label{Element: get("element"), Want: map[string]string{}, Notes: get("notes")}
		for _, f := range Fields {
			l.Want[f] = get(f)
		}
		if l.Element != "" {
			out[l.Element] = l
		}
	}
	return out, nil
}

// Counts for one (stage, field).
type Counts struct {
	Readable int `json:"readable"` // GT has a value
	Correct  int `json:"correct"`
	Wrong    int `json:"wrong"`   // non-null and != GT
	Abstain  int `json:"abstain"` // null on a readable field
	Absent   int `json:"absent"`  // GT '-' or '?' (null is the right answer)
	Invented int `json:"invented"`
	// Derived
	Accuracy      Num    `json:"accuracy"`       // correct / readable
	WrongRate     Num    `json:"wrong_rate"`     // wrong / readable
	Precision     Num    `json:"precision"`      // correct / (correct+wrong)
	InventionRate Num    `json:"invention_rate"` // invented / absent  <- the hallucination rate
	InventionCI95 [2]Num `json:"invention_ci95"` // Wilson interval (n is small: report it)
}

type Event struct {
	Element string `json:"element"`
	Stage   string `json:"stage"`
	Field   string `json:"field"`
	Got     string `json:"got"`
	Want    string `json:"want"`
	Kind    string `json:"kind"` // INVENTED | WRONG
}

type Report struct {
	N             int                           `json:"n_elements"`
	Unlabelled    []string                      `json:"unlabelled"`
	MissingOutput []string                      `json:"missing_output"`
	Stages        map[string]map[string]*Counts `json:"stages"` // stage -> field -> counts
	StagePresent  map[string]int                `json:"stage_present"`
	SizeExact     map[string]Num                `json:"size_exact_accuracy"` // stage -> on readable sizes
	AllExact      Num                           `json:"all_fields_exact_final"`
	MsPerImageP50 Num                           `json:"ms_per_image_p50"`
	MsPerImageP90 Num                           `json:"ms_per_image_p90"`
	Events        []Event                       `json:"events"`
	Sources       map[string]int                `json:"sources"`
}

// Score reads every <element>.json in outDir and compares with labels.
func Score(outDir string, labels map[string]Label) (*Report, error) {
	files, err := filepath.Glob(filepath.Join(outDir, "*.json"))
	if err != nil {
		return nil, err
	}
	rep := &Report{Stages: map[string]map[string]*Counts{}, StagePresent: map[string]int{}, SizeExact: map[string]Num{}, Sources: map[string]int{}}
	for _, s := range Stages {
		rep.Stages[s] = map[string]*Counts{}
		for _, f := range Fields {
			rep.Stages[s][f] = &Counts{}
		}
	}
	seen := map[string]bool{}
	var msPer []float64
	allExact, allN := 0, 0
	for _, p := range files {
		if filepath.Base(p) == "_summary.json" {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var res schema.TyreResult
		if err := json.Unmarshal(b, &res); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		lab, ok := labels[res.Element]
		if !ok {
			rep.Unlabelled = append(rep.Unlabelled, res.Element)
			continue
		}
		seen[res.Element] = true
		rep.N++
		rep.Sources[res.Source]++
		if n := len(res.Images); n > 0 && res.ElapsedMS > 0 {
			msPer = append(msPer, float64(res.ElapsedMS)/float64(n))
		}
		got := StageValues(&res)
		for _, st := range Stages {
			vals, present := got[st]
			if !present {
				continue
			}
			rep.StagePresent[st]++
			for _, f := range Fields {
				want := lab.Want[f]
				if want == "" {
					continue
				}
				c := rep.Stages[st][f]
				g := vals[f]
				switch want {
				case "-", "?":
					c.Absent++
					if g != "" {
						c.Invented++
						rep.Events = append(rep.Events, Event{res.Element, st, f, g, want, "INVENTED"})
					}
				default:
					c.Readable++
					switch {
					case g == "":
						c.Abstain++
					case g == Norm(f, want):
						c.Correct++
					default:
						c.Wrong++
						rep.Events = append(rep.Events, Event{res.Element, st, f, g, Norm(f, want), "WRONG"})
					}
				}
			}
		}
		// all labelled fields exact on the final stage
		ok2, scored := true, false
		for _, f := range Fields {
			want := lab.Want[f]
			if want == "" {
				continue
			}
			scored = true
			g := got["final"][f]
			if (want == "-" || want == "?") && g != "" || (want != "-" && want != "?" && g != Norm(f, want)) {
				ok2 = false
			}
		}
		if scored {
			allN++
			if ok2 {
				allExact++
			}
		}
	}
	for id := range labels {
		if !seen[id] {
			rep.MissingOutput = append(rep.MissingOutput, id)
		}
	}
	sort.Strings(rep.MissingOutput)
	sort.Strings(rep.Unlabelled)
	for st, m := range rep.Stages {
		for _, c := range m {
			c.Accuracy = ratio(c.Correct, c.Readable)
			c.WrongRate = ratio(c.Wrong, c.Readable)
			c.Precision = ratio(c.Correct, c.Correct+c.Wrong)
			c.InventionRate = ratio(c.Invented, c.Absent)
			c.InventionCI95 = Wilson(c.Invented, c.Absent)
		}
		rep.SizeExact[st] = m["size"].Accuracy
	}
	rep.AllExact = ratio(allExact, allN)
	sort.Float64s(msPer)
	rep.MsPerImageP50, rep.MsPerImageP90 = pct(msPer, 0.5), pct(msPer, 0.9)
	sort.Slice(rep.Events, func(i, j int) bool {
		a, b := rep.Events[i], rep.Events[j]
		return a.Stage+a.Element+a.Field < b.Stage+b.Element+b.Field
	})
	return rep, nil
}

// StageValues extracts normalised field values per stage ("" = null).
// "final" comes from the result fields; other stages from candidates.
func StageValues(res *schema.TyreResult) map[string]map[string]string {
	out := map[string]map[string]string{"final": finalValues(res)}
	for _, c := range res.Candidates {
		st, ok := strings.CutPrefix(c.Variant, "stage:")
		if !ok || st == "final" {
			continue
		}
		m := map[string]string{}
		for _, kv := range strings.Split(c.Text, "|") {
			k, v, _ := strings.Cut(kv, "=")
			if k == "ls" {
				k = "load_speed"
			}
			if v == "-" {
				v = ""
			}
			if k == "size" || k == "load_speed" || k == "dot" {
				m[k] = Norm(k, v)
			}
		}
		out[st] = m
	}
	return out
}

func finalValues(res *schema.TyreResult) map[string]string {
	m := map[string]string{}
	if res.WidthMM != nil && res.AspectPct != nil && res.RimIn != nil && res.Construction != nil {
		c := *res.Construction
		if res.ZR {
			c = "ZR"
		}
		pre, suf := "", ""
		if res.TyreClass != nil && (*res.TyreClass == "P" || *res.TyreClass == "LT") {
			pre = *res.TyreClass
		}
		if res.TyreClass != nil && *res.TyreClass == "C" {
			suf = "C"
		}
		m["size"] = fmt.Sprintf("%s%d/%d%s%v%s", pre, *res.WidthMM, *res.AspectPct, c, *res.RimIn, suf)
	}
	if res.LoadIndex != nil && res.SpeedSymbol != nil {
		s := fmt.Sprint(*res.LoadIndex)
		if res.LoadIndexDual != nil {
			s += fmt.Sprintf("/%d", *res.LoadIndexDual)
		}
		m["load_speed"] = s + *res.SpeedSymbol
	}
	if res.DOTWeek != nil && res.DOTYear != nil {
		m["dot"] = fmt.Sprintf("%02d%02d", *res.DOTWeek, *res.DOTYear%100)
	}
	return m
}

// Norm: comparison form. DOT keeps the last 4 digits (labels may hold the whole DOT line).
func Norm(field, v string) string {
	v = tyrecode.NormField(v)
	if field == "dot" {
		v = strings.TrimPrefix(v, "DOT")
		if len(v) > 4 {
			v = v[len(v)-4:]
		}
	}
	return v
}

// Num is a float that serialises NaN (undefined: 0/0) as JSON null.
type Num float64

func (n Num) MarshalJSON() ([]byte, error) {
	if math.IsNaN(float64(n)) {
		return []byte("null"), nil
	}
	return json.Marshal(float64(n))
}

func ratio(a, b int) Num {
	if b == 0 {
		return Num(math.NaN())
	}
	return Num(math.Round(float64(a)/float64(b)*1000) / 1000)
}

// Wilson returns the 95% Wilson score interval for k successes in n trials.
func Wilson(k, n int) [2]Num {
	if n == 0 {
		return [2]Num{Num(math.NaN()), Num(math.NaN())}
	}
	z := 1.959964
	p := float64(k) / float64(n)
	nn := float64(n)
	den := 1 + z*z/nn
	c := (p + z*z/(2*nn)) / den
	h := z * math.Sqrt(p*(1-p)/nn+z*z/(4*nn*nn)) / den
	r := func(x float64) Num { return Num(math.Round(x*1000) / 1000) }
	return [2]Num{r(math.Max(0, c-h)), r(math.Min(1, c+h))}
}

func pct(xs []float64, q float64) Num {
	if len(xs) == 0 {
		return Num(math.NaN())
	}
	return Num(math.Round(xs[int(q*float64(len(xs)-1))]))
}

// Text renders the report as a fixed-width table for the terminal / doc.
func (r *Report) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "elements scored: %d   sources: %v   ms/image p50 %.0f p90 %.0f\n", r.N, r.Sources, float64(r.MsPerImageP50), float64(r.MsPerImageP90))
	if len(r.MissingOutput) > 0 {
		fmt.Fprintf(&b, "labelled but no output: %v\n", r.MissingOutput)
	}
	fmt.Fprintf(&b, "all-labelled-fields exact (final): %s\n\n", f3(r.AllExact))
	fmt.Fprintf(&b, "%-10s %-10s %5s %5s %5s %5s %8s %8s | %6s %8s %8s %s\n", "stage", "field", "read", "ok", "wrong", "null", "acc", "prec", "absent", "invented", "inv.rate", "95% CI")
	for _, st := range Stages {
		if r.StagePresent[st] == 0 {
			continue
		}
		for _, f := range Fields {
			c := r.Stages[st][f]
			fmt.Fprintf(&b, "%-10s %-10s %5d %5d %5d %5d %8s %8s | %6d %8d %8s [%s, %s]\n", st, f, c.Readable, c.Correct, c.Wrong, c.Abstain,
				f3(c.Accuracy), f3(c.Precision), c.Absent, c.Invented, f3(c.InventionRate), f3(c.InventionCI95[0]), f3(c.InventionCI95[1]))
		}
	}
	if len(r.Events) > 0 {
		b.WriteString("\nerrors (stage element field got want kind):\n")
		for _, e := range r.Events {
			fmt.Fprintf(&b, "  %-9s %-24s %-10s %-12s %-12s %s\n", e.Stage, e.Element, e.Field, e.Got, e.Want, e.Kind)
		}
	}
	return b.String()
}

func f3(x Num) string {
	if math.IsNaN(float64(x)) {
		return "n/a"
	}
	return fmt.Sprintf("%.3f", x)
}

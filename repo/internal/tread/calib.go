package tread

// Bench calibration (Saturday 09:00-15:00): gauge-labelled grooves -> gain/bias
// per method, chosen by leave-one-tyre-out (LOTO) cross-validation.
//
// labels.csv (one row per tyre x zone, header required, extra columns ignored):
//
//	tyre_id,zone,gauge1_mm,gauge2_mm,gauge3_mm,tyre_size,notes
//	t01,INNER,4.1,4.2,4.1,205/55R16,
//
// The gauge value is the MEDIAN of the readings present (3 by protocol; any number of
// gauge<N>_mm columns is read, the app's calibration export writes one per typed reading).
// Raw measurements come from rodi-l3-calib (worker run on calib-data/) or a raw.csv:
//
//	tyre_id,zone,method,operator,raw_mm,confidence,n_readings,images

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Label is the gauge truth for one tyre zone.
type Label struct {
	Tyre     string
	Zone     schema.Zone
	Readings []float64
	GaugeMM  float64 // median of Readings
	Size     string
}

// RawRow is one uncalibrated measurement session (tyre x zone x method x operator).
type RawRow struct {
	Tyre, Operator, Method string
	Zone                   schema.Zone
	RawMM, Confidence      float64
	N                      int
	Images                 string
}

// Pair joins a raw measurement with its gauge truth.
type Pair struct {
	Tyre, Operator string
	Zone           schema.Zone
	Raw, Gauge     float64
}

func normZone(s string) schema.Zone {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "INNER", "INT", "INTERIOR", "I", "1":
		return schema.ZoneInner
	case "CENTER", "CENTRE", "CENTRO", "C", "2":
		return schema.ZoneCenter
	case "OUTER", "EXT", "EXTERIOR", "O", "3":
		return schema.ZoneOuter
	}
	return ""
}

func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n == 0 {
		return math.NaN()
	}
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func readCSV(r io.Reader) ([]map[string]string, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.Comment = '#'
	cr.TrimLeadingSpace = true
	recs, err := cr.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(recs) < 1 {
		return nil, fmt.Errorf("empty csv")
	}
	hdr := recs[0]
	var out []map[string]string
	for _, rec := range recs[1:] {
		m := map[string]string{}
		for i, h := range hdr {
			if i < len(rec) {
				m[strings.ToLower(strings.TrimSpace(h))] = strings.TrimSpace(rec[i])
			}
		}
		out = append(out, m)
	}
	return out, nil
}

func parseMM(s string) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && v >= 0 && v < 30
}

var gaugeColRe = regexp.MustCompile(`^gauge(\d+)_mm$`)

// gaugeCols: the gauge<N>_mm columns of a row, in N order (any number of readings).
func gaugeCols(m map[string]string) []string {
	type col struct {
		n int
		k string
	}
	var cs []col
	for k := range m {
		if g := gaugeColRe.FindStringSubmatch(k); g != nil {
			n, _ := strconv.Atoi(g[1])
			cs = append(cs, col{n, k})
		}
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].n < cs[j].n })
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.k
	}
	return out
}

// ParseLabels reads labels.csv (see file comment).
func ParseLabels(r io.Reader) ([]Label, error) {
	rows, err := readCSV(r)
	if err != nil {
		return nil, err
	}
	var out []Label
	for i, m := range rows {
		z := normZone(m["zone"])
		if m["tyre_id"] == "" || z == "" {
			return nil, fmt.Errorf("labels row %d: need tyre_id and zone (INNER|CENTER|OUTER)", i+2)
		}
		l := Label{Tyre: m["tyre_id"], Zone: z, Size: m["tyre_size"]}
		for _, k := range gaugeCols(m) {
			if v, ok := parseMM(m[k]); ok {
				l.Readings = append(l.Readings, v)
			}
		}
		if len(l.Readings) == 0 {
			return nil, fmt.Errorf("labels row %d (%s %s): no gauge readings", i+2, l.Tyre, z)
		}
		l.GaugeMM = median(l.Readings)
		out = append(out, l)
	}
	return out, nil
}

// ParseRaw reads raw.csv (see file comment).
func ParseRaw(r io.Reader) ([]RawRow, error) {
	rows, err := readCSV(r)
	if err != nil {
		return nil, err
	}
	var out []RawRow
	for i, m := range rows {
		v, ok := parseMM(m["raw_mm"])
		z := normZone(m["zone"])
		if !ok || z == "" {
			return nil, fmt.Errorf("raw row %d: bad zone/raw_mm", i+2)
		}
		c, _ := strconv.ParseFloat(m["confidence"], 64)
		n, _ := strconv.Atoi(m["n_readings"])
		out = append(out, RawRow{Tyre: m["tyre_id"], Zone: z, Method: m["method"], Operator: m["operator"],
			RawMM: v, Confidence: c, N: n, Images: m["images"]})
	}
	return out, nil
}

// WriteRaw writes raw.csv.
func WriteRaw(w io.Writer, rows []RawRow) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"tyre_id", "zone", "method", "operator", "raw_mm", "confidence", "n_readings", "images"})
	for _, r := range rows {
		_ = cw.Write([]string{r.Tyre, string(r.Zone), r.Method, r.Operator, strconv.FormatFloat(r.RawMM, 'f', 3, 64),
			strconv.FormatFloat(r.Confidence, 'f', 2, 64), strconv.Itoa(r.N), r.Images})
	}
	cw.Flush()
	return cw.Error()
}

// Join pairs raw rows of one method with gauge labels.
func Join(raw []RawRow, labels []Label, method string) []Pair {
	idx := map[string]float64{}
	for _, l := range labels {
		idx[l.Tyre+"|"+string(l.Zone)] = l.GaugeMM
	}
	var out []Pair
	for _, r := range raw {
		if r.Method != method {
			continue
		}
		if g, ok := idx[r.Tyre+"|"+string(r.Zone)]; ok {
			out = append(out, Pair{Tyre: r.Tyre, Operator: r.Operator, Zone: r.Zone, Raw: r.RawMM, Gauge: g})
		}
	}
	return out
}

// Model is a calibration model family.
type Model string

const (
	ModelIdentity Model = "identity"
	ModelBias     Model = "bias"
	ModelLinear   Model = "gain_bias"
)

func fit(ps []Pair, m Model) (gain, bias float64) {
	switch m {
	case ModelIdentity:
		return 1, 0
	case ModelBias:
		s := 0.0
		for _, p := range ps {
			s += p.Gauge - p.Raw
		}
		return 1, s / float64(len(ps))
	}
	var sx, sy, sxx, sxy float64
	n := float64(len(ps))
	for _, p := range ps {
		sx += p.Raw
		sy += p.Gauge
		sxx += p.Raw * p.Raw
		sxy += p.Raw * p.Gauge
	}
	den := n*sxx - sx*sx
	if den < 1e-9 {
		return fit(ps, ModelBias)
	}
	gain = (n*sxy - sx*sy) / den
	bias = (sy - gain*sx) / n
	return gain, bias
}

// Stats are agreement statistics of predicted vs gauge (mm).
type Stats struct {
	N        int     `json:"n"`
	MAE      float64 `json:"mae_mm"`
	Within05 float64 `json:"pct_le_0_5"`
	Within10 float64 `json:"pct_le_1_0"`
	BABias   float64 `json:"bland_altman_bias_mm"` // mean(pred - gauge)
	BALoA    float64 `json:"bland_altman_loa_mm"`  // 1.96 * sd(pred - gauge)
	MAELow3  float64 `json:"mae_below_3mm"`        // gauge < 3 mm (the CHANGE/ILLEGAL range)
	NLow3    int     `json:"n_below_3mm"`
	StatusOK float64 `json:"pct_same_status"` // traffic light agreement
}

func stats(pred []float64, ps []Pair) Stats {
	st := Stats{N: len(ps)}
	if len(ps) == 0 {
		return st
	}
	var sa, se, see, sl float64
	var w5, w10, same int
	for i, p := range ps {
		e := math.Round(pred[i]*10)/10 - p.Gauge // graded output is rounded to 0.1 mm
		sa += math.Abs(e)
		se += e
		see += e * e
		if math.Abs(e) <= 0.5+1e-9 {
			w5++
		}
		if math.Abs(e) <= 1.0+1e-9 {
			w10++
		}
		if p.Gauge < 3 {
			sl += math.Abs(e)
			st.NLow3++
		}
		if Classify(pred[i]) == Classify(p.Gauge) {
			same++
		}
	}
	n := float64(len(ps))
	st.MAE = sa / n
	st.BABias = se / n
	sd := math.Sqrt(math.Max(0, see/n-st.BABias*st.BABias))
	st.BALoA = 1.96 * sd
	st.Within05 = 100 * float64(w5) / n
	st.Within10 = 100 * float64(w10) / n
	st.StatusOK = 100 * float64(same) / n
	if st.NLow3 > 0 {
		st.MAELow3 = sl / float64(st.NLow3)
	}
	return st
}

// ModelReport is one model's in-sample fit and LOTO cross-validation.
type ModelReport struct {
	Model    Model   `json:"model"`
	Gain     float64 `json:"gain"`
	Bias     float64 `json:"bias"`
	InSample Stats   `json:"in_sample"`
	LOTO     Stats   `json:"loto_cv"`
}

// FitReport is the calibration result for one method.
type FitReport struct {
	Method  string        `json:"method"`
	NTyres  int           `json:"n_tyres"`
	Raw     Stats         `json:"raw_uncalibrated"`
	Models  []ModelReport `json:"models"`
	Chosen  Model         `json:"chosen"`
	Warning []string      `json:"warnings,omitempty"`
}

// FitLOTO fits identity / bias / gain+bias and picks the lowest LOTO MAE.
// gain+bias needs >= 4 tyres and >= 10 pairs; bias needs >= 3 tyres.
func FitLOTO(method string, ps []Pair) (Calibration, FitReport) {
	rep := FitReport{Method: method}
	tyres := map[string]bool{}
	for _, p := range ps {
		tyres[p.Tyre] = true
	}
	rep.NTyres = len(tyres)
	raw := make([]float64, len(ps))
	for i, p := range ps {
		raw[i] = p.Raw
	}
	rep.Raw = stats(raw, ps)
	models := []Model{ModelIdentity}
	if rep.NTyres >= 3 {
		models = append(models, ModelBias)
	}
	if rep.NTyres >= 4 && len(ps) >= 10 {
		models = append(models, ModelLinear)
	}
	best := -1
	for _, m := range models {
		g, b := fit(ps, m)
		in := make([]float64, len(ps))
		for i, p := range ps {
			in[i] = g*p.Raw + b
		}
		cv := make([]float64, len(ps))
		for t := range tyres {
			var train []Pair
			for _, p := range ps {
				if p.Tyre != t {
					train = append(train, p)
				}
			}
			gg, bb := 1.0, 0.0
			if len(train) > 0 {
				gg, bb = fit(train, m)
			}
			for i, p := range ps {
				if p.Tyre == t {
					cv[i] = gg*p.Raw + bb
				}
			}
		}
		mr := ModelReport{Model: m, Gain: g, Bias: b, InSample: stats(in, ps), LOTO: stats(cv, ps)}
		rep.Models = append(rep.Models, mr)
		// prefer the simpler model unless the richer one wins by > 0.02 mm
		if best < 0 || mr.LOTO.MAE < rep.Models[best].LOTO.MAE-0.02 {
			best = len(rep.Models) - 1
		}
	}
	ch := rep.Models[best]
	rep.Chosen = ch.Model
	if ch.Gain < 0.8 || ch.Gain > 1.25 {
		rep.Warning = append(rep.Warning, fmt.Sprintf("gain %.3f outside [0.8, 1.25]: check print scale (100 %%) and the capture protocol", ch.Gain))
	}
	if rep.NTyres < 10 {
		rep.Warning = append(rep.Warning, fmt.Sprintf("only %d tyres: the brief's 30-groove minimum is not met", rep.NTyres))
	}
	cal := Calibration{Method: method, Gain: ch.Gain, Bias: ch.Bias, MAE: round3(ch.LOTO.MAE), N: len(ps)}
	return cal, rep
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// LoadCalibration reads calib/l3.json ([]Calibration). Missing file = no calibration.
func LoadCalibration(path string) ([]Calibration, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c []Calibration
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// DefaultCalibPath is where the Saturday bench fit is written (ARCHITECTURE §7).
// rodi-grade reads it (override: --calib or RODI_L3_CALIB).
const DefaultCalibPath = "calib/l3.json"

// Timing is the receptionist stopwatch for one method (timing.csv), averaged per tyre.
type Timing struct {
	Seconds float64
	Retakes float64
	N       int
}

// ParseTiming reads timing.csv: tyre_id,method,operator,seconds,retakes,notes.
// The method column is the folder label (card, stick, coin); it is mapped to the
// worker method name with MethodFromLabel.
func ParseTiming(r io.Reader) (map[string]Timing, error) {
	rows, err := readCSV(r)
	if err != nil {
		return nil, err
	}
	acc := map[string]*Timing{}
	for _, m := range rows {
		s, ok := parseMM(m["seconds"])
		if !ok {
			if v, err := strconv.ParseFloat(strings.TrimSpace(m["seconds"]), 64); err == nil {
				s, ok = v, true
			}
		}
		if !ok {
			continue
		}
		meth := MethodFromLabel(m["method"])
		t := acc[meth]
		if t == nil {
			t = &Timing{}
			acc[meth] = t
		}
		rt, _ := strconv.ParseFloat(strings.TrimSpace(m["retakes"]), 64)
		t.Seconds += s
		t.Retakes += rt
		t.N++
	}
	out := map[string]Timing{}
	for k, t := range acc {
		out[k] = Timing{Seconds: t.Seconds / float64(t.N), Retakes: t.Retakes / float64(t.N), N: t.N}
	}
	return out, nil
}

// MethodFromLabel maps a bench folder / timing label to the worker method name.
func MethodFromLabel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "card", "a1", "profile_card", "tarjeta":
		return MethodCard
	case "stick", "a2", "aruco_stick", "pal", "regla":
		return MethodStick
	case "coin", "b", "eur1", "eur1_coin", "moneda":
		return MethodCoin
	case "noref", "c", "none":
		return MethodNoRef
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// Decision thresholds of the venue bake-off (docs/03-levels/L3/REVIEW.md §Bake-off rule).
const (
	DecideTieMM       = 0.05 // LOTO MAE within this = tie
	DecideMinCoverage = 0.80 // fraction of labelled grooves the method returned a number for
	DecideMinTyres    = 5
	DecideTargetMAE   = 0.5 // brief's full-score band
)

// Candidate is one method's bake-off line.
type Candidate struct {
	Method    string  `json:"method"`
	LOTOMAE   float64 `json:"loto_mae_mm"`
	Within05  float64 `json:"pct_le_0_5"`
	MAELow3   float64 `json:"mae_below_3mm"`
	Coverage  float64 `json:"coverage"`
	NTyres    int     `json:"n_tyres"`
	Seconds   float64 `json:"seconds_per_tyre,omitempty"`
	Retakes   float64 `json:"retakes_per_tyre,omitempty"`
	Mounted   bool    `json:"works_on_mounted_wheels"`
	Eligible  bool    `json:"eligible"`
	Rejection string  `json:"rejection,omitempty"`
}

// Decision is the bake-off outcome: the router/UI order and why.
type Decision struct {
	Order      []string    `json:"order"` // best first; the UI default is Order[0]
	Primary    string      `json:"primary"`
	Fallback   string      `json:"fallback,omitempty"`
	MeetsBrief bool        `json:"meets_full_score_band"` // primary LOTO MAE <= 0.5 mm
	Rule       string      `json:"rule"`
	Candidates []Candidate `json:"candidates"`
	Notes      []string    `json:"notes,omitempty"`
}

// MountedOK: methods that work on a wheel still on the car (the card needs the crest free).
func MountedOK(method string) bool { return method != MethodCard }

// Decide applies the bake-off rule to the fitted reports:
//  1. eligible = >= DecideMinTyres tyres and >= 80 % coverage of the labelled grooves
//     (expected = labelled grooves x operators that shot the method);
//  2. rank by the chosen model's LOTO MAE;
//  3. a tie (<= 0.05 mm) goes to: higher % <= 0.5 mm, then fewer seconds per tyre,
//     then fewer retakes, then works on mounted wheels;
//  4. mountedOnly (RODI tests on cars) drops the card to the end;
//  5. ineligible methods follow, by LOTO MAE. Option C is never ranked: it is the last resort.
func Decide(reps []FitReport, expected map[string]int, timing map[string]Timing, mountedOnly bool) Decision {
	var cs []Candidate
	for _, r := range reps {
		if strings.HasPrefix(r.Method, "noref") || r.Method == MethodPrior {
			continue
		}
		var ch ModelReport
		for _, m := range r.Models {
			if m.Model == r.Chosen {
				ch = m
			}
		}
		c := Candidate{Method: r.Method, LOTOMAE: round3(ch.LOTO.MAE), Within05: ch.LOTO.Within05, MAELow3: round3(ch.LOTO.MAELow3),
			NTyres: r.NTyres, Mounted: MountedOK(r.Method)}
		if e := expected[r.Method]; e > 0 {
			c.Coverage = math.Round(float64(r.Raw.N)/float64(e)*1000) / 1000
		} else {
			c.Coverage = 1
		}
		if t, ok := timing[r.Method]; ok {
			c.Seconds, c.Retakes = t.Seconds, t.Retakes
		}
		switch {
		case c.NTyres < DecideMinTyres:
			c.Rejection = fmt.Sprintf("only %d tyres (< %d)", c.NTyres, DecideMinTyres)
		case c.Coverage < DecideMinCoverage:
			c.Rejection = fmt.Sprintf("coverage %.0f %% (< %.0f %%): too many photos without a reading", 100*c.Coverage, 100*DecideMinCoverage)
		case mountedOnly && !c.Mounted:
			c.Rejection = "RODI tests on mounted wheels: the card cannot reach the crest"
		default:
			c.Eligible = true
		}
		cs = append(cs, c)
	}
	better := func(a, b Candidate) bool {
		if a.Eligible != b.Eligible {
			return a.Eligible
		}
		if math.Abs(a.LOTOMAE-b.LOTOMAE) > DecideTieMM {
			return a.LOTOMAE < b.LOTOMAE
		}
		if a.Within05 != b.Within05 {
			return a.Within05 > b.Within05
		}
		if a.Seconds > 0 && b.Seconds > 0 && math.Abs(a.Seconds-b.Seconds) >= 1 {
			return a.Seconds < b.Seconds
		}
		if a.Retakes != b.Retakes {
			return a.Retakes < b.Retakes
		}
		if a.Mounted != b.Mounted {
			return a.Mounted
		}
		return a.LOTOMAE < b.LOTOMAE
	}
	sort.SliceStable(cs, func(i, j int) bool { return better(cs[i], cs[j]) })
	d := Decision{Candidates: cs, Rule: "eligible (>=5 tyres, >=80% coverage) -> lowest LOTO MAE; tie <=0.05 mm -> %<=0.5, seconds, retakes, mounted-OK"}
	for _, c := range cs {
		d.Order = append(d.Order, c.Method)
	}
	if len(cs) > 0 && cs[0].Eligible {
		d.Primary = cs[0].Method
		d.MeetsBrief = cs[0].LOTOMAE <= DecideTargetMAE
		if len(cs) > 1 && cs[1].Eligible {
			d.Fallback = cs[1].Method
		}
	} else {
		d.Notes = append(d.Notes, "no eligible method: collect more tyres/photos before deciding")
	}
	if d.Primary != "" && !d.MeetsBrief {
		d.Notes = append(d.Notes, "primary misses the 0.5 mm band: iterate on protocol/calibration until 19:00 (ARCHITECTURE §5)")
	}
	return d
}

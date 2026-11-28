package tread

// Bench calibration (Saturday 09:00-15:00): gauge-labelled grooves -> gain/bias
// per method, chosen by leave-one-tyre-out (LOTO) cross-validation.
//
// labels.csv (one row per tyre x zone, header required, extra columns ignored):
//
//	tyre_id,zone,gauge1_mm,gauge2_mm,gauge3_mm,tyre_size,notes
//	t01,INNER,4.1,4.2,4.1,205/55R16,
//
// The gauge value is the MEDIAN of the readings present (3 by protocol).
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
		for _, k := range []string{"gauge1_mm", "gauge2_mm", "gauge3_mm", "gauge4_mm", "gauge5_mm"} {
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

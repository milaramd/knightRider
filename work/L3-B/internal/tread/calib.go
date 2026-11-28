package tread

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sort"
)

// LoadCalibration reads calib/l3.json ([]Calibration). A missing file is not an error: it
// returns nil (identity) so the demo runs before the Saturday bench session.
func LoadCalibration(path string) ([]Calibration, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cal []Calibration
	if err := json.Unmarshal(b, &cal); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cal, nil
}

// Sample is one gauge-labelled groove: the raw worker reading and the gauge value (mm).
// Tyre groups samples for leave-one-tyre-out cross-validation.
type Sample struct {
	Tyre  string
	RawMM float64
	Gauge float64
}

// FitReport is what the bench session writes next to calib/l3.json (B.md, "calibration").
type FitReport struct {
	Calibration
	LOTOMAE   float64 `json:"loto_mae_mm"`    // leave-one-tyre-out MAE (honest estimate)
	Within05  float64 `json:"within_0_5_pct"` // % of LOTO errors <= 0.5 mm
	Within10  float64 `json:"within_1_0_pct"`
	BABias    float64 `json:"bland_altman_bias_mm"` // mean(pred - gauge), LOTO
	MAEBelow3 float64 `json:"loto_mae_below_3mm"`   // LOTO MAE for gauge < 3 mm (NaN -> -1 if none)
	NTyres    int     `json:"n_tyres"`
}

// FitLinear fits gauge ≈ gain*raw + bias by least squares. With fewer than 2 distinct raw
// values it returns a bias-only fit (gain 1).
func FitLinear(method string, s []Sample) Calibration {
	n := float64(len(s))
	if n == 0 {
		return Calibration{Method: method}
	}
	var sx, sy, sxx, sxy float64
	for _, p := range s {
		sx += p.RawMM
		sy += p.Gauge
		sxx += p.RawMM * p.RawMM
		sxy += p.RawMM * p.Gauge
	}
	den := n*sxx - sx*sx
	if math.Abs(den) < 1e-9 {
		return Calibration{Method: method, Gain: 1, Bias: (sy - sx) / n, N: len(s)}
	}
	g := (n*sxy - sx*sy) / den
	return Calibration{Method: method, Gain: g, Bias: (sy - g*sx) / n, N: len(s)}
}

// FitLOTO fits on all samples and reports leave-one-tyre-out errors.
func FitLOTO(method string, s []Sample) FitReport {
	full := FitLinear(method, s)
	tyres := map[string]bool{}
	for _, p := range s {
		tyres[p.Tyre] = true
	}
	names := make([]string, 0, len(tyres))
	for t := range tyres {
		names = append(names, t)
	}
	sort.Strings(names)
	var errs, below []float64
	bias := 0.0
	for _, t := range names {
		var train, test []Sample
		for _, p := range s {
			if p.Tyre == t {
				test = append(test, p)
			} else {
				train = append(train, p)
			}
		}
		c := FitLinear(method, train)
		if len(train) == 0 {
			c = Calibration{Method: method}
		}
		for _, p := range test {
			e := c.Apply(p.RawMM) - p.Gauge
			errs = append(errs, math.Abs(e))
			bias += e
			if p.Gauge < 3 {
				below = append(below, math.Abs(e))
			}
		}
	}
	rep := FitReport{Calibration: full, NTyres: len(names), MAEBelow3: -1}
	if len(errs) == 0 {
		return rep
	}
	rep.LOTOMAE = mean(errs)
	rep.MAE = rep.LOTOMAE
	rep.BABias = bias / float64(len(errs))
	var a, b int
	for _, e := range errs {
		if e <= 0.5 {
			a++
		}
		if e <= 1.0 {
			b++
		}
	}
	rep.Within05 = 100 * float64(a) / float64(len(errs))
	rep.Within10 = 100 * float64(b) / float64(len(errs))
	if len(below) > 0 {
		rep.MAEBelow3 = mean(below)
	}
	return rep
}

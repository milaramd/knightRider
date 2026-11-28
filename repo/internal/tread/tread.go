// Package tread implements L3: tread depth in mm for 3 zones from 1–3 photos.
// Pixel work (marker detection, edge fitting) runs in the Python worker
// (/tread/measure); this package owns zone assignment, aggregation, status
// and calibration (bias/gain fitted on venue depth-gauge data).
package tread

import (
	"context"
	"math"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// Request is one tyre: 1..3 images (sometimes more for redundancy).
type Request struct {
	Element  string
	WheelPos *schema.WheelPos
	Images   []media.Image // ZoneHint set when known (filename or UI step)
	// TyreRadiusMM feeds the card tangent correction and the coin's tread-curvature
	// prior (0 = worker default 315 mm). See TyreRadiusMM().
	TyreRadiusMM float64
	// DebugDir, when set, receives the worker's overlay PNGs (paths go to debug_images).
	// Overrides Options.DebugDir.
	DebugDir string
	// Captures is optional phone sensor data, same order as Images (API path; the
	// capture screen also embeds it in the JPEG COM segment so files-only grading has it).
	Captures []CaptureMeta
}

// CaptureMeta is per-photo phone data: gravity in camera coordinates, focal px, tread plane.
type CaptureMeta = infer.TreadCapture

// TyreRadiusMM is the nominal tread radius from the size code: rim/2 + section height.
// 205/55 R16 -> 16*25.4/2 + 205*0.55 = 315.95 mm. Returns 0 if any input is missing.
func TyreRadiusMM(widthMM, aspectPct int, rimIn float64) float64 {
	if widthMM <= 0 || aspectPct <= 0 || rimIn <= 0 {
		return 0
	}
	return rimIn*25.4/2 + float64(widthMM)*float64(aspectPct)/100
}

// Measurer is L3.
type Measurer interface {
	Measure(ctx context.Context, req Request) (*schema.TreadResult, error)
}

// Calibration is a linear correction fitted per method on gauge-labelled data:
// mm_true ≈ Gain*mm_measured + Bias. Zero value = identity.
type Calibration struct {
	Method string  `json:"method"`
	Gain   float64 `json:"gain"`
	Bias   float64 `json:"bias"`
	MAE    float64 `json:"mae_mm"` // reported in README
	N      int     `json:"n"`
}

func (c Calibration) Apply(mm float64) float64 {
	if c.Gain == 0 {
		return mm
	}
	return c.Gain*mm + c.Bias
}

// Classify maps a depth to the brief's traffic light:
// <1.6 ILLEGAL, [1.6,3.0) CHANGE, [3.0,4.0] PLAN, >4.0 OK.
func Classify(mm float64) schema.TreadStatus {
	switch {
	case math.IsNaN(mm):
		return schema.Unknown
	case mm < 1.6:
		return schema.Illegal
	case mm < 3.0:
		return schema.Change
	case mm <= 4.0:
		return schema.Plan
	default:
		return schema.OK
	}
}

// Finalize fills mean/min/status from the zone fields and rounds to 0.1 mm.
func Finalize(r *schema.TreadResult) {
	var vals []float64
	for _, p := range []**float64{&r.InnerMM, &r.CenterMM, &r.OuterMM} {
		if *p != nil {
			v := math.Round(**p*10) / 10
			*p = &v
			vals = append(vals, v)
		}
	}
	if len(vals) == 0 {
		r.MeanMM, r.MinMM, r.Status = nil, nil, nil
		return
	}
	sum, mn := 0.0, math.Inf(1)
	for _, v := range vals {
		sum += v
		mn = math.Min(mn, v)
	}
	mean := math.Round(sum/float64(len(vals))*100) / 100
	st := Classify(mn)
	r.MeanMM, r.MinMM, r.Status = &mean, &mn, &st
}

var zoneTokenRe = regexp.MustCompile(`(?i)(?:^|[_\-. ])(inner|int|interior|in|i|center|centre|centro|cen|mid|c|outer|ext|exterior|out|o|1|2|3)$`)

// ZoneFromFilename reads a zone hint from the file stem suffix:
// tyre07_inner.jpg, t7-int.jpg, t7_c.jpg, t7_3.jpg ... ("" if none).
// Numeric suffixes 1/2/3 map to INNER/CENTER/OUTER (protocol order).
func ZoneFromFilename(name string) schema.Zone {
	stem := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	m := zoneTokenRe.FindStringSubmatch(stem)
	if m == nil {
		return ""
	}
	switch strings.ToLower(m[1]) {
	case "inner", "int", "interior", "in", "i", "1":
		return schema.ZoneInner
	case "center", "centre", "centro", "cen", "mid", "c", "2":
		return schema.ZoneCenter
	case "outer", "ext", "exterior", "out", "o", "3":
		return schema.ZoneOuter
	}
	return ""
}

// GroupKey returns the element key for flat L3 input folders: the stem with
// a recognised zone suffix removed ("tyre07_inner.jpg" -> "tyre07").
func GroupKey(name string) string {
	stem := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	if loc := zoneTokenRe.FindStringIndex(stem); loc != nil && loc[0] > 0 {
		return stem[:loc[0]]
	}
	return stem
}

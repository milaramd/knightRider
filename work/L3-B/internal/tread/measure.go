package tread

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// Zone-assignment provenance (rodi.tread.v1 zones[].zone_assigned_by).
const (
	ByFilename = "filename"     // zone suffix in the file name (grading input)
	ByUIStep   = "ui_step"      // zone chosen by the capture screen step (API path)
	ByOrder    = "order"        // no hint: protocol order INNER, CENTER, OUTER, INNER, ...
	BySingle   = "single_image" // one photo for the whole tyre
	ByFilled   = "filled"       // zone not photographed: copied from the measured zones (see Options)
)

// WorkerClient is the part of infer.Client the measurer needs (fake in tests).
type WorkerClient interface {
	TreadMeasure(ctx context.Context, images []media.Image, meta infer.TreadMeta) (*infer.TreadResponse, error)
}

// Options tune the worker-backed measurer.
type Options struct {
	Method string // worker method: "eur1_coin" (option B) | "auto"
	// FillMissingZones copies the mean of the measured zones into zones that were not
	// photographed, flagged zone_assigned_by="filled", confidence halved and a warning.
	// The grader scores three zones per tyre; null would score worse than a same-tyre estimate.
	// Confirm with RODI (LEVEL-BRIEFS Q2); turn off for the customer report if they object.
	FillMissingZones bool
	DebugDir         string // when set, worker debug overlays are written here as PNG
}

// DefaultOptions is option B with zone filling on.
func DefaultOptions() Options { return Options{Method: "eur1_coin", FillMissingZones: true} }

// CaptureMeta is optional phone sensor data for one image (same order as Request.Images).
type CaptureMeta = infer.TreadCapture

type workerMeasurer struct {
	c   WorkerClient
	cal []Calibration
	opt Options
}

// NewMeasurer returns the worker-backed L3 implementation (option B: EUR 1 coin) with the given
// calibration table (nil = identity; see LoadCalibration).
func NewMeasurer(workerURL string, cal []Calibration) Measurer {
	return NewMeasurerWith(infer.New(workerURL), cal, DefaultOptions())
}

// NewMeasurerWith wires an explicit client (tests, alternative workers) and options.
func NewMeasurerWith(c WorkerClient, cal []Calibration, opt Options) Measurer {
	if opt.Method == "" {
		opt.Method = "eur1_coin"
	}
	return &workerMeasurer{c: c, cal: cal, opt: opt}
}

// Assignment is the zone given to one image and how it was decided.
type Assignment struct {
	Zone schema.Zone
	By   string
}

// AssignZones decides which zone each image measures. Hints win (file name or UI step);
// images without a hint get the protocol order INNER, CENTER, OUTER (repeating), skipping
// zones already covered by hinted images when that keeps the order meaningful.
func AssignZones(imgs []media.Image) []Assignment {
	out := make([]Assignment, len(imgs))
	order := []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter}
	covered := map[schema.Zone]bool{}
	var unhinted []int
	for i, im := range imgs {
		z := schema.Zone(strings.ToUpper(strings.TrimSpace(im.ZoneHint)))
		switch z {
		case schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter:
			by := ByUIStep
			if ZoneFromFilename(im.Name) == z || ZoneFromFilename(im.Path) == z {
				by = ByFilename
			}
			out[i] = Assignment{Zone: z, By: by}
			covered[z] = true
		default:
			unhinted = append(unhinted, i)
		}
	}
	if len(unhinted) == 0 {
		return out
	}
	if len(imgs) == 1 {
		out[0] = Assignment{Zone: schema.ZoneCenter, By: BySingle}
		return out
	}
	free := []schema.Zone{}
	for _, z := range order {
		if !covered[z] {
			free = append(free, z)
		}
	}
	if len(free) == 0 || len(unhinted) > len(free) {
		free = order
	}
	for k, i := range unhinted {
		out[i] = Assignment{Zone: free[k%len(free)], By: ByOrder}
	}
	return out
}

// CalibrationFor picks the calibration row for a method (identity if none).
func CalibrationFor(cal []Calibration, method string) Calibration {
	for _, c := range cal {
		if c.Method == method {
			return c
		}
	}
	return Calibration{Method: method}
}

type zoneAcc struct {
	vals  []float64
	confs []float64
	image string
	by    string
}

func (m *workerMeasurer) Measure(ctx context.Context, req Request) (*schema.TreadResult, error) {
	if len(req.Images) == 0 {
		return nil, errors.New("tread: no images")
	}
	asg := AssignZones(req.Images)
	meta := infer.TreadMeta{Method: m.opt.Method, Debug: m.opt.DebugDir != "", TyreRadiusMM: req.TyreRadiusMM}
	for _, a := range asg {
		meta.Zones = append(meta.Zones, string(a.Zone))
	}
	if len(req.Captures) == len(req.Images) {
		meta.Captures = req.Captures
	}
	resp, err := m.c.TreadMeasure(ctx, req.Images, meta)
	if err != nil {
		return nil, err
	}
	return m.assemble(req, asg, resp)
}

// assemble turns raw worker readings into rodi.tread.v1: calibration, per-zone median,
// optional fill, rounding, min/mean and the traffic light (Finalize).
func (m *workerMeasurer) assemble(req Request, asg []Assignment, resp *infer.TreadResponse) (*schema.TreadResult, error) {
	r := schema.NewTreadResult(req.Element)
	r.WheelPos = req.WheelPos
	for _, im := range req.Images {
		r.Images = append(r.Images, im.Name)
	}
	r.Method = resp.Method
	if r.Method == "" {
		r.Method = m.opt.Method
	}
	cal := CalibrationFor(m.cal, r.Method)
	if cal.Gain == 0 {
		r.Warnings = append(r.Warnings, "uncalibrated: no gain/bias for method "+r.Method+" (calib/l3.json)")
	}
	byName := map[string]int{}
	for i, im := range req.Images {
		byName[im.Name] = i
	}
	acc := map[schema.Zone]*zoneAcc{}
	var refs []string
	for k, z := range resp.Zones {
		i := k
		if j, ok := byName[z.Image]; ok {
			i = j
		}
		if i >= len(asg) {
			continue
		}
		a := asg[i]
		for _, w := range z.Warnings {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s: %s", req.Images[i].Name, w))
		}
		if z.Reference != "" {
			refs = append(refs, z.Reference)
		}
		if m.opt.DebugDir != "" && z.DebugPNG != "" {
			if p, err := writeDebug(m.opt.DebugDir, req.Element, i, z.DebugPNG); err == nil {
				r.DebugImages = append(r.DebugImages, p)
			}
		}
		if z.MM == nil || math.IsNaN(*z.MM) {
			continue
		}
		v := math.Max(0, math.Min(20, cal.Apply(*z.MM)))
		za := acc[a.Zone]
		if za == nil {
			za = &zoneAcc{image: req.Images[i].Name, by: a.By}
			acc[a.Zone] = za
		}
		za.vals = append(za.vals, v)
		za.confs = append(za.confs, z.Confidence)
	}
	measured := []float64{}
	minConf := math.Inf(1)
	for _, zn := range []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter} {
		za := acc[zn]
		if za == nil {
			continue
		}
		v := median(za.vals)
		c := mean(za.confs)
		measured = append(measured, v)
		minConf = math.Min(minConf, c)
		r.Zones = append(r.Zones, schema.ZoneReading{Zone: zn, MM: schema.Ptr(math.Round(v*10) / 10), Confidence: schema.Ptr(round3(c)),
			Image: za.image, NReadings: len(za.vals), ZoneAssignedBy: za.by})
		setZone(r, zn, v)
	}
	if len(measured) == 0 {
		r.Fail(errors.New("no zone measured: reference not found in any image"))
		r.Reference = nil
		Finalize(r)
		return r, nil
	}
	if m.opt.FillMissingZones && len(measured) < 3 {
		fill := mean(measured)
		for _, zn := range []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter} {
			if acc[zn] != nil {
				continue
			}
			c := minConf * 0.5
			r.Zones = append(r.Zones, schema.ZoneReading{Zone: zn, MM: schema.Ptr(math.Round(fill*10) / 10), Confidence: schema.Ptr(round3(c)), ZoneAssignedBy: ByFilled})
			setZone(r, zn, fill)
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s not photographed: filled with the mean of measured zones", strings.ToLower(string(zn))))
			minConf = math.Min(minConf, c)
		}
		sort.SliceStable(r.Zones, func(i, j int) bool { return zoneRank(r.Zones[i].Zone) < zoneRank(r.Zones[j].Zone) })
	}
	r.OK = true
	ref := "EUR1_COIN"
	if len(refs) > 0 {
		ref = refs[0]
	}
	r.Reference = &ref
	r.Confidence = schema.Ptr(round3(minConf))
	Finalize(r)
	return r, nil
}

func setZone(r *schema.TreadResult, z schema.Zone, v float64) {
	switch z {
	case schema.ZoneInner:
		r.InnerMM = schema.Ptr(v)
	case schema.ZoneCenter:
		r.CenterMM = schema.Ptr(v)
	case schema.ZoneOuter:
		r.OuterMM = schema.Ptr(v)
	}
}

func zoneRank(z schema.Zone) int {
	switch z {
	case schema.ZoneInner:
		return 0
	case schema.ZoneCenter:
		return 1
	}
	return 2
}

func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	t := 0.0
	for _, x := range v {
		t += x
	}
	return t / float64(len(v))
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

func writeDebug(dir, element string, i int, b64 string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, fmt.Sprintf("%s_l3_%d.png", element, i))
	return p, os.WriteFile(p, b, 0o644)
}

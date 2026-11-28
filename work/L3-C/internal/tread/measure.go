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
	"github.com/marcel/rodi-vision/internal/schema"
)

// NoRefConfidenceCap: option C (no reference object) never claims more than this.
const NoRefConfidenceCap = 0.3

// WorkerMeasurer is L3: the worker's router picks A (ArUco), B (coin) or C (no
// reference) per image and returns raw mm; this side assigns zones, applies the
// per-method calibration, aggregates and fills status.
type WorkerMeasurer struct {
	Client *infer.Client
	Cal    map[string]Calibration
	// AllowCloud lets option C use the hosted VLM voter. API only; rodi-grade keeps it false.
	AllowCloud bool
	// DebugDir, if set, receives the worker's overlay PNGs (debug_images[]).
	DebugDir string
	// PriorMM is an OPT-IN constant used only when every zone is null (no reference,
	// no TWI). Off (nil) by default: the brief says never output a number from nothing.
	// Its expected error is the spread of the test set (see docs/03-levels/L3/C.md).
	PriorMM *float64
}

// NewMeasurer returns the router-backed L3 implementation.
func NewMeasurer(workerURL string, cal []Calibration) Measurer {
	return &WorkerMeasurer{Client: infer.New(workerURL), Cal: calibIndex(cal)}
}

type reading struct {
	zone       schema.Zone
	mm         float64
	conf       float64
	image      string
	method     string
	reference  string
	assignedBy string
}

var allZones = []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter}

func isNoRef(method string) bool { return strings.HasPrefix(method, "noref") }

func (m *WorkerMeasurer) Measure(ctx context.Context, req Request) (*schema.TreadResult, error) {
	res := schema.NewTreadResult(req.Element)
	res.WheelPos = req.WheelPos
	if len(req.Images) == 0 {
		return nil, errors.New("no images")
	}
	hints := make([]string, len(req.Images))
	nHint := 0
	for i, im := range req.Images {
		res.Images = append(res.Images, im.Name)
		hints[i] = im.ZoneHint
		if im.ZoneHint != "" {
			nHint++
		}
	}
	// Protocol order fallback: exactly 3 unlabelled photos = inner, centre, outer.
	byOrder := nHint == 0 && len(req.Images) == 3
	if byOrder {
		for i := range hints {
			hints[i] = string(allZones[i])
		}
	}
	resp, err := m.Client.TreadMeasure(ctx, req.Images, infer.TreadMeta{
		Method: "auto", Zones: hints, Debug: m.DebugDir != "", AllowCloud: m.AllowCloud,
	})
	if err != nil {
		return nil, err
	}
	var rs []reading
	var pooled []reading // readings without a zone: apply to every zone left empty
	for i, z := range resp.Zones {
		for _, w := range z.Warnings {
			res.Warnings = append(res.Warnings, z.Image+": "+w)
		}
		if p := m.writeDebug(req.Element, i, z.DebugPNG); p != "" {
			res.DebugImages = append(res.DebugImages, p)
		}
		if z.MM == nil {
			continue
		}
		method := z.Method
		if method == "" {
			method = resp.Method
		}
		cal := m.Cal[method]
		mm := math.Max(0, cal.Apply(*z.MM))
		conf := z.Confidence
		if isNoRef(method) || z.Reference == "NONE" || z.Reference == "WEAR_BAR" {
			conf = math.Min(conf, NoRefConfidenceCap)
		}
		r := reading{mm: mm, conf: conf, image: z.Image, method: method, reference: z.Reference}
		hint := ""
		if i < len(hints) && len(resp.Zones) == len(req.Images) {
			hint = hints[i]
		}
		switch {
		case hint != "" && byOrder:
			r.zone, r.assignedBy = schema.Zone(hint), "order"
		case hint != "":
			r.zone, r.assignedBy = schema.Zone(hint), "filename"
		case z.Zone != "":
			r.zone, r.assignedBy = schema.Zone(z.Zone), "geometry" // worker saw several grooves
		default:
			r.assignedBy = "single_image"
			pooled = append(pooled, r)
			continue
		}
		rs = append(rs, r)
	}
	have := map[schema.Zone]bool{}
	for _, r := range rs {
		have[r.zone] = true
	}
	if len(pooled) > 0 {
		for _, z := range allZones {
			if have[z] {
				continue
			}
			for _, p := range pooled {
				p.zone = z
				rs = append(rs, p)
			}
		}
	}
	if len(rs) == 0 && m.PriorMM != nil {
		for _, z := range allZones {
			rs = append(rs, reading{zone: z, mm: *m.PriorMM, conf: 0.05, method: "prior", reference: "NONE", assignedBy: "single_image"})
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("no measurement: population prior %.1f mm used (opt-in)", *m.PriorMM))
	}
	m.aggregate(res, rs)
	Finalize(res)
	if res.MinMM == nil {
		res.Fail(errors.New("no zone measured: no reference object and no wear bar usable; enter by hand"))
	} else {
		res.OK = true
	}
	return res, nil
}

func (m *WorkerMeasurer) aggregate(res *schema.TreadResult, rs []reading) {
	methods := map[string]bool{}
	refs := map[string]int{}
	minConf := math.Inf(1)
	for _, z := range allZones {
		var vals, confs []float64
		var first *reading
		for i := range rs {
			if rs[i].zone != z {
				continue
			}
			if first == nil {
				first = &rs[i]
			}
			vals = append(vals, rs[i].mm)
			confs = append(confs, rs[i].conf)
			methods[rs[i].method] = true
			refs[rs[i].reference]++
		}
		if first == nil {
			res.Zones = append(res.Zones, schema.ZoneReading{Zone: z, MM: nil})
			continue
		}
		mm, c := median(vals), median(confs)
		minConf = math.Min(minConf, c)
		zr := schema.ZoneReading{Zone: z, MM: schema.Ptr(math.Round(mm*10) / 10), Confidence: schema.Ptr(math.Round(c*1000) / 1000),
			Image: first.image, NReadings: len(vals), ZoneAssignedBy: first.assignedBy}
		res.Zones = append(res.Zones, zr)
		v := mm
		switch z {
		case schema.ZoneInner:
			res.InnerMM = &v
		case schema.ZoneCenter:
			res.CenterMM = &v
		case schema.ZoneOuter:
			res.OuterMM = &v
		}
	}
	if len(methods) == 0 {
		res.Method = "none"
		res.Reference = schema.Ptr("NONE")
		return
	}
	ms := make([]string, 0, len(methods))
	for k := range methods {
		ms = append(ms, k)
	}
	sort.Strings(ms)
	res.Method = strings.Join(ms, "+")
	res.Reference = schema.Ptr(dominantRef(refs))
	res.Confidence = schema.Ptr(math.Round(minConf*1000) / 1000)
}

// refStrength: on a tie the weaker reference is reported (honest side).
var refStrength = map[string]int{"NONE": 0, "WEAR_BAR": 1, "EUR1_COIN": 2, "ARUCO_GAUGE": 3, "PROFILE_CARD": 3}

func dominantRef(refs map[string]int) string {
	best, bn := "NONE", -1
	for r, n := range refs {
		if n > bn || (n == bn && refStrength[r] < refStrength[best]) {
			best, bn = r, n
		}
	}
	return best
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

func (m *WorkerMeasurer) writeDebug(element string, i int, b64 string) string {
	if m.DebugDir == "" || b64 == "" {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return ""
	}
	if err := os.MkdirAll(m.DebugDir, 0o755); err != nil {
		return ""
	}
	p := filepath.Join(m.DebugDir, fmt.Sprintf("%s_l3_%d.png", element, i))
	if os.WriteFile(p, b, 0o644) != nil {
		return ""
	}
	return p
}

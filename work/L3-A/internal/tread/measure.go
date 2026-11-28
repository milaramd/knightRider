package tread

// L3 option A (printed ArUco reference): the worker returns raw per-groove
// readings; this file turns them into the three zones, combines repeated
// photos, applies the bench calibration and fills rodi.tread.v1.
//
// Zone rules (docs/03-levels/L3/A.md §Zones):
//   - Profile card (A1): each photo is aimed at ONE groove. The groove nearest
//     the camera axis (smallest |ray_slope|) is that photo's reading; other
//     grooves in the same photo are used only if the view can show their depth
//     (no "occlusion_limited" warning). Readings are clustered by lateral
//     position x_mm on the card (+X = outer side, printed arrow).
//     A zone hint (filename/UI step) wins; otherwise geometry: lowest x = INNER,
//     highest x = OUTER, middle cluster (or mean of the two middle ones on
//     4-groove tyres) = CENTER.
//   - Depth stick (A2): one reading per photo; zone from the hint, else photo
//     order 1/2/3 = INNER/CENTER/OUTER.
//   - Repeats of one zone: confidence-weighted mean; if they disagree by more
//     than TWISpreadMM the max is kept (a tread-wear bar under the tangent or
//     under the stick reads shallow, never deep).

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

const (
	MethodCard  = "profile_card"
	MethodStick = "aruco_stick"
	// TWISpreadMM: two readings of one zone further apart than this => keep the max.
	TWISpreadMM = 0.8
	// clusterTolMM: readings of the same groove across photos (card may shift a bit).
	clusterTolMM = 7.0
	// AimMaxSlope: the aimed groove must be near the camera axis (|lateral ray slope|
	// <= 0.08, i.e. <= 24 mm off-axis at 300 mm, or ~4.6 deg of yaw); otherwise the
	// photo has no primary groove and its zone hint is not applied to a neighbour.
	AimMaxSlope = 0.08
	// secondaryMaxFrac: a non-aimed groove is used only if the view could show
	// ~3x its measured depth (depth <= 0.35 * visible_limit).
	secondaryMaxFrac = 0.35
)

type workerMeasurer struct {
	client *infer.Client
	cal    map[string]Calibration
}

// NewMeasurer returns the option-A measurer (worker /tread/measure + Go zones/calibration).
func NewMeasurer(workerURL string, cal []Calibration) Measurer {
	m := &workerMeasurer{client: infer.New(workerURL), cal: map[string]Calibration{}}
	for _, c := range cal {
		m.cal[c.Method] = c
	}
	return m
}

func (m *workerMeasurer) Measure(ctx context.Context, req Request) (*schema.TreadResult, error) {
	if len(req.Images) == 0 {
		return nil, fmt.Errorf("no images")
	}
	meta := infer.TreadMeta{Method: "auto", Debug: true, TyreRadiusMM: req.TyreRadiusMM}
	for _, im := range req.Images {
		meta.Zones = append(meta.Zones, im.ZoneHint)
	}
	resp, err := m.client.TreadMeasure(ctx, req.Images, meta)
	if err != nil {
		return nil, err
	}
	hints := make(map[string]schema.Zone, len(req.Images))
	order := make([]string, 0, len(req.Images))
	for _, im := range req.Images {
		name := im.Name
		if name == "" {
			name = filepath.Base(im.Path)
		}
		hints[name] = schema.Zone(im.ZoneHint)
		order = append(order, name)
	}
	asm := Assemble(resp, order, hints)
	res := asm.Result(req.Element, m.cal)
	res.WheelPos = req.WheelPos
	if req.DebugDir != "" {
		res.DebugImages = writeDebug(req.DebugDir, req.Element, resp)
	}
	return res, nil
}

// Reading is one raw groove depth from one photo.
type Reading struct {
	Image      string
	Method     string // MethodCard | MethodStick
	MM         float64
	Confidence float64
	XMM        *float64
	RaySlope   float64
	Primary    bool // the groove this photo was aimed at
	Limited    bool // occlusion-limited: the view cannot show this depth (reads shallow)
	Hint       schema.Zone
	Warnings   []string
}

// ZoneRaw is the combined, UNCALIBRATED value of one zone (input to the bench fit).
type ZoneRaw struct {
	Zone       schema.Zone
	MM         float64
	Confidence float64
	Method     string
	Images     []string
	N          int
	AssignedBy string
	Warnings   []string
}

// Assembly holds the zone values before calibration and rounding.
type Assembly struct {
	Zones    map[schema.Zone]*ZoneRaw
	Method   string
	Warnings []string
}

func methodOf(ref string) string {
	switch ref {
	case "PROFILE_CARD":
		return MethodCard
	case "ARUCO_GAUGE":
		return MethodStick
	}
	return ""
}

func hasPrefix(ws []string, p string) bool {
	for _, w := range ws {
		if strings.HasPrefix(w, p) {
			return true
		}
	}
	return false
}

// Assemble converts the worker response into zone values. order = image names
// in capture order; hints = zone hint per image name ("" if none).
func Assemble(resp *infer.TreadResponse, order []string, hints map[string]schema.Zone) *Assembly {
	a := &Assembly{Zones: map[schema.Zone]*ZoneRaw{}}
	warnSet := map[string]bool{}
	addWarn := func(w string) {
		if !warnSet[w] {
			warnSet[w] = true
			a.Warnings = append(a.Warnings, w)
		}
	}
	for _, im := range resp.Images {
		for _, w := range im.Warnings {
			addWarn(im.Image + ": " + w)
		}
	}
	byImage := map[string][]infer.TreadZone{}
	for _, z := range resp.Zones {
		byImage[z.Image] = append(byImage[z.Image], z)
	}
	var cards, sticks []Reading
	for idx, name := range order {
		zs := byImage[name]
		best := primaryCardGroove(zs, hints[name])
		if best >= 0 && abs(ptrOr(zs[best].RaySlope, 9)) > AimMaxSlope {
			addWarn(fmt.Sprintf("%s: no groove near the crosshair (nearest at ray slope %.2f): aim at the groove", name, ptrOr(zs[best].RaySlope, 9)))
			best = -1
		}
		for i, z := range zs {
			if z.MM == nil {
				for _, w := range z.Warnings {
					addWarn(name + ": " + w)
				}
				continue
			}
			r := Reading{Image: name, Method: methodOf(z.Reference), MM: *z.MM, Confidence: z.Confidence,
				XMM: z.XMM, RaySlope: ptrOr(z.RaySlope, 0), Hint: hints[name], Warnings: z.Warnings}
			switch r.Method {
			case MethodCard:
				r.Primary = i == best
				r.Limited = hasPrefix(z.Warnings, "occlusion_limited")
				if !r.Primary {
					// another groove in the frame: only if this view can clearly show its depth
					if r.Limited || (z.VisibleLimitMM != nil && r.MM > secondaryMaxFrac**z.VisibleLimitMM) {
						continue
					}
					r.Hint = "" // the hint names the aimed groove only
					r.Confidence *= 0.7
				} else if r.Limited {
					addWarn(name + ": aimed groove is occlusion-limited, re-aim the crosshair at the groove")
				}
				cards = append(cards, r)
			case MethodStick:
				if r.Hint == "" {
					r.Hint = orderZone(idx, len(order))
				}
				sticks = append(sticks, r)
			}
		}
	}
	if len(cards) > 0 {
		a.assignCard(cards)
	}
	for _, r := range sticks {
		by := "filename"
		if hints[r.Image] == "" {
			by = "order"
		}
		if r.Hint == "" {
			continue
		}
		a.add(r.Hint, []Reading{r}, by, addWarn)
	}
	methods := map[string]bool{}
	for _, z := range a.Zones {
		methods[z.Method] = true
	}
	var ms []string
	for m := range methods {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	a.Method = strings.Join(ms, "+")
	if a.Method == "" {
		a.Method = "none"
	}
	return a
}

// primaryCardGroove picks the groove a card photo was aimed at. With a zone
// hint the choice must agree with the lateral order of the grooves seen in the
// photo (INNER = lowest x, OUTER = highest x, CENTER = a non-extreme groove),
// so an aiming error never relabels a neighbour; without a hint it is the
// groove nearest the camera axis. Returns -1 if none.
func primaryCardGroove(zs []infer.TreadZone, hint schema.Zone) int {
	var idx []int
	for i, z := range zs {
		if z.MM != nil && z.XMM != nil && methodOf(z.Reference) == MethodCard {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return -1
	}
	sort.Slice(idx, func(a, b int) bool { return *zs[idx[a]].XMM < *zs[idx[b]].XMM })
	nearest := func(c []int) int {
		b := c[0]
		for _, i := range c {
			if abs(ptrOr(zs[i].RaySlope, 9)) < abs(ptrOr(zs[b].RaySlope, 9)) {
				b = i
			}
		}
		return b
	}
	switch {
	case hint == schema.ZoneInner:
		return idx[0]
	case hint == schema.ZoneOuter:
		return idx[len(idx)-1]
	case hint == schema.ZoneCenter && len(idx) >= 3:
		return nearest(idx[1 : len(idx)-1])
	}
	return nearest(idx)
}

// orderZone: stick photos without hints follow the protocol order
// INNER, CENTER, OUTER (repeated for a second pass); 2 photos = INNER, OUTER.
func orderZone(idx, n int) schema.Zone {
	zs := []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter}
	switch n {
	case 1:
		return schema.ZoneCenter
	case 2:
		return []schema.Zone{schema.ZoneInner, schema.ZoneOuter}[idx]
	}
	return zs[idx%3]
}

type cluster struct {
	x    float64
	rs   []Reading
	hint schema.Zone
}

func (a *Assembly) assignCard(rs []Reading) {
	addWarn := func(w string) { a.Warnings = append(a.Warnings, w) }
	// cluster by lateral position
	sort.Slice(rs, func(i, j int) bool { return ptrOr(rs[i].XMM, 0) < ptrOr(rs[j].XMM, 0) })
	var cl []*cluster
	for _, r := range rs {
		x := ptrOr(r.XMM, 0)
		if n := len(cl); n > 0 && x-cl[n-1].x <= clusterTolMM {
			c := cl[n-1]
			c.rs = append(c.rs, r)
			c.x = mean(xsOf(c.rs))
		} else {
			cl = append(cl, &cluster{x: x, rs: []Reading{r}})
		}
	}
	// hints from primary readings
	used := map[schema.Zone]bool{}
	for _, c := range cl {
		for _, r := range c.rs {
			if r.Primary && r.Hint != "" {
				if c.hint != "" && c.hint != r.Hint {
					addWarn(fmt.Sprintf("groove at x=%.0f mm has two zone hints (%s, %s): kept %s", c.x, c.hint, r.Hint, c.hint))
					continue
				}
				c.hint = r.Hint
			}
		}
	}
	for _, c := range cl {
		if c.hint != "" {
			if used[c.hint] {
				addWarn(fmt.Sprintf("zone %s hinted on two grooves; the second (x=%.0f mm) is ignored", c.hint, c.x))
				continue
			}
			used[c.hint] = true
			a.add(c.hint, c.rs, "filename", addWarn)
		}
	}
	var free []*cluster
	for _, c := range cl {
		if c.hint == "" {
			free = append(free, c)
		}
	}
	if len(free) == 0 {
		return
	}
	geo := func(z schema.Zone, cs ...*cluster) {
		if used[z] || len(cs) == 0 {
			return
		}
		var all []Reading
		for _, c := range cs {
			all = append(all, c.rs...)
		}
		if len(cs) == 2 {
			// 4-groove tyre: CENTER = mean of the two middle grooves, each combined first
			z1 := combine(cs[0].rs, addWarn)
			z2 := combine(cs[1].rs, addWarn)
			zr := &ZoneRaw{Zone: z, MM: (z1.MM + z2.MM) / 2, Confidence: math.Min(z1.Confidence, z2.Confidence),
				Method: z1.Method, Images: append(z1.Images, z2.Images...), N: z1.N + z2.N, AssignedBy: "geometry"}
			a.Zones[z] = zr
			used[z] = true
			return
		}
		a.add(z, all, "geometry", addWarn)
		used[z] = true
	}
	// with hints present, only the remaining zones are filled, in x order
	if len(cl) == len(free) {
		switch n := len(free); {
		case n == 1:
			z := schema.ZoneCenter
			if free[0].x < -25 {
				z = schema.ZoneInner
			} else if free[0].x > 25 {
				z = schema.ZoneOuter
			}
			geo(z, free[0])
		case n == 2:
			geo(schema.ZoneInner, free[0])
			geo(schema.ZoneOuter, free[1])
		default:
			geo(schema.ZoneInner, free[0])
			geo(schema.ZoneOuter, free[n-1])
			mid := free[1 : n-1]
			if len(mid) == 1 || len(mid) == 2 {
				geo(schema.ZoneCenter, mid...)
			} else {
				// 5+ grooves: the one nearest x=0
				best := mid[0]
				for _, c := range mid {
					if math.Abs(c.x) < math.Abs(best.x) {
						best = c
					}
				}
				geo(schema.ZoneCenter, best)
			}
		}
		return
	}
	var left []schema.Zone
	for _, z := range []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter} {
		if !used[z] {
			left = append(left, z)
		}
	}
	// prefer primary (aimed) clusters for the remaining zones, in x order
	var prim []*cluster
	for _, c := range free {
		for _, r := range c.rs {
			if r.Primary {
				prim = append(prim, c)
				break
			}
		}
	}
	for i, z := range left {
		if i < len(prim) {
			geo(z, prim[i])
		}
	}
}

func (a *Assembly) add(z schema.Zone, rs []Reading, by string, addWarn func(string)) {
	if old, ok := a.Zones[z]; ok {
		// merge with an existing reading for the zone
		merged := combine(append(readingsFrom(old), rs...), addWarn)
		merged.Zone, merged.AssignedBy = z, old.AssignedBy
		a.Zones[z] = merged
		return
	}
	zr := combine(rs, addWarn)
	zr.Zone, zr.AssignedBy = z, by
	a.Zones[z] = zr
}

func readingsFrom(z *ZoneRaw) []Reading {
	return []Reading{{Image: strings.Join(z.Images, ","), Method: z.Method, MM: z.MM, Confidence: z.Confidence}}
}

// combine merges repeated readings of one zone (see TWISpreadMM).
// Occlusion-limited readings are dropped when an unlimited one exists.
func combine(rs []Reading, addWarn func(string)) *ZoneRaw {
	var ok []Reading
	for _, r := range rs {
		if !r.Limited {
			ok = append(ok, r)
		}
	}
	if len(ok) > 0 {
		rs = ok
	}
	zr := &ZoneRaw{Method: rs[0].Method, N: len(rs)}
	mn, mx := math.Inf(1), math.Inf(-1)
	var sw, s float64
	var imgs []string
	seen := map[string]bool{}
	for _, r := range rs {
		mn, mx = math.Min(mn, r.MM), math.Max(mx, r.MM)
		w := math.Max(r.Confidence, 0.05)
		sw += w
		s += w * r.MM
		if !seen[r.Image] {
			seen[r.Image] = true
			imgs = append(imgs, r.Image)
		}
		zr.Confidence = math.Max(zr.Confidence, r.Confidence)
	}
	zr.Images = imgs
	if len(rs) > 1 && mx-mn > TWISpreadMM {
		zr.MM = mx
		zr.Confidence *= 0.8
		zr.Warnings = append(zr.Warnings, fmt.Sprintf("readings disagree (%.1f..%.1f mm): kept the max (wear bar under one view?)", mn, mx))
		if addWarn != nil {
			addWarn(zr.Warnings[len(zr.Warnings)-1])
		}
	} else {
		zr.MM = s / sw
		if len(rs) > 1 {
			zr.Confidence = math.Min(1, zr.Confidence*1.05)
		}
	}
	return zr
}

// Result applies calibration (per method), rounding and the traffic light.
func (a *Assembly) Result(element string, cal map[string]Calibration) *schema.TreadResult {
	r := schema.NewTreadResult(element)
	r.Method = a.Method
	r.Warnings = append(r.Warnings, a.Warnings...)
	seen := map[string]bool{}
	var confs []float64
	for _, z := range []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter} {
		zr, ok := a.Zones[z]
		if !ok {
			r.Zones = append(r.Zones, schema.ZoneReading{Zone: z, MM: nil})
			continue
		}
		v := zr.MM
		if c, ok := cal[zr.Method]; ok {
			v = c.Apply(v)
		}
		v = math.Max(0, v)
		v = math.Round(v*10) / 10
		conf := math.Round(zr.Confidence*100) / 100
		confs = append(confs, conf)
		zrd := schema.ZoneReading{Zone: z, MM: schema.Ptr(v), Confidence: schema.Ptr(conf),
			Image: strings.Join(zr.Images, ","), NReadings: zr.N, ZoneAssignedBy: zr.AssignedBy}
		r.Zones = append(r.Zones, zrd)
		switch z {
		case schema.ZoneInner:
			r.InnerMM = schema.Ptr(v)
		case schema.ZoneCenter:
			r.CenterMM = schema.Ptr(v)
		case schema.ZoneOuter:
			r.OuterMM = schema.Ptr(v)
		}
		for _, im := range zr.Images {
			if !seen[im] {
				seen[im] = true
				r.Images = append(r.Images, im)
			}
		}
	}
	switch {
	case strings.Contains(a.Method, MethodCard) && strings.Contains(a.Method, MethodStick):
		r.Reference = schema.Ptr("PROFILE_CARD")
	case strings.Contains(a.Method, MethodCard):
		r.Reference = schema.Ptr("PROFILE_CARD")
	case strings.Contains(a.Method, MethodStick):
		r.Reference = schema.Ptr("ARUCO_GAUGE")
	default:
		r.Reference = schema.Ptr("NONE")
	}
	Finalize(r)
	if len(confs) == 0 {
		r.OK = false
		r.Error = "no reference target measured (no ArUco card/stick found or no groove visible)"
		r.Confidence = schema.Ptr(0.0)
		return r
	}
	mn := 1.0
	for _, c := range confs {
		mn = math.Min(mn, c)
	}
	if len(confs) < 3 {
		mn *= float64(len(confs)) / 3
		r.Warnings = append(r.Warnings, fmt.Sprintf("only %d of 3 zones measured", len(confs)))
	}
	r.Confidence = schema.Ptr(math.Round(mn*100) / 100)
	r.OK = true
	return r
}

func writeDebug(dir, element string, resp *infer.TreadResponse) []string {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	var out []string
	write := func(img, b64 string) {
		if b64 == "" {
			return
		}
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return
		}
		stem := strings.TrimSuffix(filepath.Base(img), filepath.Ext(img))
		p := filepath.Join(dir, sanitize(element+"_"+stem)+"_l3.png")
		if os.WriteFile(p, b, 0o644) == nil {
			out = append(out, p)
		}
	}
	for _, z := range resp.Zones {
		write(z.Image, z.DebugPNG)
	}
	for _, im := range resp.Images {
		write(im.Image, im.DebugPNG)
	}
	return out
}

func sanitize(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			b[i] = '_'
		}
	}
	return string(b)
}

func ptrOr(p *float64, d float64) float64 {
	if p == nil {
		return d
	}
	return *p
}

func abs(v float64) float64 { return math.Abs(v) }

func mean(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

func xsOf(rs []Reading) []float64 {
	out := make([]float64, len(rs))
	for i, r := range rs {
		out[i] = ptrOr(r.XMM, 0)
	}
	return out
}

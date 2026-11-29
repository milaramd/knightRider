package tread

// L3 merged measurer (docs/03-levels/L3/REVIEW.md).
//
// The worker's router (worker/rodi_worker/tread_router.py) decides per photo
// which reference is in it and which option measures it:
//
//	ArUco card   -> option A1 profile_card  (one entry per groove, x_mm on the card)
//	ArUco stick  -> option A2 aruco_stick   (one reading per photo)
//	EUR 1 coin   -> option B  eur1_coin     (one reading per photo)
//	nothing      -> option C  noref_*       (off by default: null + warning)
//
// The worker returns RAW mm. This file owns everything else:
//   - zones: card photos by lateral order on the card (A); single-reading
//     photos by hint (filename / UI step), worker geometry, else protocol order;
//   - repeats of one zone: confidence-weighted mean, or the MAX when they
//     disagree by more than TWISpreadMM (a wear bar only ever reads shallow);
//   - per-method calibration (calib/l3.json), clamp, round to 0.1, Finalize
//     (traffic light from the ROUNDED min);
//   - honesty: no reference => every numeric key null + ok:false + "enter by
//     hand" (never 0); no-reference readings capped at confidence 0.3; the
//     reported reference is the weaker one on a tie; cloud is never on the
//     graded path (AllowCloud is only set by the API).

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

// Method names as returned by the worker (and used as calibration keys).
const (
	MethodCard  = "profile_card"
	MethodStick = "aruco_stick"
	MethodCoin  = "eur1_coin"
	MethodNoRef = "noref_twi_depth"
	MethodPrior = "prior"
)

// zone_assigned_by values (schemas/tread.v1.json).
const (
	ByFilename = "filename"     // zone suffix in the file name (grading input)
	ByUIStep   = "ui_step"      // zone chosen by the capture screen step (API path)
	ByOrder    = "order"        // no hint: protocol order INNER, CENTER, OUTER, ...
	ByGeometry = "geometry"     // lateral position on the card / worker geometry
	BySingle   = "single_image" // one photo for the whole tyre
	ByFilled   = "filled"       // not photographed: mean of the measured zones (opt-in)
)

const (
	// TWISpreadMM: two readings of one zone further apart than this => keep the max.
	TWISpreadMM = 0.8
	// NoRefConfidenceCap: option C (no reference object) never claims more than this.
	NoRefConfidenceCap = 0.3
	// clusterTolMM: readings of the same groove across card photos (card may shift a bit).
	clusterTolMM = 7.0
	// AimMaxSlope: the aimed card groove must be near the camera axis (|lateral ray slope|
	// <= 0.08, i.e. <= 24 mm off-axis at 300 mm); otherwise the photo has no primary groove.
	AimMaxSlope = 0.08
	// secondaryMaxFrac: a non-aimed card groove is used only if depth <= 0.35 * visible_limit.
	secondaryMaxFrac = 0.35
	maxMM            = 20.0
)

// ManualEntryWarning is the stable warning the capture screen keys on.
const ManualEntryWarning = "MANUAL_ENTRY_REQUIRED: no reference measured; enter the depths by hand (gauge)"

// WorkerClient is the part of infer.Client the measurer needs (fake in tests).
type WorkerClient interface {
	TreadMeasure(ctx context.Context, images []media.Image, meta infer.TreadMeta) (*infer.TreadResponse, error)
}

// Options tune the measurer. The zero value is the graded default.
type Options struct {
	// Method forces the worker's first option ("auto" = router decides). The router still
	// requires the reference to be detected before option B runs (see tread_router.py).
	Method string
	// DebugDir receives the worker overlays (debug_images[]); Request.DebugDir overrides it.
	DebugDir string
	// AllowCloud lets option C ask a hosted VLM. API only; rodi-grade never sets it (ruling #16).
	AllowCloud bool
	// FillMissingZones copies the mean of the measured zones into zones that were not
	// photographed (zone_assigned_by "filled", confidence x0.5, warning). OFF by default:
	// turn on for grading only if RODI scores three zones and a null zone scores worse (Q2).
	FillMissingZones bool
	// PriorMM is an opt-in population prior used only when no zone was measured
	// (confidence 0.05, method "prior"). Off by default: no numbers from nothing.
	PriorMM *float64
}

// WorkerMeasurer is the worker-backed L3 implementation.
type WorkerMeasurer struct {
	c   WorkerClient
	cal map[string]Calibration
	Opt Options
}

// NewMeasurer returns the router-backed measurer with the graded defaults.
func NewMeasurer(workerURL string, cal []Calibration) Measurer {
	return NewMeasurerWith(infer.New(workerURL), cal, Options{})
}

// NewMeasurerWith wires an explicit client (tests) and options.
func NewMeasurerWith(c WorkerClient, cal []Calibration, opt Options) *WorkerMeasurer {
	m := &WorkerMeasurer{c: c, cal: map[string]Calibration{}, Opt: opt}
	for _, k := range cal {
		m.cal[k.Method] = k
	}
	return m
}

func imageName(im media.Image) string {
	if im.Name != "" {
		return im.Name
	}
	return filepath.Base(im.Path)
}

// Measure implements Measurer.
func (m *WorkerMeasurer) Measure(ctx context.Context, req Request) (*schema.TreadResult, error) {
	if len(req.Images) == 0 {
		return nil, errors.New("tread: no images")
	}
	method := m.Opt.Method
	if method == "" {
		method = "auto"
	}
	meta := infer.TreadMeta{Method: method, Debug: true, TyreRadiusMM: req.TyreRadiusMM, AllowCloud: m.Opt.AllowCloud}
	order := make([]string, 0, len(req.Images))
	hints := make(map[string]Hint, len(req.Images))
	for _, im := range req.Images {
		meta.Zones = append(meta.Zones, im.ZoneHint)
		n := imageName(im)
		order = append(order, n)
		hints[n] = HintOf(im)
	}
	if len(req.Captures) == len(req.Images) {
		meta.Captures = req.Captures
	}
	resp, err := m.c.TreadMeasure(ctx, req.Images, meta)
	if err != nil {
		return nil, err
	}
	asm := Assemble(resp, order, hints)
	res := asm.Result(req.Element, m.cal, m.Opt)
	res.WheelPos = req.WheelPos
	if len(res.Images) == 0 {
		res.Images = append(res.Images, order...)
	}
	dir := m.Opt.DebugDir
	if req.DebugDir != "" {
		dir = req.DebugDir
	}
	if dir != "" {
		res.DebugImages = writeDebug(dir, req.Element, resp)
	}
	return res, nil
}

// Hint is the zone hint of one image and where it came from.
type Hint struct {
	Zone schema.Zone
	By   string // ByFilename | ByUIStep | ""
}

// HintOf reads the hint of one image: "filename" when the file suffix says the same
// zone (grading input), else "ui_step" (capture screen).
func HintOf(im media.Image) Hint {
	z := schema.Zone(strings.ToUpper(strings.TrimSpace(im.ZoneHint)))
	switch z {
	case schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter:
	default:
		return Hint{}
	}
	if ZoneFromFilename(imageName(im)) == z || (im.Path != "" && ZoneFromFilename(im.Path) == z) {
		return Hint{Zone: z, By: ByFilename}
	}
	return Hint{Zone: z, By: ByUIStep}
}

// Reading is one raw groove depth from one photo.
type Reading struct {
	Image      string
	Method     string
	Reference  string
	MM         float64
	Confidence float64
	XMM        *float64
	RaySlope   float64
	Primary    bool // card: the groove this photo was aimed at
	Limited    bool // card: occlusion-limited, the view cannot show this depth (reads shallow)
	Hint       schema.Zone
	HintBy     string
	Warnings   []string
}

// ZoneRaw is the combined, UNCALIBRATED value of one zone (input to the bench fit).
type ZoneRaw struct {
	Zone       schema.Zone
	MM         float64
	Confidence float64
	Method     string
	Reference  string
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
	refs     map[string]int
}

// methodOf names the option that produced a worker entry.
func methodOf(z infer.TreadZone) string {
	if strings.HasPrefix(z.Method, "hack26_") {
		// colleague backend (infer.Hack26): its own method, so none of our stick,
		// coin or card calibrations applies; Reference still says if it was scaled.
		return z.Method
	}
	switch z.Reference {
	case "PROFILE_CARD":
		return MethodCard
	case "ARUCO_GAUGE":
		return MethodStick
	case "EUR1_COIN":
		return MethodCoin
	}
	if z.Method != "" && z.Method != "none" {
		return z.Method
	}
	if z.Reference == "WEAR_BAR" {
		return MethodNoRef
	}
	return "unknown"
}

// IsNoRef reports readings that had no physical reference object (option C, prior).
func IsNoRef(method, ref string) bool {
	return strings.HasPrefix(method, "noref") || method == MethodPrior || ref == "WEAR_BAR" || ref == "NONE" || ref == ""
}

func hasPrefix(ws []string, p string) bool {
	for _, w := range ws {
		if strings.HasPrefix(w, p) {
			return true
		}
	}
	return false
}

var allZones = []schema.Zone{schema.ZoneInner, schema.ZoneCenter, schema.ZoneOuter}

// Assemble converts the worker response into zone values. order = image names
// in capture order; hints = zone hint per image name.
func Assemble(resp *infer.TreadResponse, order []string, hints map[string]Hint) *Assembly {
	a := &Assembly{Zones: map[schema.Zone]*ZoneRaw{}, refs: map[string]int{}}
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
	var cards, singles []Reading
	singleImgs := map[string]bool{}
	for _, name := range order {
		zs := byImage[name]
		h := hints[name]
		best := primaryCardGroove(zs, h.Zone)
		if best >= 0 && math.Abs(ptrOr(zs[best].RaySlope, 9)) > AimMaxSlope {
			addWarn(fmt.Sprintf("%s: no groove near the crosshair (nearest at ray slope %.2f): aim at the groove", name, ptrOr(zs[best].RaySlope, 9)))
			best = -1
		}
		for i, z := range zs {
			if z.MM == nil || math.IsNaN(*z.MM) {
				for _, w := range z.Warnings {
					addWarn(name + ": " + w)
				}
				continue
			}
			r := Reading{Image: name, Method: methodOf(z), Reference: z.Reference, MM: *z.MM, Confidence: z.Confidence,
				XMM: z.XMM, RaySlope: ptrOr(z.RaySlope, 0), Hint: h.Zone, HintBy: h.By, Warnings: z.Warnings}
			for _, w := range z.Warnings {
				addWarn(name + ": " + w)
			}
			if IsNoRef(r.Method, r.Reference) {
				r.Confidence = math.Min(r.Confidence, NoRefConfidenceCap)
			}
			if r.Method == MethodCard {
				r.Primary = i == best
				r.Limited = hasPrefix(z.Warnings, "occlusion_limited")
				if !r.Primary {
					// another groove in the frame: only if this view can clearly show its depth
					if r.Limited || (z.VisibleLimitMM != nil && r.MM > secondaryMaxFrac**z.VisibleLimitMM) {
						continue
					}
					r.Hint, r.HintBy = "", "" // the hint names the aimed groove only
					r.Confidence *= 0.7
				} else if r.Limited {
					addWarn(name + ": aimed groove is occlusion-limited, re-aim the crosshair at the groove")
				}
				cards = append(cards, r)
				continue
			}
			if r.Hint == "" && z.Zone != "" {
				// the worker could tell the zone itself (e.g. option C saw several grooves)
				r.Hint, r.HintBy = schema.Zone(strings.ToUpper(z.Zone)), ByGeometry
			}
			singles = append(singles, r)
			singleImgs[name] = true
		}
	}
	if len(cards) > 0 {
		a.assignCard(cards)
	}
	a.assignSingles(singles, order, singleImgs, hints, addWarn)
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

// assignSingles places one-reading-per-photo methods (stick, coin, no-reference).
// Hint (filename / UI step / worker geometry) wins; un-hinted photos follow the
// protocol order INNER, CENTER, OUTER over the zones not hinted, repeating; a
// lone un-hinted photo is CENTER (single_image), except for no-reference
// whole-tread estimates, which are pooled into every empty zone.
func (a *Assembly) assignSingles(rs []Reading, order []string, isSingle map[string]bool, hints map[string]Hint, addWarn func(string)) {
	if len(rs) == 0 {
		return
	}
	covered := map[schema.Zone]bool{}
	var unhinted []string
	for _, n := range order {
		if !isSingle[n] {
			continue
		}
		if hints[n].Zone != "" {
			covered[hints[n].Zone] = true
		} else {
			unhinted = append(unhinted, n)
		}
	}
	for _, r := range rs {
		if r.Hint != "" && r.HintBy == ByGeometry {
			covered[r.Hint] = true
		}
	}
	var free []schema.Zone
	for _, z := range allZones {
		if !covered[z] {
			free = append(free, z)
		}
	}
	if len(free) == 0 || len(unhinted) > len(free) {
		free = allZones
	}
	orderZone := map[string]schema.Zone{}
	for k, n := range unhinted {
		orderZone[n] = free[k%len(free)]
	}
	lone := len(unhinted) == 1 && len(covered) == 0
	var pooled []Reading
	for _, r := range rs {
		switch {
		case r.Hint != "":
			by := r.HintBy
			if by == "" {
				by = ByFilename
			}
			a.add(r.Hint, []Reading{r}, by, addWarn)
		case lone && IsNoRef(r.Method, r.Reference):
			pooled = append(pooled, r)
		case lone:
			a.add(schema.ZoneCenter, []Reading{r}, BySingle, addWarn)
		default:
			a.add(orderZone[r.Image], []Reading{r}, ByOrder, addWarn)
		}
	}
	for _, z := range allZones {
		if _, ok := a.Zones[z]; ok || len(pooled) == 0 {
			continue
		}
		a.add(z, pooled, BySingle, addWarn)
	}
}

// primaryCardGroove picks the groove a card photo was aimed at. With a zone
// hint the choice must agree with the lateral order of the grooves seen in the
// photo (INNER = lowest x, OUTER = highest x, CENTER = a non-extreme groove),
// so an aiming error never relabels a neighbour; without a hint it is the
// groove nearest the camera axis. Returns -1 if none.
func primaryCardGroove(zs []infer.TreadZone, hint schema.Zone) int {
	var idx []int
	for i, z := range zs {
		if z.MM != nil && z.XMM != nil && methodOf(z) == MethodCard {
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
			if math.Abs(ptrOr(zs[i].RaySlope, 9)) < math.Abs(ptrOr(zs[b].RaySlope, 9)) {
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

type cluster struct {
	x    float64
	rs   []Reading
	hint schema.Zone
	by   string
}

func (a *Assembly) assignCard(rs []Reading) {
	addWarn := func(w string) { a.Warnings = append(a.Warnings, w) }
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
	used := map[schema.Zone]bool{}
	for _, z := range allZones {
		if _, ok := a.Zones[z]; ok {
			used[z] = true
		}
	}
	for _, c := range cl {
		for _, r := range c.rs {
			if r.Primary && r.Hint != "" {
				if c.hint != "" && c.hint != r.Hint {
					addWarn(fmt.Sprintf("groove at x=%.0f mm has two zone hints (%s, %s): kept %s", c.x, c.hint, r.Hint, c.hint))
					continue
				}
				c.hint, c.by = r.Hint, r.HintBy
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
			by := c.by
			if by == "" {
				by = ByFilename
			}
			a.add(c.hint, c.rs, by, addWarn)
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
		if len(cs) == 2 {
			// 4-groove tyre: CENTER = mean of the two middle grooves, each combined first
			z1 := combine(cs[0].rs, addWarn)
			z2 := combine(cs[1].rs, addWarn)
			a.Zones[z] = &ZoneRaw{Zone: z, MM: (z1.MM + z2.MM) / 2, Confidence: math.Min(z1.Confidence, z2.Confidence),
				Method: z1.Method, Reference: z1.Reference, Images: append(z1.Images, z2.Images...), N: z1.N + z2.N, AssignedBy: ByGeometry}
			used[z] = true
			return
		}
		var all []Reading
		for _, c := range cs {
			all = append(all, c.rs...)
		}
		a.add(z, all, ByGeometry, addWarn)
		used[z] = true
	}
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
	for _, z := range allZones {
		if !used[z] {
			left = append(left, z)
		}
	}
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
	for _, r := range rs {
		a.refs[r.Reference]++
	}
	if old, ok := a.Zones[z]; ok {
		if old.Method != rs[0].Method {
			addWarn(fmt.Sprintf("zone %s measured with %s and %s: readings combined", z, old.Method, rs[0].Method))
		}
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
	return []Reading{{Image: strings.Join(z.Images, ","), Method: z.Method, Reference: z.Reference, MM: z.MM, Confidence: z.Confidence}}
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
	zr := &ZoneRaw{Method: rs[0].Method, Reference: rs[0].Reference, N: len(rs)}
	mn, mx := math.Inf(1), math.Inf(-1)
	var sw, s float64
	seen := map[string]bool{}
	for _, r := range rs {
		mn, mx = math.Min(mn, r.MM), math.Max(mx, r.MM)
		w := math.Max(r.Confidence, 0.05)
		sw += w
		s += w * r.MM
		if !seen[r.Image] {
			seen[r.Image] = true
			zr.Images = append(zr.Images, r.Image)
		}
		zr.Confidence = math.Max(zr.Confidence, r.Confidence)
	}
	if len(rs) > 1 && mx-mn > TWISpreadMM {
		zr.MM = mx
		zr.Confidence *= 0.8
		w := fmt.Sprintf("readings disagree (%.1f..%.1f mm): kept the max (wear bar under one view?)", mn, mx)
		zr.Warnings = append(zr.Warnings, w)
		if addWarn != nil {
			addWarn(w)
		}
	} else {
		zr.MM = s / sw
		if len(rs) > 1 {
			zr.Confidence = math.Min(1, zr.Confidence*1.05)
		}
	}
	return zr
}

// refStrength: on a tie the weaker reference is reported (honest side).
var refStrength = map[string]int{"": 0, "NONE": 0, "WEAR_BAR": 1, "EUR1_COIN": 2, "ARUCO_GAUGE": 3, "PROFILE_CARD": 3}

func dominantRef(refs map[string]int) string {
	best, bn := "NONE", -1
	for r, n := range refs {
		if r == "" {
			r = "NONE"
		}
		if n > bn || (n == bn && refStrength[r] < refStrength[best]) {
			best, bn = r, n
		}
	}
	return best
}

// Result applies calibration (per method), rounding and the traffic light.
func (a *Assembly) Result(element string, cal map[string]Calibration, opt Options) *schema.TreadResult {
	r := schema.NewTreadResult(element)
	r.Method = a.Method
	r.Warnings = append(r.Warnings, a.Warnings...)
	if len(a.Zones) == 0 && opt.PriorMM != nil {
		for _, z := range allZones {
			a.Zones[z] = &ZoneRaw{Zone: z, MM: *opt.PriorMM, Confidence: 0.05, Method: MethodPrior, Reference: "NONE", AssignedBy: BySingle}
		}
		a.refs["NONE"] += 3
		r.Method = MethodPrior
		r.Warnings = append(r.Warnings, fmt.Sprintf("no measurement: population prior %.1f mm used (opt-in, not a measurement)", *opt.PriorMM))
	}
	uncal := map[string]bool{}
	var measured []float64
	var confs []float64
	seenImg := map[string]bool{}
	for _, z := range allZones {
		zr, ok := a.Zones[z]
		if !ok {
			continue
		}
		v := zr.MM
		if c, ok := cal[zr.Method]; ok {
			v = c.Apply(v)
		} else if zr.Method != MethodPrior {
			uncal[zr.Method] = true
		}
		v = math.Round(math.Max(0, math.Min(maxMM, v))*10) / 10
		conf := zr.Confidence
		if IsNoRef(zr.Method, zr.Reference) {
			conf = math.Min(conf, NoRefConfidenceCap)
		}
		conf = math.Round(conf*100) / 100
		confs = append(confs, conf)
		measured = append(measured, v)
		r.Zones = append(r.Zones, schema.ZoneReading{Zone: z, MM: schema.Ptr(v), Confidence: schema.Ptr(conf),
			Image: strings.Join(zr.Images, ","), NReadings: zr.N, ZoneAssignedBy: zr.AssignedBy})
		setZone(r, z, v)
		for _, im := range zr.Images {
			for _, one := range strings.Split(im, ",") {
				if one != "" && !seenImg[one] {
					seenImg[one] = true
					r.Images = append(r.Images, one)
				}
			}
		}
	}
	for _, m := range sortedKeys(uncal) {
		r.Warnings = append(r.Warnings, "uncalibrated: no gain/bias for method "+m+" in calib/l3.json")
	}
	if len(measured) == 0 {
		// Never a number from nothing, never a zero: every numeric key stays null.
		for _, z := range allZones {
			r.Zones = append(r.Zones, schema.ZoneReading{Zone: z, MM: nil})
		}
		r.Method = "none"
		r.Reference = schema.Ptr("NONE")
		r.Confidence = nil
		r.Warnings = append(r.Warnings, ManualEntryWarning)
		Finalize(r)
		r.Fail(errors.New("no zone measured: no reference object (card, stick or EUR 1 coin) found; enter by hand"))
		return r
	}
	mn := 1.0
	for _, c := range confs {
		mn = math.Min(mn, c)
	}
	if len(measured) < 3 {
		if opt.FillMissingZones {
			fill := mean(measured)
			fv := math.Round(fill*10) / 10
			for _, z := range allZones {
				if _, ok := a.Zones[z]; ok {
					continue
				}
				c := math.Round(mn*0.5*100) / 100
				r.Zones = append(r.Zones, schema.ZoneReading{Zone: z, MM: schema.Ptr(fv), Confidence: schema.Ptr(c), ZoneAssignedBy: ByFilled})
				setZone(r, z, fv)
				r.Warnings = append(r.Warnings, fmt.Sprintf("%s not photographed: filled with the mean of the measured zones (not a measurement)", strings.ToLower(string(z))))
				confs = append(confs, c)
			}
			mn = math.Min(mn, mn*0.5)
		} else {
			mn *= float64(len(measured)) / 3
			r.Warnings = append(r.Warnings, fmt.Sprintf("only %d of 3 zones measured", len(measured)))
			for _, z := range allZones {
				if _, ok := a.Zones[z]; !ok {
					r.Zones = append(r.Zones, schema.ZoneReading{Zone: z, MM: nil})
				}
			}
		}
		sort.SliceStable(r.Zones, func(i, j int) bool { return zoneRank(r.Zones[i].Zone) < zoneRank(r.Zones[j].Zone) })
	}
	r.Reference = schema.Ptr(dominantRef(a.refs))
	r.Confidence = schema.Ptr(math.Round(mn*100) / 100)
	Finalize(r)
	r.OK = true
	return r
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

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func writeDebug(dir, element string, resp *infer.TreadResponse) []string {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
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
		if seen[p] {
			return
		}
		if os.WriteFile(p, b, 0o644) == nil {
			seen[p] = true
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

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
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

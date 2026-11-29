package intake

import (
	"context"
	"math"
	"sort"

	"github.com/marcel/rodi-vision/internal/schema"
)

// GeoComparer is the option-C comparer: it matches damages by (side, part)
// and diagram proximity. It decides nothing final: "new" items are
// "Posible daño nuevo" (PENDING) for a human to settle with the side-by-side
// keyframes of the same sector (web Compare screen).
//
// TODO(L5-C compare, worker): per-sector keyframe registration (ORB + RANSAC
// homography, ECC refine) and an SSIM diff to flag new damage that nobody
// annotated. Needs a self-recorded check-in/check-out pair; RODI's 5 samples
// are 5 different cars.
type GeoComparer struct {
	MaxDist float64 // diagram units; same-side items closer than this match
}

func NewComparer() Comparer { return GeoComparer{MaxDist: 0.15} }

func (g GeoComparer) Compare(_ context.Context, ci, co *schema.Intake) (*schema.Compare, error) {
	z, err := schema.Zones()
	if err != nil {
		return nil, err
	}
	out := &schema.Compare{Schema: schema.CompareV1, OK: true, Checkin: ci.Element, Checkout: co.Element,
		New: []schema.CompareItem{}, Existing: []schema.CompareItem{}, NotSeen: []schema.CompareItem{}}
	// Proposals the receptionist rejected are not damage. Check-out ones are
	// left out; check-in ones still take part in the matching: a check-out
	// damage that matches a proposal rejected at check-in was visible when the
	// car came in, so it is listed as existing (checkin_status REJECTED), not
	// as new. An unmatched rejected proposal is not listed at all.
	a := ci.Damages
	var b []schema.Damage
	for _, d := range co.Damages {
		if d.Status != schema.Rejected {
			b = append(b, d)
		}
	}
	type pair struct {
		i, j  int
		score float64
		rej   bool
	}
	var pairs []pair
	for i, x := range a {
		for j, y := range b {
			if s, ok := g.match(z, x, y); ok {
				pairs = append(pairs, pair{i, j, s, x.Status == schema.Rejected})
			}
		}
	}
	// Best score first; on a tie a real check-in damage wins over a rejected one.
	sort.SliceStable(pairs, func(p, q int) bool {
		if pairs[p].score != pairs[q].score {
			return pairs[p].score > pairs[q].score
		}
		return !pairs[p].rej && pairs[q].rej
	})
	usedA, usedB := map[int]bool{}, map[int]bool{}
	for _, p := range pairs { // greedy one-to-one
		if usedA[p.i] || usedB[p.j] {
			continue
		}
		usedA[p.i], usedB[p.j] = true, true
		x, y := a[p.i], b[p.j]
		it := schema.CompareItem{
			CheckoutN: schema.Ptr(y.N), CheckinN: schema.Ptr(x.N), Part: y.Part, Side: y.Side, Type: y.Type,
			MatchScore:   schema.Ptr(math.Round(p.score*100) / 100),
			CheckinFrame: framePath(ci, x), CheckoutFrame: framePath(co, y), Status: y.Status}
		if p.rej {
			it.CheckinStatus = schema.Rejected
		}
		out.Existing = append(out.Existing, it)
	}
	for j, y := range b {
		if !usedB[j] {
			out.New = append(out.New, schema.CompareItem{CheckoutN: schema.Ptr(y.N), Part: y.Part, Side: y.Side,
				Type: y.Type, CheckinFrame: viewFrame(ci, y), CheckoutFrame: framePath(co, y), Status: schema.Pending})
		}
	}
	for i, x := range a {
		if !usedA[i] && x.Status != schema.Rejected {
			out.NotSeen = append(out.NotSeen, schema.CompareItem{CheckinN: schema.Ptr(x.N), Part: x.Part, Side: x.Side,
				Type: x.Type, CheckinFrame: framePath(ci, x), CheckoutFrame: viewFrame(co, x), Status: x.Status})
		}
	}
	return out, nil
}

// match: same side (BOTH matches either flank) and either the same part or
// diagram points closer than MaxDist (BUMPER_REAR corner vs QUARTER_REAR).
// The score is in [0, 1]: the same type adds a small bonus, capped at 1.
func (g GeoComparer) match(z *schema.ZoneCatalog, x, y schema.Damage) (float64, bool) {
	if !(x.Side == y.Side || x.Side == schema.Both || y.Side == schema.Both) {
		return 0, false
	}
	px, okx := z.Anchor(x.Part, x.Side)
	py, oky := z.Anchor(y.Part, y.Side)
	if x.Diagram != nil {
		px, okx = *x.Diagram, true
	}
	if y.Diagram != nil {
		py, oky = *y.Diagram, true
	}
	d := 1.0
	if okx && oky {
		d = math.Hypot(px.X-py.X, px.Y-py.Y)
	}
	if x.Part == y.Part {
		s := 1 - 0.5*math.Min(1, d/g.MaxDist)
		if x.Type == y.Type {
			s += 0.1
		}
		return math.Min(1, s), true
	}
	if d < g.MaxDist {
		return 0.5 * (1 - d/g.MaxDist), true
	}
	return 0, false
}

func framePath(in *schema.Intake, d schema.Damage) *string {
	if d.Evidence != nil && d.Evidence.OverviewPath != "" {
		return schema.Ptr(d.Evidence.OverviewPath)
	}
	return viewFrame(in, d)
}

// viewFrame: the keyframe of the other video that looks at the same area,
// for the side-by-side decision.
func viewFrame(in *schema.Intake, d schema.Damage) *string {
	want := viewsShowing(d)
	best, bs := "", -1.0
	for _, k := range in.Walk.Keyframes {
		v, ok := ParseView(k.View)
		if !ok || k.Path == "" || !want[v] {
			continue
		}
		if k.Sharpness > bs {
			best, bs = k.Path, k.Sharpness
		}
	}
	if best == "" {
		return nil
	}
	return &best
}

// viewsShowing lists the views from which a part/side is visible.
func viewsShowing(d schema.Damage) map[View]bool {
	g := groupOfPart[d.Part]
	m := map[View]bool{}
	switch {
	case g == "front":
		m[Front] = true
		if d.Side != schema.Right {
			m[FrontLeft] = true
		}
		if d.Side != schema.Left {
			m[FrontRight] = true
		}
	case g == "rear":
		m[Rear] = true
		if d.Side != schema.Right {
			m[RearLeft] = true
		}
		if d.Side != schema.Left {
			m[RearRight] = true
		}
	case d.Side == schema.Left:
		m[LeftV], m[FrontLeft], m[RearLeft] = true, true, true
	case d.Side == schema.Right:
		m[RightV], m[FrontRight], m[RearRight] = true, true, true
	}
	return m
}

package intake

import "math"

// Rect is an axis-aligned box in normalised image coordinates (x,y,w,h).
type Rect struct{ X, Y, W, H float64 }

func RectFrom(b []float64) Rect {
	if len(b) < 4 {
		return Rect{}
	}
	return Rect{b[0], b[1], b[2], b[3]}
}

func (r Rect) Area() float64 { return math.Max(r.W, 0) * math.Max(r.H, 0) }
func (r Rect) CX() float64   { return r.X + r.W/2 }
func (r Rect) CY() float64   { return r.Y + r.H/2 }

func (r Rect) Intersect(o Rect) Rect {
	x0, y0 := math.Max(r.X, o.X), math.Max(r.Y, o.Y)
	x1, y1 := math.Min(r.X+r.W, o.X+o.W), math.Min(r.Y+r.H, o.Y+o.H)
	if x1 <= x0 || y1 <= y0 {
		return Rect{}
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

func (r Rect) Union(o Rect) Rect {
	if r.Area() == 0 {
		return o
	}
	if o.Area() == 0 {
		return r
	}
	x0, y0 := math.Min(r.X, o.X), math.Min(r.Y, o.Y)
	x1, y1 := math.Max(r.X+r.W, o.X+o.W), math.Max(r.Y+r.H, o.Y+o.H)
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

func (r Rect) IoU(o Rect) float64 {
	i := r.Intersect(o).Area()
	u := r.Area() + o.Area() - i
	if u <= 0 {
		return 0
	}
	return i / u
}

// PolyArea is the absolute shoelace area of a simple polygon.
func PolyArea(p [][2]float64) float64 {
	if len(p) < 3 {
		return 0
	}
	s := 0.0
	for i := range p {
		j := (i + 1) % len(p)
		s += p[i][0]*p[j][1] - p[j][0]*p[i][1]
	}
	return math.Abs(s) / 2
}

// ClipPolyRect clips a polygon to a rectangle (Sutherland–Hodgman). Works for
// any simple polygon against a convex clip region; for concave input the
// result can contain degenerate zero-area bridges, which do not change area.
func ClipPolyRect(p [][2]float64, r Rect) [][2]float64 {
	type edge struct {
		inside func(q [2]float64) bool
		cross  func(a, b [2]float64) [2]float64
	}
	lerpX := func(a, b [2]float64, x float64) [2]float64 {
		t := (x - a[0]) / (b[0] - a[0])
		return [2]float64{x, a[1] + t*(b[1]-a[1])}
	}
	lerpY := func(a, b [2]float64, y float64) [2]float64 {
		t := (y - a[1]) / (b[1] - a[1])
		return [2]float64{a[0] + t*(b[0]-a[0]), y}
	}
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	edges := []edge{
		{func(q [2]float64) bool { return q[0] >= x0 }, func(a, b [2]float64) [2]float64 { return lerpX(a, b, x0) }},
		{func(q [2]float64) bool { return q[0] <= x1 }, func(a, b [2]float64) [2]float64 { return lerpX(a, b, x1) }},
		{func(q [2]float64) bool { return q[1] >= y0 }, func(a, b [2]float64) [2]float64 { return lerpY(a, b, y0) }},
		{func(q [2]float64) bool { return q[1] <= y1 }, func(a, b [2]float64) [2]float64 { return lerpY(a, b, y1) }},
	}
	out := p
	for _, e := range edges {
		if len(out) == 0 {
			return nil
		}
		in := out
		out = nil
		prev := in[len(in)-1]
		for _, cur := range in {
			ci, pi := e.inside(cur), e.inside(prev)
			switch {
			case ci && pi:
				out = append(out, cur)
			case ci && !pi:
				out = append(out, e.cross(prev, cur), cur)
			case !ci && pi:
				out = append(out, e.cross(prev, cur))
			}
			prev = cur
		}
	}
	return out
}

// BoxInPoly is the fraction of the box area covered by the polygon (0..1):
// "damage bbox ∩ part mask" normalised by the damage box.
func BoxInPoly(b Rect, poly [][2]float64) float64 {
	if b.Area() <= 0 {
		return 0
	}
	return math.Min(1, PolyArea(ClipPolyRect(poly, b))/b.Area())
}

// Cosine similarity of two equal-length vectors (0 if either is empty/zero).
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

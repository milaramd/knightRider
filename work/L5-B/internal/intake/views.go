package intake

import (
	"math"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

// FrameGeom is what one frame's part masks say about the camera viewpoint.
// All left/right reasoning is here, in the vehicle frame (ARCHITECTURE §3):
// the camera is outside looking in, so if front-ward parts sit on screen-LEFT
// of rear-ward parts the camera sees the vehicle's LEFT flank, whatever the
// walk direction.
type FrameGeom struct {
	Evidence     float64 // 0..1, how much part evidence the frame has
	HasU         bool
	U            float64 // weighted mean longitudinal position (0 front .. 1 rear)
	SideFrac     float64 // weight share of flank parts (doors, mirrors, wheels)
	Sign         int     // +1: u grows to screen-right => LEFT flank; -1 => RIGHT flank; 0 unknown
	SignStrength float64 // 0..1
	fitA, fitB   float64 // u ≈ fitA + fitB*x
	fitOK        bool
	FrontFace    Rect // union bbox of front-face parts in this frame
	RearFace     Rect
}

// UAt predicts the longitudinal position at screen x (used to tell the front
// wheel from the rear one, or a fender from a quarter panel).
func (g FrameGeom) UAt(x float64) (float64, bool) {
	if !g.fitOK {
		return 0, false
	}
	return math.Min(1, math.Max(0, g.fitA+g.fitB*x)), true
}

type viewIdeal struct {
	u, side float64
	sign    int
}

var ideals = [NumViews]viewIdeal{
	ViewFront: {0.08, 0.10, 0}, ViewFrontRight: {0.25, 0.45, -1}, ViewRight: {0.50, 0.85, -1},
	ViewRearRight: {0.75, 0.45, -1}, ViewRear: {0.92, 0.10, 0}, ViewRearLeft: {0.75, 0.45, +1},
	ViewLeft: {0.50, 0.85, +1}, ViewFrontLeft: {0.25, 0.45, +1},
}

// AnalyzeFrame computes the viewpoint geometry from the part instances of one frame.
func AnalyzeFrame(parts []infer.PartSeg) FrameGeom {
	var g FrameGeom
	var wTot, wSide, wU, sx, su float64
	type pt struct{ x, u, w float64 }
	var pts []pt
	for _, p := range parts {
		c := partClassType(p.Class)
		r := RectFrom(p.BBox)
		w := p.Score * math.Sqrt(r.Area())
		if w <= 0 {
			continue
		}
		wTot += w
		if sideClass[c] {
			wSide += w
		}
		switch faceClass[c] {
		case -1:
			g.FrontFace = g.FrontFace.Union(r)
		case +1:
			g.RearFace = g.RearFace.Union(r)
		}
		if u, ok := partU[c]; ok {
			pts = append(pts, pt{r.CX(), u, w})
			wU += w
			sx += w * r.CX()
			su += w * u
		}
	}
	if wTot == 0 {
		return g
	}
	g.Evidence = math.Min(1, wTot/0.15)
	g.SideFrac = wSide / wTot
	if wU > 0 {
		g.HasU = true
		mx, mu := sx/wU, su/wU
		g.U = mu
		var cxx, cuu, cxu float64
		for _, p := range pts {
			cxx += p.w * (p.x - mx) * (p.x - mx)
			cuu += p.w * (p.u - mu) * (p.u - mu)
			cxu += p.w * (p.x - mx) * (p.u - mu)
		}
		cxx, cuu, cxu = cxx/wU, cuu/wU, cxu/wU
		sdx, sdu := math.Sqrt(cxx), math.Sqrt(cuu)
		if len(pts) >= 2 && sdx > 0.03 && sdu > 0.05 {
			r := cxu / (sdx * sdu)
			g.fitB = cxu / cxx
			g.fitA = mu - g.fitB*mx
			g.fitOK = math.Abs(r) > 0.5
			g.SignStrength = math.Abs(r) * math.Min(1, sdu/0.2) * math.Min(1, sdx/0.15)
			if r > 0 {
				g.Sign = +1
			} else if r < 0 {
				g.Sign = -1
			}
		}
	}
	return g
}

// Emission returns per-view log-likelihoods (max = 0) for a frame. A frame
// without part evidence returns a flat row so the HMM carries the state.
func (g FrameGeom) Emission() [NumViews]float64 {
	var em [NumViews]float64
	if g.Evidence == 0 {
		return em
	}
	const sigU, sigS, kSign, kFacePenalty = 0.18, 0.30, 2.5, 1.5
	best := math.Inf(-1)
	for v := View(0); v < NumViews; v++ {
		id := ideals[v]
		ll := -sq(g.SideFrac-id.side) / (2 * sigS * sigS)
		if g.HasU {
			ll -= sq(g.U-id.u) / (2 * sigU * sigU)
		}
		if id.sign == 0 {
			ll -= kFacePenalty * g.SignStrength
		} else {
			ll += kSign * g.SignStrength * float64(g.Sign*id.sign)
		}
		em[v] = g.Evidence * ll
		best = math.Max(best, em[v])
	}
	for v := range em {
		em[v] = math.Max(em[v]-best, -8)
	}
	return em
}

func sq(x float64) float64 { return x * x }

// viewSide is the flank a view sees (LEFT/RIGHT) or CENTER for face-on views.
func viewSide(v View) schema.Side {
	switch v {
	case ViewLeft, ViewFrontLeft, ViewRearLeft:
		return schema.Left
	case ViewRight, ViewFrontRight, ViewRearRight:
		return schema.Right
	}
	return schema.Center
}

func viewEnd(v View) int { // -1 front, +1 rear, 0 flank
	switch v {
	case ViewFront, ViewFrontLeft, ViewFrontRight:
		return -1
	case ViewRear, ViewRearLeft, ViewRearRight:
		return +1
	}
	return 0
}

// Locate assigns the zones.json part, side and a sub-position to a damage box
// in one frame, using that frame's part masks and the smoothed view.
// partConf is the box∩mask coverage of the winning part (0 when the part was
// inferred from geometry only).
func Locate(det Rect, parts []infer.PartSeg, g FrameGeom, v View) (part string, side schema.Side, position *string, partConf float64) {
	bestCls, bestScore := "", 0.0
	var bestBox Rect
	for _, p := range parts {
		c := partClassType(p.Class)
		if _, known := zonePartFor[c]; !known && c != "wheel" {
			continue
		}
		cov := BoxInPoly(det, p.Poly)
		if len(p.Poly) < 3 { // no polygon: fall back to box overlap
			cov = det.Intersect(RectFrom(p.BBox)).Area() / math.Max(det.Area(), 1e-9)
		}
		if s := cov * p.Score; cov >= 0.2 && s > bestScore {
			bestCls, bestScore, partConf, bestBox = c, s, cov, RectFrom(p.BBox)
		}
	}
	cx := det.CX()
	switch {
	case bestCls == "wheel":
		part = "RIM_FRONT"
		if !isFrontAt(cx, g, v) {
			part = "RIM_REAR"
		}
	case bestCls != "":
		part = zonePartFor[bestCls]
	default:
		// Not on any segmented part: Carparts-seg has no fender, quarter,
		// sill or roof classes, so infer from the longitudinal fit.
		part = "OTHER"
		if viewEnd(v) == 0 || g.fitOK {
			if u, ok := g.UAt(cx); ok {
				switch {
				case u < 0.3:
					part = "FENDER_FRONT"
				case u > 0.75:
					part = "QUARTER_REAR"
				case det.Y+det.H > 0.75:
					part = "SILL"
				}
			}
		}
	}
	side = sideFor(part, det, g, v)
	if bestBox.Area() > 0 && det.CY() > bestBox.Y+0.7*bestBox.H {
		position = schema.Ptr("zona baja")
	}
	if (part == "BUMPER_FRONT" || part == "BUMPER_REAR") && (side == schema.Left || side == schema.Right) {
		position = schema.Ptr("esquina")
	}
	return
}

func isFrontAt(x float64, g FrameGeom, v View) bool {
	if u, ok := g.UAt(x); ok {
		return u < 0.5
	}
	switch viewEnd(v) {
	case -1:
		return true
	case +1:
		return false
	}
	if v == ViewLeft { // front on screen-left
		return x < 0.5
	}
	return x > 0.5
}

func sideFor(part string, det Rect, g FrameGeom, v View) schema.Side {
	z, err := schema.Zones()
	if err == nil {
		if p, ok := z.Part(part); ok && !p.Sided {
			return schema.Center
		}
	}
	if s := viewSide(v); s != schema.Center {
		return s
	}
	// Face-on view: position inside the face. Camera in FRONT looks
	// rearward, so screen-right is the vehicle's LEFT; in REAR it is RIGHT.
	face := g.FrontFace
	if viewEnd(v) == +1 {
		face = g.RearFace
	}
	if face.W <= 0 {
		return schema.Center
	}
	rel := (det.CX() - face.X) / face.W
	var right schema.Side = schema.Left
	var left schema.Side = schema.Right
	if viewEnd(v) == +1 {
		right, left = schema.Right, schema.Left
	}
	switch {
	case rel > 0.62:
		return right
	case rel < 0.38:
		return left
	}
	return schema.Center
}

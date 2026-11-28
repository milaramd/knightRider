package intake

import (
	"math"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

// box part with a rectangular polygon.
func bp(cls string, x, y, w, h float64) infer.PartSeg {
	return infer.PartSeg{Class: cls, Score: 0.9, BBox: []float64{x, y, w, h},
		Poly: [][2]float64{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}}}
}

// flipX mirrors a frame horizontally (what the camera sees on the other flank).
func flipX(ps []infer.PartSeg) []infer.PartSeg {
	out := make([]infer.PartSeg, len(ps))
	for i, p := range ps {
		q := p
		q.BBox = []float64{1 - p.BBox[0] - p.BBox[2], p.BBox[1], p.BBox[2], p.BBox[3]}
		q.Poly = nil
		for _, pt := range p.Poly {
			q.Poly = append(q.Poly, [2]float64{1 - pt[0], pt[1]})
		}
		out[i] = q
	}
	return out
}

// Left flank: front of the car on screen-left (ARCHITECTURE §3).
var leftFlank = []infer.PartSeg{
	bp("front_left_light", 0.02, 0.45, 0.08, 0.06), bp("left_mirror", 0.30, 0.35, 0.06, 0.05),
	bp("front_left_door", 0.36, 0.35, 0.18, 0.35), bp("back_left_door", 0.54, 0.35, 0.16, 0.35),
	bp("back_left_light", 0.88, 0.42, 0.08, 0.06), bp("wheel", 0.12, 0.6, 0.14, 0.2), bp("wheel", 0.72, 0.6, 0.14, 0.2),
}

var frontFace = []infer.PartSeg{
	bp("front_light", 0.15, 0.45, 0.15, 0.07), bp("front_light", 0.70, 0.45, 0.15, 0.07),
	bp("front_bumper", 0.12, 0.52, 0.76, 0.2), bp("hood", 0.15, 0.3, 0.7, 0.15), bp("front_glass", 0.22, 0.12, 0.56, 0.18),
}

var rearFace = []infer.PartSeg{
	bp("back_light", 0.12, 0.40, 0.15, 0.08), bp("back_light", 0.73, 0.40, 0.15, 0.08),
	bp("back_bumper", 0.10, 0.52, 0.80, 0.2), bp("tailgate", 0.2, 0.2, 0.6, 0.3), bp("back_glass", 0.25, 0.1, 0.5, 0.15),
}

// Front-left corner: front face on screen-left, left flank on screen-right.
var frontLeftCorner = []infer.PartSeg{
	bp("front_light", 0.05, 0.45, 0.1, 0.06), bp("front_light", 0.3, 0.45, 0.08, 0.06),
	bp("front_bumper", 0.02, 0.5, 0.4, 0.18), bp("hood", 0.1, 0.3, 0.35, 0.15),
	bp("mirror", 0.55, 0.32, 0.06, 0.05), bp("front_door", 0.62, 0.32, 0.3, 0.35), bp("wheel", 0.42, 0.58, 0.14, 0.2),
}

func argmax(e [NumViews]float64) View {
	b := View(0)
	for v := View(1); v < NumViews; v++ {
		if e[v] > e[b] {
			b = v
		}
	}
	return b
}

func TestEmissionArgmax(t *testing.T) {
	cases := []struct {
		name  string
		parts []infer.PartSeg
		want  View
	}{
		{"left flank", leftFlank, ViewLeft},
		{"right flank (mirrored)", flipX(leftFlank), ViewRight},
		{"front face", frontFace, ViewFront},
		{"rear face", rearFace, ViewRear},
		{"front-left corner", frontLeftCorner, ViewFrontLeft},
		{"front-right corner (mirrored)", flipX(frontLeftCorner), ViewFrontRight},
	}
	for _, c := range cases {
		g := AnalyzeFrame(c.parts)
		if got := argmax(g.Emission()); got != c.want {
			t.Errorf("%s: got %v want %v (U=%.2f side=%.2f sign=%d str=%.2f)", c.name, got, c.want, g.U, g.SideFrac, g.Sign, g.SignStrength)
		}
	}
}

func TestEmptyFrameIsFlat(t *testing.T) {
	e := AnalyzeFrame(nil).Emission()
	for _, x := range e {
		if x != 0 {
			t.Fatal("want flat row")
		}
	}
}

func TestLocate(t *testing.T) {
	g := AnalyzeFrame(leftFlank)
	part, side, _, pc := Locate(Rect{0.40, 0.45, 0.05, 0.05}, leftFlank, g, ViewLeft)
	if part != "DOOR_FRONT" || side != schema.Left || pc < 0.99 {
		t.Errorf("door: %s %s %.2f", part, side, pc)
	}
	part, side, _, _ = Locate(Rect{0.15, 0.65, 0.05, 0.05}, leftFlank, g, ViewLeft)
	if part != "RIM_FRONT" || side != schema.Left {
		t.Errorf("front wheel: %s %s", part, side)
	}
	part, _, _, _ = Locate(Rect{0.75, 0.65, 0.05, 0.05}, leftFlank, g, ViewLeft)
	if part != "RIM_REAR" {
		t.Errorf("rear wheel: %s", part)
	}
	// Same frames mirrored = right flank: the wheel on screen-right is the front one.
	rf := flipX(leftFlank)
	gr := AnalyzeFrame(rf)
	part, side, _, _ = Locate(Rect{0.80, 0.65, 0.05, 0.05}, rf, gr, ViewRight)
	if part != "RIM_FRONT" || side != schema.Right {
		t.Errorf("right front wheel: %s %s", part, side)
	}
	// Gap between door and rear light, above the wheel, no mask: quarter panel by u-fit.
	part, _, _, pc = Locate(Rect{0.80, 0.40, 0.04, 0.04}, leftFlank, g, ViewLeft)
	if part != "QUARTER_REAR" || pc != 0 {
		t.Errorf("quarter: %s %.2f", part, pc)
	}
}

func TestLocateFaceSides(t *testing.T) {
	gf := AnalyzeFrame(frontFace)
	// FRONT view: camera looks rearward, screen-right = vehicle LEFT.
	part, side, pos, _ := Locate(Rect{0.80, 0.6, 0.05, 0.05}, frontFace, gf, ViewFront)
	if part != "BUMPER_FRONT" || side != schema.Left || pos == nil || *pos != "esquina" {
		t.Errorf("front bumper screen-right: %s %s %v", part, side, pos)
	}
	_, side, _, _ = Locate(Rect{0.48, 0.6, 0.04, 0.05}, frontFace, gf, ViewFront)
	if side != schema.Center {
		t.Errorf("front bumper centre: %s", side)
	}
	gr := AnalyzeFrame(rearFace)
	// REAR view: screen-right = vehicle RIGHT (elisenda's rear-right corner).
	part, side, _, _ = Locate(Rect{0.80, 0.6, 0.05, 0.05}, rearFace, gr, ViewRear)
	if part != "BUMPER_REAR" || side != schema.Right {
		t.Errorf("rear bumper screen-right: %s %s", part, side)
	}
	// Unsided part -> CENTER even on a flank view.
	part, side, _, _ = Locate(Rect{0.4, 0.3, 0.05, 0.05}, rearFace, gr, ViewRearLeft)
	if part != "TAILGATE" || side != schema.Center {
		t.Errorf("tailgate: %s %s", part, side)
	}
}

func TestGeom(t *testing.T) {
	sq := [][2]float64{{0, 0}, {1, 0}, {1, 1}, {0, 1}}
	if a := PolyArea(sq); a != 1 {
		t.Fatal(a)
	}
	if a := PolyArea(ClipPolyRect(sq, Rect{0.5, 0.5, 1, 1})); math.Abs(a-0.25) > 1e-12 {
		t.Fatal(a)
	}
	tri := [][2]float64{{0, 0}, {1, 0}, {0, 1}}
	if c := BoxInPoly(Rect{0, 0, 1, 1}, tri); math.Abs(c-0.5) > 1e-12 {
		t.Fatal(c)
	}
	// Concave L-shape: area 3 of a 2x2 square with one quadrant missing.
	L := [][2]float64{{0, 0}, {2, 0}, {2, 1}, {1, 1}, {1, 2}, {0, 2}}
	if a := PolyArea(ClipPolyRect(L, Rect{0, 0, 2, 2})); math.Abs(a-3) > 1e-12 {
		t.Fatal(a)
	}
	if a := PolyArea(ClipPolyRect(L, Rect{1, 1, 1, 1})); a > 1e-12 {
		t.Fatal("missing quadrant should be empty", a)
	}
	if c := Cosine([]float32{1, 0}, []float32{1, 0}); c != 1 {
		t.Fatal(c)
	}
	if (Rect{0, 0, 1, 1}).IoU(Rect{0.5, 0, 1, 1}) != 1.0/3 {
		t.Fatal("iou")
	}
}

package intake

import (
	"math"
	"math/rand"
	"testing"
)

func onehot(v View, strength float64) [NumViews]float64 {
	var e [NumViews]float64
	for i := range e {
		e[i] = -strength
	}
	e[v] = 0
	return e
}

func TestRingDist(t *testing.T) {
	cases := []struct {
		a, b View
		d    int
	}{
		{ViewFront, ViewFrontRight, 1}, {ViewFrontRight, ViewFront, -1}, {ViewFrontLeft, ViewFront, 1},
		{ViewFront, ViewFrontLeft, -1}, {ViewFront, ViewRear, 4}, {ViewLeft, ViewRight, 4}, {ViewRear, ViewRear, 0},
		{ViewRearLeft, ViewFrontRight, 4}, {ViewLeft, ViewFront, 2},
	}
	for _, c := range cases {
		if got := ringDist(c.a, c.b); got != c.d && !(abs(c.d) == 4 && abs(got) == 4) {
			t.Errorf("ringDist(%v,%v)=%d want %d", c.a, c.b, got, c.d)
		}
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func TestTransitionRowsNormalised(t *testing.T) {
	lt := DefaultHMM.logTransition()
	for a := View(0); a < NumViews; a++ {
		s := 0.0
		for b := View(0); b < NumViews; b++ {
			s += math.Exp(lt[a][b])
		}
		if math.Abs(s-1) > 1e-9 {
			t.Fatalf("row %v sums to %v", a, s)
		}
	}
}

// A clean clockwise walk with 20% of frames flipped to the opposite side
// (the classic L/R error) and 20% empty frames must come back exact.
func TestViterbiSmoothsFlipsAndGaps(t *testing.T) {
	seq := []View{ViewFront, ViewFrontRight, ViewRight, ViewRearRight, ViewRear, ViewRearLeft, ViewLeft, ViewFrontLeft}
	var truth []View
	for _, v := range seq {
		for i := 0; i < 15; i++ {
			truth = append(truth, v)
		}
	}
	rng := rand.New(rand.NewSource(1))
	em := make([][NumViews]float64, len(truth))
	for i, v := range truth {
		switch r := rng.Float64(); {
		case r < 0.2:
			em[i] = onehot(mirror(v), 2) // wrong side
		case r < 0.4:
			// no evidence: flat row
		default:
			em[i] = onehot(v, 2)
		}
	}
	path := Viterbi(em, DefaultHMM)
	wrong := 0
	for i := range truth {
		if path[i] != truth[i] {
			wrong++
		}
	}
	// Boundaries may shift by a frame or two; anything more is a regression.
	if wrong > 8 {
		t.Fatalf("%d/%d frames wrong after smoothing", wrong, len(truth))
	}
	if d := WalkDirection(path); d != "CW" {
		t.Fatalf("direction %s want CW", d)
	}
	segs := Segments(path, 4)
	if len(segs) != len(seq) {
		t.Fatalf("got %d segments want %d: %+v", len(segs), len(seq), segs)
	}
}

// mirror swaps LEFT and RIGHT (vehicle frame), keeping FRONT/REAR.
func mirror(v View) View {
	return View((int(NumViews) - int(v)) % int(NumViews))
}

func TestMirror(t *testing.T) {
	if mirror(ViewLeft) != ViewRight || mirror(ViewFrontLeft) != ViewFrontRight || mirror(ViewFront) != ViewFront || mirror(ViewRear) != ViewRear {
		t.Fatal("mirror broken")
	}
}

func TestWalkDirectionCCW(t *testing.T) {
	path := []View{ViewRear, ViewRear, ViewRearLeft, ViewLeft, ViewLeft, ViewFrontLeft, ViewFront}
	if d := WalkDirection(path); d != "CW" {
		// REAR -> REAR_LEFT -> LEFT -> FRONT_LEFT -> FRONT is clockwise seen from above
		// (front at top, vehicle left on the viewer's left).
		t.Fatalf("got %s", d)
	}
	rev := []View{ViewFront, ViewFrontLeft, ViewLeft, ViewRearLeft, ViewRear}
	if d := WalkDirection(rev); d != "CCW" {
		t.Fatalf("got %s", d)
	}
	if d := WalkDirection([]View{ViewLeft, ViewLeft, ViewFrontLeft, ViewLeft}); d != "UNKNOWN" {
		t.Fatalf("got %s", d)
	}
}

func TestViterbiEmpty(t *testing.T) {
	if Viterbi(nil, DefaultHMM) != nil {
		t.Fatal("want nil")
	}
	p := Viterbi(make([][NumViews]float64, 5), DefaultHMM)
	for _, v := range p[1:] {
		if v != p[0] {
			t.Fatal("flat evidence should keep one state")
		}
	}
}

func TestSegmentsAbsorbsFlicker(t *testing.T) {
	path := []View{ViewLeft, ViewLeft, ViewLeft, ViewRight, ViewLeft, ViewLeft, ViewRear, ViewRear, ViewRear}
	s := Segments(path, 2)
	if len(s) != 2 || s[0].View != ViewLeft || s[0].End != 5 || s[1].View != ViewRear {
		t.Fatalf("%+v", s)
	}
	if v, err := ParseView("REAR_LEFT"); err != nil || v != ViewRearLeft {
		t.Fatal(v, err)
	}
}

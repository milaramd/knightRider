package intake

import (
	"math"

	"github.com/marcel/rodi-vision/internal/schema"
)

// TapZone is what a receptionist tap auto-fills.
type TapZone struct {
	Part     string      `json:"part"`
	Side     schema.Side `json:"side"`
	Position string      `json:"position"`
}

// ZoneFromTap maps a tap at (x, y) ∈ [0,1]² on an upright keyframe of the
// given view to a part/side/position. It assumes the car roughly fills the
// frame (the strip shows sector keyframes). The receptionist can still
// change the part with one chip; the SIDE is what must never be wrong, and
// it comes from the view (screen rule) plus, on FRONT/REAR, from the tap x:
// facing the FRONT, the vehicle's RIGHT is on screen-left; facing the REAR,
// the vehicle's LEFT is on screen-left.
//
// Mirrored in web/src/l5/zonemap.ts — keep both in sync (cases in
// testdata/l5/tapzone_cases.json are checked by the Go test).
func ZoneFromTap(v View, x, y float64) TapZone {
	x, y = clamp(x, 0, 1), clamp(y, 0, 1)
	switch v {
	case Front:
		return frontFace(sideFromFrontX(x), y)
	case Rear:
		return rearFace(sideFromRearX(x), y)
	case LeftV:
		return flank(schema.Left, x, y)
	case RightV:
		return flank(schema.Right, 1-x, y)
	case FrontLeft: // front face on screen-left, left flank on screen-right
		if x < 0.45 {
			return frontFace(schema.Left, y)
		}
		return flank(schema.Left, (x-0.45)/0.55*0.6, y)
	case FrontRight: // front face on screen-right
		if x > 0.55 {
			return frontFace(schema.Right, y)
		}
		return flank(schema.Right, (0.55-x)/0.55*0.6, y)
	case RearLeft: // rear face on screen-right, left flank on screen-left
		if x > 0.55 {
			return rearFace(schema.Left, y)
		}
		return flank(schema.Left, 1-(0.55-x)/0.55*0.6, y)
	case RearRight: // rear face on screen-left
		if x < 0.45 {
			return rearFace(schema.Right, y)
		}
		return flank(schema.Right, 1-(x-0.45)/0.55*0.6, y)
	}
	return TapZone{Part: "OTHER", Side: schema.Center}
}

func sideFromFrontX(x float64) schema.Side {
	switch {
	case x < 0.35:
		return schema.Right
	case x > 0.65:
		return schema.Left
	}
	return schema.Center
}

func sideFromRearX(x float64) schema.Side {
	switch {
	case x < 0.35:
		return schema.Left
	case x > 0.65:
		return schema.Right
	}
	return schema.Center
}

func frontFace(side schema.Side, y float64) TapZone {
	switch {
	case y < 0.3:
		return TapZone{Part: "WINDSHIELD", Side: schema.Center}
	case y < 0.55:
		return TapZone{Part: "BONNET", Side: side, Position: lateral(side)}
	case y < 0.7 && side != schema.Center:
		return TapZone{Part: "HEADLIGHT", Side: side}
	}
	pos := "centro"
	if side != schema.Center {
		pos = "esquina"
	}
	return TapZone{Part: "BUMPER_FRONT", Side: side, Position: pos}
}

func rearFace(side schema.Side, y float64) TapZone {
	switch {
	case y < 0.35:
		return TapZone{Part: "REAR_WINDOW", Side: schema.Center}
	case y < 0.6 && side != schema.Center:
		return TapZone{Part: "TAILLIGHT", Side: side}
	case y < 0.6:
		return TapZone{Part: "TAILGATE", Side: schema.Center}
	}
	pos := "centro"
	if side != schema.Center {
		pos = "esquina"
	}
	return TapZone{Part: "BUMPER_REAR", Side: side, Position: pos}
}

func lateral(side schema.Side) string {
	if side == schema.Center {
		return "zona central"
	}
	return "lateral"
}

// flank: along = 0 at the front end of the side, 1 at the rear end.
func flank(side schema.Side, along, y float64) TapZone {
	along = clamp(along, 0, 1)
	vert := ""
	switch {
	case y > 0.65:
		vert = "zona baja"
	case y < 0.4:
		vert = "zona alta"
	}
	switch {
	case y < 0.18:
		return TapZone{Part: "ROOF_EDGE", Side: side}
	case y > 0.7 && along < 0.22:
		return TapZone{Part: "RIM_FRONT", Side: side}
	case y > 0.7 && along > 0.78:
		return TapZone{Part: "RIM_REAR", Side: side}
	case y > 0.82:
		return TapZone{Part: "SILL", Side: side}
	case along < 0.22:
		return TapZone{Part: "FENDER_FRONT", Side: side, Position: vert}
	case y < 0.4:
		return TapZone{Part: "SIDE_WINDOW", Side: side}
	case along < 0.5:
		return TapZone{Part: "DOOR_FRONT", Side: side, Position: vert}
	case along < 0.78:
		return TapZone{Part: "DOOR_REAR", Side: side, Position: vert}
	}
	return TapZone{Part: "QUARTER_REAR", Side: side, Position: vert}
}

// ZoneFromDiagram returns the part/side whose top-view anchor is nearest to
// a tap on the diagram (front at the top, x=0 = vehicle LEFT).
func ZoneFromDiagram(z *schema.ZoneCatalog, x, y float64) TapZone {
	best, bd := TapZone{Part: "OTHER", Side: schema.Center}, math.Inf(1)
	for _, p := range z.Parts {
		if p.Part == "OTHER" {
			continue
		}
		for s, a := range p.Anchors {
			if d := math.Hypot(a[0]-x, a[1]-y); d < bd {
				bd = d
				best = TapZone{Part: p.Part, Side: schema.Side(s)}
			}
		}
	}
	return best
}

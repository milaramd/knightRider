package tyrecode

import "github.com/marcel/rodi-vision/internal/schema"

// plausibility scores a parse in [0,1] for L2 candidate ranking:
//
//	size (width+aspect+rim valid)      0.45
//	load index in table                0.15
//	speed symbol in table              0.15
//	DOT date valid and not in future   0.15
//	load index consistent with width   0.10
//
// then multiplied by the parse confidence (repairs, assumptions, junk), so a
// string that needed OCR repair always loses to an equivalent clean one.
// Partial strings (size only, DOT only) get partial credit.
func plausibility(r *schema.TyreResult) float64 {
	s := 0.0
	if r.WidthMM != nil && r.RimIn != nil {
		s += 0.30
		if !contains(r.Warnings, "WIDTH_UNUSUAL") && !contains(r.Warnings, "RIM_UNUSUAL") {
			s += 0.05
		}
		if r.AspectPct != nil && !contains(r.Warnings, "ASPECT_UNUSUAL") {
			s += 0.10
		}
	}
	if r.LoadKG != nil {
		s += 0.15
	}
	if r.SpeedKMH != nil && r.SpeedSymbol != nil {
		s += 0.15
	}
	if r.ManufacturedOn != nil && r.AgeYears != nil {
		s += 0.15
	} else if r.DOTWeek != nil && !contains(r.Warnings, "DOT_WEEK_INVALID") {
		s += 0.05
	}
	if r.WidthMM != nil && r.LoadIndex != nil {
		// Loose band fitted by hand on common passenger/van sizes
		// (155→79, 205→91, 235/35→91, 265/70→115, 215C→109): LI within
		// [0.3·w+20, 0.3·w+65]. A bonus only; never used to reject.
		lo, hi := 0.3*float64(*r.WidthMM)+20, 0.3*float64(*r.WidthMM)+65
		if li := float64(*r.LoadIndex); li >= lo && li <= hi {
			s += 0.10
		}
	}
	c := 0.0
	if r.Confidence != nil {
		c = *r.Confidence
	}
	if !r.OK && r.DOTWeek != nil {
		c = 1 // DOT-only partial: score on the DOT credit alone
	}
	return round2(s * c)
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

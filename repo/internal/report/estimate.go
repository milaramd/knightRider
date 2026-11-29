package report

import "math"

// EstimateParams are ASSUMPTIONS, not measurements. Every sentence built from
// them is marked estimate=true and says "Estimación … supone N km al mes".
//
// Defaults (to be confirmed with RODI on Saturday):
//   - KmPerMonth 1000: ~12 000 km/year, a round figure for a private car in
//     Spain. Override per vehicle when the odometer history is known.
//   - Wear rate 0.08–0.21 mm per 1000 km: a tyre going from ~8 mm (new) to
//     1.6 mm (legal limit) over 80 000 km (slow) … 30 000 km (fast).
//     6.4 mm / 80 = 0.08, 6.4 mm / 30 = 0.213.
type EstimateParams struct {
	KmPerMonth     float64
	WearMinPer1000 float64 // mm per 1000 km, slow wear
	WearMaxPer1000 float64 // mm per 1000 km, fast wear
	TargetMM       float64 // estimate months until min tread reaches this
	MaxMonthsShown int     // cap for the upper bound (tyre age dominates beyond)
}

func DefaultEstimateParams() EstimateParams {
	return EstimateParams{KmPerMonth: 1000, WearMinPer1000: 0.08, WearMaxPer1000: 0.21, TargetMM: 3.0, MaxMonthsShown: 60}
}

// MonthsToTarget returns a [lo, hi] month range until minMM reaches TargetMM,
// or ok=false when the tread is already at/below the target or params are
// unusable. lo uses the fast wear rate (floored), hi the slow one (ceiled).
func (p EstimateParams) MonthsToTarget(minMM float64) (lo, hi int, ok bool) {
	if p.KmPerMonth <= 0 || p.WearMinPer1000 <= 0 || p.WearMaxPer1000 < p.WearMinPer1000 {
		return 0, 0, false
	}
	margin := minMM - p.TargetMM
	if !(margin > 0) {
		return 0, 0, false
	}
	perMonthFast := p.WearMaxPer1000 * p.KmPerMonth / 1000
	perMonthSlow := p.WearMinPer1000 * p.KmPerMonth / 1000
	lo = int(math.Floor(margin / perMonthFast))
	hi = int(math.Ceil(margin / perMonthSlow))
	if p.MaxMonthsShown > 0 && hi > p.MaxMonthsShown {
		hi = p.MaxMonthsShown
	}
	if lo > hi {
		lo = hi
	}
	return lo, hi, true
}

// Measured returns params that apply one measured wear rate (mm per month,
// from the vehicle's previous visit) instead of the assumed km/month range,
// so MonthsToTarget stays the single months-to-change computation. lo and hi
// then differ only by rounding. The cap is kept (default when unset).
func (p EstimateParams) Measured(mmPerMonth, targetMM float64) EstimateParams {
	capM := p.MaxMonthsShown
	if capM <= 0 {
		capM = DefaultEstimateParams().MaxMonthsShown
	}
	return EstimateParams{KmPerMonth: 1000, WearMinPer1000: mmPerMonth, WearMaxPer1000: mmPerMonth, TargetMM: targetMM, MaxMonthsShown: capM}
}

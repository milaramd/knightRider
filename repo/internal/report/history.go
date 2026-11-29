package report

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Wear since the previous visit. Only numbers measured on both visits are
// compared; the months figures reuse EstimateParams.MonthsToTarget with the
// measured rate (EstimateParams.Measured) and are always labelled estimates.
// MinHistoryDays: an earlier inspection closer than this is the same stay (a
// check-out, a re-check), not a previous visit: the change would be noise.
const MinHistoryDays = 14

const (
	minHistoryDays = MinHistoryDays
	minRateDays    = 60    // a wear rate needs at least two months between visits
	minRateWearT   = 3     // tenths: less than 0,3 mm of wear is within measurement noise
	maxRateT       = 10    // tenths per month: over 1 mm a month is not plausible road wear
	tyreChangedT   = 10    // tread grew by 1,0 mm or more: not the same tyre (or not comparable)
	daysPerMonth   = 30.44 // mean month
)

// PreviousFromReport takes the wheels with a tread minimum from an earlier
// frozen CUSTOMER report. nil when it has none (nothing to compare with).
func PreviousFromReport(date time.Time, r *schema.Report) *PreviousVisit {
	if r == nil || date.IsZero() {
		return nil
	}
	pv := &PreviousVisit{Date: date, Wheels: map[schema.WheelPos]PreviousWheel{}}
	for _, pos := range schema.WheelPositions {
		w, ok := r.Wheels[pos]
		if !ok || w.MinMM == nil || math.IsNaN(*w.MinMM) {
			continue
		}
		pw := PreviousWheel{MinMM: *w.MinMM}
		if w.Tyre != nil {
			pw.DOTWeek, pw.DOTYear = w.Tyre.DOTWeek, w.Tyre.DOTYear
		}
		pv.Wheels[pos] = pw
	}
	if len(pv.Wheels) == 0 {
		return nil
	}
	return pv
}

func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// history compares the current wheels with the previous visit. inspected is
// the day the current wheels were measured: the interval (days, rate, "hace N
// meses", the minimum-gap guards) runs between the two measurements, never to
// the day the report is built. nil when there is no previous visit, it is too
// recent, or no wheel was measured on both visits.
func (e engine) history(prev *PreviousVisit, inspected time.Time, wheels map[schema.WheelPos]schema.WheelReport) *schema.WearHistory {
	if prev == nil || prev.Date.IsZero() {
		return nil
	}
	pd := dayOf(prev.Date)
	days := int(math.Round(dayOf(inspected).Sub(pd).Hours() / 24))
	if days < minHistoryDays {
		return nil
	}
	date := pd.Format("02/01/2006")
	h := &schema.WearHistory{PreviousDate: pd.Format("2006-01-02"), Days: days, Wheels: map[schema.WheelPos]schema.WheelWear{}}
	months := float64(days) / daysPerMonth
	for _, pos := range schema.WheelPositions {
		pw, ok := prev.Wheels[pos]
		cur := wheels[pos]
		if !ok || cur.MinMM == nil || tenths(pw.MinMM) < 0 || tenths(pw.MinMM) > maxPlausibleT {
			continue
		}
		ww := schema.WheelWear{PreviousMM: round1(pw.MinMM), MinMM: *cur.MinMM}
		ww.DeltaMM = round1(ww.MinMM - ww.PreviousMM)
		dT := tenths(ww.DeltaMM)
		dotChanged := cur.Tyre != nil && cur.Tyre.DOTWeek != nil && cur.Tyre.DOTYear != nil &&
			pw.DOTWeek != nil && pw.DOTYear != nil &&
			(*cur.Tyre.DOTWeek != *pw.DOTWeek || *cur.Tyre.DOTYear != *pw.DOTYear)
		ww.TyreChanged = dotChanged || dT >= tyreChangedT
		switch {
		case dotChanged:
			ww.TextES = fmt.Sprintf("Neumático distinto al de la visita del %s (entonces %s, ahora %s).", date, mmES(&ww.PreviousMM), mmES(&ww.MinMM))
			ww.TextCA = fmt.Sprintf("Pneumàtic diferent del de la visita del %s (llavors %s, ara %s).", date, mmES(&ww.PreviousMM), mmES(&ww.MinMM))
		case ww.TyreChanged:
			ww.TextES = fmt.Sprintf("Más dibujo que en la visita del %s (entonces %s, ahora %s): probablemente se cambió el neumático.", date, mmES(&ww.PreviousMM), mmES(&ww.MinMM))
			ww.TextCA = fmt.Sprintf("Més dibuix que a la visita del %s (llavors %s, ara %s): probablement es va canviar el pneumàtic.", date, mmES(&ww.PreviousMM), mmES(&ww.MinMM))
		case dT == 0:
			ww.TextES = fmt.Sprintf("Sin cambios desde la visita del %s (%s).", date, mmES(&ww.PreviousMM))
			ww.TextCA = fmt.Sprintf("Sense canvis des de la visita del %s (%s).", date, mmES(&ww.PreviousMM))
		case dT > 0:
			ww.TextES = fmt.Sprintf("%s desde la visita del %s (antes %s): dentro del margen de medida.", signedMM(ww.DeltaMM), date, mmES(&ww.PreviousMM))
			ww.TextCA = fmt.Sprintf("%s des de la visita del %s (abans %s): dins del marge de mesura.", signedMM(ww.DeltaMM), date, mmES(&ww.PreviousMM))
		default:
			ww.TextES = fmt.Sprintf("%s desde la visita del %s (antes %s).", signedMM(ww.DeltaMM), date, mmES(&ww.PreviousMM))
			ww.TextCA = fmt.Sprintf("%s des de la visita del %s (abans %s).", signedMM(ww.DeltaMM), date, mmES(&ww.PreviousMM))
		}
		if !ww.TyreChanged && days >= minRateDays && -dT >= minRateWearT {
			rate := math.Round(-ww.DeltaMM/months*100) / 100
			if rate > 0 && int(math.Round(rate*10)) <= maxRateT {
				ww.MMPerMonth = &rate
				ww.MonthsTo3 = e.monthsAt(rate, 3.0, ww.MinMM)
				ww.MonthsTo16 = e.monthsAt(rate, 1.6, ww.MinMM)
				es, ca := wearEstimateText(ww, e.est.Measured(rate, 0).MaxMonthsShown)
				ww.TextES += es
				ww.TextCA += ca
			}
		}
		h.Wheels[pos] = ww
	}
	if len(h.Wheels) == 0 {
		return nil
	}
	ago, agoCA := fmt.Sprintf("hace %d días", days), fmt.Sprintf("fa %d dies", days)
	if days >= minRateDays {
		m := int(months) // completed months: 262 days is "hace 8 meses"
		ago, agoCA = fmt.Sprintf("hace %d meses", m), fmt.Sprintf("fa %d mesos", m)
		if m == 1 {
			ago, agoCA = "hace 1 mes", "fa 1 mes"
		}
	}
	h.TextES = fmt.Sprintf("Comparado con su visita anterior del %s (%s).", date, ago)
	h.TextCA = fmt.Sprintf("Comparat amb la seva visita anterior del %s (%s).", date, agoCA)
	return h
}

// monthsAt: months until minMM reaches target at the measured rate.
func (e engine) monthsAt(rate, target, minMM float64) *[2]int {
	lo, hi, ok := e.est.Measured(rate, target).MonthsToTarget(minMM)
	if !ok {
		return nil
	}
	return &[2]int{lo, hi}
}

func wearEstimateText(ww schema.WheelWear, capM int) (es, ca string) {
	es = fmt.Sprintf(" Desgaste medido: %s mm al mes.", num2ES(*ww.MMPerMonth))
	ca = fmt.Sprintf(" Desgast mesurat: %s mm al mes.", num2ES(*ww.MMPerMonth))
	var pes, pca []string
	if m := ww.MonthsTo3; m != nil {
		pes = append(pes, "3 mm "+monthsES(m[0], m[1], capM))
		pca = append(pca, "3 mm "+monthsCA(m[0], m[1], capM))
	}
	if m := ww.MonthsTo16; m != nil {
		pes = append(pes, "1,6 mm "+monthsES(m[0], m[1], capM))
		pca = append(pca, "1,6 mm "+monthsCA(m[0], m[1], capM))
	}
	if len(pes) > 0 {
		es += " Estimación a ese ritmo: llegaría a " + strings.Join(pes, " y a ") + "."
		ca += " Estimació a aquest ritme: arribaria a " + strings.Join(pca, " i a ") + "."
	}
	return es, ca
}

// monthsES renders a [lo, hi] month range: "en unos 7 meses", "en 7–8 meses".
func monthsES(lo, hi, capM int) string {
	switch {
	case capM > 0 && hi >= capM:
		return fmt.Sprintf("en más de %d años", capM/12)
	case lo <= 0:
		if hi <= 1 {
			return "en menos de 1 mes"
		}
		return fmt.Sprintf("en menos de %d meses", hi)
	case lo == hi && lo == 1:
		return "en 1 mes"
	case lo == hi:
		return fmt.Sprintf("en unos %d meses", lo)
	}
	return fmt.Sprintf("en %d–%d meses", lo, hi)
}

func monthsCA(lo, hi, capM int) string {
	switch {
	case capM > 0 && hi >= capM:
		return fmt.Sprintf("en més de %d anys", capM/12)
	case lo <= 0:
		if hi <= 1 {
			return "en menys d'1 mes"
		}
		return fmt.Sprintf("en menys de %d mesos", hi)
	case lo == hi && lo == 1:
		return "en 1 mes"
	case lo == hi:
		return fmt.Sprintf("en uns %d mesos", lo)
	}
	return fmt.Sprintf("en %d–%d mesos", lo, hi)
}

// measuredPlanText replaces the assumption-based AXLE_*_PLAN estimate when a
// wheel of the axle has a measured wear rate (the faster one, to be safe).
func (e engine) measuredPlanText(h *schema.WearHistory, a axleDef, minMM *float64) (es, ca string, ok bool) {
	if h == nil || minMM == nil {
		return "", "", false
	}
	var rate float64
	for _, p := range []schema.WheelPos{a.left, a.right} {
		if w, ok := h.Wheels[p]; ok && w.MMPerMonth != nil && *w.MMPerMonth > rate {
			rate = *w.MMPerMonth
		}
	}
	if rate <= 0 {
		return "", "", false
	}
	p := e.est.Measured(rate, 3.0)
	lo, hi, ok := p.MonthsToTarget(*minMM)
	if !ok {
		return "", "", false
	}
	d := h.PreviousDate
	if t, err := time.Parse("2006-01-02", d); err == nil {
		d = t.Format("02/01/2006")
	}
	return fmt.Sprintf(" Estimación según el desgaste medido desde la visita del %s (%s mm al mes): llegaría a 3 mm %s.", d, num2ES(rate), monthsES(lo, hi, p.MaxMonthsShown)),
		fmt.Sprintf(" Estimació segons el desgast mesurat des de la visita del %s (%s mm al mes): arribaria a 3 mm %s.", d, num2ES(rate), monthsCA(lo, hi, p.MaxMonthsShown)), true
}

// signedMM: -1.2 -> "−1,2 mm", 0.3 -> "+0,3 mm" (typographic minus).
func signedMM(v float64) string {
	if v < 0 {
		return "−" + numES(-v) + " mm"
	}
	return "+" + numES(v) + " mm"
}

// num2ES: 0.15 -> "0,15".
func num2ES(v float64) string { return strings.Replace(fmt.Sprintf("%.2f", v), ".", ",", 1) }

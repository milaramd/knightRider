package report

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tread"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

// Thresholds. Changing one is a behaviour change: update rules_test.go and the
// L4 doc in the same commit. Units: mm, years.
const (
	AlignmentDiffMM    = 1.5 // |inner-outer| > this => ALIGNMENT_CHECK (ARCHITECTURE ruling 15)
	InflationDiffMM    = 1.0 // centre vs both shoulders
	AxleSideDiffMM     = 2.0 // |left-right| min_mm on one axle => AXLE_*_SIDE_DIFF
	AgeWarnYears       = 6
	AgeReplaceYears    = 10
	LowConfidence      = 0.5 // AUTO tread below this => LOW_CONFIDENCE_MEASUREMENT
	BorderlineMarginMM = 0.5 // AUTO tread within this of a traffic-light threshold => STATUS_BORDERLINE
)

// Stable rule codes. Never rename one: the jury demo, the UI copy and tests key on them.
const (
	CodeReplaceNowFront = "AXLE_FRONT_REPLACE_NOW"
	CodeReplaceNowRear  = "AXLE_REAR_REPLACE_NOW"
	CodeReplaceFront    = "AXLE_FRONT_REPLACE"
	CodeReplaceRear     = "AXLE_REAR_REPLACE"
	CodePlanFront       = "AXLE_FRONT_PLAN"
	CodePlanRear        = "AXLE_REAR_PLAN"
	CodeSideDiffFront   = "AXLE_FRONT_SIDE_DIFF"
	CodeSideDiffRear    = "AXLE_REAR_SIDE_DIFF"
	CodeMismatchFront   = "AXLE_FRONT_MISMATCH"
	CodeMismatchRear    = "AXLE_REAR_MISMATCH"
	CodeAlignment       = "ALIGNMENT_CHECK"
	CodeOverinflation   = "OVERINFLATION"
	CodeUnderinflation  = "UNDERINFLATION"
	CodeAgeWarn         = "TYRE_AGE_WARN"
	CodeAgeReplace      = "TYRE_AGE_REPLACE"
	CodeNewToRear       = "NEW_TYRES_TO_REAR"
	CodeMissingTread    = "TREAD_NOT_MEASURED"
	CodeLowConfidence   = "LOW_CONFIDENCE_MEASUREMENT"
	CodeBorderline      = "STATUS_BORDERLINE"
	CodeAllOK           = "ALL_OK"
)

// Priorities, most important first.
const (
	PrioUrgent = "URGENT"
	PrioAction = "ACTION"
	PrioAdvice = "ADVICE"
	PrioInfo   = "INFO"
)

// Wear patterns (rodi.report.v1 wheel.wear_pattern).
const (
	WearEven      = "EVEN"
	WearInner     = "INNER"
	WearOuter     = "OUTER"
	WearCenter    = "CENTER"
	WearShoulders = "SHOULDERS"
	WearUnknown   = "UNKNOWN"
)

type engine struct{ now func() time.Time }

// NewEngine returns the deterministic L4 rule engine. No I/O, no randomness;
// only generated_at depends on the clock.
func NewEngine() Engine { return engine{now: time.Now} }

type axleDef struct {
	key, scope  string
	left, right schema.WheelPos
	nameES      string
	nameCA      string
	replaceNow  string
	replace     string
	plan        string
	sideDiff    string
	mismatch    string
}

var axles = []axleDef{
	{"front", "AXLE_FRONT", schema.FL, schema.FR, "eje delantero", "eix davanter",
		CodeReplaceNowFront, CodeReplaceFront, CodePlanFront, CodeSideDiffFront, CodeMismatchFront},
	{"rear", "AXLE_REAR", schema.RL, schema.RR, "eje trasero", "eix posterior",
		CodeReplaceNowRear, CodeReplaceRear, CodePlanRear, CodeSideDiffRear, CodeMismatchRear},
}

var wheelNameES = map[schema.WheelPos]string{
	schema.FL: "delantera izquierda", schema.FR: "delantera derecha",
	schema.RL: "trasera izquierda", schema.RR: "trasera derecha",
}
var wheelNameCA = map[schema.WheelPos]string{
	schema.FL: "davantera esquerra", schema.FR: "davantera dreta",
	schema.RL: "posterior esquerra", schema.RR: "posterior dreta",
}

// severity orders statuses for "worst of". UNKNOWN ranks above OK so that a
// missing wheel can never make an axle or the car look fine.
func severity(s schema.TreadStatus) int {
	switch s {
	case schema.Illegal:
		return 4
	case schema.Change:
		return 3
	case schema.Plan:
		return 2
	case schema.Unknown:
		return 1
	}
	return 0
}

func worst(ss ...schema.TreadStatus) schema.TreadStatus {
	w := schema.OK
	for _, s := range ss {
		if severity(s) > severity(w) {
			w = s
		}
	}
	return w
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// mmES formats 2.7 as "2,7 mm" (Spanish/Catalan decimal comma).
func mmES(v float64) string {
	return strings.Replace(fmt.Sprintf("%.1f mm", round1(v)), ".", ",", 1)
}

func (e engine) Build(ctx context.Context, in Input) (*schema.Report, error) {
	ref := in.RefDate
	if ref.IsZero() {
		ref = e.now().UTC()
	}
	lang := in.Lang
	if lang != "ca" {
		lang = "es"
	}
	r := &schema.Report{
		Envelope:        schema.Envelope{Schema: schema.ReportV1, Level: 4, Element: in.Element, OK: true},
		GeneratedAt:     e.now().UTC().Format(time.RFC3339),
		RefDate:         ref.Format("2006-01-02"),
		Lang:            lang,
		Vehicle:         in.Vehicle,
		Wheels:          map[schema.WheelPos]schema.WheelReport{},
		Axles:           map[string]schema.AxleReport{},
		Recommendations: []schema.Recommendation{},
	}
	var recs []schema.Recommendation
	add := func(code, prio, scope, es, ca string) {
		recs = append(recs, schema.Recommendation{Code: code, Priority: prio, Scope: scope, TextES: es, TextCA: ca})
	}

	// ---- per wheel ----
	for _, pos := range schema.WheelPositions {
		w := buildWheel(pos, in.Wheels[pos], ref)
		r.Wheels[pos] = w
		p := string(pos)
		nes, nca := wheelNameES[pos], wheelNameCA[pos]

		if w.MinMM == nil {
			add(CodeMissingTread, PrioInfo, p,
				fmt.Sprintf("Rueda %s: no se ha podido medir la profundidad. Pida que la midan con profundímetro.", nes),
				fmt.Sprintf("Roda %s: no s'ha pogut mesurar la profunditat. Demaneu que la mesurin amb profundímetre.", nca))
		} else if w.TreadSource == "AUTO" {
			if w.TreadConfidence != nil && *w.TreadConfidence < LowConfidence {
				add(CodeLowConfidence, PrioInfo, p,
					fmt.Sprintf("Rueda %s: medición automática con confianza baja. Recomendamos confirmarla con profundímetro.", nes),
					fmt.Sprintf("Roda %s: mesura automàtica amb confiança baixa. Recomanem confirmar-la amb profundímetre.", nca))
			} else if th, ok := nearThreshold(*w.MinMM); ok {
				add(CodeBorderline, PrioInfo, p,
					fmt.Sprintf("Rueda %s: %s está cerca del límite de %s; una medición con profundímetro puede cambiar el color.", nes, mmES(*w.MinMM), mmES(th)),
					fmt.Sprintf("Roda %s: %s és a prop del límit de %s; una mesura amb profundímetre pot canviar el color.", nca, mmES(*w.MinMM), mmES(th)))
			}
		}

		if w.InnerMM != nil && w.OuterMM != nil && math.Abs(*w.InnerMM-*w.OuterMM) > AlignmentDiffMM {
			edgeES, edgeCA := "interior", "interior"
			if *w.OuterMM < *w.InnerMM {
				edgeES, edgeCA = "exterior", "exterior"
			}
			add(CodeAlignment, PrioAdvice, p,
				fmt.Sprintf("Rueda %s: desgaste irregular, más gastada por el lado %s (%s de diferencia). Recomendamos revisar la alineación (paralelo).", nes, edgeES, mmES(math.Abs(*w.InnerMM-*w.OuterMM))),
				fmt.Sprintf("Roda %s: desgast irregular, més gastada pel costat %s (%s de diferència). Recomanem revisar l'alineació (paral·lel).", nca, edgeCA, mmES(math.Abs(*w.InnerMM-*w.OuterMM))))
		}
		if w.InnerMM != nil && w.CenterMM != nil && w.OuterMM != nil {
			i, c, o := *w.InnerMM, *w.CenterMM, *w.OuterMM
			if c < i-InflationDiffMM && c < o-InflationDiffMM {
				add(CodeOverinflation, PrioAdvice, p,
					fmt.Sprintf("Rueda %s: el centro está más gastado que los lados. Suele indicar presión demasiado alta; revise la presión.", nes),
					fmt.Sprintf("Roda %s: el centre està més gastat que els costats. Sol indicar pressió massa alta; reviseu la pressió.", nca))
			} else if i < c-InflationDiffMM && o < c-InflationDiffMM {
				add(CodeUnderinflation, PrioAdvice, p,
					fmt.Sprintf("Rueda %s: los dos lados están más gastados que el centro. Suele indicar presión baja; revise la presión.", nes),
					fmt.Sprintf("Roda %s: els dos costats estan més gastats que el centre. Sol indicar pressió baixa; reviseu la pressió.", nca))
			}
		}
		if w.Tyre != nil && w.Tyre.AgeYears != nil {
			age := *w.Tyre.AgeYears
			switch {
			case age >= AgeReplaceYears:
				add(CodeAgeReplace, PrioAction, p,
					fmt.Sprintf("Rueda %s: el neumático tiene %d años. La goma se endurece y agrieta con el tiempo; recomendamos cambiarlo aunque tenga dibujo.", nes, age),
					fmt.Sprintf("Roda %s: el pneumàtic té %d anys. La goma s'endureix i s'esquerda amb el temps; recomanem canviar-lo encara que tingui dibuix.", nca, age))
			case age >= AgeWarnYears:
				add(CodeAgeWarn, PrioAdvice, p,
					fmt.Sprintf("Rueda %s: el neumático tiene %d años. Conviene revisar que no tenga grietas en el flanco.", nes, age),
					fmt.Sprintf("Roda %s: el pneumàtic té %d anys. Convé revisar que no tingui esquerdes al flanc.", nca, age))
			}
		}
	}

	// ---- per axle ----
	replaced := map[string]bool{}
	for _, a := range axles {
		lw, rw := r.Wheels[a.left], r.Wheels[a.right]
		ar := schema.AxleReport{Status: worst(lw.Status, rw.Status), Action: "NONE"}
		if lw.MinMM != nil && rw.MinMM != nil {
			ar.DiffMM = schema.Ptr(round1(math.Abs(*lw.MinMM - *rw.MinMM)))
		}
		lowest := minOf(lw.MinMM, rw.MinMM)
		switch ar.Status {
		case schema.Illegal:
			ar.Action = "REPLACE_NOW"
			replaced[a.key] = true
			add(a.replaceNow, PrioUrgent, a.scope,
				fmt.Sprintf("Cambiar el %s ya: hay un neumático con %s, por debajo del mínimo legal de 1,6 mm. No es seguro circular así.", a.nameES, mmES(lowest)),
				fmt.Sprintf("Canviar l'%s ja: hi ha un pneumàtic amb %s, per sota del mínim legal d'1,6 mm. No és segur circular així.", a.nameCA, mmES(lowest)))
		case schema.Change:
			ar.Action = "REPLACE"
			replaced[a.key] = true
			add(a.replace, PrioAction, a.scope,
				fmt.Sprintf("Cambiar el %s (las dos ruedas): profundidad mínima %s, por debajo de 3 mm. Todavía es legal, pero frena peor en mojado.", a.nameES, mmES(lowest)),
				fmt.Sprintf("Canviar l'%s (les dues rodes): profunditat mínima %s, per sota de 3 mm. Encara és legal, però frena pitjor en mullat.", a.nameCA, mmES(lowest)))
		case schema.Plan:
			ar.Action = "PLAN"
			add(a.plan, PrioAdvice, a.scope,
				fmt.Sprintf("Planificar el cambio del %s en los próximos meses: profundidad mínima %s.", a.nameES, mmES(lowest)),
				fmt.Sprintf("Planificar el canvi de l'%s en els propers mesos: profunditat mínima %s.", a.nameCA, mmES(lowest)))
		}
		if ar.DiffMM != nil && *ar.DiffMM > AxleSideDiffMM {
			add(a.sideDiff, PrioAdvice, a.scope,
				fmt.Sprintf("En el %s hay %s de diferencia entre izquierda y derecha. Lo normal es que se gasten igual; conviene revisar presiones y suspensión.", a.nameES, mmES(*ar.DiffMM)),
				fmt.Sprintf("A l'%s hi ha %s de diferència entre esquerra i dreta. El normal és que es gastin igual; convé revisar pressions i suspensió.", a.nameCA, mmES(*ar.DiffMM)))
		}
		if fields := mismatch(lw.Tyre, rw.Tyre); len(fields) > 0 {
			add(a.mismatch, PrioAction, a.scope,
				fmt.Sprintf("Los dos neumáticos del %s no coinciden (%s). En un mismo eje deben ser iguales.", a.nameES, strings.Join(fields, ", ")),
				fmt.Sprintf("Els dos pneumàtics de l'%s no coincideixen (%s). En un mateix eix han de ser iguals.", a.nameCA, strings.Join(fields, ", ")))
		}
		r.Axles[a.key] = ar
	}

	// Two new tyres only, on the front: the new pair goes to the rear axle
	// (industry practice: the better grip belongs at the back to avoid oversteer).
	if replaced["front"] && !replaced["rear"] {
		add(CodeNewToRear, PrioInfo, "VEHICLE",
			"Si solo cambia dos neumáticos, los nuevos se montan detrás y los traseros actuales pasan delante: así el coche es más estable en mojado.",
			"Si només canvieu dos pneumàtics, els nous es munten darrere i els posteriors actuals passen davant: així el cotxe és més estable en mullat.")
	}

	statuses := make([]schema.TreadStatus, 0, 4)
	for _, pos := range schema.WheelPositions {
		statuses = append(statuses, r.Wheels[pos].Status)
	}
	r.OverallStatus = worst(statuses...)

	hasAction := false
	for _, rc := range recs {
		if rc.Priority == PrioUrgent || rc.Priority == PrioAction || rc.Priority == PrioAdvice {
			hasAction = true
		}
	}
	if r.OverallStatus == schema.OK && !hasAction {
		add(CodeAllOK, PrioInfo, "VEHICLE",
			"Los cuatro neumáticos están en buen estado. No hace falta hacer nada ahora.",
			"Els quatre pneumàtics estan en bon estat. No cal fer res ara.")
	}

	sortRecs(recs)
	r.Recommendations = recs
	r.SummaryES = summaryES(r)
	return r, nil
}

func nearThreshold(mm float64) (float64, bool) {
	for _, th := range []float64{1.6, 3.0, 4.0} {
		if math.Abs(mm-th) < BorderlineMarginMM {
			return th, true
		}
	}
	return 0, false
}

func minOf(a, b *float64) float64 {
	switch {
	case a != nil && b != nil:
		return math.Min(*a, *b)
	case a != nil:
		return *a
	case b != nil:
		return *b
	}
	return math.NaN()
}

func buildWheel(pos schema.WheelPos, wi WheelInput, ref time.Time) schema.WheelReport {
	w := schema.WheelReport{WheelPos: pos, Status: schema.Unknown, TreadSource: wi.TreadSource, WearPattern: WearUnknown}
	if w.TreadSource == "" {
		w.TreadSource = "MISSING"
	}
	if t := wi.Tread; t != nil {
		c := *t // never mutate the caller's result
		tread.Finalize(&c)
		w.InnerMM, w.CenterMM, w.OuterMM, w.MinMM = c.InnerMM, c.CenterMM, c.OuterMM, c.MinMM
		w.TreadConfidence = c.Confidence
		if c.MinMM != nil {
			w.Status = tread.Classify(*c.MinMM)
		}
	}
	if w.MinMM == nil {
		w.TreadSource = "MISSING"
	}
	w.WearPattern = wearPattern(w.InnerMM, w.CenterMM, w.OuterMM)
	w.Tyre = tyreSummary(wi.Tyre, wi.TyreSource, ref)
	return w
}

// wearPattern: alignment (one shoulder) wins over inflation (centre vs both shoulders).
func wearPattern(in, ce, out *float64) string {
	if in != nil && out != nil && math.Abs(*in-*out) > AlignmentDiffMM {
		if *in < *out {
			return WearInner
		}
		return WearOuter
	}
	if in == nil || ce == nil || out == nil {
		return WearUnknown
	}
	i, c, o := *in, *ce, *out
	switch {
	case c < i-InflationDiffMM && c < o-InflationDiffMM:
		return WearCenter
	case i < c-InflationDiffMM && o < c-InflationDiffMM:
		return WearShoulders
	}
	return WearEven
}

func tyreSummary(t *schema.TyreResult, source string, ref time.Time) *schema.TyreSummary {
	if t == nil {
		return nil
	}
	s := &schema.TyreSummary{LoadIndex: t.LoadIndex, SpeedSymbol: t.SpeedSymbol, DOTWeek: t.DOTWeek, DOTYear: t.DOTYear, Source: source}
	if s.Source == "" {
		s.Source = "MANUAL"
	}
	if t.WidthMM != nil && t.AspectPct != nil && t.RimIn != nil {
		cons := "R"
		if t.Construction != nil && *t.Construction != "" {
			cons = *t.Construction
		}
		if t.ZR {
			cons = "ZR"
		}
		rim := strings.TrimSuffix(fmt.Sprintf("%.1f", *t.RimIn), ".0")
		s.Size = schema.Ptr(fmt.Sprintf("%d/%d %s%s", *t.WidthMM, *t.AspectPct, cons, rim))
	}
	// Age is recomputed against the report's ref date (same rule as L1: completed
	// years from the Monday of the DOT ISO week), falling back to the L1/L2 value.
	s.AgeYears = t.AgeYears
	if t.DOTWeek != nil && t.DOTYear != nil {
		if mon, err := tyrecode.ISOWeekMonday(*t.DOTYear, *t.DOTWeek); err == nil && !mon.After(ref) {
			y, _ := tyrecode.Age(mon, ref)
			s.AgeYears = &y
		}
	}
	return s
}

// mismatch lists fields that differ between two tyres of one axle. Unknown
// fields are not compared (no claim without data).
func mismatch(a, b *schema.TyreSummary) []string {
	if a == nil || b == nil {
		return nil
	}
	var out []string
	if a.Size != nil && b.Size != nil && *a.Size != *b.Size {
		out = append(out, fmt.Sprintf("medida %s / %s", *a.Size, *b.Size))
	}
	if a.LoadIndex != nil && b.LoadIndex != nil && *a.LoadIndex != *b.LoadIndex {
		out = append(out, fmt.Sprintf("índice de carga %d / %d", *a.LoadIndex, *b.LoadIndex))
	}
	if a.SpeedSymbol != nil && b.SpeedSymbol != nil && *a.SpeedSymbol != *b.SpeedSymbol {
		out = append(out, fmt.Sprintf("código de velocidad %s / %s", *a.SpeedSymbol, *b.SpeedSymbol))
	}
	return out
}

var prioRank = map[string]int{PrioUrgent: 0, PrioAction: 1, PrioAdvice: 2, PrioInfo: 3}
var scopeRank = map[string]int{"VEHICLE": 0, "AXLE_FRONT": 1, "AXLE_REAR": 2, "FL": 3, "FR": 4, "RL": 5, "RR": 6}

func sortRecs(recs []schema.Recommendation) {
	sort.SliceStable(recs, func(i, j int) bool {
		a, b := recs[i], recs[j]
		if prioRank[a.Priority] != prioRank[b.Priority] {
			return prioRank[a.Priority] < prioRank[b.Priority]
		}
		if scopeRank[a.Scope] != scopeRank[b.Scope] {
			return scopeRank[a.Scope] < scopeRank[b.Scope]
		}
		return a.Code < b.Code
	})
}

// summaryES is the one-line headline of the customer page. Built only from
// the axle results, so it can never contradict the recommendation list.
func summaryES(r *schema.Report) string {
	var urgent, other []string
	for _, a := range axles {
		switch r.Axles[a.key].Action {
		case "REPLACE_NOW":
			urgent = append(urgent, "cambiar el "+a.nameES+" urgentemente")
		case "REPLACE":
			other = append(other, "cambiar el "+a.nameES)
		case "PLAN":
			other = append(other, "planificar el cambio del "+a.nameES)
		}
	}
	parts := append(urgent, other...)
	missing, extra := 0, 0
	for _, pos := range schema.WheelPositions {
		if r.Wheels[pos].Status == schema.Unknown {
			missing++
		}
	}
	for _, rc := range r.Recommendations {
		if !strings.HasPrefix(rc.Scope, "AXLE_") || strings.HasSuffix(rc.Code, "_MISMATCH") || strings.HasSuffix(rc.Code, "_SIDE_DIFF") {
			if rc.Priority != PrioInfo {
				extra++
			}
		}
	}
	var s string
	switch {
	case len(parts) > 0:
		s = "Recomendamos " + joinES(parts) + "."
	case missing == 4:
		return "No hay mediciones de los neumáticos."
	case extra > 0:
		s = "El dibujo de las ruedas medidas está bien, pero hay puntos a revisar."
	case r.OverallStatus == schema.OK:
		s = "Neumáticos en buen estado."
	default:
		s = "El dibujo de las ruedas medidas está bien."
	}
	switch {
	case missing == 1:
		s += " Falta medir 1 rueda."
	case missing > 1:
		s += fmt.Sprintf(" Faltan %d ruedas por medir.", missing)
	}
	return s
}

func joinES(p []string) string {
	if len(p) == 1 {
		return p[0]
	}
	return strings.Join(p[:len(p)-1], ", ") + " y " + p[len(p)-1]
}

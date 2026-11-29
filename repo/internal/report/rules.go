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
)

// Stable rule codes. UI, tests and the jury demo depend on these strings:
// never rename, only add. Axle codes exist for FRONT and REAR.
const (
	CodeFrontReplaceNow = "AXLE_FRONT_REPLACE_NOW" // URGENT: any front wheel < 1.6 mm
	CodeRearReplaceNow  = "AXLE_REAR_REPLACE_NOW"
	CodeFrontReplace    = "AXLE_FRONT_REPLACE" // ACTION: any front wheel in [1.6, 3.0)
	CodeRearReplace     = "AXLE_REAR_REPLACE"
	CodeFrontPlan       = "AXLE_FRONT_PLAN" // ADVICE: any front wheel in [3.0, 4.0]
	CodeRearPlan        = "AXLE_REAR_PLAN"
	CodeFrontUneven     = "AXLE_FRONT_UNEVEN" // ADVICE: |left-right| min_mm > 2.0
	CodeRearUneven      = "AXLE_REAR_UNEVEN"
	CodeFrontMismatch   = "AXLE_FRONT_MISMATCH" // ADVICE: size/load/speed differ on one axle
	CodeRearMismatch    = "AXLE_REAR_MISMATCH"
	CodeAlignment       = "ALIGNMENT_CHECK"      // ADVICE per wheel: |inner-outer| > 1.5
	CodeOverinflation   = "OVERINFLATION"        // ADVICE per wheel: centre < both shoulders by > 1.0
	CodeUnderinflation  = "UNDERINFLATION"       // ADVICE per wheel: both shoulders < centre by > 1.0
	CodeAgeWarn         = "TYRE_AGE_WARN"        // ADVICE per wheel: DOT age >= 6 years
	CodeAgeReplace      = "TYRE_AGE_REPLACE"     // ACTION per wheel: DOT age >= 10 years
	CodeNewToRear       = "NEW_TYRES_TO_REAR"    // ADVICE: only the front pair is replaced
	CodeTreadMissing    = "TREAD_MISSING"        // INFO per wheel: no depth available
	CodeTreadImplaus    = "TREAD_IMPLAUSIBLE"    // INFO per wheel: value outside [0, 12] mm, discarded
	CodeLowConfidence   = "TREAD_LOW_CONFIDENCE" // INFO per wheel: AUTO value with confidence < 0.5
	CodeBorderline      = "STATUS_BORDERLINE"    // INFO per wheel: AUTO value within 0.5 mm of 1.6/3.0/4.0 (from option B)
	CodeAllOK           = "ALL_OK"               // INFO: nothing else to do
)

// AllCodes lists every code the engine can emit (rules_test checks coverage).
var AllCodes = []string{
	CodeFrontReplaceNow, CodeRearReplaceNow, CodeFrontReplace, CodeRearReplace,
	CodeFrontPlan, CodeRearPlan, CodeFrontUneven, CodeRearUneven,
	CodeFrontMismatch, CodeRearMismatch, CodeAlignment, CodeOverinflation,
	CodeUnderinflation, CodeAgeWarn, CodeAgeReplace, CodeNewToRear,
	CodeTreadMissing, CodeTreadImplaus, CodeLowConfidence, CodeBorderline, CodeAllOK,
}

// Thresholds in tenths of a millimetre (integer compare => no float edge bugs).
const (
	alignDiffT     = 15  // |inner-outer| > 1.5 mm  (ARCHITECTURE ruling #15)
	inflationDiffT = 10  // centre vs shoulders > 1.0 mm
	axleDiffT      = 20  // |left-right| > 2.0 mm
	maxPlausibleT  = 120 // new car tyres are ~8 mm; winter/4x4 up to ~11 mm
	ageWarnYears   = 6
	ageReplaceYrs  = 10
	lowConfidence  = 0.5
	borderlineT    = 5 // AUTO min_mm within 0.5 mm of a traffic-light threshold
)

var thresholdsT = []int{16, 30, 40}

const (
	prioUrgent = "URGENT"
	prioAction = "ACTION"
	prioAdvice = "ADVICE"
	prioInfo   = "INFO"
)

type engine struct {
	now func() time.Time
	est EstimateParams // zero value => no months-to-change estimate
}

// NewEngine returns the deterministic L4 rule engine. AXLE_*_PLAN carries a
// labelled months-to-change range (estimate=true) built from
// DefaultEstimateParams (assumptions, see estimate.go).
func NewEngine() Engine { return engine{now: time.Now, est: DefaultEstimateParams()} }

// NewEngineWith lets the caller change (or, with EstimateParams{}, disable)
// the months-to-change estimate, e.g. once RODI gives a km/month figure.
func NewEngineWith(est EstimateParams) Engine { return engine{now: time.Now, est: est} }

type axleDef struct {
	key, scope  string
	left, right schema.WheelPos
	es, ca      string
}

var axleDefs = []axleDef{
	{"front", "AXLE_FRONT", schema.FL, schema.FR, "eje delantero", "eix davanter"},
	{"rear", "AXLE_REAR", schema.RL, schema.RR, "eje trasero", "eix posterior"},
}

var wheelES = map[schema.WheelPos]string{
	schema.FL: "delantera izquierda", schema.FR: "delantera derecha",
	schema.RL: "trasera izquierda", schema.RR: "trasera derecha",
}
var wheelCA = map[schema.WheelPos]string{
	schema.FL: "davantera esquerra", schema.FR: "davantera dreta",
	schema.RL: "posterior esquerra", schema.RR: "posterior dreta",
}

func (e engine) Build(ctx context.Context, in Input) (*schema.Report, error) {
	ref := in.RefDate
	if ref.IsZero() {
		ref = e.now().UTC().Truncate(24 * time.Hour)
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
		wr, implausible := buildWheel(pos, in.Wheels[pos], ref)
		r.Wheels[pos] = wr
		p := string(pos)
		if implausible {
			add(CodeTreadImplaus, prioInfo, p,
				fmt.Sprintf("Rueda %s: el valor de profundidad recibido no es plausible y se ha descartado. Hay que volver a medirla.", wheelES[pos]),
				fmt.Sprintf("Roda %s: el valor de profunditat rebut no és plausible i s'ha descartat. Cal tornar-la a mesurar.", wheelCA[pos]))
		}
		if wr.Status == schema.Unknown {
			add(CodeTreadMissing, prioInfo, p,
				fmt.Sprintf("Rueda %s: sin medición de dibujo. El estado de esta rueda no está evaluado.", wheelES[pos]),
				fmt.Sprintf("Roda %s: sense mesura del dibuix. L'estat d'aquesta roda no està avaluat.", wheelCA[pos]))
		}
		if wr.TreadSource == "AUTO" && wr.TreadConfidence != nil && *wr.TreadConfidence < lowConfidence && wr.Status != schema.Unknown {
			add(CodeLowConfidence, prioInfo, p,
				fmt.Sprintf("Rueda %s: medición automática con confianza baja. Recomendamos confirmarla con profundímetro.", wheelES[pos]),
				fmt.Sprintf("Roda %s: mesura automàtica amb confiança baixa. Recomanem confirmar-la amb profundímetre.", wheelCA[pos]))
		}
		if t, ok := borderline(wr); ok {
			add(CodeBorderline, prioInfo, p,
				fmt.Sprintf("Rueda %s: %s está cerca del límite de %s; una medición con profundímetro puede cambiar el color.", wheelES[pos], mmES(wr.MinMM), mmES(&t)),
				fmt.Sprintf("Roda %s: %s és a prop del límit de %s; una mesura amb profundímetre pot canviar el color.", wheelCA[pos], mmES(wr.MinMM), mmES(&t)))
		}
		switch wr.WearPattern {
		case "INNER", "OUTER":
			add(CodeAlignment, prioAdvice, p,
				fmt.Sprintf("Rueda %s: desgaste irregular (interior %s, exterior %s). Recomendamos revisar la alineación.", wheelES[pos], mmES(wr.InnerMM), mmES(wr.OuterMM)),
				fmt.Sprintf("Roda %s: desgast irregular (interior %s, exterior %s). Recomanem revisar l'alineació.", wheelCA[pos], mmES(wr.InnerMM), mmES(wr.OuterMM)))
		case "CENTER":
			add(CodeOverinflation, prioAdvice, p,
				fmt.Sprintf("Rueda %s: más desgaste en el centro (%s) que en los laterales. Suele indicar presión excesiva: revisar la presión.", wheelES[pos], mmES(wr.CenterMM)),
				fmt.Sprintf("Roda %s: més desgast al centre (%s) que als laterals. Sol indicar pressió excessiva: revisar la pressió.", wheelCA[pos], mmES(wr.CenterMM)))
		case "SHOULDERS":
			add(CodeUnderinflation, prioAdvice, p,
				fmt.Sprintf("Rueda %s: más desgaste en los dos laterales que en el centro (%s). Suele indicar presión baja: revisar la presión.", wheelES[pos], mmES(wr.CenterMM)),
				fmt.Sprintf("Roda %s: més desgast als dos laterals que al centre (%s). Sol indicar pressió baixa: revisar la pressió.", wheelCA[pos], mmES(wr.CenterMM)))
		}
	}
	addAgeRecs(r, add)
	inspected := in.InspectedAt
	if inspected.IsZero() {
		inspected = ref
	}
	r.History = e.history(in.Previous, inspected, r.Wheels)

	// ---- per axle ----
	for _, a := range axleDefs {
		l, rt := r.Wheels[a.left], r.Wheels[a.right]
		ax := schema.AxleReport{Status: combine(l.Status, rt.Status)}
		ax.Action = actionFor(ax.Status)
		if l.MinMM != nil && rt.MinMM != nil {
			d := round1(math.Abs(*l.MinMM - *rt.MinMM))
			ax.DiffMM = &d
		}
		r.Axles[a.key] = ax
		AX := strings.ToUpper(a.key)
		minAxle := minPtr(l.MinMM, rt.MinMM)
		switch ax.Action {
		case "REPLACE_NOW":
			add("AXLE_"+AX+"_REPLACE_NOW", prioUrgent, a.scope,
				fmt.Sprintf("Cambiar el %s de inmediato: hay un neumático con %s, por debajo del mínimo legal de 1,6 mm. No circular hasta sustituir la pareja.", a.es, mmES(minAxle)),
				fmt.Sprintf("Canviar l'%s immediatament: hi ha un pneumàtic amb %s, per sota del mínim legal d'1,6 mm. No circular fins a substituir la parella.", a.ca, mmES(minAxle)))
		case "REPLACE":
			add("AXLE_"+AX+"_REPLACE", prioAction, a.scope,
				fmt.Sprintf("Cambiar el %s: mínimo medido %s. Por debajo de 3 mm la frenada en mojado empeora; se sustituyen los dos neumáticos del eje.", a.es, mmES(minAxle)),
				fmt.Sprintf("Canviar l'%s: mínim mesurat %s. Per sota de 3 mm la frenada en mullat empitjora; se substitueixen els dos pneumàtics de l'eix.", a.ca, mmES(minAxle)))
		case "PLAN":
			es := fmt.Sprintf("Planificar el cambio del %s: mínimo medido %s. Aún es legal, pero conviene cambiarlos antes de bajar de 3 mm.", a.es, mmES(minAxle))
			ca := fmt.Sprintf("Planificar el canvi de l'%s: mínim mesurat %s. Encara és legal, però convé canviar-los abans de baixar de 3 mm.", a.ca, mmES(minAxle))
			estES, estCA, isEst := e.measuredPlanText(r.History, a, minAxle)
			if !isEst {
				estES, estCA, isEst = e.estimateText(minAxle)
			}
			add("AXLE_"+AX+"_PLAN", prioAdvice, a.scope, es+estES, ca+estCA)
			recs[len(recs)-1].Estimate = isEst
		}
		if ax.DiffMM != nil && tenths(*ax.DiffMM) > axleDiffT {
			add("AXLE_"+AX+"_UNEVEN", prioAdvice, a.scope,
				fmt.Sprintf("Diferencia de %s entre las dos ruedas del %s. Revisar presiones y montar siempre neumáticos iguales por eje.", mmES(ax.DiffMM), a.es),
				fmt.Sprintf("Diferència de %s entre les dues rodes de l'%s. Revisar pressions i muntar sempre pneumàtics iguals per eix.", mmES(ax.DiffMM), a.ca))
		}
		if what := mismatch(l.Tyre, rt.Tyre); what != "" {
			add("AXLE_"+AX+"_MISMATCH", prioAdvice, a.scope,
				fmt.Sprintf("Los neumáticos del %s no son iguales (%s). En un mismo eje deben coincidir medida, índice de carga y de velocidad.", a.es, what),
				fmt.Sprintf("Els pneumàtics de l'%s no són iguals (%s). En un mateix eix han de coincidir mida, índex de càrrega i de velocitat.", a.ca, what))
		}
	}

	// ---- vehicle ----
	front, rear := r.Axles["front"], r.Axles["rear"]
	replaces := func(a string) bool { return a == "REPLACE" || a == "REPLACE_NOW" }
	if replaces(front.Action) && !replaces(rear.Action) && rear.Status != schema.Unknown {
		add(CodeNewToRear, prioAdvice, "VEHICLE",
			"Si solo se cambian dos neumáticos, los nuevos se montan en el eje trasero y los traseros actuales pasan delante: el coche es más estable al frenar y en curva sobre mojado.",
			"Si només es canvien dos pneumàtics, els nous es munten a l'eix posterior i els posteriors actuals passen davant: el cotxe és més estable en frenar i en corba sobre mullat.")
	}
	r.OverallStatus = combine(combine(r.Wheels[schema.FL].Status, r.Wheels[schema.FR].Status),
		combine(r.Wheels[schema.RL].Status, r.Wheels[schema.RR].Status))
	// ALL_OK only when nothing at all was flagged (not even a discarded or
	// low-confidence value): "all fine" must never sit next to a caveat.
	if len(recs) == 0 && r.OverallStatus == schema.OK {
		add(CodeAllOK, prioInfo, "VEHICLE",
			"Los cuatro neumáticos están en buen estado. No hace falta ninguna intervención; volveremos a revisarlos en la próxima visita.",
			"Els quatre pneumàtics estan en bon estat. No cal cap intervenció; els tornarem a revisar a la propera visita.")
	}

	sort.SliceStable(recs, func(i, j int) bool {
		if pi, pj := prioRank[recs[i].Priority], prioRank[recs[j].Priority]; pi != pj {
			return pi < pj
		}
		return scopeRank[recs[i].Scope] < scopeRank[recs[j].Scope]
	})
	if recs != nil {
		r.Recommendations = recs
	}
	r.SummaryES = summaryES(r)
	return r, nil
}

var prioRank = map[string]int{prioUrgent: 0, prioAction: 1, prioAdvice: 2, prioInfo: 3}
var scopeRank = map[string]int{"VEHICLE": 0, "AXLE_FRONT": 1, "AXLE_REAR": 2, "FL": 3, "FR": 4, "RL": 5, "RR": 6}
var statusRank = map[schema.TreadStatus]int{schema.OK: 0, schema.Plan: 1, schema.Change: 2, schema.Illegal: 3}

// addAgeRecs emits TYRE_AGE_* once per group of wheels sharing code and age:
// all four => scope VEHICLE, both wheels of an axle => AXLE_*, else per wheel.
// Keeps the customer page short ("los cuatro neumáticos tienen 8 años").
func addAgeRecs(r *schema.Report, add func(code, prio, scope, es, ca string)) {
	type key struct {
		code string
		age  int
	}
	groups := map[key][]schema.WheelPos{}
	var order []key
	for _, pos := range schema.WheelPositions {
		t := r.Wheels[pos].Tyre
		if t == nil || t.AgeYears == nil || *t.AgeYears < ageWarnYears {
			continue
		}
		k := key{CodeAgeWarn, *t.AgeYears}
		if k.age >= ageReplaceYrs {
			k.code = CodeAgeReplace
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], pos)
	}
	emit := func(k key, scope, whoES, whoCA string, plural bool) {
		prio := prioAdvice
		adviceES, adviceCA := "La goma envejece: revisar grietas en cada visita.", "La goma envelleix: revisar esquerdes a cada visita."
		if k.code == CodeAgeReplace {
			prio = prioAction
			adviceES, adviceCA = "A partir de 10 años se recomienda sustituirlos aunque conserven dibujo.", "A partir de 10 anys es recomana substituir-los encara que conservin dibuix."
		}
		vES, vCA := "tiene", "té"
		if plural {
			vES, vCA = "tienen", "tenen"
		}
		add(k.code, prio, scope, fmt.Sprintf("%s %s %d años. %s", whoES, vES, k.age, adviceES),
			fmt.Sprintf("%s %s %d anys. %s", whoCA, vCA, k.age, adviceCA))
	}
	for _, k := range order {
		ws := groups[k]
		in := map[schema.WheelPos]bool{}
		for _, w := range ws {
			in[w] = true
		}
		if len(ws) == 4 {
			emit(k, "VEHICLE", "Los cuatro neumáticos", "Els quatre pneumàtics", true)
			continue
		}
		for _, a := range axleDefs {
			if in[a.left] && in[a.right] {
				emit(k, a.scope, "Los dos neumáticos del "+a.es, "Els dos pneumàtics de l'"+a.ca, true)
				delete(in, a.left)
				delete(in, a.right)
			}
		}
		for _, pos := range schema.WheelPositions {
			if in[pos] {
				emit(k, string(pos), "El neumático de la rueda "+wheelES[pos], "El pneumàtic de la roda "+wheelCA[pos], false)
			}
		}
	}
}

// combine = worst of two statuses. An UNKNOWN wheel never lets the result
// claim OK: honest reports don't say "fine" about a tyre nobody measured.
func combine(a, b schema.TreadStatus) schema.TreadStatus {
	if a == schema.Unknown && b == schema.Unknown {
		return schema.Unknown
	}
	if a == schema.Unknown || b == schema.Unknown {
		k := a
		if a == schema.Unknown {
			k = b
		}
		if k == schema.OK {
			return schema.Unknown
		}
		return k
	}
	if statusRank[a] >= statusRank[b] {
		return a
	}
	return b
}

func actionFor(s schema.TreadStatus) string {
	switch s {
	case schema.Illegal:
		return "REPLACE_NOW"
	case schema.Change:
		return "REPLACE"
	case schema.Plan:
		return "PLAN"
	}
	return "NONE"
}

var validSources = map[string]bool{"AUTO": true, "CORRECTED": true, "MANUAL": true, "GAUGE": true}

// buildWheel normalises one wheel. Second return: a value was discarded as implausible.
func buildWheel(pos schema.WheelPos, wi WheelInput, ref time.Time) (schema.WheelReport, bool) {
	wr := schema.WheelReport{WheelPos: pos, Status: schema.Unknown, TreadSource: "MISSING", WearPattern: "UNKNOWN"}
	implausible := false
	if t := wi.Tread; t != nil {
		clean := func(p *float64) *float64 {
			if p == nil || math.IsNaN(*p) {
				return nil
			}
			if tenths(*p) < 0 || tenths(*p) > maxPlausibleT {
				implausible = true
				return nil
			}
			v := round1(*p)
			return &v
		}
		wr.InnerMM, wr.CenterMM, wr.OuterMM = clean(t.InnerMM), clean(t.CenterMM), clean(t.OuterMM)
		wr.MinMM = minPtr(minPtr(wr.InnerMM, wr.CenterMM), wr.OuterMM)
		if wr.MinMM != nil {
			wr.Status = tread.Classify(*wr.MinMM)
			wr.TreadSource = wi.TreadSource
			if !validSources[wr.TreadSource] {
				wr.TreadSource = "MANUAL"
			}
			wr.TreadConfidence = t.Confidence
			wr.WearPattern = wearPattern(wr.InnerMM, wr.CenterMM, wr.OuterMM)
		}
	}
	wr.Tyre = tyreSummary(wi, ref)
	return wr, implausible
}

// wearPattern needs all three zones. Alignment (inner/outer) wins over the
// inflation patterns because it is the costlier problem to leave unfixed.
func wearPattern(in, c, out *float64) string {
	if in == nil || c == nil || out == nil {
		return "UNKNOWN"
	}
	i, m, o := tenths(*in), tenths(*c), tenths(*out)
	switch {
	case i-o < -alignDiffT:
		return "INNER" // inner shoulder has less rubber left
	case i-o > alignDiffT:
		return "OUTER"
	case i-m > inflationDiffT && o-m > inflationDiffT:
		return "CENTER"
	case m-i > inflationDiffT && m-o > inflationDiffT:
		return "SHOULDERS"
	}
	return "EVEN"
}

func tyreSummary(wi WheelInput, ref time.Time) *schema.TyreSummary {
	t := wi.Tyre
	if t == nil {
		return nil
	}
	s := &schema.TyreSummary{LoadIndex: t.LoadIndex, SpeedSymbol: t.SpeedSymbol, DOTWeek: t.DOTWeek, DOTYear: t.DOTYear, AgeYears: t.AgeYears}
	s.Source = wi.TyreSource
	if s.Source == "" {
		s.Source = t.Source
	}
	s.Source = tyreSource(s.Source)
	if t.WidthMM != nil && t.AspectPct != nil && t.RimIn != nil {
		c := "R"
		if t.Construction != nil && *t.Construction != "" {
			c = *t.Construction
		}
		if t.ZR {
			c = "ZR"
		}
		size := fmt.Sprintf("%d/%d %s%g", *t.WidthMM, *t.AspectPct, c, *t.RimIn)
		if t.TyreClass != nil && *t.TyreClass == "C" {
			size += "C"
		}
		s.Size = &size
	}
	if s.AgeYears == nil && t.DOTWeek != nil && t.DOTYear != nil {
		if a, ok := completedYears(*t.DOTYear, *t.DOTWeek, ref); ok {
			s.AgeYears = &a
		}
	}
	return s
}

// tyreSource maps rodi.tyre.v1 sources (text|ocr|ocr+vlm|vlm|manual) and the
// report enum onto the report enum.
func tyreSource(src string) string {
	switch strings.ToLower(src) {
	case "ocr", "ocr+vlm", "vlm", "auto":
		return "AUTO"
	case "corrected":
		return "CORRECTED"
	case "gauge":
		return "GAUGE"
	}
	return "MANUAL"
}

// completedYears from the Monday of the ISO week (ARCHITECTURE §9).
func completedYears(year, week int, ref time.Time) (int, bool) {
	if week < 1 || week > 53 {
		return 0, false
	}
	jan4 := time.Date(year, 1, 4, 0, 0, 0, 0, time.UTC)
	wd := int(jan4.Weekday())
	if wd == 0 {
		wd = 7
	}
	mon := jan4.AddDate(0, 0, 1-wd+(week-1)*7)
	if mon.After(ref) {
		return 0, false
	}
	y := ref.Year() - mon.Year()
	if mon.AddDate(y, 0, 0).After(ref) {
		y--
	}
	return y, true
}

func mismatch(a, b *schema.TyreSummary) string {
	if a == nil || b == nil {
		return ""
	}
	var diffs []string
	if a.Size != nil && b.Size != nil && *a.Size != *b.Size {
		diffs = append(diffs, fmt.Sprintf("medida %s / %s", *a.Size, *b.Size))
	}
	if a.LoadIndex != nil && b.LoadIndex != nil && *a.LoadIndex != *b.LoadIndex {
		diffs = append(diffs, fmt.Sprintf("carga %d / %d", *a.LoadIndex, *b.LoadIndex))
	}
	if a.SpeedSymbol != nil && b.SpeedSymbol != nil && !strings.EqualFold(*a.SpeedSymbol, *b.SpeedSymbol) {
		diffs = append(diffs, fmt.Sprintf("velocidad %s / %s", *a.SpeedSymbol, *b.SpeedSymbol))
	}
	return strings.Join(diffs, ", ")
}

func summaryES(r *schema.Report) string { return summaryText(r, "es") }

// summaryText is the 1–3 sentence headline of the report, per axle, built
// only from numbers in the report (renderer calls it with "ca" too).
func summaryText(r *schema.Report, lang string) string {
	ca := lang == "ca"
	tr := func(es, c string) string {
		if ca {
			return c
		}
		return es
	}
	var parts []string
	for _, a := range axleDefs {
		ax := r.Axles[a.key]
		l, rt := r.Wheels[a.left], r.Wheels[a.right]
		name := tr(a.es, a.ca)
		name = strings.ToUpper(name[:1]) + name[1:]
		rng := rangeES(l.MinMM, rt.MinMM)
		switch ax.Status {
		case schema.OK:
			parts = append(parts, fmt.Sprintf(tr("%s en buen estado (%s).", "%s en bon estat (%s)."), name, rng))
		case schema.Plan:
			parts = append(parts, fmt.Sprintf(tr("%s: aún legal, conviene planificar el cambio (%s).", "%s: encara legal, convé planificar el canvi (%s)."), name, rng))
		case schema.Change:
			parts = append(parts, fmt.Sprintf(tr("%s: hay que cambiar los neumáticos (%s).", "%s: cal canviar els pneumàtics (%s)."), name, rng))
		case schema.Illegal:
			parts = append(parts, fmt.Sprintf(tr("%s: por debajo del mínimo legal (%s), cambiar antes de circular.", "%s: per sota del mínim legal (%s), canviar abans de circular."), name, rng))
		default:
			parts = append(parts, fmt.Sprintf(tr("%s: medición incompleta.", "%s: mesura incompleta."), name))
		}
	}
	n := 0
	for _, rc := range r.Recommendations {
		if rc.Priority == prioAdvice && !strings.HasSuffix(rc.Code, "_PLAN") {
			n++
		}
	}
	if n == 1 {
		parts = append(parts, tr("Hay además 1 consejo de mantenimiento.", "Hi ha a més 1 consell de manteniment."))
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf(tr("Hay además %d consejos de mantenimiento.", "Hi ha a més %d consells de manteniment."), n))
	}
	return strings.Join(parts, " ")
}

func rangeES(a, b *float64) string {
	switch {
	case a == nil && b == nil:
		return "sin medir"
	case a == nil:
		return mmES(b)
	case b == nil:
		return mmES(a)
	case tenths(*a) == tenths(*b):
		return mmES(a)
	}
	lo, hi := math.Min(*a, *b), math.Max(*a, *b)
	return numES(lo) + "–" + numES(hi) + " mm"
}

// ---- small numeric helpers ----

func tenths(v float64) int     { return int(math.Round(v * 10)) }
func round1(v float64) float64 { return float64(tenths(v)) / 10 }

func minPtr(a, b *float64) *float64 {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	case *b < *a:
		return b
	}
	return a
}

// numES formats 2.7 as "2,7" (Spanish/Catalan decimal comma).
func numES(v float64) string { return strings.Replace(fmt.Sprintf("%.1f", v), ".", ",", 1) }

func mmES(p *float64) string {
	if p == nil {
		return "—"
	}
	return numES(*p) + " mm"
}

// borderline reports whether an AUTO (AI) reading sits within 0.5 mm of a
// traffic-light threshold, i.e. L3 noise could flip its colour. Skipped when
// TREAD_LOW_CONFIDENCE already asks for a gauge (one ask per wheel).
func borderline(wr schema.WheelReport) (float64, bool) {
	if wr.TreadSource != "AUTO" || wr.MinMM == nil {
		return 0, false
	}
	if wr.TreadConfidence != nil && *wr.TreadConfidence < lowConfidence {
		return 0, false
	}
	m := tenths(*wr.MinMM)
	for _, t := range thresholdsT {
		d := m - t
		if d < 0 {
			d = -d
		}
		if d <= borderlineT {
			return float64(t) / 10, true
		}
	}
	return 0, false
}

// estimateText is the labelled months-to-change range appended to AXLE_*_PLAN
// (from option C). It is an assumption-based range, never a single number,
// and always says so.
func (e engine) estimateText(minMM *float64) (es, ca string, ok bool) {
	if minMM == nil {
		return "", "", false
	}
	lo, hi, ok := e.est.MonthsToTarget(*minMM)
	if !ok || hi <= 0 {
		return "", "", false
	}
	km := fmt.Sprintf("%.0f", e.est.KmPerMonth)
	if lo <= 0 {
		return fmt.Sprintf(" Estimación: menos de %d meses hasta llegar a 3 mm (supone %s km al mes; no es una medida).", hi, km),
			fmt.Sprintf(" Estimació: menys de %d mesos fins a arribar a 3 mm (suposa %s km al mes; no és una mesura).", hi, km), true
	}
	return fmt.Sprintf(" Estimación: entre %d y %d meses hasta llegar a 3 mm (supone %s km al mes; no es una medida).", lo, hi, km),
		fmt.Sprintf(" Estimació: entre %d i %d mesos fins a arribar a 3 mm (suposa %s km al mes; no és una mesura).", lo, hi, km), true
}

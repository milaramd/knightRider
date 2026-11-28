package report

import (
	"math"
	"strconv"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Bilingual (es/ca) sentence templates, one per rule code. These templates are
// the ONLY source of customer-facing claims. Placeholders are {name}. An
// optional LLM may rephrase the rendered sentence, but guard.go rejects any
// rephrase that changes a number, a unit, a claim concept, a position, the
// negation count, or that introduces a brand / proper noun (see Check).

type tmpl struct{ es, ca string }

var templates = map[string]tmpl{
	"AXLE_REPLACE_NOW": {
		es: "Cambiar ya el {axle_es}: el neumático {wheel_es} tiene {mm} mm, por debajo del mínimo legal de 1,6 mm. No circule con el vehículo hasta cambiarlos.",
		ca: "Canviar ja l'{axle_ca}: el pneumàtic {wheel_ca} té {mm} mm, per sota del mínim legal d'1,6 mm. No circuleu amb el vehicle fins que es canviïn.",
	},
	"AXLE_REPLACE": {
		es: "Cambiar el {axle_es}: el neumático {wheel_es} tiene {mm} mm y recomendamos cambiar por debajo de 3 mm. Se cambian los dos neumáticos del mismo eje.",
		ca: "Canviar l'{axle_ca}: el pneumàtic {wheel_ca} té {mm} mm i recomanem canviar per sota de 3 mm. Es canvien els dos pneumàtics del mateix eix.",
	},
	"AXLE_PLAN": {
		es: "Planificar el cambio del {axle_es}: el neumático {wheel_es} tiene {mm} mm. Estimación: entre {m_lo} y {m_hi} meses hasta llegar a 3 mm (supone {kmpm} km al mes; no es una medida).",
		ca: "Planificar el canvi de l'{axle_ca}: el pneumàtic {wheel_ca} té {mm} mm. Estimació: entre {m_lo} i {m_hi} mesos fins a arribar a 3 mm (suposa {kmpm} km al mes; no és una mesura).",
	},
	"AXLE_PLAN_NOEST": { // PLAN with min exactly 3.0 mm: no months to show
		es: "Planificar el cambio del {axle_es}: el neumático {wheel_es} tiene {mm} mm, justo en el límite recomendado de 3 mm.",
		ca: "Planificar el canvi de l'{axle_ca}: el pneumàtic {wheel_ca} té {mm} mm, just al límit recomanat de 3 mm.",
	},
	"AXLE_OK": {
		es: "El {axle_es} está bien: mínimo {mm} mm. Estimación: entre {m_lo} y {m_hi} meses hasta llegar a 3 mm (supone {kmpm} km al mes; no es una medida).",
		ca: "L'{axle_ca} està bé: mínim {mm} mm. Estimació: entre {m_lo} i {m_hi} mesos fins a arribar a 3 mm (suposa {kmpm} km al mes; no és una mesura).",
	},
	"AXLE_DIFF": {
		es: "En el {axle_es} hay {diff} mm de diferencia entre el neumático izquierdo y el derecho. Recomendamos revisar la presión y que los dos neumáticos sean iguales.",
		ca: "A l'{axle_ca} hi ha {diff} mm de diferència entre el pneumàtic esquerre i el dret. Recomanem revisar la pressió i que els dos pneumàtics siguin iguals.",
	},
	"ALIGNMENT_CHECK": {
		es: "El neumático {wheel_es} se gasta más por el lado {side_es} ({inner} mm interior, {outer} mm exterior). Recomendamos revisar la alineación.",
		ca: "El pneumàtic {wheel_ca} es desgasta més pel costat {side_ca} ({inner} mm interior, {outer} mm exterior). Recomanem revisar l'alineació.",
	},
	"OVERINFLATION": {
		es: "El neumático {wheel_es} se gasta más por el centro ({center} mm) que por los lados ({inner} y {outer} mm). Puede indicar presión demasiado alta: recomendamos revisar la presión.",
		ca: "El pneumàtic {wheel_ca} es desgasta més pel centre ({center} mm) que pels costats ({inner} i {outer} mm). Pot indicar pressió massa alta: recomanem revisar la pressió.",
	},
	"UNDERINFLATION": {
		es: "El neumático {wheel_es} se gasta más por los lados ({inner} y {outer} mm) que por el centro ({center} mm). Puede indicar presión baja: recomendamos revisar la presión.",
		ca: "El pneumàtic {wheel_ca} es desgasta més pels costats ({inner} i {outer} mm) que pel centre ({center} mm). Pot indicar pressió baixa: recomanem revisar la pressió.",
	},
	"TYRE_AGE_WARN": {
		es: "El neumático {wheel_es} tiene {age} años (fabricado en {year}). A partir de 6 años recomendamos revisarlo cada año aunque tenga dibujo.",
		ca: "El pneumàtic {wheel_ca} té {age} anys (fabricat el {year}). A partir de 6 anys recomanem revisar-lo cada any encara que tingui dibuix.",
	},
	"TYRE_AGE_REPLACE": {
		es: "El neumático {wheel_es} tiene {age} años (fabricado en {year}). Con 10 años o más recomendamos cambiarlo aunque tenga dibujo.",
		ca: "El pneumàtic {wheel_ca} té {age} anys (fabricat el {year}). Amb 10 anys o més recomanem canviar-lo encara que tingui dibuix.",
	},
	"AXLE_MISMATCH": {
		es: "Los dos neumáticos del {axle_es} no son iguales ({left} / {right}). En un mismo eje deben tener la misma medida, carga y velocidad.",
		ca: "Els dos pneumàtics de l'{axle_ca} no són iguals ({left} / {right}). En un mateix eix han de tenir la mateixa mida, càrrega i velocitat.",
	},
	"NEW_TYRES_TO_REAR": {
		es: "Si solo se cambian dos neumáticos, los nuevos se montan en el eje trasero para mantener la estabilidad.",
		ca: "Si només es canvien dos pneumàtics, els nous es munten a l'eix posterior per mantenir l'estabilitat.",
	},
	"TREAD_MISSING": {
		es: "El neumático {wheel_es} no se ha medido. Pida al taller que lo mida con profundímetro.",
		ca: "El pneumàtic {wheel_ca} no s'ha mesurat. Demaneu al taller que el mesuri amb profundímetre.",
	},
	"VERIFY_WITH_GAUGE": {
		es: "La medida del neumático {wheel_es} es automática y con confianza baja: recomendamos confirmarla con profundímetro.",
		ca: "La mesura del pneumàtic {wheel_ca} és automàtica i amb confiança baixa: recomanem confirmar-la amb profundímetre.",
	},
	"SUMMARY": {
		es: "Estado general: {status_es}. {first_es}",
		ca: "Estat general: {status_ca}. {first_ca}",
	},
	"SUMMARY_NONE": {
		es: "Estado general: {status_es}. No hay recomendaciones.",
		ca: "Estat general: {status_ca}. No hi ha recomanacions.",
	},
}

var wheelNames = map[schema.WheelPos]tmpl{
	schema.FL: {"delantero izquierdo", "davanter esquerre"},
	schema.FR: {"delantero derecho", "davanter dret"},
	schema.RL: {"trasero izquierdo", "posterior esquerre"},
	schema.RR: {"trasero derecho", "posterior dret"},
}

var axleNames = map[string]tmpl{
	"front": {"eje delantero", "eix davanter"},
	"rear":  {"eje trasero", "eix posterior"},
}

var sideNames = map[string]tmpl{
	"INNER": {"interior", "interior"},
	"OUTER": {"exterior", "exterior"},
}

var statusNames = map[schema.TreadStatus]tmpl{
	schema.Illegal: {"ilegal, no circular", "il·legal, no circular"},
	schema.Change:  {"cambiar", "canviar"},
	schema.Plan:    {"planificar el cambio", "planificar el canvi"},
	schema.OK:      {"correcto", "correcte"},
	schema.Unknown: {"sin datos suficientes", "sense dades suficients"},
}

// render fills a template; params hold both languages' variants where needed.
func render(code string, p map[string]string) (es, ca string) {
	t, ok := templates[code]
	if !ok {
		return code, code
	}
	pairs := make([]string, 0, 2*len(p))
	for k, v := range p {
		pairs = append(pairs, "{"+k+"}", v)
	}
	r := strings.NewReplacer(pairs...)
	return r.Replace(t.es), r.Replace(t.ca)
}

// fmtMM formats a depth with one decimal and a decimal comma (es/ca):
// 2.7 -> "2,7", 3 -> "3". Integers keep no decimals so the post-filter and the
// customer see the same token.
func fmtMM(v float64) string {
	v = math.Round(v*10) / 10
	if v == math.Trunc(v) {
		return strconv.Itoa(int(v))
	}
	return strings.Replace(strconv.FormatFloat(v, 'f', 1, 64), ".", ",", 1)
}

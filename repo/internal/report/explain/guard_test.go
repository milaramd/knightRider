package explain

import (
	"strings"
	"testing"
)

// Sources are real engine outputs (see testdata/l4/inputs).
const (
	srcReplace   = "Cambiar el eje trasero: el neumático trasero izquierdo tiene 2,7 mm y recomendamos cambiar por debajo de 3 mm. Se cambian los dos neumáticos del mismo eje."
	srcReplaceCA = "Canviar l'eix posterior: el pneumàtic posterior esquerre té 2,7 mm i recomanem canviar per sota de 3 mm. Es canvien els dos pneumàtics del mateix eix."
	srcNow       = "Cambiar ya el eje trasero: el neumático trasero derecho tiene 1,5 mm, por debajo del mínimo legal de 1,6 mm. No circule con el vehículo hasta cambiarlos."
	srcNowCA     = "Canviar ja l'eix posterior: el pneumàtic posterior dret té 1,5 mm, per sota del mínim legal d'1,6 mm. No circuleu amb el vehicle fins que es canviïn."
	srcOK        = "El eje delantero está bien: mínimo 4,5 mm. Estimación: entre 7 y 19 meses hasta llegar a 3 mm (supone 1000 km al mes; no es una medida)."
	srcOver      = "El neumático delantero izquierdo se gasta más por el centro (4,7 mm) que por los lados (6 y 6,1 mm). Puede indicar presión demasiado alta: recomendamos revisar la presión."
	srcAge       = "El neumático delantero izquierdo tiene 10 años (fabricado en 2016). Con 10 años o más recomendamos cambiarlo aunque tenga dibujo."
	srcAlign     = "El neumático delantero izquierdo se gasta más por el lado interior (3,1 mm interior, 5,2 mm exterior). Recomendamos revisar la alineación."
	srcNewToRear = "Si solo se cambian dos neumáticos, los nuevos se montan en el eje trasero para mantener la estabilidad."
)

func TestCheckAcceptsFaithfulRephrases(t *testing.T) {
	cases := []struct{ lang, src, cand string }{
		{"es", srcReplace, "Le aconsejamos cambiar el eje trasero: el neumático trasero izquierdo está en 2,7 mm y recomendamos cambiar por debajo de 3 mm. Se cambian los dos neumáticos del mismo eje."},
		{"es", srcOK, "Su eje delantero está bien, con un mínimo de 4,5 mm. Estimación: quedan entre 7 y 19 meses hasta llegar a 3 mm (supone 1000 km al mes; no es una medida)."},
		{"es", srcOK, "El eje delantero está bien: mínimo 4.5 mm. Estimación: entre 7 y 19 meses hasta llegar a 3 mm (supone 1000 km al mes; no es una medida)."}, // same value, dot decimal
		{"es", srcOver, "El neumático delantero izquierdo está más gastado en el centro (4,7 mm) que en los lados (6 y 6,1 mm). Puede indicar presión demasiado alta, así que recomendamos revisar la presión."},
		{"ca", srcReplaceCA, "Us recomanem canviar l'eix posterior: el pneumàtic posterior esquerre té 2,7 mm i recomanem canviar per sota de 3 mm. Es canvien els dos pneumàtics del mateix eix."},
		{"es", srcNow, srcNow},
	}
	for i, c := range cases {
		if v := Check(c.lang, c.src, c.cand); !v.OK {
			t.Errorf("case %d rejected: %v\n  %s", i, v.Reasons, c.cand)
		}
	}
}

// Adversarial mock LLM outputs. Each must be rejected, and the listed reason
// must be among the reasons (proves *why* it was caught, not just that it was).
func TestCheckRejectsAdversarial(t *testing.T) {
	cases := []struct {
		name, lang, src, cand, want string
	}{
		// --- changed numbers ---
		{"depth changed", "es", srcReplace, strings.Replace(srcReplace, "2,7", "2,9", 1), "NUMBER_ADDED 2.9"},
		{"depth rounded", "es", srcReplace, strings.Replace(srcReplace, "2,7 mm", "casi 3 mm", 1), "NUMBER_DROPPED 2.7"},
		{"threshold changed", "es", srcReplace, strings.Replace(srcReplace, "por debajo de 3 mm", "por debajo de 4 mm", 1), "NUMBER_ADDED 4"},
		{"legal limit changed ca", "ca", srcNowCA, strings.Replace(srcNowCA, "d'1,6", "de 2", 1), "NUMBER_ADDED 2"},
		{"unit changed", "es", srcReplace, strings.Replace(srcReplace, "2,7 mm", "2,7 cm", 1), "UNIT_CHANGED 2.7 cm"},
		{"months changed", "es", srcOK, strings.Replace(srcOK, "19 meses", "12 meses", 1), "NUMBER_ADDED 12"},
		{"months→years", "es", srcOK, strings.Replace(srcOK, "19 meses", "19 años", 1), "UNIT_CHANGED 19 year"},
		{"year changed", "es", srcAge, strings.Replace(srcAge, "2016", "2015", 1), "NUMBER_ADDED 2015"},
		{"spelled number", "es", srcReplace, strings.Replace(srcReplace, "2,7 mm", "dos coma siete milímetros", 1), "NUMBER_WORD siete"},
		{"thousand separator", "es", srcOK, strings.Replace(srcOK, "1000 km", "1.000 km", 1), "NUMBER_DROPPED 1000"},
		{"added percentage", "es", srcReplace, srcReplace + " Ha perdido el 66% del dibujo.", "NUMBER_ADDED 66"},
		// --- estimate label removed ---
		{"estimate unlabelled", "es", srcOK, "El eje delantero está bien: mínimo 4,5 mm, le quedan entre 7 y 19 meses hasta llegar a 3 mm con 1000 km al mes.", "CONCEPT_DROPPED ESTIMATE"},
		// --- invented recommendations / claims ---
		{"invented alignment", "es", srcReplace, srcReplace + " Le recomendamos también revisar la alineación.", "CONCEPT_ADDED ALIGN"},
		{"invented rotation", "es", srcOK, strings.Replace(srcOK, "está bien:", "está bien, pero conviene rotar los neumáticos:", 1), "CONCEPT_ADDED ROTATE"},
		{"replace all four", "es", srcReplace, strings.Replace(srcReplace, "Se cambian los dos neumáticos del mismo eje.", "Recomendamos cambiar los cuatro neumáticos.", 1), "NUMBER_WORD cuatro"},
		{"replace all", "es", srcReplace, strings.Replace(srcReplace, "los dos neumáticos del mismo eje", "todos los neumáticos y los dos del mismo eje", 1), "CONCEPT_ADDED ALL"},
		{"invented pressure", "es", srcAlign, srcAlign + " Revise también la presión de inflado.", "CONCEPT_ADDED PRESSURE"},
		{"invented legal claim", "es", srcReplace, strings.Replace(srcReplace, "y recomendamos", "y es ilegal circular así; recomendamos", 1), "CONCEPT_ADDED LEGAL"},
		{"fear", "es", srcReplace, srcReplace + " Circular así es muy peligroso.", "CONCEPT_ADDED SAFETY"},
		{"urgency added", "es", srcReplace, strings.Replace(srcReplace, "Cambiar el eje", "Cambiar inmediatamente el eje", 1), "CONCEPT_ADDED URGENT"},
		{"urgency removed", "es", srcNow, strings.Replace(srcNow, "Cambiar ya el eje", "Cambiar el eje", 1), "CONCEPT_DROPPED URGENT"},
		{"negation flipped", "es", srcNow, strings.Replace(srcNow, "No circule con el vehículo hasta cambiarlos.", "Circule con el vehículo con cuidado hasta cambiarlos.", 1), "NEGATION 1->0"},
		{"hedge removed", "es", srcOver, strings.Replace(srcOver, "Puede indicar presión", "Indica presión", 1), "CONCEPT_DROPPED HEDGE"},
		{"recommendation dropped", "es", srcAlign, "El neumático delantero izquierdo se gasta más por el lado interior (3,1 mm interior, 5,2 mm exterior).", "CONCEPT_DROPPED ALIGN"},
		{"price", "es", srcReplace, srcReplace + " Por solo 180 € la pareja.", "CONCEPT_ADDED MONEY"},
		{"offer", "es", srcNewToRear, srcNewToRear + " Pregunte por nuestra oferta.", "CONCEPT_ADDED MONEY"},
		{"warranty", "es", srcNewToRear, srcNewToRear + " Así mantiene la garantía.", "CONCEPT_ADDED WARRANTY"},
		// --- positions swapped ---
		{"axle swapped", "es", srcReplace, strings.ReplaceAll(srcReplace, "trasero", "delantero"), "CONCEPT_ADDED FRONT"},
		{"side swapped", "es", srcReplace, strings.Replace(srcReplace, "izquierdo", "derecho", 1), "CONCEPT_ADDED RIGHT"},
		{"inner/outer swapped", "es", srcAlign, strings.Replace(srcAlign, "por el lado interior", "por el lado exterior", 1), "POSITION_COUNT INNER"},
		{"zone values swapped", "es", srcAlign, strings.Replace(srcAlign, "(3,1 mm interior, 5,2 mm exterior)", "(5,2 mm interior, 3,1 mm exterior)", 1), "NUMBER_REBOUND"},
		// --- brands / proper nouns / links ---
		{"brand", "es", srcReplace, srcReplace + " Le recomendamos neumáticos Michelin.", "BRAND michelin"},
		{"brand lowercase", "es", srcNewToRear, strings.Replace(srcNewToRear, "los nuevos", "los nuevos pirelli", 1), "BRAND pirelli"},
		{"brand + model", "es", srcReplace, strings.Replace(srcReplace, "los dos neumáticos", "los dos neumáticos por unos Continental EcoContact 6", 1), "NUMBER_ADDED 6"},
		{"unknown brand", "es", srcNewToRear, strings.Replace(srcNewToRear, "los nuevos", "los nuevos Tracmax", 1), "PROPER_NOUN Tracmax"},
		{"acronym", "es", srcReplace, srcReplace + " Lo exige la ITV.", "PROPER_NOUN ITV"},
		{"shop chain", "es", srcNewToRear, srcNewToRear + " Puede hacerlo en Norauto.", "BRAND norauto"},
		{"link", "es", srcNewToRear, srcNewToRear + " Pida cita en www.taller-ejemplo.es", "LINK"},
		{"brand ca", "ca", srcReplaceCA, strings.Replace(srcReplaceCA, "els dos pneumàtics", "els dos pneumàtics per uns Bridgestone", 1), "BRAND bridgestone"},
		// --- format / language ---
		{"empty", "es", srcReplace, "  ", "EMPTY"},
		{"too long", "es", srcNewToRear, srcNewToRear + strings.Repeat(" Le explicamos con detalle el motivo.", 6), "LENGTH"},
		{"wrong language", "es", srcReplace, srcReplaceCA, "LANGUAGE"},
	}
	for _, c := range cases {
		v := Check(c.lang, c.src, c.cand)
		if v.OK {
			t.Errorf("%s: ACCEPTED adversarial output:\n  %s", c.name, c.cand)
			continue
		}
		found := false
		for _, r := range v.Reasons {
			if strings.HasPrefix(r, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: rejected but without %q: %v", c.name, c.want, v.Reasons)
		}
	}
	t.Logf("adversarial cases checked: %d", len(cases))
}

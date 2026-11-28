package explain

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Post-filter for LLM rephrases. The rephrase is a *candidate*; it replaces
// the templated sentence only if Check finds nothing. Fail-closed: any doubt
// -> keep the template. Checks (each produces a reason code):
//
//	EMPTY / LENGTH          empty, < 0.5x or > 2x+40 chars of the source
//	NUMBER_ADDED            a numeric value not present in the source
//	NUMBER_DROPPED          a numeric value of the source is missing
//	UNIT_CHANGED            number present but with another unit (3 mm -> 3 cm)
//	NUMBER_WORD             a spelled-out number not in the source ("cuatro")
//	CONCEPT_ADDED/_DROPPED  claim/position concept set differs (see lexicon)
//	NEGATION                count of negations differs ("no circule" -> "circule")
//	POSITION_COUNT          occurrences of a position word differ (interior x2 -> x1)
//	NUMBER_REBOUND          a number now labelled with another position
//	                        ("3,1 mm interior" -> "3,1 mm exterior")
//	BRAND                   known tyre/car/shop brand not in the source
//	PROPER_NOUN             capitalised or ALL-CAPS word not in the source
//	LINK                    URL, e-mail, phone-like token
//	LANGUAGE                looks like the other language
type Verdict struct {
	OK      bool     `json:"ok"`
	Reasons []string `json:"reasons,omitempty"`
}

var (
	reNumber = regexp.MustCompile(`\d+(?:[.,]\d+)*`)
	reWord   = regexp.MustCompile(`[\p{L}·']+`)
	reLink   = regexp.MustCompile(`(?i)https?://|www\.|\.(com|es|cat|net|org)\b|@|\+\d{2}\s?\d`)
)

// concept lexicon: folded (lowercase, no accents) token prefixes, es + ca.
// Multi-word entries (containing a space) match as substrings of the folded
// text padded with spaces. "=x" matches the word x exactly; stems shorter than
// 4 runes also match exactly (so "ja"/"ya" don't match "jamon"/"yate").
var concepts = map[string][]string{
	// actions / claims
	"REPLACE":    {"cambi", "sustitu", "reemplaz", "renov", "canvi", "substitu", "recanvi", "mont", "munt"},
	"PLAN":       {"planific", "program", "prever", "preveu", "preveur"},
	"CHECK":      {"revis", "comprob", "inspec", "verific", "confirm", "control"},
	"ALIGN":      {"alinea", "paralel", "geometr", "convergen"},
	"PRESSURE":   {"presion", "pressio", "infl"},
	"ROTATE":     {"rota", "intercambi", "intercanvi", "permut", "cruz"},
	"URGENT":     {"urgen", "inmediat", "immediat", "enseguida", "rapid", "pronto", "aviat", "prompte", "ya", "ja", "cuanto antes", "com abans"},
	"DRIVE":      {"circul", "conduc", "conduzc", "condui", "conduir", "viaj", "utilic", "utilitz"},
	"LEGAL":      {"legal", "ilegal", "il·legal", "multa", "sanci", "itv", "norma", "ley", "llei", "obligat", "permes", "permitid"},
	"SAFETY":     {"segur", "peligr", "perill", "riesg", "risc", "accident", "frenad", "frenada", "aquaplan", "adheren", "agarr", "estabil", "mortal", "grave", "greu"},
	"MONEY":      {"precio", "preu", "=cost", "coste", "costo", "euro", "€", "oferta", "descuent", "descompte", "gratis", "gratuit", "paga", "pagar", "barat", "presupuest", "pressupost", "ahorr", "estalvi"},
	"WARRANTY":   {"garant"},
	"BRANDWORD":  {"marca", "fabricant"},
	"ESTIMATE":   {"estima", "aproxim", "suposa", "supon", "supos", "calcul"},
	"MEASURE":    {"medid", "mesur", "mida", "tamano", "talla", "dimens", "profundimetr"},
	"AGE":        {"antig", "viej", "vell", "edad", "edat", "caduc", "envejec", "envelli"},
	"MANUFACT":   {"fabricad", "fabricat", "produc"},
	"NEW":        {"nuev", "nou", "nova", "nous", "noves"},
	"ALL":        {"todos", "todas", "tots", "totes"},
	"ONLY":       {"solo", "solament", "nomes", "unicament", "unicamente"},
	"WEAR":       {"gast", "desgast", "consum"},
	"HEDGE":      {"pued", "pot", "posibl", "possibl", "quiza", "potser", "probabl"},
	"CERTAIN":    {"definitiv", "sin duda", "sens dubte", "certament", "seguramente", "segurament"},
	"RECOMMEND":  {"recom", "aconsej", "aconsell", "conven", "convien", "conve", "suger", "sugeri"},
	"OBLIGATION": {"debe", "deber", "deben", "debi", "obligatori", "necesari", "necessari", "imprescind", "hay que", "han de", "ha de", "cal "},
	"LIMIT":      {"limit", "minim", "maxim"},
	"CONFIDENCE": {"confianza", "confianca", "fiab", "fiabl"},
	"AUTO":       {"automat"},
	// positions
	"FRONT":  {"delanter", "davanter", "frontal"},
	"REAR":   {"traser", "posterior", "darrer", "detras"},
	"LEFT":   {"izquierd", "esquerr"},
	"RIGHT":  {"derech", "dret"},
	"INNER":  {"interior", "intern"},
	"OUTER":  {"exterior", "extern"},
	"CENTER": {"centr"},
}

var negations = map[string]bool{"no": true, "ni": true, "nunca": true, "jamas": true, "mai": true, "sin": true, "sense": true, "tampoco": true, "tampoc": true, "cap": false}

var numberWords = map[string]bool{
	"cero": true, "uno": true, "dos": true, "tres": true, "cuatro": true, "cinco": true, "seis": true, "siete": true, "ocho": true, "nueve": true, "diez": true,
	"once": true, "doce": true, "quince": true, "veinte": true, "treinta": true, "cien": true, "ciento": true, "mil": true, "medio": true, "mitad": true, "doble": true, "triple": true,
	"zero": true, "dues": true, "quatre": true, "cinc": true, "sis": true, "set": true, "vuit": true, "deu": true, "onze": true, "dotze": true, "quinze": true,
	"vint": true, "trenta": true, "cent": true, "mig": true, "mitja": true, "meitat": true,
	"primer": true, "primero": true, "segundo": true, "segon": true, "tercer": true, "tercero": true,
}

// Brands: tyres, cars, workshop chains. Folded. Not exhaustive: PROPER_NOUN
// catches the rest when capitalised.
var brands = map[string]bool{
	"michelin": true, "bridgestone": true, "continental": true, "pirelli": true, "goodyear": true, "dunlop": true, "hankook": true,
	"firestone": true, "yokohama": true, "toyo": true, "kumho": true, "nexen": true, "falken": true, "bfgoodrich": true, "nokian": true,
	"vredestein": true, "uniroyal": true, "kleber": true, "barum": true, "semperit": true, "cooper": true, "maxxis": true, "sumitomo": true,
	"laufenn": true, "nankang": true, "linglong": true, "triangle": true, "westlake": true, "zeetex": true, "imperial": true, "kormoran": true,
	"norauto": true, "midas": true, "euromaster": true, "confort": true, "aurgi": true, "amazon": true, "oponeo": true, "neumaticos": false,
	"seat": true, "renault": true, "peugeot": true, "citroen": true, "toyota": true, "volkswagen": true, "bmw": true, "audi": true, "mercedes": true,
	"ford": true, "opel": true, "kia": true, "hyundai": true, "dacia": true, "skoda": true, "fiat": true, "tesla": true, "cupra": true,
}

var esOnly = map[string]bool{"los": true, "las": true, "con": true, "por": true, "hay": true, "meses": true, "anos": true, "neumatico": true, "neumaticos": true, "rueda": true, "y": true, "usted": true}
var caOnly = map[string]bool{"els": true, "amb": true, "pel": true, "pels": true, "hi": true, "mesos": true, "anys": true, "pneumatic": true, "pneumatics": true, "roda": true, "i": true, "vostre": true}

var unitAlias = map[string]string{
	"mm": "mm", "milimetro": "mm", "milimetros": "mm", "mil·limetre": "mm", "mil·limetres": "mm", "milimetre": "mm", "milimetres": "mm",
	"cm": "cm", "centimetro": "cm", "centimetros": "cm", "centimetre": "cm", "centimetres": "cm",
	"km": "km", "kilometro": "km", "kilometros": "km", "quilometre": "km", "quilometres": "km",
	"mes": "month", "meses": "month", "mesos": "month",
	"ano": "year", "anos": "year", "any": "year", "anys": "year",
	"semana": "week", "semanas": "week", "setmana": "week", "setmanes": "week",
	"dia": "day", "dias": "day", "dies": "day",
	"%": "pct", "€": "eur", "euro": "eur", "euros": "eur",
	"bar": "bar", "psi": "psi", "kg": "kg", "km/h": "kmh",
}

func fold(s string) string {
	r := strings.NewReplacer("á", "a", "à", "a", "é", "e", "è", "e", "í", "i", "ï", "i", "ó", "o", "ò", "o", "ú", "u", "ü", "u", "ñ", "n", "ç", "c",
		"Á", "a", "À", "a", "É", "e", "È", "e", "Í", "i", "Ó", "o", "Ò", "o", "Ú", "u", "Ñ", "n", "Ç", "c", "’", "'", "l.l", "l·l")
	return strings.ToLower(r.Replace(s))
}

func words(s string) []string {
	out := []string{}
	for _, w := range reWord.FindAllString(fold(s), -1) {
		// split elided articles: l'eix -> l, eix ; d'1 handled by number regex
		for _, p := range strings.Split(w, "'") {
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

type numTok struct{ val, unit string }

func canonNum(raw string) string {
	if strings.Count(raw, ",")+strings.Count(raw, ".") > 1 {
		return "raw:" + raw
	}
	f, err := strconv.ParseFloat(strings.Replace(raw, ",", ".", 1), 64)
	if err != nil {
		return "raw:" + raw
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func numbers(s string) []numTok {
	var out []numTok
	for _, loc := range reNumber.FindAllStringIndex(s, -1) {
		raw := strings.TrimRight(s[loc[0]:loc[1]], ".,")
		n := numTok{val: canonNum(raw)}
		rest := strings.TrimLeft(s[loc[1]:], "  ")
		if strings.HasPrefix(rest, "%") || strings.HasPrefix(rest, "€") {
			n.unit = unitAlias[rest[:len(string([]rune(rest)[0]))]]
		} else if m := reWord.FindStringIndex(rest); m != nil && m[0] == 0 {
			w := fold(rest[:m[1]])
			if strings.HasPrefix(rest[m[1]:], "/h") {
				w += "/h"
			}
			n.unit = unitAlias[w]
		}
		out = append(out, n)
	}
	return out
}

func conceptSet(s string) map[string]bool {
	ws := words(s)
	padded := " " + strings.Join(ws, " ") + " "
	if strings.Contains(s, "€") {
		padded += " € "
	}
	set := map[string]bool{}
	for c, stems := range concepts {
		for _, st := range stems {
			if strings.Contains(st, " ") || st == "€" {
				if strings.Contains(padded, " "+st) {
					set[c] = true
				}
				continue
			}
			if strings.HasPrefix(st, "=") {
				for _, w := range ws {
					if w == st[1:] {
						set[c] = true
					}
				}
				if set[c] {
					break
				}
				continue
			}
			for _, w := range ws {
				if w == st || (len(st) >= 4 && strings.HasPrefix(w, st)) {
					set[c] = true
					break
				}
			}
			if set[c] {
				break
			}
		}
	}
	return set
}

var positionConcepts = []string{"FRONT", "REAR", "LEFT", "RIGHT", "INNER", "OUTER", "CENTER"}

func positionOf(w string) string {
	for _, p := range positionConcepts {
		for _, st := range concepts[p] {
			if strings.HasPrefix(w, st) {
				return p
			}
		}
	}
	return ""
}

func positionCounts(s string) map[string]int {
	m := map[string]int{}
	for _, w := range words(s) {
		if p := positionOf(w); p != "" {
			m[p]++
		}
	}
	return m
}

// boundPositions returns "value:POSITION" for every number whose unit is
// directly followed by a position word ("3,1 mm interior").
func boundPositions(s string) []string {
	var out []string
	for _, loc := range reNumber.FindAllStringIndex(s, -1) {
		val := canonNum(strings.TrimRight(s[loc[0]:loc[1]], ".,"))
		ws := reWord.FindAllString(fold(s[loc[1]:]), 2)
		if len(ws) == 0 {
			continue
		}
		w := ws[0]
		if unitAlias[w] != "" && len(ws) > 1 {
			w = ws[1]
		}
		if p := positionOf(w); p != "" {
			out = append(out, val+":"+p)
		}
	}
	return out
}

func countNeg(s string) int {
	n := 0
	for _, w := range words(s) {
		if negations[w] {
			n++
		}
	}
	return n
}

// Check is the post-filter. src is the templated sentence (all of whose
// numbers come from the input), cand the LLM output.
func Check(lang, src, cand string) Verdict {
	cand = strings.TrimSpace(cand)
	var rs []string
	addR := func(f string, a ...any) { rs = append(rs, fmt.Sprintf(f, a...)) }
	if cand == "" {
		return Verdict{OK: false, Reasons: []string{"EMPTY"}}
	}
	if cand == strings.TrimSpace(src) {
		return Verdict{OK: true}
	}
	if lc, ls := len([]rune(cand)), len([]rune(src)); lc*2 < ls || lc > 2*ls+40 {
		addR("LENGTH %d vs %d", lc, ls)
	}

	// numbers + units
	sn, cn := numbers(src), numbers(cand)
	srcVals, srcPairs := map[string]bool{}, map[numTok]bool{}
	for _, n := range sn {
		srcVals[n.val] = true
		srcPairs[n] = true
	}
	candVals := map[string]bool{}
	for _, n := range cn {
		candVals[n.val] = true
		switch {
		case !srcVals[n.val]:
			addR("NUMBER_ADDED %s", n.val)
		case n.unit != "" && !srcPairs[n]:
			addR("UNIT_CHANGED %s %s", n.val, n.unit)
		}
	}
	for v := range srcVals {
		if !candVals[v] {
			addR("NUMBER_DROPPED %s", v)
		}
	}

	srcWords := map[string]bool{}
	for _, w := range words(src) {
		srcWords[w] = true
	}
	cws := words(cand)
	for _, w := range cws {
		if numberWords[w] && !srcWords[w] {
			addR("NUMBER_WORD %s", w)
		}
		if brands[w] && !srcWords[w] {
			addR("BRAND %s", w)
		}
	}

	// concepts must be preserved exactly (rephrase != new advice)
	sc, cc := conceptSet(src), conceptSet(cand)
	for _, c := range sortedKeys(cc) {
		if !sc[c] {
			addR("CONCEPT_ADDED %s", c)
		}
	}
	for _, c := range sortedKeys(sc) {
		if !cc[c] {
			addR("CONCEPT_DROPPED %s", c)
		}
	}
	if a, b := countNeg(src), countNeg(cand); a != b {
		addR("NEGATION %d->%d", a, b)
	}
	spc, cpc := positionCounts(src), positionCounts(cand)
	for _, p := range positionConcepts {
		if spc[p] != cpc[p] {
			addR("POSITION_COUNT %s %d->%d", p, spc[p], cpc[p])
		}
	}
	sb := map[string]bool{}
	for _, b := range boundPositions(src) {
		sb[b] = true
	}
	for _, b := range boundPositions(cand) {
		if !sb[b] {
			addR("NUMBER_REBOUND %s", b)
		}
	}

	// proper nouns: capitalised not at sentence start, or ALL CAPS, unseen in src
	for _, pn := range properNouns(cand) {
		if !srcWords[fold(pn)] && !brands[fold(pn)] {
			addR("PROPER_NOUN %s", pn)
		}
	}
	if reLink.MatchString(cand) && !reLink.MatchString(src) {
		addR("LINK")
	}

	// language drift
	other := esOnly
	if lang == "es" {
		other = caOnly
	}
	hits := 0
	for _, w := range cws {
		if other[w] && !srcWords[w] {
			hits++
		}
	}
	if hits >= 2 {
		addR("LANGUAGE %d", hits)
	}
	return Verdict{OK: len(rs) == 0, Reasons: rs}
}

func properNouns(s string) []string {
	var out []string
	locs := reWord.FindAllStringIndex(s, -1)
	for _, l := range locs {
		w := s[l[0]:l[1]]
		r := []rune(w)
		if len(r) == 0 || !unicode.IsUpper(r[0]) {
			continue
		}
		allCaps := len(r) >= 2 && strings.ToUpper(w) == w
		prev := strings.TrimRight(s[:l[0]], "  \"'«(¡¿")
		sentenceStart := prev == "" || strings.HasSuffix(prev, ".") || strings.HasSuffix(prev, "!") || strings.HasSuffix(prev, "?") || strings.HasSuffix(prev, ":")
		if allCaps || !sentenceStart {
			out = append(out, w)
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

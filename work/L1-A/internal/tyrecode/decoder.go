package tyrecode

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Option A: Normalize → pull the DOT block out → ONE anchored regex for
// size + service description → table lookups → flags from the leftover tokens.
// All grammar knowledge for the size lives in reSize; fix the grammar there.

// reSize is the whole size + service description. It is anchored to a token
// boundary (not ^) so leading brand/model text is skipped; the leftmost match
// wins.
var reSize = regexp.MustCompile(`(?:^|[^A-Z0-9.])` +
	`(?:(?P<pre>P|LT|ST)\s*)?` + // P-metric / light truck / special trailer prefix
	`(?P<w>\d{3})` + // section width, mm
	`(?:/|\s)?` + // slash (may be missing or a space)
	`(?P<a>\d{2})?` + // aspect ratio, % (omitted on some C tyres: 185R14C)
	`(?:\s*(?P<cons>ZR|R|D|B|-)\s*|\s+)` + // construction, or just a gap
	`(?P<rim>\d{2}(?:\.5)?)` + // rim diameter, inches
	`(?:\s*(?P<suf>C|LT)\b)?` + // commercial / light-truck suffix
	`(?:\s*(?P<po>\()?(?P<li>\d{2,3})(?:/(?P<li2>\d{2,3}))?\s*(?P<po2>\()?(?P<sym>[A-Z])(?:(?P<pc>\))|\b))?`)

var (
	idx         = func(name string) int { return reSize.SubexpIndex(name) }
	iPre, iW    = idx("pre"), idx("w")
	iA, iCons   = idx("a"), idx("cons")
	iRim, iSuf  = idx("rim"), idx("suf")
	iPo, iLi    = idx("po"), idx("li")
	iLi2, iPo2  = idx("li2"), idx("po2")
	iSym, iPc   = idx("sym"), idx("pc")
	reDateToken = regexp.MustCompile(`^\d{3,4}$`)
	// loose twins: every digit slot also accepts its OCR look-alike letters.
	reSizeLoose      = regexp.MustCompile(strings.ReplaceAll(reSize.String(), `\d`, `[0-9`+ocrLetters+`]`))
	reDateTokenLoose = regexp.MustCompile(`^[0-9` + ocrLetters + `]{3,4}$`)
	reDOTToken       = regexp.MustCompile(`^[A-Z0-9]{1,8}$`)
	reAltSvc         = regexp.MustCompile(`^\(\d{2,3}(?:/\d{2,3})?[A-Z]\)$`)
)

// flagAliases: token → flags. "RF"/"REINF" are reinforced (= extra load in
// ETRTO terms) so they also emit XL; run-flat brand markers map to RFT.
var flagAliases = map[string][]string{
	"XL": {"XL"}, "REINF": {"XL"}, "REINFORCED": {"XL"}, "RF": {"XL", "RF"},
	"RFT": {"RFT"}, "ROF": {"RFT"}, "SSR": {"RFT"}, "ZP": {"RFT"}, "ZPS": {"RFT"},
	"RSC": {"RFT"}, "EMT": {"RFT"}, "DSST": {"RFT"}, "HRS": {"RFT"}, "RUNFLAT": {"RFT"},
	"M+S": {"M+S"}, "3PMSF": {"3PMSF"},
}

// ignorable tokens carry no field we output.
var ignorable = map[string]bool{"TL": true, "TT": true, "TUBELESS": true, "RADIAL": true, "TUBE": true, "TYPE": true}

type decoder struct{}

// NewDecoder returns the option-A L1 decoder. It also implements Scorer.
func NewDecoder() Decoder { return decoder{} }

// NewScorer returns the L1 grammar as an L2 candidate scorer.
func NewScorer() Scorer { return decoder{} }

func (decoder) Decode(ctx context.Context, element, raw string, ref time.Time) (*schema.TyreResult, error) {
	start := time.Now()
	res, _ := best(raw, ref)
	res.Element = element
	res.ElapsedMS = time.Since(start).Milliseconds()
	return res, nil
}

func (decoder) Score(text string, ref time.Time) (*schema.TyreResult, float64) {
	return best(text, ref)
}

// best parses the normalised text with the strict regex and, unless that
// parse is already clean, again with the loose (OCR look-alike) regex, and
// keeps the higher-scoring result.
func best(raw string, ref time.Time) (*schema.TyreResult, float64) {
	norm := Normalize(raw)
	r1 := parse(raw, norm, ref, false)
	s1 := plausibility(r1)
	if r1.OK && r1.LoadIndex != nil && r1.SpeedSymbol != nil && *r1.Confidence == 1 {
		return r1, s1
	}
	r2 := parse(raw, norm, ref, true)
	if s2 := plausibility(r2); s2 > s1 && contains(r2.Warnings, "OCR_REPAIRED") {
		return r2, s2
	}
	return r1, s1
}

type span struct{ a, b int }

// parse runs the grammar on an already-normalised string. With loose=true
// digit slots accept OCR look-alikes (O→0, S→5, …), repaired per slot.
func parse(raw, s string, ref time.Time, loose bool) *schema.TyreResult {
	res := schema.NewTyreResult(1, "", "text")
	res.RawText = schema.Ptr(raw)
	conf := 1.0
	fc := map[string]float64{}
	warn := func(code string) {
		for _, w := range res.Warnings {
			if w == code {
				return
			}
		}
		res.Warnings = append(res.Warnings, code)
	}
	repairs := 0
	digits := func(x string) string {
		if !loose {
			return x
		}
		b := []byte(x)
		for i, c := range b {
			if d, ok := ocrDigit[c]; ok {
				b[i] = d
				repairs++
			}
		}
		return string(b)
	}

	toks, spans := tokens(s)
	used := make([]bool, len(toks))

	// ---- DOT block: "DOT" then up to 5 plant/type tokens, date = last 3–4 digit token.
	var dotDate string
	dotFound := false
	for i, t := range toks {
		if t != "DOT" {
			continue
		}
		dotFound = true
		used[i] = true
		date := -1
		for j := i + 1; j < len(toks) && j <= i+5; j++ {
			if !reDOTToken.MatchString(toks[j]) || isKnownToken(toks[j]) {
				break
			}
			if reDateToken.MatchString(toks[j]) {
				date = j
				// keep going only while the following token is also a date-like digit group
				if j+1 < len(toks) && len(toks[j+1]) == 4 && reDateToken.MatchString(toks[j+1]) {
					continue
				}
				break
			}
		}
		if date < 0 && loose { // no clean date: last look-alike token of the DOT run
			for j := i + 1; j < len(toks) && j <= i+5; j++ {
				if !reDOTToken.MatchString(toks[j]) || isKnownToken(toks[j]) {
					break
				}
				if reDateTokenLoose.MatchString(toks[j]) && strings.IndexAny(toks[j], "0123456789") >= 0 {
					date = j
				}
			}
		}
		if date >= 0 {
			for k := i + 1; k <= date; k++ {
				used[k] = true
			}
			dotDate = digits(toks[date])
			res.DOTRaw = schema.Ptr(strings.Join(toks[i:date+1], " "))
		}
		break
	}

	// ---- size + service description: one regex on the string with DOT tokens blanked.
	masked := []byte(s)
	for i, u := range used {
		if u {
			for k := spans[i].a; k < spans[i].b; k++ {
				masked[k] = ' '
			}
		}
	}
	re := reSize
	if loose {
		re = reSizeLoose
	}
	m := re.FindSubmatchIndex(masked)
	g := func(i int) string {
		if m == nil || m[2*i] < 0 {
			return ""
		}
		return string(masked[m[2*i]:m[2*i+1]])
	}
	var parts []string
	if m != nil {
		start, end := m[0], m[1]
		for i := range toks { // tokens overlapping the match are consumed
			if spans[i].b > start && spans[i].a < end {
				used[i] = true
				if spans[i].b > end { // match stopped mid-token: the tail is junk
					warn("UNRECOGNIZED_TEXT")
					conf *= 0.9
				}
			}
		}
		if pre := g(iPre); pre == "P" || pre == "LT" {
			res.TyreClass = schema.Ptr(pre)
		} else if pre == "ST" {
			warn("TYRE_CLASS_ST")
		}
		if suf := g(iSuf); suf != "" {
			res.TyreClass = schema.Ptr(suf)
			if suf == "C" {
				res.Flags = append(res.Flags, "C")
			}
		}
		wS, aS, rimS := digits(g(iW)), digits(g(iA)), digits(g(iRim))
		w, _ := strconv.Atoi(wS)
		res.WidthMM = schema.Ptr(w)
		sizeConf := 1.0
		if w < 115 || w > 455 || w%5 != 0 {
			warn("WIDTH_UNUSUAL")
			sizeConf *= 0.6
		}
		if a := aS; a != "" {
			av, _ := strconv.Atoi(a)
			res.AspectPct = schema.Ptr(av)
			if av < 20 || av > 95 || av%5 != 0 {
				warn("ASPECT_UNUSUAL")
				sizeConf *= 0.6
			}
		} else {
			warn("ASPECT_OMITTED")
		}
		switch c := g(iCons); c {
		case "ZR":
			res.Construction = schema.Ptr("R")
			res.ZR = true
		case "R", "D", "B":
			res.Construction = schema.Ptr(c)
		case "-":
			res.Construction = schema.Ptr("D")
		default:
			// "205 55 16": no construction letter. Virtually every car tyre
			// is radial; assume R but say so and lower confidence.
			res.Construction = schema.Ptr("R")
			warn("CONSTRUCTION_ASSUMED")
			sizeConf *= 0.8
		}
		rim, _ := strconv.ParseFloat(rimS, 64)
		res.RimIn = schema.Ptr(rim)
		if rim < 10 || rim > 24 {
			warn("RIM_UNUSUAL")
			sizeConf *= 0.6
		}
		fc["size"] = sizeConf
		conf *= sizeConf
		sizeStr := g(iPre) + wS
		if res.AspectPct != nil {
			sizeStr += "/" + aS
		}
		cons := "R"
		if res.ZR {
			cons = "ZR"
		} else if res.Construction != nil {
			cons = *res.Construction
		}
		sizeStr += " " + cons + rimS + g(iSuf)
		parts = append(parts, sizeStr)

		// service description
		if li := digits(g(iLi)); li != "" {
			lsConf := 1.0
			v, _ := strconv.Atoi(li)
			res.LoadIndex = schema.Ptr(v)
			if kg, ok := LoadIndexKG[v]; ok {
				res.LoadKG = schema.Ptr(kg)
			} else {
				warn("LOAD_INDEX_UNKNOWN")
				lsConf = 0.8
			}
			svc := li
			if li2 := digits(g(iLi2)); li2 != "" {
				v2, _ := strconv.Atoi(li2)
				res.LoadIndexDual = schema.Ptr(v2)
				if kg, ok := LoadIndexKG[v2]; ok {
					res.LoadKGDual = schema.Ptr(kg)
				} else {
					warn("LOAD_INDEX_UNKNOWN")
					lsConf = 0.8
				}
				if v2 >= v {
					warn("LOAD_INDEX_DUAL_NOT_LOWER")
					lsConf *= 0.7
				}
				svc += "/" + li2
			}
			sym := g(iSym)
			res.SpeedSymbol = schema.Ptr(sym)
			if kmh, ok := SpeedKMH[sym]; ok {
				res.SpeedKMH = schema.Ptr(kmh)
			} else {
				warn("SPEED_SYMBOL_UNKNOWN")
				lsConf *= 0.8
			}
			paren := g(iPo) != "" || g(iPo2) != "" || g(iPc) != ""
			if paren {
				res.SpeedOpenEnded = true
				svc = "(" + svc + sym + ")"
			} else {
				svc += sym
			}
			fc["load_speed"] = lsConf
			conf *= lsConf
			parts = append(parts, svc)
		} else {
			warn("NO_SERVICE_DESC")
			if res.ZR { // bare ZR: > 240 km/h, no symbol
				res.SpeedKMH = schema.Ptr(240)
				res.SpeedOpenEnded = true
			}
		}
	} else {
		warn("SIZE_UNPARSED")
	}

	// ---- leftover tokens: flags, alt service description, junk; DOT fallback.
	unknown := 0
	for i, t := range toks {
		if used[i] {
			continue
		}
		if fs, ok := flagAliases[t]; ok {
			used[i] = true
			for _, f := range fs {
				if !contains(res.Flags, f) {
					res.Flags = append(res.Flags, f)
				}
			}
			continue
		}
		if ignorable[t] {
			used[i] = true
			continue
		}
		if reAltSvc.MatchString(t) {
			used[i] = true
			warn("ALT_SERVICE_DESC_IGNORED")
			continue
		}
		if m != nil && i < len(toks) && spans[i].b <= m[0] {
			// text before the size (brand, model): skip silently
			used[i] = true
			continue
		}
	}
	if !dotFound {
		// no DOT keyword: accept a lone trailing 4-digit group as the date code
		for i := len(toks) - 1; i >= 0; i-- {
			if used[i] {
				continue
			}
			if len(toks[i]) == 4 && reDateToken.MatchString(toks[i]) && i == lastUnused(used) {
				used[i] = true
				dotDate = toks[i]
				res.DOTRaw = schema.Ptr(toks[i])
				warn("DOT_KEYWORD_MISSING")
			}
			break
		}
	}
	for i := range toks {
		if !used[i] {
			unknown++
		}
	}
	if unknown > 0 {
		warn("UNRECOGNIZED_TEXT")
		conf *= 0.9
	}
	for _, f := range res.Flags {
		if f != "C" {
			parts = append(parts, f)
		}
	}

	// ---- DOT date → week/year/age
	dotConf := 1.0
	switch {
	case dotDate == "":
		if dotFound {
			warn("DOT_DATE_MISSING")
			conf *= 0.9
		} else {
			warn("NO_DOT")
		}
	case len(dotDate) == 3:
		// pre-2000: WWY, decade not encoded → year unknown
		wk, _ := strconv.Atoi(dotDate[:2])
		res.DOTWeek = schema.Ptr(wk)
		warn("PRE_2000_DOT")
		if wk < 1 || wk > 53 {
			warn("DOT_WEEK_INVALID")
		}
		dotConf = 0.5
	default:
		wk, yr, _ := DOTDate(dotDate)
		res.DOTWeek, res.DOTYear = schema.Ptr(wk), schema.Ptr(yr)
		if mon, err := ISOWeekMonday(yr, wk); err != nil {
			warn("DOT_WEEK_INVALID")
			dotConf = 0.3
		} else {
			res.ManufacturedOn = schema.Ptr(mon.Format("2006-01-02"))
			if mon.After(ref) {
				warn("DOT_IN_FUTURE")
				dotConf = 0.3
			} else {
				y, mo := Age(mon, ref)
				res.AgeYears, res.AgeMonths = schema.Ptr(y), schema.Ptr(mo)
			}
		}
		if contains(res.Warnings, "DOT_KEYWORD_MISSING") {
			dotConf *= 0.7
		}
	}
	if dotDate != "" {
		fc["dot"] = dotConf
		if len(dotDate) == 4 { // pre-2000 is a clean parse of an old tyre, not an error
			conf *= dotConf
		}
		parts = append(parts, "DOT "+dotDate)
	}

	if repairs > 0 {
		warn("OCR_REPAIRED")
		conf *= 0.8
	}
	res.OK = res.WidthMM != nil && res.RimIn != nil
	if !res.OK {
		res.Error = "SIZE_UNPARSED: no tyre size found in input"
		conf = 0
		if res.DOTWeek != nil {
			conf = 0.3 // partial: DOT only
		}
	}
	if len(parts) > 0 {
		res.Normalized = schema.Ptr(strings.Join(parts, " "))
	}
	conf = float64(int(conf*100+0.5)) / 100
	res.Confidence = schema.Ptr(conf)
	if len(fc) > 0 {
		res.FieldsConfidence = fc
	}
	return res
}

func lastUnused(used []bool) int {
	for i := len(used) - 1; i >= 0; i-- {
		if !used[i] {
			return i
		}
	}
	return -1
}

func isKnownToken(t string) bool {
	_, f := flagAliases[t]
	return f || ignorable[t]
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// tokens splits on spaces and returns each token with its byte span.
func tokens(s string) ([]string, []span) {
	var toks []string
	var spans []span
	i := 0
	for i < len(s) {
		for i < len(s) && s[i] == ' ' {
			i++
		}
		j := i
		for j < len(s) && s[j] != ' ' {
			j++
		}
		if j > i {
			toks = append(toks, s[i:j])
			spans = append(spans, span{i, j})
		}
		i = j
	}
	return toks, spans
}

package tyrecode

// INTERIM L1 grammar for L2 option A.
//
// ARCHITECTURE ruling 4 says L2 must use the L1 grammar (tyrecode.Scorer). L1 was not
// merged when L2-A was scaffolded, so this file provides a small, conservative Scorer that
// the SidewallReader uses ONLY when the Decoder it is given does not implement Scorer.
// Delete this file (and the fallback in NewSidewallReader) once the merged L1 decoder
// implements Scorer; the voting in sidewall.go only depends on the Scorer interface.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

type interimScorer struct{}

// digit-slot OCR confusions (rubber glyphs: O/0, I/1, S/5, B/8, Z/2, G/6, Q/D/0)
var digitRepair = strings.NewReplacer("O", "0", "Q", "0", "D", "0", "I", "1", "L", "1", "|", "1",
	"S", "5", "B", "8", "Z", "2", "G", "6", "T", "7", "A", "4")

const dg = `[0-9OQDILSBZGTA|]` // digit slot, repaired with digitRepair

var (
	reSize  = regexp.MustCompile(`(?:^|[^0-9A-Z])(P|LT)?\s*(` + dg + `{3})\s*(?:/|\s)\s*(` + dg + `{2})\s*(ZR|R|D|B|-)?\s*(` + dg + `{2})(C)?`)
	reLS    = regexp.MustCompile(`^\s*(` + dg + `{2,3})(?:\s*/\s*([0-9]{2,3}))?\s*\(?([A-Z])\)?(?:[^A-Z0-9]|$)`)
	reLSAny = regexp.MustCompile(`(?:^|[^0-9A-Z/])([0-9]{2,3})(?:/([0-9]{2,3}))?\s?\(?([JKLMNPQRSTUHVWY])\)?(?:[^A-Z0-9]|$)`)
	reDOT   = regexp.MustCompile(`D[O0Q]T\s*(.*)$`)
	reTok4  = regexp.MustCompile(dg + `{4}`)
	reXL    = regexp.MustCompile(`(?:^|[^A-Z])XL(?:[^A-Z]|$)`)
	reMS    = regexp.MustCompile(`M\s*\+\s*S|M/S|M&S`)
	// "/" read as 1, 7, I or | : "215170R16" -> "215/70R16" (only when an R+rim follows)
	reSlash = regexp.MustCompile(`(^|[^0-9])([0-9]{3})[17IL|]([0-9]{2})(\s*Z?R\s*[0-9]{2})`)
)

func repairInt(s string) (n int, repaired bool, ok bool) {
	r := digitRepair.Replace(s)
	v, err := strconv.Atoi(r)
	return v, r != s, err == nil
}

// Score parses one (noisy) OCR string. Partial strings are fine: "91V" alone scores 0.25.
func (interimScorer) Score(text string, ref time.Time) (*schema.TyreResult, float64) {
	res := schema.NewTyreResult(2, "", "ocr")
	res.RawText = schema.Ptr(text)
	t := strings.ToUpper(strings.TrimSpace(text))
	t = strings.NewReplacer("\\", "/", "—", "-", "–", "-", "‘", "", "’", "", ",", " ", ".", " ").Replace(t)
	score, repaired, rejected := 0.0, false, 0
	if !strings.Contains(t, "/") {
		if t2 := reSlash.ReplaceAllString(t, "$1$2/$3$4"); t2 != t {
			t, repaired = t2, true
		}
	}
	var normParts []string

	rest := t
	for _, m := range reSize.FindAllStringSubmatchIndex(t, -1) {
		g := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return t[m[2*i]:m[2*i+1]]
		}
		w, r1, ok1 := repairInt(g(2))
		a, r2, ok2 := repairInt(g(3))
		rim, r3, ok3 := repairInt(g(5))
		if !(ok1 && ok2 && ok3 && w >= 125 && w <= 355 && w%5 == 0 && a >= 25 && a <= 85 && a%5 == 0 && rim >= 12 && rim <= 24) {
			continue // permissive pattern; invalid matches are just not a size
		}
		repaired = repaired || r1 || r2 || r3
		res.WidthMM, res.AspectPct, res.RimIn = schema.Ptr(w), schema.Ptr(a), schema.Ptr(float64(rim))
		cons := g(4)
		switch cons {
		case "ZR":
			res.ZR, cons = true, "R"
		case "", "-":
			if cons == "" {
				res.Warnings = append(res.Warnings, "CONSTRUCTION_ASSUMED_R")
			}
			cons = "R" // "205/55 16": radial is the only realistic passenger case
		}
		res.Construction = schema.Ptr(cons)
		if p := g(1); p != "" {
			res.TyreClass = schema.Ptr(p)
		} else if g(6) == "C" {
			res.TyreClass = schema.Ptr("C")
			res.Flags = append(res.Flags, "C")
		}
		score += 0.5
		z := ""
		if res.ZR {
			z = "Z"
		}
		normParts = append(normParts, fmt.Sprintf("%d/%d %s%s%d%s", w, a, z, cons, rim, g(6)))
		rest = t[m[1]:]
		break
	}

	// load/speed: right after the size if we had one, else anywhere (standalone "91V").
	var lsm []string
	if res.WidthMM != nil {
		lsm = reLS.FindStringSubmatch(rest)
	}
	if lsm == nil {
		dotless := t
		if i := reDOT.FindStringIndex(t); i != nil {
			dotless = t[:i[0]]
		}
		if res.WidthMM == nil {
			lsm = reLSAny.FindStringSubmatch(dotless)
		}
	}
	if lsm != nil {
		li, r, ok := repairInt(lsm[1])
		kg, okLI := LoadIndexKG[li]
		kmh, okSp := SpeedKMH[lsm[3]]
		if ok && okLI && okSp {
			repaired = repaired || r
			res.LoadIndex, res.LoadKG = schema.Ptr(li), schema.Ptr(kg)
			ls := fmt.Sprintf("%d", li)
			if lsm[2] != "" {
				if d, err := strconv.Atoi(lsm[2]); err == nil {
					if dk, ok := LoadIndexKG[d]; ok {
						res.LoadIndexDual, res.LoadKGDual = schema.Ptr(d), schema.Ptr(dk)
						ls += "/" + lsm[2]
					}
				}
			}
			res.SpeedSymbol, res.SpeedKMH = schema.Ptr(lsm[3]), schema.Ptr(kmh)
			score += 0.25
			normParts = append(normParts, ls+lsm[3])
		} else {
			rejected++
		}
	}

	if m := reDOT.FindStringSubmatch(t); m != nil {
		toks := reTok4.FindAllString(m[1], -1)
		if len(toks) > 0 {
			code := toks[len(toks)-1]
			rc := digitRepair.Replace(code)
			if wk, yr, err := DOTDate(rc); err == nil {
				if mon, err := ISOWeekMonday(yr, wk); err == nil && !mon.After(ref) {
					repaired = repaired || rc != code
					res.DOTRaw, res.DOTWeek, res.DOTYear = schema.Ptr(rc), schema.Ptr(wk), schema.Ptr(yr)
					res.ManufacturedOn = schema.Ptr(mon.Format("2006-01-02"))
					y, mo := Age(mon, ref)
					res.AgeYears, res.AgeMonths = schema.Ptr(y), schema.Ptr(mo)
					score += 0.25
					normParts = append(normParts, "DOT "+rc)
				} else {
					rejected++
				}
			} else {
				rejected++
			}
		}
	}
	if reXL.MatchString(t) {
		res.Flags = append(res.Flags, "XL")
	}
	if reMS.MatchString(t) {
		res.Flags = append(res.Flags, "M+S")
	}
	if repaired {
		score *= 0.9
		res.Warnings = append(res.Warnings, "OCR_REPAIRED")
	}
	score -= 0.15 * float64(rejected)
	if score < 0 {
		score = 0
	}
	if len(normParts) > 0 {
		res.Normalized = schema.Ptr(strings.Join(normParts, " "))
		res.OK = res.WidthMM != nil
	}
	res.Confidence = schema.Ptr(score)
	return res, score
}

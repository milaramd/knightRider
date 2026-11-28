package tyrecode

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// shimScorer is a deliberately small stand-in for the L1 grammar so L2 can be
// built and measured before L1 is merged. NewSidewallReader uses the L1
// Decoder instead as soon as it implements Scorer (ARCHITECTURE ruling #4:
// one grammar). TODO(L2 merge): delete this file once L1's Scorer lands.
//
// It understands: [P|LT]WWW/AA [Z]R|D|B RR[C] LI[/LI2]SS ... DOT .... WWYY
// with OCR-confusion repair in digit slots (O->0, I/l->1, S->5, B->8, Z->2, G->6).
type shimScorer struct{}

var (
	digitFix = strings.NewReplacer("O", "0", "Q", "0", "D", "0", "I", "1", "L", "1", "|", "1", "S", "5", "B", "8", "Z", "2", "G", "6", "T", "7")
	// size: width, separator (slash often read as 1/7/I or lost), aspect, construction, rim
	sizeRe = regexp.MustCompile(`(?:^|[^0-9A-Z])(P|LT)?\s*([0-9OISBZG]{3})\s*[/1I7|]?\s*([0-9OISBZG]{2})\s*(ZR|R|D|B|-)\s*([0-9OISBZG]{2}(?:[.,]5)?)(C)?`)
	lsRe   = regexp.MustCompile(`^\s*([0-9OISBZG]{2,3})(?:/([0-9OISBZG]{2,3}))?\s*(\(Y\)|[HJKLMNPQRSTUVWY])\b`)
	dotRe  = regexp.MustCompile(`D[O0]T`)
	wordRe = regexp.MustCompile(`[0-9A-Z]+`)
)

func fixDigits(s string) (string, int) {
	f := digitFix.Replace(s)
	n := 0
	for i := range s {
		if s[i] != f[i] {
			n++
		}
	}
	return f, n
}

func (shimScorer) Score(text string, ref time.Time) (*schema.TyreResult, float64) {
	r := schema.NewTyreResult(2, "", "ocr")
	up := strings.ToUpper(strings.TrimSpace(text))
	r.RawText = schema.Ptr(text)
	score, repairs := 0.0, 0
	rest := up
	if m := sizeRe.FindStringSubmatchIndex(up); m != nil {
		g := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return up[m[2*i]:m[2*i+1]]
		}
		ws, n1 := fixDigits(g(2))
		as, n2 := fixDigits(g(3))
		rs, n3 := fixDigits(strings.ReplaceAll(g(5), ",", "."))
		w, _ := strconv.Atoi(ws)
		a, _ := strconv.Atoi(as)
		rim, _ := strconv.ParseFloat(rs, 64)
		if w >= 125 && w <= 355 && w%5 == 0 && a >= 25 && a <= 85 && a%5 == 0 && rim >= 10 && rim <= 24 {
			repairs += n1 + n2 + n3
			r.WidthMM, r.AspectPct, r.RimIn = schema.Ptr(w), schema.Ptr(a), schema.Ptr(rim)
			c := g(4)
			if c == "ZR" {
				r.ZR, c = true, "R"
			}
			if c == "-" {
				c = "D"
			}
			r.Construction = schema.Ptr(c)
			if p := g(1); p != "" {
				r.TyreClass = schema.Ptr(p)
			} else if g(6) == "C" {
				r.TyreClass = schema.Ptr("C")
			}
			score += 0.5
			rest = up[m[1]:]
			if ls := lsRe.FindStringSubmatch(rest); ls != nil {
				lis, n4 := fixDigits(ls[1])
				li, _ := strconv.Atoi(lis)
				sym := strings.Trim(ls[3], "()")
				if kg, ok := LoadIndexKG[li]; ok {
					if kmh, ok2 := SpeedKMH[sym]; ok2 {
						repairs += n4
						r.LoadIndex, r.LoadKG = schema.Ptr(li), schema.Ptr(kg)
						r.SpeedSymbol, r.SpeedKMH = schema.Ptr(ls[3]), schema.Ptr(kmh)
						r.SpeedOpenEnded = ls[3] == "(Y)"
						score += 0.25
					}
				}
			}
		}
	}
	// DOT: last 4-char token after "DOT" that repairs to a valid week/year (not in the future)
	if loc := dotRe.FindStringIndex(up); loc != nil {
		toks := wordRe.FindAllString(up[loc[1]:], -1)
		if len(toks) > 4 { // DOT plant, size, [options], date: the date is within 4 tokens
			toks = toks[:4]
		}
		for i := len(toks) - 1; i >= 0; i-- {
			if len(toks[i]) != 4 {
				continue
			}
			d, n := fixDigits(toks[i])
			wk, yr, err := DOTDate(d)
			if err != nil || wk < 1 || wk > ISOWeeksInYear(yr) || yr > ref.Year() {
				continue
			}
			if mon, err := ISOWeekMonday(yr, wk); err == nil && !mon.After(ref) {
				repairs += n
				r.DOTRaw = schema.Ptr("DOT " + strings.Join(toks[:i+1], " "))
				r.DOTWeek, r.DOTYear = schema.Ptr(wk), schema.Ptr(yr)
				r.ManufacturedOn = schema.Ptr(mon.Format("2006-01-02"))
				y, mo := Age(mon, ref)
				r.AgeYears, r.AgeMonths = schema.Ptr(y), schema.Ptr(mo)
				score += 0.25
				break
			}
		}
	}
	if score == 0 {
		return r, 0
	}
	score -= 0.04 * float64(repairs)
	if score < 0.05 {
		score = 0.05
	}
	r.Normalized = schema.Ptr(normalized(r))
	r.OK = r.WidthMM != nil
	return r, score
}

func normalized(r *schema.TyreResult) string {
	var parts []string
	if r.WidthMM != nil {
		c := *r.Construction
		if r.ZR {
			c = "ZR"
		}
		parts = append(parts, fmt.Sprintf("%d/%d %s%s", *r.WidthMM, *r.AspectPct, c, strconv.FormatFloat(*r.RimIn, 'f', -1, 64)))
	}
	if r.LoadIndex != nil {
		parts = append(parts, fmt.Sprintf("%d%s", *r.LoadIndex, *r.SpeedSymbol))
	}
	if r.DOTWeek != nil {
		parts = append(parts, fmt.Sprintf("DOT %02d%02d", *r.DOTWeek, *r.DOTYear%100))
	}
	return strings.Join(parts, " ")
}

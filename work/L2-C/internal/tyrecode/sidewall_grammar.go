package tyrecode

// Field-level grammar used by L2 option C.
//
// ARCHITECTURE ruling #4: there is ONE grammar (L1's Scorer). This file is
// only used when the injected Decoder does not implement Scorer (true for the
// scaffold stub until an L1 option is merged); see scorerFor(). The field
// validators (validSize, validLoadSpeed, validDOT) are ALSO applied to the
// Scorer's output and to every VLM answer, because they encode the "never
// output a field the grammar rejects" rule independently of the parser.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

type sizeVal struct {
	Class  string // "", "P", "LT", "C"
	Width  int
	Aspect int
	Constr string // R | D | B
	ZR     bool
	Rim    float64
}

func (s sizeVal) Key() string {
	c := s.Constr
	if s.ZR {
		c = "ZR"
	}
	pre, suf := "", ""
	if s.Class == "P" || s.Class == "LT" {
		pre = s.Class
	}
	if s.Class == "C" {
		suf = "C"
	}
	return fmt.Sprintf("%s%d/%d%s%s%s", pre, s.Width, s.Aspect, c, fmtRim(s.Rim), suf)
}

func (s sizeVal) Pretty() string {
	c := s.Constr
	if s.ZR {
		c = "ZR"
	}
	pre, suf := "", ""
	if s.Class == "P" || s.Class == "LT" {
		pre = s.Class
	}
	if s.Class == "C" {
		suf = "C"
	}
	return fmt.Sprintf("%s%d/%d %s%s%s", pre, s.Width, s.Aspect, c, fmtRim(s.Rim), suf)
}

func fmtRim(r float64) string { return strconv.FormatFloat(r, 'f', -1, 64) }

type lsVal struct {
	LI, LIDual int // LIDual 0 = none
	SS         string
	Open       bool // "(Y)"
}

func (l lsVal) Key() string {
	s := strconv.Itoa(l.LI)
	if l.LIDual > 0 {
		s += "/" + strconv.Itoa(l.LIDual)
	}
	return s + l.SS
}

type dotVal struct {
	Week, Year int
	Code       string // WWYY
}

func (d dotVal) Key() string { return d.Code }

// fields is what both OCR and VLM paths reduce to.
type fields struct {
	Size  *sizeVal
	LS    *lsVal
	DOT   *dotVal
	Flags []string
	// DOTAnchored: the date code was found after a "DOT" token (OCR only).
	DOTAnchored bool
	Warnings    []string
}

// ---------- validators (always applied) ----------

func validSize(s sizeVal) error {
	switch {
	case s.Width < 125 || s.Width > 395 || s.Width%5 != 0:
		return fmt.Errorf("width %d", s.Width)
	case s.Aspect < 20 || s.Aspect > 95 || s.Aspect%5 != 0:
		return fmt.Errorf("aspect %d", s.Aspect)
	case s.Rim < 10 || s.Rim > 24 || (s.Rim != float64(int(s.Rim)) && s.Rim-float64(int(s.Rim)) != 0.5):
		return fmt.Errorf("rim %v", s.Rim)
	case s.Constr != "R" && s.Constr != "D" && s.Constr != "B":
		return fmt.Errorf("construction %q", s.Constr)
	}
	// metric widths end in 5 (…, 195, 205, …); 5-multiples ending in 0 are not ETRTO passenger sizes.
	if s.Width%10 != 5 {
		return fmt.Errorf("width %d not ETRTO (…5)", s.Width)
	}
	return nil
}

func validLoadSpeed(l lsVal) error {
	if _, ok := LoadIndexKG[l.LI]; !ok {
		return fmt.Errorf("load index %d unknown", l.LI)
	}
	if l.LIDual != 0 {
		if _, ok := LoadIndexKG[l.LIDual]; !ok || l.LIDual > l.LI || l.LI-l.LIDual > 4 {
			return fmt.Errorf("dual load index %d/%d", l.LI, l.LIDual)
		}
	}
	if _, ok := SpeedKMH[l.SS]; !ok {
		return fmt.Errorf("speed symbol %q", l.SS)
	}
	return nil
}

// validDOT returns a warning code ("" = ok) – same codes as L1.
func validDOT(d dotVal, ref time.Time) string {
	if d.Year < 2000 {
		return "PRE_2000_DOT"
	}
	if d.Week < 1 || d.Week > ISOWeeksInYear(d.Year) {
		return "DOT_WEEK_INVALID"
	}
	m, err := ISOWeekMonday(d.Year, d.Week)
	if err != nil {
		return "DOT_WEEK_INVALID"
	}
	if !ref.IsZero() && m.After(ref) {
		return "DOT_IN_FUTURE"
	}
	return ""
}

// ---------- fallback parser (until L1's Scorer is merged) ----------

// digit-slot OCR confusions on embossed rubber.
var confuse = strings.NewReplacer("O", "0", "Q", "0", "D", "0", "I", "1", "L", "1", "|", "1", "!", "1",
	"Z", "2", "S", "5", "B", "8", "G", "6", "T", "7", "A", "4")

func fixDigits(s string) string { return confuse.Replace(strings.ToUpper(s)) }

const dg = `[0-9OQDILSBZG|]`

var (
	reSize = regexp.MustCompile(`(?:\b(P|LT))?\s*(` + dg + `{3})\s*[/\\]\s*(` + dg + `{2})\s*(ZR|R|D|B)\s*(` + dg + `{2}(?:[.,]5)?)\s*(C\b)?`)
	reLS   = regexp.MustCompile(`(?:^|[^0-9A-Z])\(?(` + dg + `{2,3})(?:\s*/\s*([0-9]{2,3}))?\s*([JKLMNPQRSTUHVWY])\)?(?:$|[^0-9A-Z+])`)
	reDOT  = regexp.MustCompile(`D\s*[O0]\s*T\b(.*)`)
	reDate = regexp.MustCompile(`(?:^|[^0-9A-Z])(` + dg + `{3,4})\s*$`)
	reIso4 = regexp.MustCompile(`(?:^|[^0-9A-Z])([0-9]{4})(?:$|[^0-9A-Z])`)
	reFlag = regexp.MustCompile(`\b(XL|RFT|RF|M\+S|M/S|3PMSF|REINFORCED|EXTRA LOAD|RUN ?FLAT)\b`)
)

// parseFields extracts every field it can from one text (a line or a
// concatenation of lines), repairing OCR confusions in digit slots only.
func parseFields(text string, ref time.Time) fields {
	var f fields
	up := strings.ToUpper(text)
	rest := up
	if m := reSize.FindStringSubmatchIndex(up); m != nil {
		g := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return up[m[2*i]:m[2*i+1]]
		}
		w, _ := strconv.Atoi(fixDigits(g(2)))
		a, _ := strconv.Atoi(fixDigits(g(3)))
		rim, _ := strconv.ParseFloat(strings.ReplaceAll(fixDigits(g(5)), ",", "."), 64)
		s := sizeVal{Class: g(1), Width: w, Aspect: a, Rim: rim, Constr: g(4)}
		if s.Constr == "ZR" {
			s.Constr, s.ZR = "R", true
		}
		if g(6) == "C" {
			s.Class = "C"
		}
		if validSize(s) == nil {
			f.Size = &s
			rest = up[m[1]:] // load/speed follows the size
		}
	}
	lsSrc := rest
	if f.Size == nil {
		lsSrc = up
	}
	if dm := reDOT.FindStringIndex(lsSrc); dm != nil {
		lsSrc = lsSrc[:dm[0]] // load/speed never sits inside the DOT serial
	}
	for _, m := range reLS.FindAllStringSubmatch(lsSrc, -1) {
		li, _ := strconv.Atoi(fixDigits(m[1]))
		l := lsVal{LI: li, SS: m[3]}
		if m[2] != "" {
			l.LIDual, _ = strconv.Atoi(m[2])
		}
		l.Open = strings.Contains(lsSrc, "("+m[1]) && l.SS == "Y"
		if validLoadSpeed(l) == nil {
			f.LS = &l
			break
		}
	}
	if m := reDOT.FindStringSubmatch(up); m != nil {
		if dm := reDate.FindStringSubmatch(strings.TrimSpace(m[1])); dm != nil {
			code := fixDigits(dm[1])
			if len(code) == 3 {
				f.Warnings = append(f.Warnings, "PRE_2000_DOT")
			} else if d, ok := mkDOT(code); ok {
				if w := validDOT(d, ref); w == "" {
					f.DOT, f.DOTAnchored = &d, true
				} else {
					f.Warnings = append(f.Warnings, w)
				}
			}
		}
	}
	if f.DOT == nil && f.Size == nil { // a lone date oval: "3423"
		if m := reIso4.FindStringSubmatch(up); m != nil {
			if d, ok := mkDOT(m[1]); ok && validDOT(d, ref) == "" {
				f.DOT = &d
			}
		}
	}
	for _, m := range reFlag.FindAllStringSubmatch(up, -1) {
		switch m[1] {
		case "XL", "REINFORCED", "EXTRA LOAD":
			f.Flags = appendUniq(f.Flags, "XL")
		case "RFT", "RUN FLAT", "RUNFLAT":
			f.Flags = appendUniq(f.Flags, "RFT")
		case "RF":
			f.Flags = appendUniq(f.Flags, "RF")
		case "M+S", "M/S":
			f.Flags = appendUniq(f.Flags, "M+S")
		case "3PMSF":
			f.Flags = appendUniq(f.Flags, "3PMSF")
		}
	}
	return f
}

func mkDOT(code string) (dotVal, bool) {
	w, y, err := DOTDate(code)
	if err != nil {
		return dotVal{}, false
	}
	return dotVal{Week: w, Year: y, Code: code}, true
}

func appendUniq(xs []string, x string) []string {
	for _, y := range xs {
		if y == x {
			return xs
		}
	}
	return append(xs, x)
}

// miniScorer adapts parseFields to the Scorer interface.
type miniScorer struct{}

func (miniScorer) Score(text string, ref time.Time) (*schema.TyreResult, float64) {
	f := parseFields(text, ref)
	res := schema.NewTyreResult(2, "", "ocr")
	res.RawText = schema.Ptr(text)
	fillResult(res, f, ref)
	sc := 0.0
	if f.Size != nil {
		sc += 0.5
	}
	if f.LS != nil {
		sc += 0.25
	}
	if f.DOT != nil {
		sc += 0.25
	}
	return res, sc
}

// scorerFor returns L1's Scorer when the decoder provides one.
func scorerFor(dec Decoder) Scorer {
	if s, ok := dec.(Scorer); ok {
		return s
	}
	return miniScorer{}
}

// fieldsFromResult converts any Scorer's TyreResult back into fields and
// re-applies the validators (so a lenient L1 cannot leak an invalid field).
func fieldsFromResult(r *schema.TyreResult, ref time.Time) fields {
	var f fields
	if r == nil {
		return f
	}
	if r.WidthMM != nil && r.AspectPct != nil && r.RimIn != nil && r.Construction != nil {
		s := sizeVal{Width: *r.WidthMM, Aspect: *r.AspectPct, Rim: *r.RimIn, Constr: *r.Construction, ZR: r.ZR}
		if r.TyreClass != nil {
			s.Class = *r.TyreClass
		}
		if validSize(s) == nil {
			f.Size = &s
		}
	}
	if r.LoadIndex != nil && r.SpeedSymbol != nil {
		l := lsVal{LI: *r.LoadIndex, SS: *r.SpeedSymbol, Open: r.SpeedOpenEnded}
		if r.LoadIndexDual != nil {
			l.LIDual = *r.LoadIndexDual
		}
		if validLoadSpeed(l) == nil {
			f.LS = &l
		}
	}
	if r.DOTWeek != nil && r.DOTYear != nil {
		d := dotVal{Week: *r.DOTWeek, Year: *r.DOTYear, Code: fmt.Sprintf("%02d%02d", *r.DOTWeek, *r.DOTYear%100)}
		if validDOT(d, ref) == "" {
			f.DOT = &d
			f.DOTAnchored = r.DOTRaw != nil
		}
	}
	f.Flags = append(f.Flags, r.Flags...)
	f.Warnings = append(f.Warnings, r.Warnings...)
	return f
}

// fillResult writes fields + derived values (kg, km/h, date, age) into res.
func fillResult(res *schema.TyreResult, f fields, ref time.Time) {
	if s := f.Size; s != nil {
		res.WidthMM, res.AspectPct, res.RimIn = schema.Ptr(s.Width), schema.Ptr(s.Aspect), schema.Ptr(s.Rim)
		res.Construction, res.ZR = schema.Ptr(s.Constr), s.ZR
		if s.Class != "" {
			res.TyreClass = schema.Ptr(s.Class)
		}
	}
	if l := f.LS; l != nil {
		res.LoadIndex = schema.Ptr(l.LI)
		if kg, ok := LoadIndexKG[l.LI]; ok {
			res.LoadKG = schema.Ptr(kg)
		}
		if l.LIDual > 0 {
			res.LoadIndexDual = schema.Ptr(l.LIDual)
			if kg, ok := LoadIndexKG[l.LIDual]; ok {
				res.LoadKGDual = schema.Ptr(kg)
			}
		}
		res.SpeedSymbol = schema.Ptr(l.SS)
		if v, ok := SpeedKMH[l.SS]; ok {
			res.SpeedKMH = schema.Ptr(v)
		}
		res.SpeedOpenEnded = l.Open
	}
	if d := f.DOT; d != nil {
		res.DOTWeek, res.DOTYear = schema.Ptr(d.Week), schema.Ptr(d.Year)
		if m, err := ISOWeekMonday(d.Year, d.Week); err == nil {
			res.ManufacturedOn = schema.Ptr(m.Format("2006-01-02"))
			if !ref.IsZero() {
				y, mo := Age(m, ref)
				if mo >= 0 {
					res.AgeYears, res.AgeMonths = schema.Ptr(y), schema.Ptr(mo)
				}
			}
		}
	}
	res.Flags = append(res.Flags[:0], f.Flags...)
	if res.Flags == nil {
		res.Flags = []string{}
	}
	for _, w := range f.Warnings {
		res.Warnings = appendUniq(res.Warnings, w)
	}
}

// canonical renders fields as the L1 input format ("205/55 R16 91V DOT 3423").
func canonical(f fields) string {
	var parts []string
	if f.Size != nil {
		parts = append(parts, f.Size.Pretty())
	}
	if f.LS != nil {
		k := f.LS.Key()
		if f.LS.Open {
			k = "(" + k + ")"
		}
		parts = append(parts, k)
	}
	parts = append(parts, f.Flags...)
	if f.DOT != nil {
		parts = append(parts, "DOT "+f.DOT.Code)
	}
	return strings.Join(parts, " ")
}

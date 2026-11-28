package tyrecode

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Warning codes emitted in rodi.tyre.v1 warnings[].
const (
	WSizeUnparsed       = "SIZE_UNPARSED"
	WNoLoadSpeed        = "NO_LOAD_SPEED"
	WNoDOT              = "NO_DOT"
	WDOTDateMissing     = "DOT_DATE_MISSING"
	WDOTPrefixMissing   = "DOT_PREFIX_MISSING"
	WDOTInFuture        = "DOT_IN_FUTURE"
	WDOTWeekInvalid     = "DOT_WEEK_INVALID"
	WPre2000DOT         = "PRE_2000_DOT"
	WLoadIndexUnknown   = "LOAD_INDEX_UNKNOWN"
	WLoadDualOrder      = "LOAD_DUAL_INCONSISTENT"
	WLoadWidthMismatch  = "LOAD_WIDTH_INCONSISTENT"
	WWidthUnusual       = "WIDTH_UNUSUAL"
	WAspectUnusual      = "ASPECT_UNUSUAL"
	WRimUnusual         = "RIM_UNUSUAL"
	WConstrAssumed      = "CONSTRUCTION_ASSUMED_R"
	WSizeSepMissing     = "SIZE_SEPARATOR_MISSING"
	WSpeedOpenUnusual   = "SPEED_PARENS_UNUSUAL"
	WJunkIgnored        = "JUNK_IGNORED"
	WMultipleSizes      = "MULTIPLE_SIZES"
	WMultipleService    = "MULTIPLE_SERVICE_DESCRIPTIONS"
	WOutOfOrder         = "FIELDS_OUT_OF_ORDER"
	WRepaired           = "REPAIRED"
	WNothingDecoded     = "NOTHING_DECODED"
	WZRWithoutSpeed     = "ZR_NO_SPEED_SYMBOL"
	WMultipleDOT        = "MULTIPLE_DOT"
	WDOTPartsUnreadable = "DOT_DATE_UNREADABLE"
)

// eval is the semantic reading of one (normalized) string.
type eval struct {
	text   string
	res    *schema.TyreResult
	key    string  // canonical normalized form ("" when nothing usable)
	plaus  float64 // grammar plausibility in [0,1]
	conf   float64 // L1 confidence before repairs
	hot    []span  // where the grammar or the semantics rejected something
	semHot []span  // subset of hot caused by out-of-set values (not syntax)
	usable bool
	hasSz  bool
	hasSv  bool
	hasDOT bool
}

func (e *eval) warn(code string) {
	if !slices.Contains(e.res.Warnings, code) {
		e.res.Warnings = append(e.res.Warnings, code)
	}
}

// flagOrder is the canonical order of flags in normalized output.
var flagOrder = []string{"C", "XL", "RF", "RFT", "M+S", "3PMSF"}

// interpret turns parsed items into a TyreResult + plausibility. Pure.
func interpret(text string, ref time.Time) *eval {
	items := parse(text)
	e := &eval{text: text, res: schema.NewTyreResult(1, "", "text"), conf: 1}
	r := e.res
	var size, svc, dot, bare *pitem
	junk, order := 0, []string{}
	for k := range items {
		it := &items[k]
		switch it.kind {
		case "size":
			if size == nil {
				size = it
				order = append(order, "size")
			} else {
				e.warn(WMultipleSizes)
			}
		case "service":
			if svc == nil {
				svc = it
				order = append(order, "service")
			} else {
				e.warn(WMultipleService)
			}
		case "dot":
			if dot == nil || (!dot.has("date") && it.has("date")) {
				if dot != nil {
					e.warn(WMultipleDOT)
				}
				dot = it
				order = append(order, "dot")
			} else {
				e.warn(WMultipleDOT)
			}
		case "baredate":
			// Only a trailing 4-digit group after the size/service is read as
			// an unlabelled DOT date; anywhere else it is junk.
			if bare == nil && (size != nil || svc != nil) {
				bare = it
			} else {
				junk++
				e.hot = append(e.hot, it.span)
			}
		case "flag":
			f := flagCanon[text[it.s:it.e]]
			if f == "" { // multi-space variants normalise to single space already
				f = flagCanon[strings.Join(strings.Fields(text[it.s:it.e]), " ")]
			}
			if f != "" && !slices.Contains(r.Flags, f) {
				r.Flags = append(r.Flags, f)
			}
		case "junk":
			junk++
			e.hot = append(e.hot, it.span)
		}
	}

	p := 0.0
	clean := true
	sub := func(s span) string { return text[s.s:s.e] }
	semHot := func(s span) { e.hot = append(e.hot, s); e.semHot = append(e.semHot, s) }

	// ---- size
	var width, aspect int
	if size != nil {
		e.hasSz = true
		p += 0.40
		if s, ok := size.field("class"); ok {
			r.TyreClass = schema.Ptr(sub(s))
		}
		ws, _ := size.field("width")
		as, _ := size.field("aspect")
		rs, _ := size.field("rim")
		width, _ = strconv.Atoi(sub(ws))
		aspect, _ = strconv.Atoi(sub(as))
		rim, _ := strconv.ParseFloat(sub(rs), 64)
		r.WidthMM, r.AspectPct, r.RimIn = schema.Ptr(width), schema.Ptr(aspect), schema.Ptr(rim)
		if cs, ok := size.field("constr"); ok {
			c := sub(cs)
			switch c {
			case "ZR":
				r.ZR, c = true, "R"
			case "-":
				c = "D"
			}
			r.Construction = schema.Ptr(c)
		} else {
			r.Construction = schema.Ptr("R")
			e.warn(WConstrAssumed)
			p -= 0.06
			e.conf -= 0.2
			clean = false
		}
		if size.has("nosep") {
			e.warn(WSizeSepMissing)
			p -= 0.02
			e.conf -= 0.05
		}
		if size.has("csuffix") {
			r.TyreClass = schema.Ptr("C")
			if !slices.Contains(r.Flags, "C") {
				r.Flags = append(r.Flags, "C")
			}
		}
		if width < 125 || width > 395 || width%10 != 5 {
			e.warn(WWidthUnusual)
			semHot(ws)
			p -= 0.12
			clean = false
		}
		if aspect < 25 || aspect > 95 || aspect%5 != 0 {
			e.warn(WAspectUnusual)
			semHot(as)
			p -= 0.12
			clean = false
		}
		if rim < 10 || rim > 24 || (rim != math.Trunc(rim) && rim-math.Trunc(rim) != 0.5) {
			e.warn(WRimUnusual)
			semHot(rs)
			p -= 0.12
			clean = false
		}
	} else {
		e.warn(WSizeUnparsed)
		clean = false
	}

	// ---- service description
	if svc != nil {
		e.hasSv = true
		p += 0.25
		ls, _ := svc.field("li")
		li, _ := strconv.Atoi(sub(ls))
		r.LoadIndex = schema.Ptr(li)
		if kg, ok := LoadIndexKG[li]; ok {
			r.LoadKG = schema.Ptr(kg)
		} else {
			e.warn(WLoadIndexUnknown)
			semHot(ls)
			p -= 0.12
			clean = false
		}
		if l2s, ok := svc.field("li2"); ok {
			li2, _ := strconv.Atoi(sub(l2s))
			r.LoadIndexDual = schema.Ptr(li2)
			if kg, ok := LoadIndexKG[li2]; ok {
				r.LoadKGDual = schema.Ptr(kg)
			} else {
				e.warn(WLoadIndexUnknown)
				semHot(l2s)
				p -= 0.08
				clean = false
			}
			if li2 >= li || li-li2 > 4 { // twin fitment index is 1..4 below single
				e.warn(WLoadDualOrder)
				semHot(l2s)
				p -= 0.08
				clean = false
			}
		}
		ss, _ := svc.field("speed")
		sym := sub(ss)
		r.SpeedSymbol = schema.Ptr(sym)
		r.SpeedKMH = schema.Ptr(SpeedKMH[sym]) // grammar only admits table symbols
		if svc.has("paren") {
			if sym == "W" || sym == "Y" {
				r.SpeedOpenEnded = true
			} else {
				e.warn(WSpeedOpenUnusual)
			}
		}
		if size != nil {
			d := math.Abs(float64(li) - expectedLI(width, aspect, r.TyreClass))
			switch {
			case d <= 10:
				p += 0.10
			case d <= 18:
				p += 0.04
			default:
				e.warn(WLoadWidthMismatch)
				semHot(ls)
				p -= 0.06
				clean = false
			}
		}
	} else {
		if r.ZR {
			r.SpeedKMH, r.SpeedOpenEnded = schema.Ptr(240), true
			e.warn(WZRWithoutSpeed)
		}
		e.warn(WNoLoadSpeed)
		clean = false
	}

	// ---- DOT
	setDate := func(code string, s span, bonus float64) {
		w, y, _ := DOTDate(code)
		r.DOTWeek, r.DOTYear = schema.Ptr(w), schema.Ptr(y)
		mon, err := ISOWeekMonday(y, w)
		if err != nil {
			e.warn(WDOTWeekInvalid)
			semHot(s)
			p += 0.04
			clean = false
			return
		}
		r.ManufacturedOn = schema.Ptr(mon.Format("2006-01-02"))
		if mon.After(ref) {
			e.warn(WDOTInFuture)
			semHot(s)
			p += 0.06
			clean = false
			return
		}
		yy, mm := Age(mon, ref)
		r.AgeYears, r.AgeMonths = schema.Ptr(yy), schema.Ptr(mm)
		p += bonus
	}
	switch {
	case dot != nil:
		e.hasDOT = true
		r.DOTRaw = schema.Ptr(text[dot.s:dot.e])
		if ds, ok := dot.field("date"); ok {
			setDate(sub(ds), ds, 0.15)
		} else if grps := dot.all("dotgrp"); len(grps) > 0 && isDigits(sub(grps[len(grps)-1])) && len(sub(grps[len(grps)-1])) == 3 {
			// Pre-2000 code WWY: week + last digit of the year (decade unknown).
			g := sub(grps[len(grps)-1])
			w, _ := strconv.Atoi(g[:2])
			r.DOTWeek = schema.Ptr(w)
			e.warn(WPre2000DOT)
			// Legal but rare in 2026 (a 26+ year old tyre); for OCR it is more
			// often a lost digit, so the DOT groups become semantic hot spots.
			p += 0.06
			for _, g := range grps {
				semHot(g)
			}
			if w < 1 || w > 53 {
				e.warn(WDOTWeekInvalid)
				semHot(grps[len(grps)-1])
				p -= 0.06
			}
		} else {
			e.warn(WDOTDateMissing)
			for _, g := range grps { // syntax problem: the date group did not parse
				e.hot = append(e.hot, g)
			}
			if len(grps) == 0 {
				e.hot = append(e.hot, dot.span)
			}
			p += 0.02
			clean = false
		}
	case bare != nil && (size != nil || svc != nil):
		e.hasDOT = true
		r.DOTRaw = schema.Ptr(text[bare.s:bare.e])
		e.warn(WDOTPrefixMissing)
		e.conf -= 0.1
		setDate(text[bare.s:bare.e], bare.span, 0.10)
	default:
		if bare != nil {
			e.hot = append(e.hot, bare.span)
		}
		e.warn(WNoDOT)
	}

	// ---- order, junk, totals
	if !orderOK(order) {
		e.warn(WOutOfOrder)
		p -= 0.03
	}
	// Unexplained content lowers plausibility: a reading that accounts for
	// more of the input is preferred over one that skips it as junk.
	if cov := coverage(text, items); cov < 1 {
		p *= 0.6 + 0.4*cov
	}
	if junk > 0 {
		e.warn(WJunkIgnored)
		p -= math.Min(0.05, 0.01*float64(junk))
		e.conf -= math.Min(0.15, 0.05*float64(junk))
	}
	if size != nil && svc != nil && clean {
		p += 0.10
	}
	e.plaus = math.Max(0, math.Min(1, p))
	e.conf = math.Max(0.05, e.conf)
	e.usable = size != nil || svc != nil || (dot != nil && r.DOTWeek != nil)
	slices.SortStableFunc(r.Flags, func(a, b string) int {
		return slices.Index(flagOrder, a) - slices.Index(flagOrder, b)
	})
	if e.usable {
		e.key = canonical(r, svc != nil && svc.has("paren"))
		r.Normalized = schema.Ptr(e.key)
	}
	r.FieldsConfidence = map[string]float64{}
	return e
}

// expectedLI is a soft, empirical centre for the load index of a passenger
// tyre of this size (fit by hand; max |error| 6.75 on the 45 sizes in gtExtra
// of eval_test.go). It is used ONLY as a ranking bonus, never to fill a value.
func expectedLI(width, aspect int, class *string) float64 {
	c := 0.3*float64(width) + 29 + 0.15*float64(aspect-55)
	if class != nil && (*class == "C" || *class == "LT") {
		c += 12
	}
	return c
}

func coverage(text string, items []pitem) float64 {
	tot, ok := 0, 0
	for _, it := range items {
		n := 0
		for i := it.s; i < it.e; i++ {
			if text[i] != ' ' {
				n++
			}
		}
		tot += n
		if it.kind != "junk" {
			ok += n
		}
	}
	if tot == 0 {
		return 0
	}
	return float64(ok) / float64(tot)
}

func orderOK(order []string) bool {
	rank := map[string]int{"size": 0, "service": 1, "dot": 2}
	for i := 1; i < len(order); i++ {
		if rank[order[i]] < rank[order[i-1]] {
			return false
		}
	}
	return true
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// canonical renders the decoded fields, e.g. "205/55 R16 91V XL DOT 3423".
// Two strings with the same canonical form decode to the same values.
func canonical(r *schema.TyreResult, paren bool) string {
	var parts []string
	if r.WidthMM != nil {
		cls := ""
		if r.TyreClass != nil && *r.TyreClass != "C" {
			cls = *r.TyreClass
		}
		con := *r.Construction
		if r.ZR {
			con = "ZR"
		}
		rim := strconv.FormatFloat(*r.RimIn, 'f', -1, 64)
		if r.TyreClass != nil && *r.TyreClass == "C" {
			rim += "C"
		}
		parts = append(parts, fmt.Sprintf("%s%d/%d %s%s", cls, *r.WidthMM, *r.AspectPct, con, rim))
	}
	if r.LoadIndex != nil && r.SpeedSymbol != nil {
		sv := strconv.Itoa(*r.LoadIndex)
		if r.LoadIndexDual != nil {
			sv += "/" + strconv.Itoa(*r.LoadIndexDual)
		}
		sv += *r.SpeedSymbol
		if paren {
			sv = "(" + sv + ")"
		}
		parts = append(parts, sv)
	}
	for _, f := range r.Flags {
		if f != "C" {
			parts = append(parts, f)
		}
	}
	switch {
	case r.DOTYear != nil && r.DOTWeek != nil:
		parts = append(parts, fmt.Sprintf("DOT %02d%02d", *r.DOTWeek, *r.DOTYear%100))
	case r.DOTWeek != nil:
		// pre-2000: keep the 3-digit code as read
		if r.DOTRaw != nil {
			f := strings.Fields(*r.DOTRaw)
			parts = append(parts, "DOT "+strings.TrimPrefix(f[len(f)-1], "DOT"))
		}
	}
	return strings.Join(parts, " ")
}

// fillFieldConfidence sets per-field confidence for L2 voting.
func fillFieldConfidence(e *eval, base float64) {
	r := e.res
	fc := r.FieldsConfidence
	field := func(name string, present bool, bad ...string) {
		if !present {
			return
		}
		v := base
		for _, w := range bad {
			if slices.Contains(r.Warnings, w) {
				v *= 0.5
			}
		}
		fc[name] = round3(v)
	}
	field("size", e.hasSz, WWidthUnusual, WAspectUnusual, WRimUnusual, WConstrAssumed)
	field("load_speed", e.hasSv, WLoadIndexUnknown, WLoadDualOrder, WLoadWidthMismatch)
	field("dot", r.DOTWeek != nil, WDOTWeekInvalid, WDOTInFuture, WDOTPrefixMissing)
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// ---------- Decoder (L1) ----------

// needsRepair: L1 only searches repairs when the literal parse has a syntax
// hot spot AND is missing something (size, service, DOT date). A complete
// code with a brand name around it is left alone.
func needsRepair(e *eval) bool {
	syntax := false
	for _, h := range e.hot {
		if !slices.Contains(e.semHot, h) {
			syntax = true
		}
	}
	return syntax && (!e.hasSz || !e.hasSv || slices.Contains(e.res.Warnings, WDOTDateMissing))
}

type grammarDecoder struct{ opt Options }

// NewGrammarDecoder returns the option-C decoder: PEG grammar + bounded
// repair search. Repairs are only attempted when the literal parse leaves
// syntax junk; semantically odd but well-formed input (week 53 in a 52-week
// year, a DOT in the future) is reported, never "fixed".
func NewGrammarDecoder() Decoder { return grammarDecoder{opt: Options{}} }

func (d grammarDecoder) Decode(ctx context.Context, element, raw string, ref time.Time) (*schema.TyreResult, error) {
	start := time.Now()
	norm := Normalize(raw)
	e := interpret(norm, ref)
	conf := e.conf
	if needsRepair(e) {
		opt := d.opt
		opt.Ref = ref
		opt.SemanticRepairs = false
		if c := CandidatesWith(norm, opt); len(c) > 0 && c[0].Cost > 0 && c[0].ev.hasSz && c[0].Score > e.plaus+0.05 {
			e = c[0].ev
			conf = math.Min(conf, c[0].Score)
			e.warn(WRepaired)
		}
	}
	r := e.res
	r.Envelope = schema.Envelope{Schema: schema.TyreV1, Level: 1, Element: element}
	r.Source = "text"
	r.RawText = schema.Ptr(raw)
	r.OK = e.usable
	if !e.usable {
		e.warn(WNothingDecoded)
		r.Error = "no tyre size, service description or DOT date found"
		conf = 0
	}
	r.Confidence = schema.Ptr(round3(conf))
	fillFieldConfidence(e, conf)
	r.ElapsedMS = time.Since(start).Milliseconds()
	return r, ctx.Err()
}

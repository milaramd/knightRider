package tyrecode

// The tyre-code grammar (L1, and the validator for L2 OCR candidates).
//
// Input is Normalize()d text. PEG notation (/ = ordered choice):
//
//	Code      <- _ (Item _)* EOF
//	Item      <- Size / Dot / Flag / Service / Ignored / BareDate / Junk
//
//	Size      <- Class? _ Width _ '/' _ Aspect _ Constr _ Rim CSuffix?          # 205/55 R16, P215/65R15, 215/65 R16C
//	           / Class? Width _ Aspect _ Constr _ Rim CSuffix? #nosep           # 205 55 R16, 20555R16
//	           / Class? Width _ ('/' / ' ') _ Aspect ' '+ Rim !AlNum #noconstr  # 205 55 16
//	Class     <- 'LT' / 'P'
//	Width     <- [0-9]{3}            Aspect <- [0-9]{2}
//	Constr    <- 'ZR' / 'R' / 'D' / 'B' / '-'
//	Rim       <- [0-9]{2} ('.' [0-9])?
//	CSuffix   <- 'C' !Alpha
//
//	Service   <- '(' _ Load _ Speed _ ')' #paren                              # (95Y)
//	           / Load _ '(' Speed ')' #paren                                   # 95(Y)
//	           / Load _ Speed (!AlNum / &Flag)                                 # 91V, 91 V, 109/107R
//	Load      <- LI (_ '/' _ LI)?    LI <- [0-9]{2,3}
//	Speed     <- [JKLMNPQRSTUHVWY]
//
//	Dot       <- 'DOT' _ (!Date4 DotGroup _)* Date4?                           # DOT XXXX XXXX 3423, DOT3423, DOT 345
//	DotGroup  <- !Flag AlNum{1,8} !AlNum
//	Date4     <- [0-9]{4} !AlNum
//	Flag      <- ('3PMSF' / 'M+S' / 'M/S' / 'M&S' / 'MS' / 'XL' / 'EXTRA LOAD' / 'REINFORCED' / 'RFT' / 'RUNFLAT' / 'RUN FLAT'
//	              / 'ROF' / 'SSR' / 'ZP' / 'RF' / 'EMT' / 'DSST' ...) !AlNum
//	Ignored   <- ('TUBELESS' / 'TL' / 'TT' / 'RADIAL' / 'SL') !AlNum
//	BareDate  <- [0-9]{4} !AlNum                                               # date oval read without 'DOT'
//	Junk      <- [0-9]+ / [A-Z]+ / .                                           # skipped, but recorded (repair hot-spot)
//
// The grammar is deliberately order-free at the item level: OCR lines arrive
// in any order and partial crops (size only, DOT only) must still parse.
// Order and completeness are judged by the semantic scorer, not the parser.

var (
	gWS     = byteIn(" ")
	gSP     = rep(gWS, 0, -1)
	gSP1    = rep(gWS, 1, -1)
	gDigit  = byteRange('0', '9')
	gAlpha  = byteRange('A', 'Z')
	gAlNum  = alt(gDigit, gAlpha)
	gEnd    = not(gAlNum)
	gAnyB   = func(c *pctx, i int) (int, bool) { return i + 1, i < len(c.in) }
	gMarkOf = func(name string) pfn { return capt(name, lit("")) }

	gFlag      pfn
	gItem      pfn
	gFlagWords = []struct{ lit, flag string }{
		{"3PMSF", "3PMSF"}, {"M+S", "M+S"}, {"M/S", "M+S"}, {"M&S", "M+S"}, {"MS", "M+S"},
		{"XL", "XL"}, {"EXTRA LOAD", "XL"}, {"EXTRALOAD", "XL"}, {"REINFORCED", "XL"}, {"REINF", "XL"},
		{"RFT", "RFT"}, {"RUNFLAT", "RFT"}, {"RUN FLAT", "RFT"}, {"ROF", "RFT"}, {"SSR", "RFT"},
		{"ZP", "RFT"}, {"EMT", "RFT"}, {"DSST", "RFT"}, {"RF", "RF"},
	}
	flagCanon = map[string]string{}
)

func init() {
	var fl []pfn
	for _, w := range gFlagWords {
		fl = append(fl, seq(lit(w.lit), gEnd))
		flagCanon[w.lit] = w.flag
	}
	gFlag = alt(fl...)

	class := capt("class", alt(lit("LT"), lit("P")))
	width := capt("width", rep(gDigit, 3, 3))
	aspect := capt("aspect", rep(gDigit, 2, 2))
	constr := capt("constr", alt(lit("ZR"), lit("R"), lit("D"), lit("B"), lit("-")))
	rim := capt("rim", seq(rep(gDigit, 2, 2), opt(seq(lit("."), gDigit))))
	csuf := capt("csuffix", seq(lit("C"), not(gAlpha)))
	size := capt("size", alt(
		seq(opt(class), gSP, width, gSP, lit("/"), gSP, aspect, gSP, constr, gSP, rim, opt(csuf)),
		seq(opt(class), width, gSP, aspect, gSP, constr, gSP, rim, opt(csuf), gMarkOf("nosep")),
		seq(opt(class), width, alt(seq(gSP, lit("/"), gSP), gSP1), aspect, gSP1, rim, gEnd, gMarkOf("noconstr")),
	))

	li := rep(gDigit, 2, 3)
	load := seq(capt("li", li), opt(seq(gSP, lit("/"), gSP, capt("li2", li))))
	speed := capt("speed", byteIn("JKLMNPQRSTUHVWY"))
	service := capt("service", alt(
		seq(lit("("), gSP, load, gSP, speed, gSP, lit(")"), gMarkOf("paren")),
		seq(load, gSP, lit("("), speed, lit(")"), gMarkOf("paren")),
		seq(load, gSP, speed, alt(gEnd, and(gFlag))),
	))

	date4 := seq(rep(gDigit, 4, 4), gEnd)
	dotGroup := seq(not(gFlag), capt("dotgrp", rep(gAlNum, 1, 8)), gEnd)
	dot := capt("dot", seq(lit("DOT"), gSP, rep(seq(not(date4), dotGroup, gSP), 0, 6), opt(capt("date", date4))))

	flag := capt("flag", gFlag)
	ignored := capt("ignored", alt(
		seq(lit("TUBELESS"), gEnd), seq(lit("TL"), gEnd), seq(lit("TT"), gEnd),
		seq(lit("RADIAL"), gEnd), seq(lit("SL"), gEnd)))
	bare := capt("baredate", date4)
	junk := capt("junk", alt(rep(gDigit, 1, -1), rep(gAlpha, 1, -1), gAnyB))

	gItem = alt(size, dot, flag, service, ignored, bare, junk)
}

type span struct{ s, e int }

type pitem struct {
	kind string
	span
	caps []pcap // child captures (fields), in match order
}

func (it *pitem) field(name string) (span, bool) {
	for _, c := range it.caps {
		if c.name == name {
			return span{c.start, c.end}, true
		}
	}
	return span{}, false
}

func (it *pitem) all(name string) []span {
	var out []span
	for _, c := range it.caps {
		if c.name == name {
			out = append(out, span{c.start, c.end})
		}
	}
	return out
}

func (it *pitem) has(name string) bool { _, ok := it.field(name); return ok }

// parse runs the item grammar over normalized text. It never fails: anything
// not covered by a real item becomes a junk item.
func gParse(in string) []pitem {
	c := &pctx{in: in}
	var items []pitem
	i := skipSpaces(in, 0)
	for i < len(in) {
		c.caps = c.caps[:0]
		j, ok := gItem(c, i)
		if !ok || j == i { // cannot happen (junk matches any byte); guard anyway
			j = i + 1
			items = append(items, pitem{kind: "junk", span: span{i, j}})
		} else {
			top := c.caps[len(c.caps)-1]
			items = append(items, pitem{kind: top.name, span: span{top.start, top.end},
				caps: append([]pcap(nil), c.caps[:len(c.caps)-1]...)})
		}
		i = skipSpaces(in, j)
	}
	return items
}

func skipSpaces(s string, i int) int {
	for i < len(s) && s[i] == ' ' {
		i++
	}
	return i
}

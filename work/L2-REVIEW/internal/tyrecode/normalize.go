package tyrecode

import (
	"strings"
	"unicode"
)

// normalize maps free text (typed or OCR'd) onto a small ASCII alphabet:
// A-Z 0-9 and the structural symbols / ( ) + - . & plus single spaces.
// Everything else becomes a space (it separates tokens, it never carries
// meaning). Case is folded; lowercase input is not a repair.
func normalize(s string) string {
	in := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	space := func() { b.WriteByte(' ') }
	for i := 0; i < len(in); i++ {
		r := in[i]
		if r >= 0xFF01 && r <= 0xFF5E { // fullwidth ASCII block
			r -= 0xFEE0
		}
		switch r {
		case '⁄', '∕', '／', '\\':
			r = '/'
		case '–', '—', '‐', '‑', '−':
			r = '-'
		case '|', '¦', '!':
			r = 'I' // vertical bars are OCR's 1/I/l; digit slots map I->1
		case ',', '.':
			// A decimal mark survives only in a half-inch rim ("17,5" / "17.5"
			// followed by a non-digit). Anywhere else it is OCR/typing noise
			// inside or after a token ("2.05/55", "r1.7", "x.l", "xl.") and is
			// dropped without splitting the token.
			if i > 0 && isDigitASCII(in[i-1]) && i+1 < len(in) && in[i+1] == '5' && (i+2 >= len(in) || halfRimEnd(in[i+2])) {
				b.WriteByte('.')
			}
			continue
		case '\'', '`', '´', '’', '‘', '"', '*', '~', '^':
			continue // stray OCR specks: dropped, never a separator
		case '❄':
			b.WriteString(" 3PMSF ")
			continue
		}
		r = unicode.ToUpper(r)
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case strings.ContainsRune("/()+-&", r):
			b.WriteRune(r)
		default:
			space()
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// halfRimEnd: what may follow a half-inch rim "17.5": end, space, the C/LT
// class suffix or a closing bracket. "20.5/55" or "11.5T" are noise.
func halfRimEnd(r rune) bool {
	switch r {
	case ' ', '\t', 'C', 'c', 'L', 'l', ')':
		return true
	}
	return false
}

func isDigitASCII(r rune) bool {
	if r >= 0xFF10 && r <= 0xFF19 {
		return true
	}
	return r >= '0' && r <= '9'
}

type tokKind uint8

const (
	tAlnum tokKind = iota
	tSym
)

// token is a maximal run of [A-Z0-9] or a single symbol rune, with its rune
// span in the normalized source. spaceBefore records a separator gap.
type token struct {
	kind        tokKind
	start, end  int // [start,end) rune offsets into parser.src
	spaceBefore bool
}

// tokenize is the hand-written lexer over the normalized rune slice.
func tokenize(src []rune) []token {
	var toks []token
	gap := false
	for i := 0; i < len(src); {
		r := src[i]
		switch {
		case r == ' ':
			gap = true
			i++
		case isAlnum(r):
			j := i
			for j < len(src) && isAlnum(src[j]) {
				j++
			}
			toks = append(toks, token{kind: tAlnum, start: i, end: j, spaceBefore: gap})
			gap = false
			i = j
		default:
			toks = append(toks, token{kind: tSym, start: i, end: i + 1, spaceBefore: gap})
			gap = false
			i++
		}
	}
	return toks
}

func isAlnum(r rune) bool  { return (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') }
func isDigit(r rune) bool  { return r >= '0' && r <= '9' }
func isLetter(r rune) bool { return r >= 'A' && r <= 'Z' }

// OCR-confusion repair tables, by slot type. A digit slot (width, aspect,
// rim, load index, DOT date) accepts these letters as the digit OCR most
// often confuses them with; a letter slot (construction, speed symbol,
// flags, the DOT keyword) accepts the reverse. Each use counts as a repair
// and lowers confidence.
var digitSlot = map[rune]rune{
	'O': '0', 'Q': '0', 'D': '0',
	'I': '1', 'L': '1',
	'Z': '2',
	'A': '4',
	'S': '5',
	'G': '6',
	'T': '7',
	'B': '8',
}

var letterSlot = map[rune]rune{
	'0': 'O', '1': 'I', '2': 'Z', '4': 'A', '5': 'S', '6': 'G', '7': 'T', '8': 'B',
}

// asDigit returns the digit a rune stands for in a digit slot.
func asDigit(r rune) (d rune, repaired, ok bool) {
	if isDigit(r) {
		return r, false, true
	}
	if d, ok := digitSlot[r]; ok {
		return d, true, true
	}
	return 0, false, false
}

// asLetter returns the letter a rune stands for in a letter slot.
func asLetter(r rune) (l rune, repaired, ok bool) {
	if isLetter(r) {
		return r, false, true
	}
	if l, ok := letterSlot[r]; ok {
		return l, true, true
	}
	return 0, false, false
}

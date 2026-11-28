package tyrecode

import "strings"

// Normalize maps free text onto the grammar's ASCII alphabet
//
//	[A-Z0-9] space / + ( ) . - &
//
// It never repairs content (no O->0): that is the candidate enumerator's job,
// where every repair is counted and costed. Normalisation is lossless with
// respect to tyre semantics: case, unicode look-alikes for separators and
// whitespace runs only.
func Normalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := true // suppress leading spaces
	put := func(c byte) {
		if c == ' ' {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			return
		}
		b.WriteByte(c)
		space = false
	}
	rs := []rune(s)
	isDig := func(k int) bool { return k >= 0 && k < len(rs) && rs[k] >= '0' && rs[k] <= '9' }
	for k, r := range rs {
		switch {
		case r == '.':
			// Only meaningful as a decimal point (rim 17.5); elsewhere OCR dust.
			if isDig(k-1) && isDig(k+1) {
				put('.')
			} else {
				put(' ')
			}
		case r >= 'a' && r <= 'z':
			put(byte(r - 'a' + 'A'))
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			put(byte(r))
		case r == '/', r == '／', r == '∕', r == '⁄':
			put('/')
		case r == '+', r == '(', r == ')', r == '&':
			put(byte(r))
		case r == '-', r == '‐', r == '‑', r == '‒', r == '–', r == '—':
			put('-')
		case r == '|', r == '!':
			// OCR glyphs for '1', 'I' or '/'. Kept as distinct bytes so the
			// enumerator can decide in context.
			put(byte(r))
		default:
			// whitespace, commas, quotes, *, unicode junk, emoji ...
			put(' ')
		}
	}
	return strings.TrimRight(b.String(), " ")
}

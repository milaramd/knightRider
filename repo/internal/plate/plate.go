// Package plate turns OCR lines from a photo of a Spanish licence plate into
// ranked plate candidates. It is pure text work: the OCR itself is the
// worker's /ocr/sidewall (RapidOCR), the same model the L2 sidewall reader uses.
//
// Formats:
//   - current (since 2000): 4 digits + 3 consonants, "1234 BCD". The letters never
//     include vowels, Ñ or Q, which is what lets us undo the usual OCR confusions:
//     a letter seen where a digit must be (O->0, I->1, B->8, S->5 ...) and the
//     reverse, each fix costing some confidence.
//   - provincial (1971-2000): province code + 4 digits + 1-2 letters, "B 1234 XY".
//     Accepted only when read literally (no confusion fixes) and as a whole line,
//     so it never competes with a noisy current-format reading.
package plate

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// Line is one OCR text line and its recognition score (0..1).
type Line struct {
	Text  string
	Score float64
}

// Candidate is one plausible plate, formatted the way the app stores plates.
type Candidate struct {
	Plate      string  `json:"plate"`      // "1234 BCD" or "B 1234 XY"
	Confidence float64 `json:"confidence"` // 0..1, OCR score discounted by fixes and noise
	Format     string  `json:"format"`     // "current" | "provincial"
}

const (
	FormatCurrent    = "current"
	FormatProvincial = "provincial"

	maxLines     = 40   // OCR on a street photo can return lots of text; plates are short
	fixPenalty   = 0.12 // per OCR confusion undone
	noisePenalty = 0.85 // the plate sat inside a longer string (not its own token)
	pairPenalty  = 0.9  // the plate was split over two OCR lines
	keepRatio    = 0.5  // drop candidates far below the best one
	maxOut       = 4
)

// Consonants allowed in the current format (no vowels, no Ñ, no Q).
const currentLetters = "BCDFGHJKLMNPRSTVWXYZ"

// Where a digit is required, letters that OCR commonly reads instead of it.
var toDigit = map[rune]rune{
	'O': '0', 'Q': '0', 'D': '0', 'U': '0',
	'I': '1', 'L': '1', 'J': '1', '|': '1',
	'Z': '2',
	'S': '5',
	'G': '6',
	'T': '7',
	'B': '8',
}

// Where a consonant is required, digits and vowels OCR reads instead of it.
// Only targets that are valid letters are listed (O->D, not O->O).
var toLetter = map[rune]rune{
	'0': 'D', 'O': 'D', 'Q': 'D',
	'8': 'B',
	'5': 'S',
	'2': 'Z',
	'6': 'G',
	'7': 'T',
	'4': 'H', // rare, but a 4 is never valid there
}

// Spanish provincial codes used on the 1971-2000 plates.
var provinces = map[string]bool{}

func init() {
	for _, p := range strings.Fields(`A AB AL AV B BA BI BU C CA CC CE CO CR CS CU GC GE GI GR GU
		H HU IB J L LE LO LU M MA ML MU NA O OR OU P PM PO S SA SE SG SO SS T TE TF TO V VA VI Z ZA`) {
		provinces[p] = true
	}
}

// Normalize uppercases and strips everything but letters and digits:
// "1234-bcd" -> "1234BCD". It is also how two plates are compared.
func Normalize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) || r == '|' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Candidates ranks the plates found in the OCR lines, best first.
// An empty result means no plate-shaped text was found.
func Candidates(lines []Line) []Candidate {
	if len(lines) > maxLines {
		lines = append([]Line(nil), lines...)
		sort.SliceStable(lines, func(i, j int) bool { return lines[i].Score > lines[j].Score })
		lines = lines[:maxLines]
	}
	best := map[string]Candidate{}
	add := func(c Candidate) {
		c.Confidence = math.Round(clamp01(c.Confidence)*1000) / 1000
		if old, ok := best[c.Plate]; !ok || c.Confidence > old.Confidence {
			best[c.Plate] = c
		}
	}
	for _, l := range lines {
		scan(l.Text, l.Score, add)
	}
	// A plate split over two lines ("1234" + "BCD", or the EU band apart):
	// try every ordered pair, at the weaker line's score.
	for i := range lines {
		for j := range lines {
			if i == j || len(Normalize(lines[i].Text)) > 8 || len(Normalize(lines[j].Text)) > 8 {
				continue
			}
			s := math.Min(lines[i].Score, lines[j].Score) * pairPenalty
			scan(lines[i].Text+" "+lines[j].Text, s, add)
		}
	}

	out := make([]Candidate, 0, len(best))
	for _, c := range best {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Confidence != out[j].Confidence {
			return out[i].Confidence > out[j].Confidence
		}
		return out[i].Plate < out[j].Plate
	})
	if len(out) > 0 {
		floor := out[0].Confidence * keepRatio
		n := 0
		for _, c := range out {
			if c.Confidence >= floor && n < maxOut {
				out[n] = c
				n++
			}
		}
		out = out[:n]
	}
	return out
}

// scan reports every plate found in one text (a line or a pair of lines).
func scan(text string, score float64, add func(Candidate)) {
	if p, ok := provincial(text); ok {
		add(Candidate{Plate: p, Confidence: score * 0.9, Format: FormatProvincial})
	}
	// Alphanumerics with token boundaries remembered, so a window that matches a
	// whole token ("1234 BCD", "E 1234BCD") beats one cut out of a longer string.
	var chars []rune
	var startTok, endTok []bool
	prevSep := true
	for _, r := range strings.ToUpper(text) {
		if !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) || r == '|') {
			if n := len(chars); n > 0 {
				endTok[n-1] = true
			}
			prevSep = true
			continue
		}
		chars = append(chars, r)
		startTok = append(startTok, prevSep)
		endTok = append(endTok, false)
		prevSep = false
	}
	if n := len(chars); n > 0 {
		endTok[n-1] = true
	}
windows:
	for i := 0; i+7 <= len(chars); i++ {
		// A gap may only fall between the digits and the letters: "1234 BCD" yes,
		// "D 1234 BC" (the tail of one token glued to the head of the next) no.
		for k := 1; k < 7; k++ {
			if startTok[i+k] && k != 4 {
				continue windows
			}
		}
		p, fixes, ok := current(chars[i : i+7])
		if !ok {
			continue
		}
		conf := score * (1 - fixPenalty*float64(fixes))
		// Clean edges: the window starts a token (or follows the EU "E" band)
		// and ends one. Anything else is a plate cut out of other text.
		cleanStart := startTok[i] || (i == 1 && chars[0] == 'E' && startTok[0])
		if !cleanStart || !endTok[i+6] {
			conf *= noisePenalty
		}
		add(Candidate{Plate: p, Confidence: conf, Format: FormatCurrent})
	}
}

// current reads 7 characters as DDDD LLL, undoing OCR confusions.
func current(w []rune) (string, int, bool) {
	out := make([]rune, 7)
	fixes := 0
	for k, r := range w {
		if k < 4 {
			switch {
			case r >= '0' && r <= '9':
				out[k] = r
			case toDigit[r] != 0:
				out[k], fixes = toDigit[r], fixes+1
			default:
				return "", 0, false
			}
			continue
		}
		switch {
		case strings.ContainsRune(currentLetters, r):
			out[k] = r
		case toLetter[r] != 0:
			out[k], fixes = toLetter[r], fixes+1
		default:
			return "", 0, false
		}
	}
	// Four fixed characters out of seven is guessing, not reading.
	if fixes > 2 {
		return "", 0, false
	}
	return string(out[:4]) + " " + string(out[4:]), fixes, true
}

// provincial accepts "B 1234 XY", "GC-1234-A", "M1234AB" when the whole text
// is exactly that (an optional leading EU "E" aside), with no fixes.
func provincial(text string) (string, bool) {
	s := Normalize(text)
	if s == "" || strings.ContainsRune(s, '|') {
		return "", false
	}
	try := func(s string) (string, bool) {
		i := 0
		for i < len(s) && i < 2 && s[i] >= 'A' && s[i] <= 'Z' {
			i++
		}
		for ; i >= 1; i-- { // prefer the 2-letter province, fall back to 1
			if !provinces[s[:i]] {
				continue
			}
			rest := s[i:]
			if len(rest) < 5 || len(rest) > 6 || !allDigits(rest[:4]) || !allLetters(rest[4:]) {
				continue
			}
			return s[:i] + " " + rest[:4] + " " + rest[4:], true
		}
		return "", false
	}
	if p, ok := try(s); ok {
		return p, true
	}
	if strings.HasPrefix(s, "E") {
		return try(s[1:])
	}
	return "", false
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func allLetters(s string) bool {
	for _, r := range s {
		if r < 'A' || r > 'Z' || r == 'Q' {
			return false
		}
	}
	return s != ""
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

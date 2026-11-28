package tyrecode

import (
	"regexp"
	"strings"
)

// Option A normaliser: a fixed, ordered list of rewrites that turns a human or
// OCR transcription into a canonical upper-case string the big size regex can
// match. Every rewrite is idempotent and must never change a digit (digit
// repair is a separate, explicitly-flagged pass: RepairOCR).

var (
	reDecimalComma = regexp.MustCompile(`(\d),(\d)`)
	reJunk         = regexp.MustCompile(`[^A-Z0-9/.+&()\s-]+`)
	reSpaces       = regexp.MustCompile(`\s+`)
	reSlash        = regexp.MustCompile(`\s*/\s*`)
	reDOTWord      = regexp.MustCompile(`\bD[O0]T\s*(\d|[A-Z]{2}\b)`) // DOT3423, D0T 3423, DOTEX → DOT …
	reDOTAlone     = regexp.MustCompile(`\bD[O0]T\b`)
	reZSpaceR      = regexp.MustCompile(`\bZ\s+R\s*(\d)`)
	reDashSize     = regexp.MustCompile(`\b(\d{3})-(\d{2})\s*-?\s*(Z?R)`) // 205-55-R16
	reParenSpace   = regexp.MustCompile(`\(\s*|\s*\)`)
	// "91VXL", "94WRF", "99YRFT": a service description glued to a flag.
	reGluedFlag = regexp.MustCompile(`(\d{2,3}[A-Z])(XL|RF|RFT|ROF|SSR|ZP|REINF|REINFORCED|EXTRALOAD|M\+S|MS|TL)\b`)
	// "M S", "M&S", "M/S", "M + S", "MS" → M+S (only as a standalone token).
	reMS = regexp.MustCompile(`\bM\s*(?:\+|&|/)\s*S\b|\bM\s+S\b|\bMS\b`)
	// "3 PMSF", "3-PMSF" → 3PMSF
	re3PMSF = regexp.MustCompile(`\b3\s*-?\s*PMSF?\b`)
	// "EXTRA LOAD", "RUN FLAT"
	reExtraLoad = regexp.MustCompile(`\bEXTRA\s*LOAD\b`)
	reRunFlat   = regexp.MustCompile(`\bRUN\s*-?\s*FLAT\b`)
)

// Normalize returns the canonical form used for matching. It never fails.
func Normalize(s string) string {
	s = foldWidth(s)
	s = strings.ToUpper(s)
	for _, r := range []struct{ from, to string }{
		{"∕", "/"}, {"⁄", "/"}, {"\\", "/"}, {"–", "-"}, {"—", "-"}, {" ", " "},
	} {
		s = strings.ReplaceAll(s, r.from, r.to)
	}
	s = reDecimalComma.ReplaceAllString(s, "$1.$2")
	s = reJunk.ReplaceAllString(s, " ")
	s = reExtraLoad.ReplaceAllString(s, "XL")
	s = reRunFlat.ReplaceAllString(s, "RFT")
	s = reMS.ReplaceAllString(s, "M+S")
	s = re3PMSF.ReplaceAllString(s, "3PMSF")
	s = reSlash.ReplaceAllString(s, "/")
	s = reParenSpace.ReplaceAllStringFunc(s, strings.TrimSpace)
	s = reZSpaceR.ReplaceAllString(s, "ZR$1")
	s = reDashSize.ReplaceAllString(s, "$1/$2 $3")
	s = reDOTWord.ReplaceAllString(s, "DOT $1")
	s = reDOTAlone.ReplaceAllString(s, "DOT")
	s = reGluedFlag.ReplaceAllString(s, "$1 $2")
	s = reSpaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// foldWidth maps full-width ASCII (U+FF01..FF5E) to ASCII; phones' IMEs
// sometimes produce "２０５／５５".
func foldWidth(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0xFF01 && r <= 0xFF5E {
			return r - 0xFEE0
		}
		if r == 0x3000 {
			return ' '
		}
		return r
	}, s)
}

// ocrDigit is the digit-slot confusion table (OCR and hand transcription).
// Applied only inside digit slots identified by the loose regex. 'D' is left
// out on purpose (it would turn "DOT" into a digit slot).
var ocrDigit = map[byte]byte{'O': '0', 'Q': '0', 'I': '1', 'L': '1', 'S': '5', 'B': '8', 'Z': '2', 'G': '6', 'T': '7'}

const ocrLetters = "OQILSBZGT"

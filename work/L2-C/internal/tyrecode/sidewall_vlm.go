package tyrecode

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Prompt + schema for the VLM read. Design goals:
//  1. "null instead of guessing" is stated as the primary rule and is
//     structurally enforced: the model commits to a per-field legibility
//     verdict BEFORE writing values (property order), and Go drops any value
//     whose legibility is not "clear".
//  2. No world knowledge: the model is told not to complete codes from common
//     tyre sizes (the "91V" failure mode) and Go cross-checks against OCR.
//  3. Schema is Claude-structured-output compatible: every object has
//     additionalProperties:false, every property is required (nullable via
//     anyOf), no minimum/maximum/pattern (unsupported / risky) – ranges are
//     validated in Go by the L1 grammar.

const vlmSchemaName = "tyre_sidewall_v1"

// Property order matters (constrained decoding emits in schema order), so the
// schema is a literal JSON string, not a Go map.
var vlmSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["legibility", "size_text", "load_speed_text", "dot_text", "dot_date_code", "flags", "notes"],
  "properties": {
    "legibility": {
      "type": "object",
      "additionalProperties": false,
      "required": ["size", "load_speed", "dot"],
      "description": "Decide this FIRST, per field, from what is actually visible in the images.",
      "properties": {
        "size":       {"type": "string", "enum": ["clear", "partly_readable", "unreadable", "not_in_image"]},
        "load_speed": {"type": "string", "enum": ["clear", "partly_readable", "unreadable", "not_in_image"]},
        "dot":        {"type": "string", "enum": ["clear", "partly_readable", "unreadable", "not_in_image"]}
      }
    },
    "size_text": {
      "anyOf": [{"type": "string"}, {"type": "null"}],
      "description": "Size designation exactly as printed, e.g. '205/55 R16', '225/45 ZR17', '215/65 R16C'. null unless legibility.size is 'clear'."
    },
    "load_speed_text": {
      "anyOf": [{"type": "string"}, {"type": "null"}],
      "description": "Service description exactly as printed: load index + speed symbol, e.g. '91V', '109/107R', '(95Y)'. null unless legibility.load_speed is 'clear'."
    },
    "dot_text": {
      "anyOf": [{"type": "string"}, {"type": "null"}],
      "description": "The whole DOT marking as printed, e.g. 'DOT EX2T 9RK 3423'. null if not visible."
    },
    "dot_date_code": {
      "anyOf": [{"type": "string"}, {"type": "null"}],
      "description": "Only the final 4-digit date group of the DOT marking (week+year, e.g. '3423'). null unless legibility.dot is 'clear'."
    },
    "flags": {
      "type": "array",
      "items": {"type": "string", "enum": ["XL", "RF", "RFT", "M+S", "3PMSF", "C"]},
      "description": "Only markings you can see printed. Empty array if none or unsure."
    },
    "notes": {
      "anyOf": [{"type": "string"}, {"type": "null"}],
      "description": "Optional: which characters were ambiguous and why (glare, dirt, wear, cut off)."
    }
  }
}`)

const vlmSystem = `You are an OCR engine for tyre sidewalls. You transcribe embossed characters on black rubber. You do not know anything about cars.

Rules, in priority order:
1. Return null instead of guessing. A wrong value is far worse than null: a person will type the missing value in 5 seconds, but a wrong value goes unnoticed onto a customer report.
2. A field is "clear" only if you can see EVERY character of it in the images. If any character is hidden, worn, cut off by the frame, blurred or ambiguous (e.g. 6 vs 8, 1 vs 7, 3 vs 8), the field is "partly_readable" and its value MUST be null.
3. Never complete a field from what is typical. Do not infer the load index or speed symbol from the size (e.g. do not write "91V" because 205/55 R16 tyres are often 91V). Do not infer the DOT date from the tyre's look.
4. If a field is not in the images at all (e.g. the DOT is on the other face, or the photo only shows the size), use "not_in_image" and null.
5. Copy characters exactly as printed (keep 'ZR', 'C', parentheses). Do not convert or normalise.
6. The DOT date code is the LAST group of the DOT marking: exactly 4 digits (week 01-53 then 2-digit year). A 3-digit last group (pre-2000) is not a valid date code: use null.`

func vlmPrompt(nImages int) string {
	return fmt.Sprintf(`The %d image(s) above all show the sidewall of ONE tyre: full photos and zoomed crops of the same photos (crops are labelled with their source). Use the crops to resolve small characters; a character counts as seen if it is legible in any image.

Fill the JSON: first the legibility verdict per field, then the values (null for anything not 'clear').`, nImages)
}

// vlmAnswer mirrors vlmSchema.
type vlmAnswer struct {
	Legibility struct {
		Size      string `json:"size"`
		LoadSpeed string `json:"load_speed"`
		DOT       string `json:"dot"`
	} `json:"legibility"`
	SizeText      *string  `json:"size_text"`
	LoadSpeedText *string  `json:"load_speed_text"`
	DOTText       *string  `json:"dot_text"`
	DOTDateCode   *string  `json:"dot_date_code"`
	Flags         []string `json:"flags"`
	Notes         *string  `json:"notes"`
}

// vlmField is the validated VLM reading of one field group.
type vlmFieldState struct {
	Legibility string
	Rejected   string // reason the value was dropped ("" = kept or absent)
}

type vlmRead struct {
	F     fields
	State map[string]vlmFieldState // "size" | "load_speed" | "dot"
	Raw   fields                   // what the model claimed (after parsing, before legibility/consistency rules)
	Text  string                   // one-line summary of the raw answer, for candidates[]
	Model string                   // provider:model that answered (audit)
}

var re4 = regexp.MustCompile(`^[0-9]{4}$`)

// validateVLM applies, per field: (1) legibility gate, (2) the L1 grammar via
// sc (canonical string re-parse), (3) the field validators, (4) DOT internal
// consistency. Anything failing is nulled with a warning code.
func validateVLM(a vlmAnswer, sc Scorer, ref time.Time) vlmRead {
	r := vlmRead{State: map[string]vlmFieldState{
		"size":       {Legibility: a.Legibility.Size},
		"load_speed": {Legibility: a.Legibility.LoadSpeed},
		"dot":        {Legibility: a.Legibility.DOT},
	}}
	reject := func(field, why string) {
		st := r.State[field]
		st.Rejected = why
		r.State[field] = st
		r.F.Warnings = appendUniq(r.F.Warnings, "VLM_"+strings.ToUpper(field)+"_"+why)
	}
	nz := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}

	// Size
	if t := nz(a.SizeText); t != "" {
		pf := fieldsFromResult(scoreOnly(sc, t, ref), ref)
		r.Raw.Size = pf.Size
		switch {
		case pf.Size == nil:
			reject("size", "GRAMMAR")
		case a.Legibility.Size != "clear":
			reject("size", "NOT_CLEAR")
		default:
			r.F.Size = pf.Size
		}
	}
	// Load/speed: parsed in the context of a size so the L1 grammar sees a
	// well-formed code; a dummy size is used if the size itself is unknown.
	if t := nz(a.LoadSpeedText); t != "" {
		ctx := "205/55 R16 "
		if r.Raw.Size != nil {
			ctx = r.Raw.Size.Pretty() + " "
		}
		pf := fieldsFromResult(scoreOnly(sc, ctx+t, ref), ref)
		r.Raw.LS = pf.LS
		switch {
		case pf.LS == nil:
			reject("load_speed", "GRAMMAR")
		case a.Legibility.LoadSpeed != "clear":
			reject("load_speed", "NOT_CLEAR")
		default:
			r.F.LS = pf.LS
		}
	}
	// DOT
	if code := strings.ReplaceAll(nz(a.DOTDateCode), " ", ""); code != "" {
		d, ok := mkDOT(code)
		if ok && re4.MatchString(code) {
			r.Raw.DOT = &d
		}
		dt := strings.ReplaceAll(strings.ToUpper(nz(a.DOTText)), " ", "")
		switch {
		case !ok || !re4.MatchString(code):
			reject("dot", "GRAMMAR")
		case validDOT(d, ref) != "":
			reject("dot", validDOT(d, ref))
		case dt != "" && !strings.HasSuffix(dt, code):
			reject("dot", "INCONSISTENT") // date code must be the last group of the DOT text
		case a.Legibility.DOT != "clear":
			reject("dot", "NOT_CLEAR")
		default:
			r.F.DOT = &d
		}
	}
	if r.F.Size != nil { // flags only trusted alongside a clear size line
		for _, fl := range a.Flags {
			switch fl {
			case "XL", "RF", "RFT", "M+S", "3PMSF":
				r.F.Flags = appendUniq(r.F.Flags, fl)
			}
		}
	}
	r.Text = rawSummary(a)
	return r
}

func scoreOnly(sc Scorer, text string, ref time.Time) *schema.TyreResult {
	res, _ := sc.Score(text, ref)
	return res
}

func rawSummary(a vlmAnswer) string {
	v := func(p *string) string {
		if p == nil || strings.TrimSpace(*p) == "" {
			return "-"
		}
		return NormField(*p)
	}
	return fmt.Sprintf("size=%s|ls=%s|dot=%s|leg=%s,%s,%s", v(a.SizeText), v(a.LoadSpeedText), v(a.DOTDateCode),
		a.Legibility.Size, a.Legibility.LoadSpeed, a.Legibility.DOT)
}

// NormField is the comparison form shared by candidates[] and the L2
// evaluator: upper case, no spaces, no parentheses, '|' -> '/'.
func NormField(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.NewReplacer(" ", "", "(", "", ")", "", "|", "/").Replace(s)
	return s
}

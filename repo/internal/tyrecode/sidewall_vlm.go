package tyrecode

// L2 VLM fallback (option C, gated). Called only when the OCR vote is weak (a field missing or
// below LowConfidence) AND a provider is configured: Claude behind RODI_USE_CLOUD=1, a local
// Qwen-VL (openai-compat) or recorded fixtures (replay). Every answer is distrusted three ways:
//  1. the model commits to a per-field legibility verdict BEFORE writing values (schema property
//     order) and a value survives only if its own verdict is "clear";
//  2. the value is re-parsed by the L1 grammar and must pass the same field gate as an OCR vote
//     (FieldKey: no unusual sizes, LI in the table, valid past DOT week);
//  3. it is cross-checked against the OCR lines: AGREE / VLM_SUPPORTED / VLM_ONLY / DISAGREE.
// The outcome sets the field confidence; anything not seen by OCR is amber (< LowConfidence).

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/vlm"
)

const vlmSchemaName = "tyre_sidewall_v1"

// Property order matters (constrained decoding emits in schema order), so the schema is a
// literal JSON string, not a Go map. No minimum/maximum/pattern: ranges are checked in Go.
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

// vlmRead is the validated VLM reading: field -> key ("" = null).
type vlmRead struct {
	Keys     map[string]string // after legibility gate + grammar
	Raw      map[string]string // what the model claimed (grammar-parsed, before the legibility gate)
	Flags    []string
	Warnings []string
	Text     string // one-line summary of the raw answer (audit)
	Model    string // provider:model that answered
}

var re4 = regexp.MustCompile(`^[0-9]{4}$`)

// validateVLM: per field (1) the L1 grammar + field gate on the canonical re-parse, (2) the
// legibility gate, (3) DOT internal consistency. Failures are nulled with VLM_<FIELD>_<WHY>.
func validateVLM(a vlmAnswer, p Parser, ref time.Time) vlmRead {
	r := vlmRead{Keys: map[string]string{}, Raw: map[string]string{}}
	reject := func(field, why string) {
		r.Warnings = appendUniq(r.Warnings, "VLM_"+strings.ToUpper(field)+"_"+why)
	}
	nz := func(s *string) string {
		if s == nil {
			return ""
		}
		return strings.TrimSpace(*s)
	}
	key := func(text, field string) string {
		res, _ := p.Score(text, ref)
		return FieldKey(res, field)
	}
	if t := nz(a.SizeText); t != "" {
		k := key(t, FieldSize)
		r.Raw[FieldSize] = k
		switch {
		case k == "":
			reject(FieldSize, "GRAMMAR")
		case a.Legibility.Size != "clear":
			reject(FieldSize, "NOT_CLEAR")
		default:
			r.Keys[FieldSize] = k
		}
	}
	if t := nz(a.LoadSpeedText); t != "" {
		ctx := ""
		if s := r.Raw[FieldSize]; s != "" { // the service description parses best after a size
			ctx = s + " "
		}
		k := key(ctx+t, FieldLoadSpeed)
		r.Raw[FieldLoadSpeed] = k
		switch {
		case k == "":
			reject(FieldLoadSpeed, "GRAMMAR")
		case a.Legibility.LoadSpeed != "clear":
			reject(FieldLoadSpeed, "NOT_CLEAR")
		default:
			r.Keys[FieldLoadSpeed] = k
		}
	}
	if code := strings.ReplaceAll(nz(a.DOTDateCode), " ", ""); code != "" {
		k := ""
		if re4.MatchString(code) {
			k = key("DOT "+code, FieldDOT)
		}
		r.Raw[FieldDOT] = k
		dt := strings.ReplaceAll(strings.ToUpper(nz(a.DOTText)), " ", "")
		switch {
		case k == "":
			reject(FieldDOT, "GRAMMAR") // not 4 digits, invalid week, future, pre-2000
		case dt != "" && !strings.HasSuffix(dt, code):
			reject(FieldDOT, "INCONSISTENT") // the date code must be the last group of the DOT text
		case a.Legibility.DOT != "clear":
			reject(FieldDOT, "NOT_CLEAR")
		default:
			r.Keys[FieldDOT] = k
		}
	}
	if r.Keys[FieldSize] != "" { // flags only trusted alongside a clear size line
		for _, fl := range a.Flags {
			switch fl {
			case "XL", "RF", "RFT", "M+S", "3PMSF":
				r.Flags = appendUniq(r.Flags, fl)
			}
		}
	}
	v := func(s *string) string {
		if s == nil || strings.TrimSpace(*s) == "" {
			return "-"
		}
		return NormField(*s)
	}
	r.Text = fmt.Sprintf("size=%s|ls=%s|dot=%s|leg=%s,%s,%s", v(a.SizeText), v(a.LoadSpeedText), v(a.DOTDateCode),
		a.Legibility.Size, a.Legibility.LoadSpeed, a.Legibility.DOT)
	return r
}

func appendUniq(xs []string, x string) []string {
	if containsStr(xs, x) {
		return xs
	}
	return append(xs, x)
}

// ---------- request ----------

func (r *sidewallReader) askVLM(ctx context.Context, images []media.Image, ocr *infer.OCRResponse, ref time.Time) (*vlmRead, error) {
	req, err := buildVLMRequest(images, ocr, r.cfg.MaxImages, ref)
	if err != nil {
		return nil, err
	}
	resp, err := r.vlm.Extract(ctx, req)
	if err != nil {
		return nil, err
	}
	var a vlmAnswer
	dec := json.NewDecoder(strings.NewReader(string(resp.JSON)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return nil, fmt.Errorf("vlm answer does not match schema: %w", err)
	}
	vr := validateVLM(a, Parser{AgeMode: r.ageMode}, ref)
	m := resp.Model
	if m == "" {
		m = r.vlm.Model()
	}
	vr.Model = r.vlm.Name() + ":" + m
	return &vr, nil
}

// buildVLMRequest: per photo, one full view (<= vlm.MaxEdge px) and up to two zoom crops around
// the OCR boxes of the size and DOT lines (fallback: two overlapping halves of the central band,
// where the capture guide puts the text).
func buildVLMRequest(images []media.Image, ocr *infer.OCRResponse, maxImages int, ref time.Time) (vlm.Request, error) {
	req := vlm.Request{System: vlmSystem, SchemaName: vlmSchemaName, Schema: vlmSchema, MaxTokens: 4096}
	n := 0
	for _, im := range images {
		if n >= maxImages {
			break
		}
		img, err := vlm.LoadImage(im.Path)
		if err != nil {
			return req, err
		}
		full, err := vlm.EncodeJPEG(vlm.Fit(img, vlm.MaxEdge, false))
		if err != nil {
			return req, err
		}
		n++
		src := n
		req.Images = append(req.Images, vlm.Image{Label: fmt.Sprintf("IMAGE %d: photo %q, full view.", n, imgName(im)), MediaType: "image/jpeg", Data: full})
		for _, c := range cropsFor(im, img.Bounds().Dx(), img.Bounds().Dy(), ocr, ref) {
			if n >= maxImages {
				break
			}
			b, err := vlm.EncodeJPEG(vlm.Fit(vlm.Crop(img, c.r), 1024, true))
			if err != nil {
				return req, err
			}
			n++
			req.Images = append(req.Images, vlm.Image{Label: fmt.Sprintf("IMAGE %d: zoom crop of IMAGE %d (%s).", n, src, c.why), MediaType: "image/jpeg", Data: b})
		}
	}
	req.Prompt = vlmPrompt(n)
	return req, nil
}

type crop struct {
	r   vlm.RectN
	why string
}

func cropsFor(im media.Image, w, h int, ocr *infer.OCRResponse, ref time.Time) []crop {
	var out []crop
	if ocr != nil && w > 0 && h > 0 {
		name := imgName(im)
		type acc struct{ x0, y0, x1, y1 float64 }
		var size, dot *acc
		grow := func(a **acc, box [][]float64) {
			for _, p := range box {
				if len(p) < 2 {
					continue
				}
				if *a == nil {
					*a = &acc{p[0], p[1], p[0], p[1]}
				}
				(*a).x0, (*a).y0 = math.Min((*a).x0, p[0]), math.Min((*a).y0, p[1])
				(*a).x1, (*a).y1 = math.Max((*a).x1, p[0]), math.Max((*a).y1, p[1])
			}
		}
		p := Parser{}
		for _, ln := range ocr.Lines {
			// direct, untiled, unrotated reads only: their boxes are tight rectangles
			if ln.Image != name || len(ln.Box) == 0 || strings.HasPrefix(ln.Variant, "unwrap:") {
				continue
			}
			res, _ := p.Score(ln.Text, ref)
			if FieldKey(res, FieldSize) != "" || FieldKey(res, FieldLoadSpeed) != "" {
				grow(&size, ln.Box)
			}
			if FieldKey(res, FieldDOT) != "" || reHasDOT.MatchString(strings.ToUpper(ln.Text)) {
				grow(&dot, ln.Box)
			}
		}
		mk := func(a *acc, why string) {
			if a == nil {
				return
			}
			bw, bh := (a.x1-a.x0)/float64(w), (a.y1-a.y0)/float64(h)
			cx, cy := (a.x0+a.x1)/2/float64(w), (a.y0+a.y1)/2/float64(h)
			cw, ch := math.Max(bw*1.6, 0.15), math.Max(bh*2.6, 0.12)
			out = append(out, crop{vlm.RectN{X: cx - cw/2, Y: cy - ch/2, W: cw, H: ch}, why})
		}
		mk(size, "around the text OCR located as the size / service description")
		mk(dot, "around the text OCR located as the DOT marking")
	}
	if len(out) == 0 {
		out = []crop{
			{vlm.RectN{X: 0, Y: 0.3, W: 0.55, H: 0.4}, "left half of the central band"},
			{vlm.RectN{X: 0.45, Y: 0.3, W: 0.55, H: 0.4}, "right half of the central band"},
		}
	}
	return out
}

// ---------- fusion ----------

// Field outcome codes (also emitted as warnings L2_<FIELD>_<OUTCOME>).
const (
	OutAgree     = "AGREE"         // VLM == OCR vote
	OutSupported = "VLM_SUPPORTED" // OCR saw the VLM's characters (fuzzy) somewhere
	OutVLMOnly   = "VLM_ONLY"      // OCR saw nothing comparable
	OutUnchecked = "VLM_UNCHECKED" // OCR unavailable
	OutDisagree  = "DISAGREE"
	OutOCROnly   = "OCR_ONLY"
	OutNone      = "NONE"
)

// Confidence per outcome; everything the OCR did not see is amber (< LowConfidence).
var outcomeConf = map[string]float64{
	OutAgree: 0.95, OutSupported: 0.8, OutUnchecked: 0.45, OutVLMOnly: 0.45, OutDisagree: 0.35,
}

type fused struct {
	Keys     map[string]string
	Conf     map[string]float64
	Outcome  map[string]string
	Flags    []string
	Warnings []string
	UsedVLM  bool
}

// fuse merges the OCR vote with a (validated) VLM read. vr == nil => OCR vote as is.
func fuse(ov *OCRVote, ocrOK bool, vr *vlmRead, cfg SidewallConfig) fused {
	fu := fused{Keys: map[string]string{}, Conf: map[string]float64{}, Outcome: map[string]string{}}
	if vr == nil {
		for _, f := range l2Fields {
			if g := ov.Field(f); g != nil {
				fu.Keys[f], fu.Conf[f] = g.Value, g.Confidence
			}
		}
		fu.Flags = ov.Flags
		return fu
	}
	fu.Warnings = append(fu.Warnings, vr.Warnings...)
	for _, f := range l2Fields {
		vKey, oKey, oConf := vr.Keys[f], keyOf(ov.Field(f)), ov.Conf(f)
		var out, from string
		var conf float64
		switch {
		case vKey == "" && oKey == "":
			out = OutNone
		case vKey == "":
			out, from, conf = OutOCROnly, "ocr", oConf
		case !ocrOK:
			out, from = OutUnchecked, "vlm"
		case vKey == oKey:
			out, from = OutAgree, "vlm"
		case supported(vKey, ov.Texts):
			out, from = OutSupported, "vlm"
		case oKey == "":
			out, from = OutVLMOnly, "vlm"
		default:
			out = OutDisagree
			switch cfg.OnDisagree {
			case "ocr":
				from = "ocr"
			case "null":
				from = ""
			default:
				from = "vlm"
			}
		}
		if from == "vlm" && cfg.RequireSupport[f] && out != OutAgree && out != OutSupported {
			fu.Warnings = append(fu.Warnings, "L2_"+strings.ToUpper(f)+"_DROPPED_UNSUPPORTED")
			from = ""
			if oKey != "" && out == OutDisagree {
				from = "ocr"
			}
		}
		switch from {
		case "vlm":
			fu.Keys[f], conf = vKey, outcomeConf[out]
			fu.UsedVLM = true
		case "ocr":
			fu.Keys[f] = oKey
			if out == OutDisagree {
				conf = math.Min(oConf, outcomeConf[OutDisagree])
			}
		default:
			conf = 0
		}
		fu.Outcome[f], fu.Conf[f] = out, conf
		if out != OutNone {
			fu.Warnings = append(fu.Warnings, "L2_"+strings.ToUpper(f)+"_"+out)
		}
	}
	if fu.Keys[FieldSize] != "" {
		fu.Flags = append(fu.Flags, ov.Flags...)
		for _, fl := range vr.Flags {
			fu.Flags = appendUniq(fu.Flags, fl)
		}
	}
	return fu
}

// supported: does any OCR line contain the VLM key, allowing the classic rubber-OCR confusions
// (O/0, I/1, S/5, B/8, Z/2, G/6) and, for keys of 7+ characters (sizes), one more substituted
// character. Slashes are ignored.
func supported(key string, texts []string) bool {
	needle := strings.ReplaceAll(NormField(key), "/", "")
	maxSub := 0
	if len(needle) >= 7 {
		maxSub = 1
	}
	for _, t := range texts {
		hay := strings.ReplaceAll(t, "/", "")
		for i := 0; i+len(needle) <= len(hay); i++ {
			sub := 0
			for j := 0; j < len(needle) && sub <= maxSub; j++ {
				if !confEq(hay[i+j], needle[j]) {
					sub++
				}
			}
			if sub <= maxSub {
				return true
			}
		}
	}
	return false
}

func confEq(a, b byte) bool {
	if a == b {
		return true
	}
	d := func(c byte) byte {
		switch c {
		case 'O', 'Q', 'D':
			return '0'
		case 'I', 'L', '|', '!':
			return '1'
		case 'Z':
			return '2'
		case 'S':
			return '5'
		case 'B':
			return '8'
		case 'G':
			return '6'
		}
		return c
	}
	return d(a) == d(b) && (a >= '0' && a <= '9' || b >= '0' && b <= '9')
}

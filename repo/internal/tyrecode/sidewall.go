package tyrecode

// L2 sidewall reader (review merge of options A, B and C).
//
//	photos ─▶ worker /ocr/sidewall: option A's close-up ensemble (5 contrast kinds at 0°
//	          + 6 tiles = 11 views per photo; ±4° opt-in, see sidewall_vote.go) and, when a
//	          wheel/rim ellipse is found, option B's polar unwrap of the sidewall annulus
//	        ─▶ VoteOCR (sidewall_vote.go): every line + joins ─▶ L1 Parser.Score / Candidates
//	           ─▶ field-wise vote (size, load_speed, dot) with per-field confidence
//	        ─▶ only if a field is missing or below LowConfidence AND a VLM is configured
//	           (RODI_USE_CLOUD=1 + key, local Qwen-VL, or replay): option C's VLM read, distrusted
//	           by the legibility gate, the L1 grammar and the OCR cross-check (sidewall_vlm.go)
//	        ─▶ the voted keys are decoded ONCE by the L1 Decoder (kg, km/h, ISO-week Monday, age)
//	        ─▶ rodi.tyre.v1 (level 2, source ocr | ocr+vlm | vlm), fields_confidence, candidates[]
//
// There is one grammar (ARCHITECTURE ruling #4): no value reaches the output unless the L1
// parser decodes it and FieldKey's gate accepts it; a rejected field is null, never guessed.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/vlm"
)

// OCRClient is the slice of infer.Client L2 needs (fakeable in tests, cacheable in the bench).
type OCRClient interface {
	OCRSidewall(ctx context.Context, images []media.Image) (*infer.OCRResponse, error)
}

// SidewallConfig: env RODI_L2_* (see SidewallConfigFromEnv).
type SidewallConfig struct {
	// VLMMode: "fallback" (default: only when a field is missing or amber), "always", "off".
	// No provider configured => no VLM whatever the mode.
	VLMMode string
	// OnDisagree: VLM and OCR read different valid values and OCR never saw the VLM's
	// characters: "vlm" (default, amber), "ocr", "null".
	OnDisagree string
	// RequireSupport: fields whose VLM value is dropped unless OCR saw the same characters
	// (e.g. "load_speed" if the venue probes show the model invents service descriptions).
	RequireSupport map[string]bool
	MaxImages      int // images per VLM request (full views + crops), default 6
	Vote           VoteOptions
}

// SidewallConfigFromEnv reads RODI_L2_VLM_MODE, RODI_L2_ON_DISAGREE, RODI_L2_REQUIRE_SUPPORT,
// RODI_L2_MAX_IMAGES, RODI_L2_SUPPORT_FULL, RODI_L2_REPAIR (1 = also vote L1 Candidates repairs).
func SidewallConfigFromEnv() SidewallConfig {
	c := SidewallConfig{VLMMode: "fallback", OnDisagree: "vlm", RequireSupport: map[string]bool{}, MaxImages: 6, Vote: DefaultVoteOptions()}
	if v := os.Getenv("RODI_L2_VLM_MODE"); v != "" {
		c.VLMMode = v
	}
	if v := os.Getenv("RODI_L2_ON_DISAGREE"); v != "" {
		c.OnDisagree = v
	}
	for _, f := range strings.Split(os.Getenv("RODI_L2_REQUIRE_SUPPORT"), ",") {
		if f = strings.TrimSpace(f); f != "" {
			c.RequireSupport[f] = true
		}
	}
	if v, err := strconv.Atoi(os.Getenv("RODI_L2_MAX_IMAGES")); err == nil && v > 0 {
		c.MaxImages = v
	}
	if v, err := strconv.Atoi(os.Getenv("RODI_L2_SUPPORT_FULL")); err == nil && v > 0 {
		c.Vote.SupportFull = v
	}
	if os.Getenv("RODI_L2_REPAIR") == "1" {
		c.Vote.Repair = true
	}
	return c
}

type sidewallReader struct {
	ocr     OCRClient
	vlm     vlm.Provider
	dec     Decoder
	ageMode AgeMode
	cfg     SidewallConfig
	initErr string
}

// NewSidewallReader returns the L2 implementation. The VLM provider comes from the environment
// (vlm.ConfigFromEnv); nothing configured => OCR only, fully offline.
func NewSidewallReader(workerURL string, dec Decoder) SidewallReader {
	p, err := vlm.New(vlm.ConfigFromEnv())
	// PhotoCache: each sidewall job re-reads all photos of its wheel; only new ones go to the
	// worker. Not for hack-26, nor with RODI_L2_OCR_CACHE=0 (see OCRCacheFor).
	r := NewSidewallReaderWith(OCRCacheFor(infer.New(workerURL)), p, dec, SidewallConfigFromEnv()).(*sidewallReader)
	if err != nil {
		r.initErr = err.Error()
		fmt.Fprintln(os.Stderr, "L2: VLM disabled:", err)
	}
	return r
}

// NewSidewallReaderWith is the injectable constructor (tests, bench, API wiring). ocr and p may be nil.
func NewSidewallReaderWith(ocr OCRClient, p vlm.Provider, dec Decoder, cfg SidewallConfig) SidewallReader {
	if cfg.MaxImages <= 0 {
		cfg.MaxImages = 6
	}
	if cfg.RequireSupport == nil {
		cfg.RequireSupport = map[string]bool{}
	}
	if cfg.VLMMode == "" {
		cfg.VLMMode = "fallback"
	}
	if cfg.Vote == (VoteOptions{}) {
		cfg.Vote = DefaultVoteOptions()
	}
	if dec == nil {
		dec = NewDecoder()
	}
	am := cfg.Vote.AgeMode
	if pr, ok := dec.(*Parser); ok {
		am = pr.AgeMode
		cfg.Vote.AgeMode = am
	}
	return &sidewallReader{ocr: ocr, vlm: p, dec: dec, ageMode: am, cfg: cfg}
}

// ErrNoReader is the Error of a result read by nothing at all (OCR worker
// unreachable and no VLM): an outage, not an unreadable tyre.
const ErrNoReader = "no reader available (OCR worker down and no VLM)"

func (r *sidewallReader) Read(ctx context.Context, element string, images []media.Image, ref time.Time) (*schema.TyreResult, error) {
	if len(images) == 0 {
		res := schema.NewTyreResult(2, element, "ocr")
		res.Fail(errors.New("no images"))
		return res, nil
	}
	var warnings []string
	if r.initErr != "" {
		warnings = append(warnings, "VLM_CONFIG_ERROR")
	}
	// 1. Local OCR ensemble + vote (primary path; offline).
	var resp *infer.OCRResponse
	ov := &OCRVote{}
	ocrOK := false
	if r.ocr != nil {
		rsp, err := r.ocr.OCRSidewall(ctx, images)
		if err != nil {
			warnings = append(warnings, "OCR_UNAVAILABLE")
			fmt.Fprintf(os.Stderr, "L2 %s: ocr: %v\n", element, err)
		} else {
			resp, ocrOK = rsp, true
			ov = VoteOCR(rsp.Lines, ref, r.cfg.Vote)
			warnings = append(warnings, rsp.Warnings...)
		}
	}
	// 2. Gated VLM fallback.
	var vr *vlmRead
	if r.vlm != nil && r.wantVLM(ocrOK, ov) {
		read, err := r.askVLM(ctx, images, resp, ref)
		if err != nil {
			warnings = append(warnings, "VLM_FAILED")
			fmt.Fprintf(os.Stderr, "L2 %s: vlm: %v\n", element, err)
		} else {
			vr = read
		}
	}
	// 3. Fuse + decode once with L1.
	fu := fuse(ov, ocrOK, vr, r.cfg)
	res := buildResult(ctx, element, ov, ocrOK, vr, fu, r.dec, ref)
	for _, im := range images {
		res.Images = append(res.Images, imgName(im))
	}
	for _, w := range warnings {
		res.Warnings = appendUniq(res.Warnings, w)
	}
	sort.Strings(res.Warnings)
	if !res.OK && !ocrOK && vr == nil {
		res.Error = ErrNoReader
	}
	return res, nil
}

// wantVLM: the gate of the fallback. Any field missing or amber in the OCR vote.
func (r *sidewallReader) wantVLM(ocrOK bool, ov *OCRVote) bool {
	switch r.cfg.VLMMode {
	case "off":
		return false
	case "always":
		return true
	}
	if !ocrOK {
		return true
	}
	for _, f := range l2Fields {
		if ov.Conf(f) < LowConfidence {
			return true
		}
	}
	return false
}

// ResultFromVote is the offline result for an OCR vote (no VLM): what the reader returns with
// no provider configured. Used by the bench on cached worker responses.
func ResultFromVote(ctx context.Context, element string, ov *OCRVote, dec Decoder, ref time.Time) *schema.TyreResult {
	if dec == nil {
		dec = NewDecoder()
	}
	res := buildResult(ctx, element, ov, true, nil, fuse(ov, true, nil, SidewallConfig{}), dec, ref)
	sort.Strings(res.Warnings)
	return res
}

func buildResult(ctx context.Context, element string, ov *OCRVote, ocrOK bool, vr *vlmRead, fu fused, dec Decoder, ref time.Time) *schema.TyreResult {
	composed := ComposeCode(fu.Keys[FieldSize], fu.Keys[FieldLoadSpeed], fu.Keys[FieldDOT], fu.Flags)
	var res *schema.TyreResult
	if composed != "" {
		if d, err := dec.Decode(ctx, element, composed, ref); err == nil && d != nil {
			res = d
		}
	}
	if res == nil {
		res = schema.NewTyreResult(2, element, "ocr")
	}
	res.Schema, res.Level, res.Element = schema.TyreV1, 2, element
	if res.Flags == nil {
		res.Flags = []string{}
	}
	// keep only the decoder's warnings that still mean something on a voted result
	ws := []string{}
	for _, w := range res.Warnings {
		switch w {
		case "OCR_REPAIRED", "JUNK_IGNORED", "SIZE_UNPARSED", "SERVICE_UNPARSED", "NO_DOT":
			continue
		}
		ws = appendUniq(ws, w)
	}
	res.Warnings = ws
	// the decode of the composed code must give back exactly the voted keys; never trust a drift
	fc := map[string]float64{}
	for _, f := range l2Fields {
		want := fu.Keys[f]
		if want != "" && FieldKey(res, f) != want {
			clearField(res, f)
			res.Warnings = appendUniq(res.Warnings, "L2_"+strings.ToUpper(f)+"_DECODE_MISMATCH")
			want = ""
		}
		if want == "" {
			clearField(res, f)
			res.Warnings = appendUniq(res.Warnings, strings.ToUpper(f)+"_UNREAD")
			fc[f] = 0
			continue
		}
		fc[f] = round3(fu.Conf[f])
		if fc[f] < LowConfidence {
			res.Warnings = appendUniq(res.Warnings, "LOW_CONFIDENCE_"+strings.ToUpper(f))
		}
	}
	if fu.Keys[FieldDOT] == "" {
		res.Warnings = appendUniq(res.Warnings, "NO_DOT")
	}
	if len(ov.Dropped) > 0 {
		res.Warnings = appendUniq(res.Warnings, "L2_TOO_UNCERTAIN_DROPPED")
	}
	for _, w := range fu.Warnings {
		res.Warnings = appendUniq(res.Warnings, w)
	}
	res.FieldsConfidence = fc
	res.Confidence = schema.Ptr(round3(0.6*fc[FieldSize] + 0.2*fc[FieldLoadSpeed] + 0.2*fc[FieldDOT]))
	switch {
	case fu.UsedVLM && ocrOK:
		res.Source = "ocr+vlm"
	case fu.UsedVLM:
		res.Source = "vlm"
	default:
		res.Source = "ocr"
	}
	// raw_text: the verbatim OCR lines that won each field (+ the VLM's claim when it was used)
	var raws []string
	for _, f := range l2Fields {
		if g := ov.Field(f); g != nil && fu.Keys[f] == g.Value && !containsStr(raws, g.FromText) {
			raws = append(raws, g.FromText)
		}
	}
	if fu.UsedVLM && vr != nil {
		raws = append(raws, "VLM "+vr.Text)
	}
	res.RawText = nil
	if len(raws) > 0 {
		res.RawText = schema.Ptr(strings.Join(raws, " | "))
	}
	if composed == "" || (fu.Keys[FieldSize] == "" && fu.Keys[FieldLoadSpeed] == "" && fu.Keys[FieldDOT] == "") {
		res.Normalized = nil
	}
	res.Candidates = stageCandidates(ov, ocrOK, vr, fu)
	res.OK = fu.Keys[FieldSize] != "" || fu.Keys[FieldLoadSpeed] != "" || fu.Keys[FieldDOT] != ""
	res.Error = ""
	if !res.OK {
		res.Error = "no field read from the sidewall; enter it manually"
	}
	return res
}

// clearField nulls every output value of one field group.
func clearField(r *schema.TyreResult, f string) {
	switch f {
	case FieldSize:
		r.TyreClass, r.WidthMM, r.AspectPct, r.Construction, r.RimIn, r.ZR = nil, nil, nil, nil, nil, false
		r.Flags = []string{}
	case FieldLoadSpeed:
		r.LoadIndex, r.LoadIndexDual, r.LoadKG, r.LoadKGDual = nil, nil, nil, nil
		r.SpeedSymbol, r.SpeedKMH, r.SpeedOpenEnded = nil, nil, false
	case FieldDOT:
		r.DOTRaw, r.DOTWeek, r.DOTYear, r.ManufacturedOn, r.AgeYears, r.AgeMonths = nil, nil, nil, nil, nil, nil
	}
}

// stageCandidates: audit trail parsed by internal/l2eval. Stage candidates use text
// "size=<k>|ls=<k>|dot=<k>" ('-' = null) and variant "stage:<name>"; the best OCR texts follow.
func stageCandidates(ov *OCRVote, ocrOK bool, vr *vlmRead, fu fused) []schema.OCRCandidate {
	k := func(m map[string]string) string {
		g := func(f string) string {
			if m[f] == "" {
				return "-"
			}
			return m[f]
		}
		return fmt.Sprintf("size=%s|ls=%s|dot=%s", g(FieldSize), g(FieldLoadSpeed), g(FieldDOT))
	}
	out := []schema.OCRCandidate{{Text: k(fu.Keys), Score: round3(0.6*fu.Conf[FieldSize] + 0.2*fu.Conf[FieldLoadSpeed] + 0.2*fu.Conf[FieldDOT]), Variant: "stage:final"}}
	if vr != nil {
		out = append(out, schema.OCRCandidate{Text: vr.Text, Variant: "stage:vlm_raw", Image: vr.Model})
		out = append(out, schema.OCRCandidate{Text: k(vr.Keys), Variant: "stage:vlm_valid"})
	}
	if ocrOK {
		m := map[string]string{}
		for _, f := range l2Fields {
			m[f] = keyOf(ov.Field(f))
		}
		out = append(out, schema.OCRCandidate{Text: k(m), Score: round3(0.6*ov.Conf(FieldSize) + 0.2*ov.Conf(FieldLoadSpeed) + 0.2*ov.Conf(FieldDOT)), Variant: "stage:ocr_vote"})
		out = append(out, ov.Top...)
	}
	return out
}

func imgName(im media.Image) string {
	if im.Name != "" {
		return im.Name
	}
	return filepath.Base(im.Path)
}

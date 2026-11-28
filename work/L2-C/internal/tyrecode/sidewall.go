package tyrecode

// L2 option C: VLM-first with local OCR cross-check.
//
//	photos ──▶ worker /ocr/sidewall (RapidOCR, CPU) ──▶ OCR lines + boxes ──▶ grammar vote (ocrVote)
//	   │                                                     │ boxes
//	   └──▶ full view + zoom crops (Go, stdlib image) ◀───────┘
//	           └──▶ vlm.Provider (Claude | local Qwen-VL | replay) — strict JSON, null-not-guess
//	                  └──▶ validateVLM (legibility gate + L1 grammar + validators)
//	                         └──▶ fuse(OCR, VLM) per field: agree / supported / vlm_only / disagree / ocr_only
//	                                └──▶ rodi.tyre.v1 (level 2, source ocr|ocr+vlm|vlm, fields_confidence)
//
// Offline (no RODI_USE_CLOUD, no local VLM) the VLM step is skipped and the
// OCR vote is the answer: source "ocr".

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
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

// OCRClient is the slice of infer.Client L2 needs (mockable).
type OCRClient interface {
	OCRSidewall(ctx context.Context, images []media.Image) (*infer.OCRResponse, error)
}

// SidewallConfig: env RODI_L2_* (see SidewallConfigFromEnv).
type SidewallConfig struct {
	// VLMMode: "always" (option C default: VLM-first), "fallback" (only when
	// the OCR vote is weak), "off".
	VLMMode string
	// OnDisagree: VLM and OCR both read a valid but different value and OCR
	// never saw the VLM's string: "vlm" (default, low confidence), "ocr", "null".
	OnDisagree string
	// RequireSupport: fields whose VLM value is dropped unless OCR saw the
	// same characters somewhere (e.g. "load_speed" if the venue measurement
	// shows the model invents service descriptions). Default none.
	RequireSupport map[string]bool
	MaxImages      int     // images per VLM request (full views + crops), default 6
	FallbackConf   float64 // "fallback" mode: call VLM if OCR size conf < this, default 0.8
}

func SidewallConfigFromEnv() SidewallConfig {
	c := SidewallConfig{VLMMode: "always", OnDisagree: "vlm", RequireSupport: map[string]bool{}, MaxImages: 6, FallbackConf: 0.8}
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
	return c
}

type sidewallReader struct {
	ocr     OCRClient
	vlm     vlm.Provider
	sc      Scorer
	cfg     SidewallConfig
	initErr string
}

// NewSidewallReader returns the L2 implementation. The VLM provider comes from
// the environment (vlm.ConfigFromEnv); nothing configured => OCR only.
func NewSidewallReader(workerURL string, dec Decoder) SidewallReader {
	p, err := vlm.New(vlm.ConfigFromEnv())
	r := NewSidewallReaderWith(infer.New(workerURL), p, dec, SidewallConfigFromEnv()).(*sidewallReader)
	if err != nil {
		r.initErr = err.Error()
		fmt.Fprintln(os.Stderr, "L2: VLM disabled:", err)
	}
	return r
}

// NewSidewallReaderWith is the injectable constructor (tests, API wiring).
// ocr and p may be nil.
func NewSidewallReaderWith(ocr OCRClient, p vlm.Provider, dec Decoder, cfg SidewallConfig) SidewallReader {
	if cfg.MaxImages <= 0 {
		cfg.MaxImages = 6
	}
	if cfg.RequireSupport == nil {
		cfg.RequireSupport = map[string]bool{}
	}
	if cfg.VLMMode == "" {
		cfg.VLMMode = "always"
	}
	return &sidewallReader{ocr: ocr, vlm: p, sc: scorerFor(dec), cfg: cfg}
}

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

// Confidence per outcome. Amber in the UI below 0.7.
var outcomeConf = map[string]float64{
	OutAgree: 0.95, OutSupported: 0.85, OutUnchecked: 0.65, OutVLMOnly: 0.6, OutDisagree: 0.4,
}

func (r *sidewallReader) Read(ctx context.Context, element string, images []media.Image, ref time.Time) (*schema.TyreResult, error) {
	res := schema.NewTyreResult(2, element, "ocr")
	for _, im := range images {
		res.Images = append(res.Images, imgName(im))
	}
	if len(images) == 0 {
		res.Fail(errors.New("no images"))
		return res, nil
	}
	if r.initErr != "" {
		res.Warnings = append(res.Warnings, "VLM_CONFIG_ERROR")
	}

	// 1. Local OCR (cross-check + offline path).
	var ocrResp *infer.OCRResponse
	var ov ocrVote
	ocrOK := false
	if r.ocr != nil {
		resp, err := r.ocr.OCRSidewall(ctx, images)
		if err != nil {
			res.Warnings = append(res.Warnings, "OCR_UNAVAILABLE")
			fmt.Fprintf(os.Stderr, "L2 %s: ocr: %v\n", element, err)
		} else {
			ocrResp, ocrOK = resp, true
			ov = voteOCR(resp.Lines, r.sc, ref)
			res.Warnings = append(res.Warnings, resp.Warnings...)
		}
	}

	// 2. VLM.
	var vr *vlmRead
	if r.vlm != nil && r.wantVLM(ocrOK, ov) {
		read, err := r.askVLM(ctx, images, ocrResp, ref)
		if err != nil {
			res.Warnings = append(res.Warnings, "VLM_FAILED")
			fmt.Fprintf(os.Stderr, "L2 %s: vlm: %v\n", element, err)
		} else {
			vr = read
		}
	}

	// 3. Fuse.
	fu := fuse(ov, ocrOK, vr, r.cfg)
	fillResult(res, fu.F, ref)
	for _, w := range fu.Warnings {
		res.Warnings = appendUniq(res.Warnings, w)
	}
	if fu.F.DOT == nil {
		res.Warnings = appendUniq(res.Warnings, "NO_DOT")
	}
	res.FieldsConfidence = map[string]float64{"size": round2(fu.Conf["size"]), "load_speed": round2(fu.Conf["load_speed"]), "dot": round2(fu.Conf["dot"])}
	res.Confidence = schema.Ptr(round2(0.5*fu.Conf["size"] + 0.25*fu.Conf["load_speed"] + 0.25*fu.Conf["dot"]))
	switch {
	case fu.UsedVLM && ocrOK:
		res.Source = "ocr+vlm"
	case fu.UsedVLM:
		res.Source = "vlm"
	default:
		res.Source = "ocr"
	}
	if c := canonical(fu.F); c != "" {
		res.RawText, res.Normalized = schema.Ptr(c), schema.Ptr(c)
	}
	res.Candidates = candidates(ov, ocrOK, vr, fu)
	if fu.F.Size == nil && fu.F.LS == nil && fu.F.DOT == nil {
		msg := "no field readable"
		if !ocrOK && vr == nil {
			msg = "no reader available (OCR worker down and no VLM)"
		}
		res.Fail(errors.New(msg))
		return res, nil
	}
	res.OK = true
	return res, nil
}

func (r *sidewallReader) wantVLM(ocrOK bool, ov ocrVote) bool {
	switch r.cfg.VLMMode {
	case "off":
		return false
	case "fallback":
		return !ocrOK || ov.Size == nil || ov.SizeConf < r.cfg.FallbackConf || ov.DOT == nil
	default:
		return true
	}
}

// ---------- OCR vote ----------

type pick struct {
	key  string
	w    float64
	maxS float64
	n    int
	line *infer.OCRLine
	size *sizeVal
	ls   *lsVal
	dot  *dotVal
}

type ocrVote struct {
	Size              *sizeVal
	LS                *lsVal
	DOT               *dotVal
	SizeConf, LSConf  float64
	DOTConf           float64
	SizeLine, DOTLine *infer.OCRLine
	Flags             []string
	Texts             []string // normalised line texts, for support checks
	Top               []infer.OCRLine
}

func voteOCR(lines []infer.OCRLine, sc Scorer, ref time.Time) ocrVote {
	var v ocrVote
	maps := map[string]map[string]*pick{"size": {}, "ls": {}, "dot": {}}
	add := func(field, key string, s float64, ln *infer.OCRLine, f fields) {
		p := maps[field][key]
		if p == nil {
			p = &pick{key: key, size: f.Size, ls: f.LS, dot: f.DOT}
			maps[field][key] = p
		}
		p.w += s
		p.n++
		if s > p.maxS {
			p.maxS = s
			if ln != nil {
				p.line = ln
			}
		}
		if p.line == nil {
			p.line = ln
		}
	}
	consider := func(text string, s float64, ln *infer.OCRLine) {
		res, _ := sc.Score(text, ref)
		f := fieldsFromResult(res, ref)
		if f.Size == nil && f.DOT == nil && f.LS == nil { // L1 Scorer may need more context
			f = parseFields(text, ref)
		}
		if f.Size != nil {
			add("size", f.Size.Key(), s, ln, f)
		}
		if f.LS != nil && (f.Size != nil || ln != nil) {
			add("ls", f.LS.Key(), s*0.9, ln, f)
		}
		if f.DOT != nil {
			w := s
			if !f.DOTAnchored {
				w *= 0.6
			}
			add("dot", f.DOT.Key(), w, ln, f)
		}
		for _, fl := range f.Flags {
			v.Flags = appendUniq(v.Flags, fl)
		}
	}
	groups := map[string][]int{}
	for i := range lines {
		ln := &lines[i]
		v.Texts = append(v.Texts, NormField(ln.Text))
		consider(ln.Text, ln.Score, ln)
		groups[ln.Image+"\x00"+ln.Variant] = append(groups[ln.Image+"\x00"+ln.Variant], i)
	}
	// Reading-order concatenation per (image, variant): size and load/speed
	// are often split into two detections.
	for _, idx := range groups {
		if len(idx) < 2 {
			continue
		}
		sort.Slice(idx, func(a, b int) bool { return boxY(lines[idx[a]].Box) < boxY(lines[idx[b]].Box) })
		var sb strings.Builder
		mean := 0.0
		for _, i := range idx {
			sb.WriteString(lines[i].Text)
			sb.WriteByte(' ')
			mean += lines[i].Score
		}
		consider(sb.String(), 0.8*mean/float64(len(idx)), nil)
	}
	best := func(field string) (*pick, float64) {
		var b *pick
		tot := 0.0
		for _, p := range maps[field] {
			tot += p.w
			if b == nil || p.w > b.w || (p.w == b.w && p.key < b.key) {
				b = p
			}
		}
		if b == nil {
			return nil, 0
		}
		support := math.Min(1, 0.7+0.15*float64(b.n-1))
		return b, math.Min(1, b.maxS*(b.w/tot)*support)
	}
	if p, c := best("size"); p != nil {
		v.Size, v.SizeConf, v.SizeLine = p.size, c, p.line
	}
	if p, c := best("ls"); p != nil {
		v.LS, v.LSConf = p.ls, c
	}
	if p, c := best("dot"); p != nil {
		v.DOT, v.DOTConf, v.DOTLine = p.dot, c, p.line
	}
	top := append([]infer.OCRLine(nil), lines...)
	sort.SliceStable(top, func(a, b int) bool { return top[a].Score > top[b].Score })
	if len(top) > 8 {
		top = top[:8]
	}
	v.Top = top
	return v
}

func boxY(b [][]float64) float64 {
	if len(b) == 0 {
		return 0
	}
	y := 0.0
	for _, p := range b {
		if len(p) > 1 {
			y += p[1]
		}
	}
	return y / float64(len(b))
}

// ---------- VLM call ----------

func (r *sidewallReader) askVLM(ctx context.Context, images []media.Image, ocr *infer.OCRResponse, ref time.Time) (*vlmRead, error) {
	req, err := buildVLMRequest(images, ocr, r.cfg.MaxImages)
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
	vr := validateVLM(a, r.sc, ref)
	vr.Model = r.vlm.Name() + ":" + firstNonEmpty(resp.Model, r.vlm.Model())
	return &vr, nil
}

func imgName(im media.Image) string {
	if im.Name != "" {
		return im.Name
	}
	return filepath.Base(im.Path)
}

// buildVLMRequest: per photo, one full view (≤1568 px) and up to two zoom
// crops – around the OCR boxes of the size and DOT lines when the worker
// found them, otherwise two overlapping halves of the central band (where
// our capture guide puts the text).
func buildVLMRequest(images []media.Image, ocr *infer.OCRResponse, maxImages int) (vlm.Request, error) {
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
		for _, c := range cropsFor(im, img.Bounds().Dx(), img.Bounds().Dy(), ocr) {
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

func cropsFor(im media.Image, w, h int, ocr *infer.OCRResponse) []crop {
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
		for _, ln := range ocr.Lines {
			if ln.Image != name || len(ln.Box) == 0 {
				continue
			}
			f := parseFields(ln.Text, time.Time{})
			if f.Size != nil || f.LS != nil {
				grow(&size, ln.Box)
			}
			if f.DOT != nil || strings.Contains(strings.ToUpper(ln.Text), "DOT") {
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

type fused struct {
	F        fields
	Conf     map[string]float64
	Outcome  map[string]string
	Warnings []string
	UsedVLM  bool
}

func fuse(ov ocrVote, ocrOK bool, vr *vlmRead, cfg SidewallConfig) fused {
	fu := fused{Conf: map[string]float64{}, Outcome: map[string]string{}}
	var vf fields
	if vr != nil {
		vf = vr.F
		fu.Warnings = append(fu.Warnings, vr.F.Warnings...)
	}
	type fieldIO struct {
		name       string
		vKey, oKey string
		oConf      float64
	}
	key := func(k interface{ Key() string }, isNil bool) string {
		if isNil {
			return ""
		}
		return k.Key()
	}
	ios := []fieldIO{
		{name: "size", vKey: key(vf.Size, vf.Size == nil), oKey: key(ov.Size, ov.Size == nil), oConf: ov.SizeConf},
		{name: "load_speed", vKey: key(vf.LS, vf.LS == nil), oKey: key(ov.LS, ov.LS == nil), oConf: ov.LSConf},
		{name: "dot", vKey: key(vf.DOT, vf.DOT == nil), oKey: key(ov.DOT, ov.DOT == nil), oConf: ov.DOTConf},
	}
	choose := map[string]string{} // field -> "vlm" | "ocr" | ""
	for _, io := range ios {
		var out, from string
		var conf float64
		switch {
		case io.vKey == "" && io.oKey == "":
			out = OutNone
		case io.vKey == "":
			out, from, conf = OutOCROnly, "ocr", math.Min(io.oConf, 0.75)
		case !ocrOK:
			out, from = OutUnchecked, "vlm"
		case io.vKey == io.oKey:
			out, from = OutAgree, "vlm"
		case supported(io.vKey, ov.Texts):
			out, from = OutSupported, "vlm"
		case io.oKey == "":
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
		if from == "vlm" && cfg.RequireSupport[io.name] && out != OutAgree && out != OutSupported {
			fu.Warnings = append(fu.Warnings, "L2_"+strings.ToUpper(io.name)+"_DROPPED_UNSUPPORTED")
			from = ""
			if io.oKey != "" && out == OutDisagree {
				from = "ocr"
			}
		}
		if from == "vlm" && conf == 0 {
			conf = outcomeConf[out]
		}
		if from == "ocr" && conf == 0 {
			conf = math.Min(io.oConf, outcomeConf[OutDisagree])
		}
		if from == "" {
			conf = 0
		}
		fu.Outcome[io.name], fu.Conf[io.name] = out, conf
		choose[io.name] = from
		if out != OutNone {
			fu.Warnings = append(fu.Warnings, "L2_"+strings.ToUpper(io.name)+"_"+out)
		}
	}
	pickF := func(field string) (string, bool) { return choose[field], choose[field] == "vlm" }
	if from, v := pickF("size"); from != "" {
		if v {
			fu.F.Size = vf.Size
		} else {
			fu.F.Size = ov.Size
		}
		fu.UsedVLM = fu.UsedVLM || v
	}
	if from, v := pickF("load_speed"); from != "" {
		if v {
			fu.F.LS = vf.LS
		} else {
			fu.F.LS = ov.LS
		}
		fu.UsedVLM = fu.UsedVLM || v
	}
	if from, v := pickF("dot"); from != "" {
		if v {
			fu.F.DOT = vf.DOT
		} else {
			fu.F.DOT = ov.DOT
		}
		fu.UsedVLM = fu.UsedVLM || v
	}
	fu.F.Flags = append(fu.F.Flags, ov.Flags...)
	for _, fl := range vf.Flags {
		fu.F.Flags = appendUniq(fu.F.Flags, fl)
	}
	if fu.F.Size == nil {
		fu.F.Flags = nil
	}
	return fu
}

// supported: does any OCR line contain the VLM key, allowing the classic
// rubber-OCR confusions (O/0, I/1, S/5, B/8, Z/2, G/6) and, for keys of 7+
// characters (sizes), one more substituted character. Slashes are ignored.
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

// ---------- candidates (audit trail; parsed by the L2 evaluator) ----------

// Stage candidates use text "size=<k>|ls=<k>|dot=<k>" ('-' = null) and
// variant "stage:<name>". Plain OCR lines follow, best first.
func candidates(ov ocrVote, ocrOK bool, vr *vlmRead, fu fused) []schema.OCRCandidate {
	k := func(f fields) string {
		s, l, d := "-", "-", "-"
		if f.Size != nil {
			s = f.Size.Key()
		}
		if f.LS != nil {
			l = f.LS.Key()
		}
		if f.DOT != nil {
			d = f.DOT.Key()
		}
		return fmt.Sprintf("size=%s|ls=%s|dot=%s", s, l, d)
	}
	var out []schema.OCRCandidate
	out = append(out, schema.OCRCandidate{Text: k(fu.F), Score: round2(0.5*fu.Conf["size"] + 0.25*fu.Conf["load_speed"] + 0.25*fu.Conf["dot"]), Variant: "stage:final"})
	if vr != nil {
		out = append(out, schema.OCRCandidate{Text: vr.Text, Variant: "stage:vlm_raw", Image: vr.Model})
		out = append(out, schema.OCRCandidate{Text: k(vr.F), Variant: "stage:vlm_valid"})
	}
	if ocrOK {
		out = append(out, schema.OCRCandidate{Text: k(fields{Size: ov.Size, LS: ov.LS, DOT: ov.DOT}), Score: round2(ov.SizeConf), Variant: "stage:ocr_vote"})
		for _, ln := range ov.Top {
			out = append(out, schema.OCRCandidate{Text: ln.Text, Score: round2(ln.Score), Variant: ln.Variant, Image: ln.Image})
		}
	}
	return out
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

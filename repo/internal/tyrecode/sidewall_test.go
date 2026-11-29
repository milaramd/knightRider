package tyrecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/vlm"
)

var l2ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

// ---------- grammar gate (L1 parser + FieldKey) ----------

func TestFieldKeyGateOnOCRNoise(t *testing.T) {
	p := Parser{}
	cases := map[string]string{ // input -> size|ls|dot ('-' = null)
		"205/55 R16 91V DOT XXXX XXXX 3423": "205/55R16|91V|3423",
		"2O5/55RI6 9IV":                     "205/55R16|91V|-",
		"205/55R1691V":                      "205/55R16|91V|-",
		"225/45 ZR17 94W XL":                "225/45ZR17|94W|-",
		"235/40 ZR18 (95Y)":                 "235/40ZR18|95Y|-",
		"215/65 R16C 109/107R":              "215/65R16C|109/107R|-",
		"205 / 55 R 16 91 V":                "205/55R16|91V|-",
		"D0T EX2T 9RK 4521":                 "-|-|4521",
		"DOT 5323":                          "-|-|-",   // week 53 invalid in 2023
		"DOT 3427":                          "-|-|-",   // in the future at the ref date
		"207/55 R16 91V":                    "-|91V|-", // width not ETRTO: no size vote
		"205/55 R16 91X":                    "205/55R16|-|-",
		"MICHELIN PRIMACY 4":                "-|-|-",
		"TUBELESS":                          "-|-|-",
	}
	for in, want := range cases {
		res, _ := p.Score(in, l2ref)
		k := func(f string) string {
			if v := FieldKey(res, f); v != "" {
				return v
			}
			return "-"
		}
		if got := k(FieldSize) + "|" + k(FieldLoadSpeed) + "|" + k(FieldDOT); got != want {
			t.Errorf("%q -> %s want %s", in, got, want)
		}
	}
}

// ---------- OCR vote ----------

func L(text string, score float64, variant, img string) infer.OCRLine {
	return infer.OCRLine{Text: text, Score: score, Variant: variant, Image: img}
}

func TestVoteOCRCloseUps(t *testing.T) {
	ctx := context.Background()
	lines := []infer.OCRLine{
		// size photo: three variants agree, one misreads, plus a distractor
		L("205/55 R16 91V", 0.9, "flat@0+row", "size.jpg"),
		L("205/55R16 91V", 0.8, "inv@4+row", "size.jpg"),
		L("205/56 R16 91V", 0.7, "emboss@0+row", "size.jpg"), // 56: no size vote, 91V still counts
		L("205/65 R16 9IV", 0.6, "tophat@-4+row", "size.jpg"),
		L("TUBELESS", 0.95, "flat@0", "size.jpg"),
		// DOT photo: date in its own oval + one full line misread
		L("3423", 0.9, "flat@0", "dot.jpg"),
		L("3423", 0.85, "inv@0", "dot.jpg"),
		L("DOT EX2N 4C3T 3428", 0.5, "emboss@4+row", "dot.jpg"),
	}
	v := VoteOCR(lines, l2ref, DefaultVoteOptions())
	if keyOf(v.Size) != "205/55R16" || keyOf(v.LoadSpeed) != "91V" || keyOf(v.DOT) != "3423" {
		t.Fatalf("vote %+v %+v %+v", v.Size, v.LoadSpeed, v.DOT)
	}
	res := ResultFromVote(ctx, "t1", v, NewDecoder(), l2ref)
	if !res.OK || *res.WidthMM != 205 || *res.LoadKG != 615 || *res.SpeedKMH != 240 || *res.DOTYear != 2023 || *res.AgeYears != 3 || *res.ManufacturedOn != "2023-08-21" {
		t.Fatalf("decoded wrong: %+v", res)
	}
	if res.FieldsConfidence["size"] < 0.45 || res.FieldsConfidence["load_speed"] < 0.9 || res.FieldsConfidence["dot"] < 0.5 {
		t.Errorf("fields_confidence %+v", res.FieldsConfidence)
	}
	if res.Level != 2 || res.Source != "ocr" || res.Candidates[0].Variant != "stage:final" {
		t.Errorf("envelope: level=%d source=%s cands=%v", res.Level, res.Source, res.Candidates)
	}
	if res.RawText == nil || !strings.Contains(*res.RawText, "205/55") {
		t.Errorf("raw_text %v", res.RawText)
	}
	if b, _ := json.Marshal(ResultFromVote(ctx, "t0", VoteOCR([]infer.OCRLine{L("205/55R16 91V DOT 3423", 0.9, "flat@0", "a.jpg"), L("205/55R16 91V DOT 3423", 0.9, "inv@0", "a.jpg"), L("205/55R16 91V DOT 3423", 0.9, "gray@0", "a.jpg")}, l2ref, DefaultVoteOptions()), NewDecoder(), l2ref)); strings.Contains(string(b), `"warnings":null`) || strings.Contains(string(b), `"flags":null`) {
		t.Errorf("arrays must serialise as [] not null: %s", b)
	}
	// a garbled rim glued to the service description: the trailing group still votes (half weight)
	v = VoteOCR([]infer.OCRLine{L("175/40R20", 0.9, "flat@0", "a.jpg"), L("20.98T", 0.9, "flat@0#t2", "a.jpg"), L("5R2098T", 0.8, "emboss@4", "a.jpg")}, l2ref, DefaultVoteOptions())
	if keyOf(v.LoadSpeed) != "98T" {
		t.Errorf("tail service %+v", v.LoadSpeed)
	}

	// curved DOT line: only right-hand tiles carry the date, another variant saw "DOT"
	v = VoteOCR([]infer.OCRLine{
		L("DOTT8H7", 0.9, "flat@0#t0", "dot.jpg"),
		L("8HAK3417", 0.9, "flat@0#t2", "dot.jpg"),
		L("8HAK 3417", 0.9, "inv@0#t2", "dot.jpg"),
		L("2023", 0.9, "flat@0", "size.jpg"), // bare 4 digits elsewhere: half weight
	}, l2ref, DefaultVoteOptions())
	if keyOf(v.DOT) != "3417" {
		t.Errorf("tile DOT vote: %+v", v.DOT)
	}

	// nothing readable: ok=false, every value null, the warnings say why
	res = ResultFromVote(ctx, "t2", VoteOCR([]infer.OCRLine{L("RADIAL", 0.9, "flat@0", "a.jpg")}, l2ref, DefaultVoteOptions()), NewDecoder(), l2ref)
	if res.OK || res.WidthMM != nil || res.DOTYear != nil || res.LoadIndex != nil || !slices.Contains(res.Warnings, "SIZE_UNREAD") || *res.Confidence != 0 {
		t.Errorf("empty vote: %+v", res)
	}

	// one weak view: value kept, amber
	res = ResultFromVote(ctx, "t3", VoteOCR([]infer.OCRLine{L("195/65 R15", 0.6, "flat@0", "a.jpg")}, l2ref, DefaultVoteOptions()), NewDecoder(), l2ref)
	if !res.OK || res.WidthMM == nil || !slices.Contains(res.Warnings, "LOW_CONFIDENCE_SIZE") {
		t.Errorf("weak vote should be amber: %+v", res.Warnings)
	}
}

func TestVoteOCRUnwrapJoinsAndGroups(t *testing.T) {
	// option B's strip: size and service split into two detections, read in strip order;
	// a second strip variant agrees; the direct pass on the curved text misreads.
	lines := []infer.OCRLine{
		L("205/55R16", 0.95, "unwrap:flat:out", "a.jpg"),
		L("91V", 0.9, "unwrap:flat:out", "a.jpg"),
		L("DOT AB1C DE2F 3423", 0.8, "unwrap:flat:out", "a.jpg"),
		L("205/55R16 91V", 0.9, "unwrap:inv:out", "a.jpg"),
		L("205/65R16", 0.4, "flat@0", "a.jpg"),
	}
	v := VoteOCR(lines, l2ref, DefaultVoteOptions())
	if keyOf(v.Size) != "205/55R16" || keyOf(v.LoadSpeed) != "91V" || keyOf(v.DOT) != "3423" {
		t.Fatalf("vote %+v %+v %+v", v.Size, v.LoadSpeed, v.DOT)
	}
	if v.LoadSpeed.Support != 1 { // flat+inv of one strip = one view; joins never add support
		t.Errorf("load/speed support %d want 1", v.LoadSpeed.Support)
	}
	if v.Size.Confidence >= LowConfidence { // a whole-wheel photo alone stays amber
		t.Errorf("size conf %v should be amber", v.Size.Confidence)
	}
	// without joins the flat strip's "91V" still votes (L1 decodes a bare service description)
	o := DefaultVoteOptions()
	o.MaxJoin = 1
	if v := VoteOCR(lines, l2ref, o); keyOf(v.LoadSpeed) != "91V" {
		t.Errorf("no-join vote %+v", v.LoadSpeed)
	}
	// the DOT date must not be taken from the service description or from a DOT that is not last
	v = VoteOCR([]infer.OCRLine{L("195/65R15 91H DOT XYZ1 2618", 0.9, "unwrap:flat:out", "a.jpg")}, l2ref, DefaultVoteOptions())
	if keyOf(v.DOT) != "2618" || keyOf(v.LoadSpeed) != "91H" {
		t.Errorf("dot %+v ls %+v", v.DOT, v.LoadSpeed)
	}
}

func TestVoteOCRSupportIgnoresRotation(t *testing.T) {
	// the same contrast kind at three angles is one view, not three
	v := VoteOCR([]infer.OCRLine{
		L("205/55R16 91V", 0.9, "gray@-4", "a.jpg"),
		L("205/55R16 91V", 0.9, "gray@0", "a.jpg"),
		L("205/55R16 91V", 0.9, "gray@4", "a.jpg"),
	}, l2ref, DefaultVoteOptions())
	if v.Size == nil || v.Size.Support != 1 || v.Size.Confidence >= LowConfidence {
		t.Errorf("one kind at 3 angles: %+v, want support 1 and amber", v.Size)
	}
	// tiles of one kind stay separate views; their rotation does not matter either
	if a, b := viewOf(lineGroup(L("x", 1, "inv@0#t2", "a.jpg"))), viewOf(lineGroup(L("x", 1, "inv@4#t2+row", "a.jpg"))); a != b || a != "a.jpg|inv#t2" {
		t.Errorf("tile views %q %q", a, b)
	}
	// 3 kinds read once (the 0°-only default) or at 3 angles give the same support and confidence
	var one, three []infer.OCRLine
	for _, k := range []string{"gray", "flat", "inv"} {
		one = append(one, L("205/55R16 91V", 0.9, k+"@0", "a.jpg"))
		for _, a := range []string{"-4", "0", "4"} {
			three = append(three, L("205/55R16 91V", 0.9, k+"@"+a, "a.jpg"))
		}
	}
	v1, v3 := VoteOCR(one, l2ref, DefaultVoteOptions()), VoteOCR(three, l2ref, DefaultVoteOptions())
	if v1.Size.Support != 3 || v3.Size.Support != 3 || v1.Size.Confidence != v3.Size.Confidence || v1.Size.Confidence < LowConfidence {
		t.Errorf("0° only %+v vs 3 angles %+v", v1.Size, v3.Size)
	}
}

func TestVoteOCROneKindRightTwoWrongKept(t *testing.T) {
	// review case for the 0°-only default: only gray reads the size, flat and inv each misread
	// it differently. The correct size must stay (amber), not drop to null.
	lines := []infer.OCRLine{
		L("205/55R16", 0.9, "gray@0", "a.jpg"),
		L("205/65R16", 0.8, "flat@0", "a.jpg"),
		L("215/55R16", 0.8, "inv@0", "a.jpg"),
	}
	v := VoteOCR(lines, l2ref, DefaultVoteOptions())
	if keyOf(v.Size) != "205/55R16" || len(v.Dropped) != 0 {
		t.Fatalf("size %+v dropped %v", v.Size, v.Dropped)
	}
	if v.Size.Confidence >= LowConfidence {
		t.Errorf("one view against two should be amber: %v", v.Size.Confidence)
	}
	res := ResultFromVote(context.Background(), "t", v, NewDecoder(), l2ref)
	if res.WidthMM == nil || *res.WidthMM != 205 || !slices.Contains(res.Warnings, "LOW_CONFIDENCE_SIZE") ||
		slices.Contains(res.Warnings, "SIZE_UNREAD") || slices.Contains(res.Warnings, "L2_TOO_UNCERTAIN_DROPPED") {
		t.Errorf("result %v %v", res.WidthMM, res.Warnings)
	}
}

func TestVoteOCRConfidenceFloorAndRepairs(t *testing.T) {
	// a lone weak read among disagreeing ones stays below MinConf and is not emitted
	lines := []infer.OCRLine{
		L("205/55R16", 0.3, "flat@0", "a.jpg"),
		L("215/55R16", 0.3, "inv@0", "a.jpg"),
		L("225/55R16", 0.3, "gray@0", "a.jpg"),
		L("235/55R16", 0.3, "tophat@0", "a.jpg"),
	}
	v := VoteOCR(lines, l2ref, DefaultVoteOptions())
	if v.Size != nil || len(v.Dropped) != 1 {
		t.Errorf("4-way split should be dropped: %+v %v", v.Size, v.Dropped)
	}
	// RODI_L2_REPAIR=1 path: L1 Candidates proposes repairs for an incomplete literal parse
	o := DefaultVoteOptions()
	o.Repair = true
	v = VoteOCR([]infer.OCRLine{L("205/55 R16 9lV", 0.9, "flat@0", "a.jpg"), L("205/55 R16 9lV", 0.9, "inv@0", "a.jpg"), L("205/55 R16 9lV", 0.9, "gray@0", "a.jpg")}, l2ref, o)
	if keyOf(v.Size) != "205/55R16" || keyOf(v.LoadSpeed) != "91V" {
		t.Errorf("repair vote %+v %+v", v.Size, v.LoadSpeed)
	}
}

// ---------- reader with fake OCR + mocked VLM (option C fixtures) ----------

type fakeOCR struct {
	lines []infer.OCRLine
	err   error
}

func (f fakeOCR) OCRSidewall(ctx context.Context, images []media.Image) (*infer.OCRResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &infer.OCRResponse{Lines: f.lines, Warnings: []string{}}, nil
}

type mockCase struct {
	ID       string           `json:"id"`
	OCRLines *[]infer.OCRLine `json:"ocr_lines"`
	VLM      *struct {
		StopReason string          `json:"stop_reason"`
		Answer     json.RawMessage `json:"answer"`
	} `json:"vlm"`
	Cfg *struct {
		RequireSupport []string `json:"require_support"`
		OnDisagree     string   `json:"on_disagree"`
	} `json:"cfg"`
	Expect struct {
		OK              *bool              `json:"ok"`
		Source          string             `json:"source"`
		Size            *string            `json:"size"`
		LS              *string            `json:"ls"`
		DOT             *string            `json:"dot"`
		Flags           []string           `json:"flags"`
		Outcomes        map[string]string  `json:"outcomes"`
		Conf            map[string]float64 `json:"conf"`
		WarningsInclude []string           `json:"warnings_include"`
	} `json:"expect"`
}

func testImage(t *testing.T) media.Image {
	p := filepath.Join(t.TempDir(), "a.png")
	img := image.NewGray(image.Rect(0, 0, 200, 100))
	for i := range img.Pix {
		img.Pix[i] = 35
	}
	for x := 40; x < 160; x++ {
		img.Set(x, 40, color.Gray{Y: 90})
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return media.Image{Path: p, Name: "a.png"}
}

// anthropicMock serves a Messages API response whose text block is answer.
func anthropicMock(t *testing.T, stop string, answer json.RawMessage, seen *map[string]any, calls *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			atomic.AddInt32(calls, 1)
		}
		b, _ := io.ReadAll(r.Body)
		if seen != nil {
			_ = json.Unmarshal(b, seen)
		}
		txt, _ := json.Marshal(string(answer))
		if answer == nil {
			txt = []byte(`""`)
		}
		fmt.Fprintf(w, `{"id":"msg_x","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":%s}],"stop_reason":%q,"usage":{"input_tokens":3000,"output_tokens":120}}`, txt, stop)
	}))
}

func resultKey(res *schema.TyreResult, f string) string {
	if k := FieldKey(res, f); k != "" {
		return k
	}
	return "<nil>"
}

func keyOrNil(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestSidewallMockCases(t *testing.T) {
	b, err := os.ReadFile("../../testdata/l2/vlm-mock-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		RefDate string            `json:"ref_date"`
		Cases   []json.RawMessage `json:"cases"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	ref, _ := time.Parse("2006-01-02", doc.RefDate)
	img := testImage(t)
	for _, rawCase := range doc.Cases {
		var c mockCase
		if err := json.Unmarshal(rawCase, &c); err != nil {
			t.Fatal(err)
		}
		var exp map[string]json.RawMessage
		var wrap struct {
			Expect map[string]json.RawMessage `json:"expect"`
		}
		_ = json.Unmarshal(rawCase, &wrap)
		exp = wrap.Expect
		t.Run(c.ID, func(t *testing.T) {
			var ocr OCRClient = fakeOCR{err: errors.New("connection refused")}
			if c.OCRLines != nil {
				ocr = fakeOCR{lines: *c.OCRLines}
			}
			var p vlm.Provider
			if c.VLM != nil {
				srv := anthropicMock(t, c.VLM.StopReason, c.VLM.Answer, nil, nil)
				defer srv.Close()
				p = &vlm.Anthropic{BaseURL: srv.URL, APIKey: "test"}
			}
			cfg := SidewallConfig{VLMMode: "always", OnDisagree: "vlm"}
			if c.Cfg != nil {
				cfg.OnDisagree = c.Cfg.OnDisagree
				cfg.RequireSupport = map[string]bool{}
				for _, f := range c.Cfg.RequireSupport {
					cfg.RequireSupport[f] = true
				}
			}
			res, err := NewSidewallReaderWith(ocr, p, NewDecoder(), cfg).Read(context.Background(), c.ID, []media.Image{img}, ref)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.MarshalIndent(res, "", " ")
			e := c.Expect
			if e.OK != nil && res.OK != *e.OK {
				t.Errorf("ok=%v want %v (%s)", res.OK, *e.OK, res.Error)
			}
			if e.Source != "" && res.Source != e.Source {
				t.Errorf("source %s want %s", res.Source, e.Source)
			}
			check := func(name, got string, want *string) {
				if _, present := exp[name]; present && got != keyOrNil(want) {
					t.Errorf("%s=%s want %s", name, got, keyOrNil(want))
				}
			}
			check("size", resultKey(res, FieldSize), e.Size)
			check("ls", resultKey(res, FieldLoadSpeed), e.LS)
			check("dot", resultKey(res, FieldDOT), e.DOT)
			if e.Flags != nil && !slices.Equal(res.Flags, e.Flags) {
				t.Errorf("flags %v want %v", res.Flags, e.Flags)
			}
			for f, o := range e.Outcomes {
				want := "L2_" + strings.ToUpper(f) + "_" + o
				if o == OutNone {
					for _, w := range res.Warnings {
						if strings.HasPrefix(w, "L2_"+strings.ToUpper(f)+"_") && !strings.Contains(w, "DROPPED") {
							t.Errorf("outcome %s: unexpected %s", f, w)
						}
					}
					continue
				}
				if !slices.Contains(res.Warnings, want) {
					t.Errorf("warnings %v missing %s", res.Warnings, want)
				}
			}
			for f, v := range e.Conf {
				if res.FieldsConfidence[f] != v {
					t.Errorf("conf[%s]=%v want %v", f, res.FieldsConfidence[f], v)
				}
			}
			for _, w := range e.WarningsInclude {
				if !slices.Contains(res.Warnings, w) {
					t.Errorf("warnings %v missing %s", res.Warnings, w)
				}
			}
			if t.Failed() {
				t.Logf("result: %s", raw)
			}
		})
	}
}

// The VLM is a gated FALLBACK by default: a strong OCR vote never calls it.
func TestVLMFallbackGate(t *testing.T) {
	ans := json.RawMessage(`{"legibility":{"size":"clear","load_speed":"clear","dot":"clear"},"size_text":"205/55 R16","load_speed_text":"91V","dot_text":"DOT 3423","dot_date_code":"3423","flags":[],"notes":null}`)
	var calls int32
	srv := anthropicMock(t, "end_turn", ans, nil, &calls)
	defer srv.Close()
	p := &vlm.Anthropic{BaseURL: srv.URL, APIKey: "k"}
	strong := []infer.OCRLine{}
	for _, v := range []string{"flat@0", "inv@0", "gray@0"} {
		strong = append(strong, L("205/55R16 91V", 0.9, v, "a.png"), L("DOT 3423", 0.9, v, "a.png"))
	}
	img := testImage(t)
	res, _ := NewSidewallReaderWith(fakeOCR{lines: strong}, p, NewDecoder(), SidewallConfig{}).Read(context.Background(), "s", []media.Image{img}, l2ref)
	if calls != 0 || res.Source != "ocr" || !res.OK {
		t.Fatalf("strong OCR must not call the VLM: calls=%d source=%s", calls, res.Source)
	}
	// size only, weak: the fallback is consulted; it agrees on the size, DOT/LS are VLM_ONLY (amber)
	weak := []infer.OCRLine{L("205/55R16", 0.5, "flat@0", "a.png")}
	res, _ = NewSidewallReaderWith(fakeOCR{lines: weak}, p, NewDecoder(), SidewallConfig{}).Read(context.Background(), "w", []media.Image{img}, l2ref)
	if calls != 1 || res.Source != "ocr+vlm" {
		t.Fatalf("weak OCR must call the VLM once: calls=%d source=%s", calls, res.Source)
	}
	if res.FieldsConfidence["size"] != 0.95 || res.FieldsConfidence["load_speed"] >= LowConfidence || res.FieldsConfidence["dot"] >= LowConfidence {
		t.Errorf("fused confidences %v", res.FieldsConfidence)
	}
	// no provider configured: OCR only, whatever the mode
	res, _ = NewSidewallReaderWith(fakeOCR{lines: weak}, nil, NewDecoder(), SidewallConfig{VLMMode: "always"}).Read(context.Background(), "o", []media.Image{img}, l2ref)
	if res.Source != "ocr" || calls != 1 {
		t.Errorf("no provider: source %s calls %d", res.Source, calls)
	}
}

func TestVLMRequestShape(t *testing.T) {
	var seen map[string]any
	ans := json.RawMessage(`{"legibility":{"size":"clear","load_speed":"clear","dot":"clear"},"size_text":"205/55 R16","load_speed_text":"91V","dot_text":"DOT 3423","dot_date_code":"3423","flags":[],"notes":null}`)
	srv := anthropicMock(t, "end_turn", ans, &seen, nil)
	defer srv.Close()
	ocr := fakeOCR{lines: []infer.OCRLine{
		{Text: "205/55R16 91V", Score: 0.8, Variant: "flat@0", Image: "a.png", Box: [][]float64{{40, 30}, {160, 30}, {160, 50}, {40, 50}}},
		{Text: "DOT 3423", Score: 0.8, Variant: "flat@0", Image: "a.png", Box: [][]float64{{30, 70}, {90, 70}, {90, 85}, {30, 85}}},
	}}
	r := NewSidewallReaderWith(ocr, &vlm.Anthropic{BaseURL: srv.URL, APIKey: "k"}, NewDecoder(), SidewallConfig{VLMMode: "always"})
	if _, err := r.Read(context.Background(), "x", []media.Image{testImage(t)}, l2ref); err != nil {
		t.Fatal(err)
	}
	content := seen["messages"].([]any)[0].(map[string]any)["content"].([]any)
	var nImg int
	var labels []string
	for _, c := range content {
		m := c.(map[string]any)
		if m["type"] == "image" {
			nImg++
		} else {
			labels = append(labels, m["text"].(string))
		}
	}
	if nImg != 3 { // full + size crop + DOT crop
		t.Fatalf("images %d want 3; labels %v", nImg, labels)
	}
	if !strings.Contains(labels[1], "size") || !strings.Contains(labels[2], "DOT") {
		t.Errorf("crop labels %v", labels)
	}
	if !strings.Contains(seen["system"].(string), "Return null instead of guessing") {
		t.Error("system prompt lost the null rule")
	}
	sch := seen["output_config"].(map[string]any)["format"].(map[string]any)["schema"].(map[string]any)
	if req := sch["required"].([]any); req[0] != "legibility" { // the model commits before values
		t.Errorf("required order %v", req)
	}
}

func TestValidateVLMLegibilityGate(t *testing.T) {
	var a vlmAnswer
	_ = json.Unmarshal([]byte(`{"legibility":{"size":"partly_readable","load_speed":"clear","dot":"clear"},"size_text":"205/55 R16","load_speed_text":"91V","dot_text":null,"dot_date_code":"3423","flags":["XL"],"notes":null}`), &a)
	r := validateVLM(a, Parser{}, l2ref)
	if r.Keys[FieldSize] != "" || r.Raw[FieldSize] != "205/55R16" {
		t.Error("partly_readable size must be dropped but recorded as the raw claim")
	}
	if r.Keys[FieldLoadSpeed] != "91V" || r.Keys[FieldDOT] != "3423" {
		t.Errorf("clear fields must survive: %v", r.Keys)
	}
	if len(r.Flags) != 0 {
		t.Error("flags without a clear size line must be dropped")
	}
	if !slices.Contains(r.Warnings, "VLM_SIZE_NOT_CLEAR") {
		t.Errorf("warnings %v", r.Warnings)
	}
	// grammar: an LI that is not in the table and a 3-digit DOT are rejected
	_ = json.Unmarshal([]byte(`{"legibility":{"size":"clear","load_speed":"clear","dot":"clear"},"size_text":"205/55 R16","load_speed_text":"191V","dot_text":"DOT 349","dot_date_code":"349","flags":[],"notes":null}`), &a)
	r = validateVLM(a, Parser{}, l2ref)
	if r.Keys[FieldLoadSpeed] != "" || r.Keys[FieldDOT] != "" || !slices.Contains(r.Warnings, "VLM_LOAD_SPEED_GRAMMAR") || !slices.Contains(r.Warnings, "VLM_DOT_GRAMMAR") {
		t.Errorf("grammar gate: %v %v", r.Keys, r.Warnings)
	}
}

func TestSupportedConfusions(t *testing.T) {
	texts := []string{NormField("2O5/55RI6 9IV"), NormField("D0T 3A23")}
	for key, want := range map[string]bool{"91V": true, "205/55R16": true, "205/55R17": true /*1 sub allowed on sizes*/, "195/65R15": false, "3423": false, "94V": false} {
		if got := supported(key, texts); got != want {
			t.Errorf("supported(%s)=%v want %v", key, got, want)
		}
	}
}

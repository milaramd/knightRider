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
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/vlm"
)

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
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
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
func anthropicMock(t *testing.T, stop string, answer json.RawMessage, seen *map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func keyOrNil(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func resultKeys(res *schema.TyreResult) (size, ls, dot string) {
	size, ls, dot = "<nil>", "<nil>", "<nil>"
	if res.WidthMM != nil {
		s := sizeVal{Width: *res.WidthMM, Aspect: *res.AspectPct, Rim: *res.RimIn, Constr: *res.Construction, ZR: res.ZR}
		if res.TyreClass != nil {
			s.Class = *res.TyreClass
		}
		size = s.Key()
	}
	if res.LoadIndex != nil {
		l := lsVal{LI: *res.LoadIndex, SS: *res.SpeedSymbol}
		if res.LoadIndexDual != nil {
			l.LIDual = *res.LoadIndexDual
		}
		ls = l.Key()
	}
	if res.DOTWeek != nil {
		dot = fmt.Sprintf("%02d%02d", *res.DOTWeek, *res.DOTYear%100)
	}
	return
}

func TestSidewallMockCases(t *testing.T) {
	b, err := os.ReadFile("../../testdata/l2/vlm-mock-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		RefDate string     `json:"ref_date"`
		Cases   []mockCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	ref, _ := time.Parse("2006-01-02", doc.RefDate)
	img := testImage(t)
	for _, c := range doc.Cases {
		t.Run(c.ID, func(t *testing.T) {
			var ocr OCRClient = fakeOCR{err: errors.New("connection refused")}
			if c.OCRLines != nil {
				ocr = fakeOCR{lines: *c.OCRLines}
			}
			var p vlm.Provider
			if c.VLM != nil {
				srv := anthropicMock(t, c.VLM.StopReason, c.VLM.Answer, nil)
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
			r := NewSidewallReaderWith(ocr, p, NewDecoder(), cfg)
			res, err := r.Read(context.Background(), c.ID, []media.Image{img}, ref)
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
			size, ls, dot := resultKeys(res)
			var exp map[string]json.RawMessage
			_ = json.Unmarshal(mustField(b, c.ID), &exp)
			check := func(name, got string, want *string) {
				if _, present := exp[name]; !present {
					return
				}
				if got != keyOrNil(want) {
					t.Errorf("%s=%s want %s", name, got, keyOrNil(want))
				}
			}
			check("size", size, e.Size)
			check("ls", ls, e.LS)
			check("dot", dot, e.DOT)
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

// mustField returns the raw "expect" object of case id (to tell "key absent"
// from "key: null").
func mustField(doc []byte, id string) []byte {
	var d struct {
		Cases []struct {
			ID     string          `json:"id"`
			Expect json.RawMessage `json:"expect"`
		} `json:"cases"`
	}
	_ = json.Unmarshal(doc, &d)
	for _, c := range d.Cases {
		if c.ID == id {
			return c.Expect
		}
	}
	return nil
}

func TestVLMRequestShape(t *testing.T) {
	var seen map[string]any
	ans := json.RawMessage(`{"legibility":{"size":"clear","load_speed":"clear","dot":"clear"},"size_text":"205/55 R16","load_speed_text":"91V","dot_text":"DOT 3423","dot_date_code":"3423","flags":[],"notes":null}`)
	srv := anthropicMock(t, "end_turn", ans, &seen)
	defer srv.Close()
	ocr := fakeOCR{lines: []infer.OCRLine{
		{Text: "205/55R16 91V", Score: 0.8, Variant: "clahe", Image: "a.png", Box: [][]float64{{40, 30}, {160, 30}, {160, 50}, {40, 50}}},
		{Text: "DOT 3423", Score: 0.8, Variant: "clahe", Image: "a.png", Box: [][]float64{{30, 70}, {90, 70}, {90, 85}, {30, 85}}},
	}}
	r := NewSidewallReaderWith(ocr, &vlm.Anthropic{BaseURL: srv.URL, APIKey: "k"}, NewDecoder(), SidewallConfig{})
	if _, err := r.Read(context.Background(), "x", []media.Image{testImage(t)}, time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)); err != nil {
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
	// schema property order: legibility must come first (model commits before values)
	sch := seen["output_config"].(map[string]any)["format"].(map[string]any)["schema"].(map[string]any)
	req := sch["required"].([]any)
	if req[0] != "legibility" {
		t.Errorf("required order %v", req)
	}
}

func TestParseFieldsOCRNoise(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	cases := map[string]string{ // input -> size|ls|dot
		"205/55 R16 91V DOT XXXX XXXX 3423": "205/55R16|91V|3423",
		"2O5/55RI6 9IV":                     "205/55R16|91V|-",
		"225/45 ZR17 94W XL":                "225/45ZR17|94W|-",
		"235/40 ZR18 (95Y)":                 "235/40ZR18|95Y|-",
		"215/65 R16C 109/107R":              "215/65R16C|109/107R|-",
		"205 / 55 R 16 91 V":                "205/55R16|91V|-",
		"D0T EX2T 9RK 4521":                 "-|-|4521",
		"3423":                              "-|-|3423",
		"5323":                              "-|-|-", // week 53 invalid in 2023
		"205/56R16 91V":                     "-|91V|-",
		"MICHELIN PRIMACY 4":                "-|-|-",
		"205/55R16 91V DOT 3427":            "205/55R16|91V|-", // future
	}
	for in, want := range cases {
		f := parseFields(in, ref)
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
		if got := s + "|" + l + "|" + d; got != want {
			t.Errorf("%q -> %s want %s", in, got, want)
		}
	}
}

func TestValidateVLMLegibilityGate(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	var a vlmAnswer
	_ = json.Unmarshal([]byte(`{"legibility":{"size":"partly_readable","load_speed":"clear","dot":"clear"},"size_text":"205/55 R16","load_speed_text":"91V","dot_text":null,"dot_date_code":"3423","flags":["XL"],"notes":null}`), &a)
	r := validateVLM(a, miniScorer{}, ref)
	if r.F.Size != nil || r.Raw.Size == nil {
		t.Error("partly_readable size must be dropped but recorded as raw claim")
	}
	if r.F.LS == nil || r.F.DOT == nil {
		t.Error("clear fields must survive")
	}
	if len(r.F.Flags) != 0 {
		t.Error("flags without a clear size line must be dropped")
	}
	if !slices.Contains(r.F.Warnings, "VLM_SIZE_NOT_CLEAR") {
		t.Errorf("warnings %v", r.F.Warnings)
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

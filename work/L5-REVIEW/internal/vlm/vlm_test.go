package vlm

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func testReq(t *testing.T) Request {
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	b, err := EncodeJPEG(img)
	if err != nil {
		t.Fatal(err)
	}
	return Request{
		System: "sys", Prompt: "read it", SchemaName: "x",
		Schema:    json.RawMessage(`{"type":"object","additionalProperties":false,"required":["a"],"properties":{"a":{"anyOf":[{"type":"string"},{"type":"null"}]}}}`),
		Images:    []Image{{Label: "IMAGE 1", MediaType: "image/jpeg", Data: b}},
		MaxTokens: 100,
	}
}

func TestAnthropicWireFormat(t *testing.T) {
	var got map[string]any
	var hdr http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path %s", r.URL.Path)
		}
		hdr = r.Header.Clone()
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5",
		  "content":[{"type":"thinking","thinking":"..."},{"type":"text","text":"{\"a\": null}"}],
		  "stop_reason":"end_turn","usage":{"input_tokens":1200,"output_tokens":20}}`)
	}))
	defer srv.Close()
	a := &Anthropic{BaseURL: srv.URL, APIKey: "k"}
	resp, err := a.Extract(context.Background(), testReq(t))
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.JSON) != `{"a": null}` || resp.Usage.InputTokens != 1200 || resp.Model != "claude-sonnet-5-5" {
		t.Fatalf("resp %+v", resp)
	}
	if hdr.Get("x-api-key") != "k" || hdr.Get("anthropic-version") != DefaultAnthropicVersion {
		t.Errorf("headers %v", hdr)
	}
	for _, banned := range []string{"temperature", "top_p", "top_k"} { // 400 on 2026-10-21
		if _, ok := got[banned]; ok {
			t.Errorf("%s must not be sent", banned)
		}
	}
	oc := got["output_config"].(map[string]any)["format"].(map[string]any)
	if oc["type"] != "json_schema" || oc["schema"].(map[string]any)["additionalProperties"] != false {
		t.Errorf("output_config %v", oc)
	}
	msgs := got["messages"].([]any)
	content := msgs[0].(map[string]any)["content"].([]any)
	if len(content) != 3 { // label, image, prompt
		t.Fatalf("content %v", content)
	}
	src := content[1].(map[string]any)["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "image/jpeg" || src["data"] == "" {
		t.Errorf("image block %v", src)
	}
	if got["system"] != "sys" || got["model"] != DefaultAnthropicModel {
		t.Errorf("system/model %v %v", got["system"], got["model"])
	}
}

func TestAnthropicStopReasonsAndRetry(t *testing.T) {
	var calls atomic.Int32
	stop := "refusal"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(529)
			io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
			return
		}
		io.WriteString(w, `{"model":"m","content":[],"stop_reason":"`+stop+`","usage":{}}`)
	}))
	defer srv.Close()
	a := &Anthropic{BaseURL: srv.URL, APIKey: "k"}
	if _, err := a.Extract(context.Background(), testReq(t)); !errors.Is(err, ErrRefused) {
		t.Fatalf("want ErrRefused after retry, got %v", err)
	}
	if calls.Load() != 2 {
		t.Errorf("calls %d want 2 (one 529 retry)", calls.Load())
	}
	stop = "max_tokens"
	if _, err := a.Extract(context.Background(), testReq(t)); !errors.Is(err, ErrTruncated) {
		t.Fatalf("want ErrTruncated, got %v", err)
	}
}

func TestAnthropic400Surfaced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"schema: minimum not supported"}}`)
	}))
	defer srv.Close()
	_, err := (&Anthropic{BaseURL: srv.URL, APIKey: "k"}).Extract(context.Background(), testReq(t))
	if err == nil || !strings.Contains(err.Error(), "minimum not supported") {
		t.Fatalf("err %v", err)
	}
}

func TestOpenAICompatFallbackToJSONObject(t *testing.T) {
	var modes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		rf := body["response_format"].(map[string]any)["type"].(string)
		modes = append(modes, rf)
		if rf == "json_schema" {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"json_schema not supported"}`)
			return
		}
		msgs := body["messages"].([]any)
		parts := msgs[1].(map[string]any)["content"].([]any)
		if u := parts[1].(map[string]any)["image_url"].(map[string]any)["url"].(string); !strings.HasPrefix(u, "data:image/jpeg;base64,") {
			t.Errorf("image url %q", u[:30])
		}
		io.WriteString(w, `{"model":"qwen3-vl:8b","choices":[{"finish_reason":"stop","message":{"content":"<think>hmm</think>Sure:\n`+"```json\\n"+`{\"a\": \"205/55 R16\"}\n`+"```"+`"}}],"usage":{"prompt_tokens":900,"completion_tokens":30}}`)
	}))
	defer srv.Close()
	o := &OpenAICompat{BaseURL: srv.URL, ModelID: "qwen3-vl:8b"}
	resp, err := o.Extract(context.Background(), testReq(t))
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.JSON) != `{"a": "205/55 R16"}` {
		t.Errorf("json %s", resp.JSON)
	}
	if strings.Join(modes, ",") != "json_schema,json_object" {
		t.Errorf("modes %v", modes)
	}
}

func TestRecordReplay(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"{\"a\":\"x\"}"}],"stop_reason":"end_turn","usage":{}}`)
	}))
	rec := &Recorder{Inner: &Anthropic{BaseURL: srv.URL, APIKey: "k"}, Dir: dir}
	req := testReq(t)
	if _, err := rec.Extract(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	srv.Close() // replay must not need the network
	rp := &Replayer{Dir: dir, ModelID: DefaultAnthropicModel}
	resp, err := rp.Extract(context.Background(), req)
	var cb bytes.Buffer
	if err == nil {
		err = json.Compact(&cb, resp.JSON)
	}
	if err != nil || cb.String() != `{"a":"x"}` {
		t.Fatalf("replay %s %v", cb.String(), err)
	}
	req.Prompt = "different"
	if _, err := rp.Extract(context.Background(), req); !errors.Is(err, ErrNoFixture) {
		t.Fatalf("want ErrNoFixture, got %v", err)
	}
	// fixtures must not contain image bytes
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	b, _ := os.ReadFile(files[0])
	if bytes.Contains(b, []byte("/9j/")) { // base64 JPEG magic
		t.Error("fixture contains image data")
	}
}

func TestConfigGate(t *testing.T) {
	if p, err := New(Config{Provider: "none"}); p != nil || err != nil {
		t.Fatal("none must be nil,nil")
	}
	if _, err := New(Config{Provider: "anthropic", APIKey: "k"}); err == nil {
		t.Fatal("anthropic without RODI_USE_CLOUD=1 must fail")
	}
	if p, err := New(Config{Provider: "anthropic", UseCloud: true, APIKey: "k"}); err != nil || p.Name() != "anthropic" {
		t.Fatal(err)
	}
	if p, err := New(Config{Provider: "ollama", URL: "http://127.0.0.1:11434", Model: "qwen3-vl:8b"}); err != nil || p.Name() != "openai-compat" {
		t.Fatal("local provider must not need the cloud gate", err)
	}
	t.Setenv("RODI_USE_CLOUD", "")
	t.Setenv("RODI_VLM_PROVIDER", "")
	t.Setenv("RODI_VLM_REPLAY", "")
	if c := ConfigFromEnv(); c.Provider != "none" {
		t.Fatalf("default provider %q", c.Provider)
	}
}

func TestExtractJSONObject(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":1}`:                        `{"a":1}`,
		"```json\n{\"a\":\"}\"}\n```":    `{"a":"}"}`,
		`Here: {"a":{"b":[1,2]}} thanks`: `{"a":{"b":[1,2]}}`,
	} {
		got, err := ExtractJSONObject(in)
		if err != nil || string(got) != want {
			t.Errorf("%q -> %s, %v", in, got, err)
		}
	}
	if _, err := ExtractJSONObject("no json"); err == nil {
		t.Error("want error")
	}
}

// jpegWithOrientation builds a w×h JPEG (left half white) with an EXIF
// orientation tag, as a phone would write it.
func jpegWithOrientation(t *testing.T, w, h, o int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w/2; x++ {
			img.Set(x, y, color.White)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("II*\x00\x08\x00\x00\x00\x01\x00") // header + 1 IFD entry
	entry := make([]byte, 12)                         // tag, type SHORT, count 1, value
	binary.LittleEndian.PutUint16(entry[0:], 0x0112)
	binary.LittleEndian.PutUint16(entry[2:], 3)
	binary.LittleEndian.PutUint32(entry[4:], 1)
	binary.LittleEndian.PutUint16(entry[8:], uint16(o))
	tiff = append(append(tiff, entry...), 0, 0, 0, 0)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	seg = append(seg, payload...)
	b := buf.Bytes()
	return append(append([]byte{0xFF, 0xD8}, seg...), b[2:]...)
}

func TestLoadImageAppliesEXIFRotation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jpg")
	if err := os.WriteFile(p, jpegWithOrientation(t, 80, 40, 6), 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := LoadImage(p)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 40 || b.Dy() != 80 {
		t.Fatalf("orientation 6 must rotate to portrait, got %v", b)
	}
	// left (white) half rotated 90° clockwise ends up at the top
	top := color.GrayModel.Convert(img.At(20, 5)).(color.Gray).Y
	bot := color.GrayModel.Convert(img.At(20, 75)).(color.Gray).Y
	if top < 200 || bot > 50 {
		t.Errorf("rotation direction wrong: top=%d bottom=%d", top, bot)
	}
}

func TestFitAndCrop(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
	if b := Fit(img, MaxEdge, false).Bounds(); b.Dx() != MaxEdge || b.Dy() != 1176 {
		t.Errorf("fit %v", b)
	}
	c := Crop(img, RectN{X: 0.9, Y: 0.9, W: 0.5, H: 0.5}) // clamped
	if b := c.Bounds(); b.Dx() != 400 || b.Dy() != 300 {
		t.Errorf("crop %v", b)
	}
	if b := Fit(c, 1024, true).Bounds(); b.Dx() != 1024 {
		t.Errorf("upscale %v", b)
	}
}

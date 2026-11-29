package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"os"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
)

type fakePlateOCR struct {
	lines []infer.OCRLine
	err   error
	seen  []byte // bytes of the file the handler passed on
	path  string
}

func (f *fakePlateOCR) OCRPlate(_ context.Context, img media.Image) (*infer.OCRResponse, error) {
	f.path = img.Path
	f.seen, _ = os.ReadFile(img.Path)
	if f.err != nil {
		return nil, f.err
	}
	return &infer.OCRResponse{Lines: f.lines}, nil
}

func postPlate(t *testing.T, url string, file []byte) (*http.Response, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if file != nil {
		fw, _ := mw.CreateFormFile("file", "IMG_0001.JPG")
		_, _ = fw.Write(file)
	}
	_ = mw.Close()
	resp, err := http.Post(url+"/api/v1/plate/read", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestReadPlate(t *testing.T) {
	s, ts := newTestServer(t)
	ocr := &fakePlateOCR{lines: []infer.OCRLine{
		{Text: "E", Score: 0.6},
		{Text: "6494-MGP", Score: 0.93},
		{Text: "AUTOS LLEIDA", Score: 0.97},
	}}
	s.PlateOCR = ocr

	resp, out := postPlate(t, ts.URL, []byte("jpeg bytes"))
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %v", resp.StatusCode, out)
	}
	cands, _ := out["candidates"].([]any)
	if len(cands) == 0 {
		t.Fatalf("no candidates: %v", out)
	}
	best := cands[0].(map[string]any)
	if best["plate"] != "6494 MGP" || best["confidence"].(float64) <= 0 {
		t.Errorf("best = %v", best)
	}
	if raw, _ := out["raw_lines"].([]any); len(raw) != 3 {
		t.Errorf("raw_lines = %v", out["raw_lines"])
	}
	if _, ok := out["elapsed_ms"].(float64); !ok {
		t.Errorf("elapsed_ms missing: %v", out)
	}
	if string(ocr.seen) != "jpeg bytes" {
		t.Errorf("OCR got %q", ocr.seen)
	}
	if _, err := os.Stat(ocr.path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temp photo %s not removed (stat err %v)", ocr.path, err)
	}
}

func TestReadPlateNothingFound(t *testing.T) {
	s, ts := newTestServer(t)
	s.PlateOCR = &fakePlateOCR{lines: []infer.OCRLine{{Text: "205/55 R16 91V", Score: 0.9}}}
	resp, out := postPlate(t, ts.URL, []byte("x"))
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if c, ok := out["candidates"].([]any); !ok || len(c) != 0 {
		t.Errorf("candidates = %#v, want []", out["candidates"])
	}
}

func TestReadPlateErrors(t *testing.T) {
	s, ts := newTestServer(t)

	if resp, _ := postPlate(t, ts.URL, []byte("x")); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("no OCR configured: %d", resp.StatusCode)
	}

	s.PlateOCR = &fakePlateOCR{}
	if resp, _ := postPlate(t, ts.URL, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing file: %d", resp.StatusCode)
	}

	s.PlateOCR = &fakePlateOCR{err: errors.New("worker down")}
	if resp, out := postPlate(t, ts.URL, []byte("x")); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("worker down: %d %v", resp.StatusCode, out)
	}
}

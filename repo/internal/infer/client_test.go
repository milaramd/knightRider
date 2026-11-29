package infer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// OCRPlate uses the fast /ocr/plate and falls back to /ocr/sidewall on an older worker.
func TestOCRPlateRouteAndFallback(t *testing.T) {
	t.Setenv("RODI_HACK26_URL", "")
	for _, c := range []struct {
		name      string
		hasPlate  bool
		wantPaths []string
	}{
		{"new worker", true, []string{"/ocr/plate"}},
		{"old worker", false, []string{"/ocr/plate", "/ocr/sidewall"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var paths []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if r.URL.Path == "/ocr/plate" && !c.hasPlate {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(`{"lines":[{"text":"6494 MGP","score":0.97}],"timings_ms":{},"warnings":[]}`))
			}))
			defer s.Close()
			out, err := New(s.URL).OCRPlate(context.Background(), writeImgs(t, "p.jpg")[0])
			if err != nil {
				t.Fatal(err)
			}
			if len(out.Lines) != 1 || out.Lines[0].Text != "6494 MGP" {
				t.Errorf("lines = %+v", out.Lines)
			}
			if len(paths) != len(c.wantPaths) || paths[0] != c.wantPaths[0] || paths[len(paths)-1] != c.wantPaths[len(c.wantPaths)-1] {
				t.Errorf("paths = %v, want %v", paths, c.wantPaths)
			}
		})
	}
}

func TestWorkerErrorIsTyped(t *testing.T) {
	t.Setenv("RODI_HACK26_URL", "")
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer s.Close()
	_, err := New(s.URL).OCRPlate(context.Background(), writeImgs(t, "p.jpg")[0])
	var he *HTTPError
	if !errors.As(err, &he) || he.Code != 500 || he.Error() != "worker /ocr/plate: HTTP 500: boom" {
		t.Fatalf("err = %v", err)
	}
}

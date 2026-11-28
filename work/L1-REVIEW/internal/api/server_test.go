package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><div id=root></div>"), 0o644)
	s := &Server{StaticDir: dir, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker(), Version: "test"}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func TestHealthSPAAndStubs(t *testing.T) {
	_, ts := newTestServer(t)
	cases := []struct {
		method, path string
		want         int
		contains     string
	}{
		{"GET", "/healthz", 200, `"status":"ok"`},
		{"GET", "/readyz", 200, "not configured"},
		{"GET", "/recepcion/nueva", 200, "<div id=root>"}, // client route -> index.html
		{"GET", "/api/v1/zones", 200, "BUMPER_FRONT"},
		{"GET", "/api/v1/schemas/tread.v1", 200, "rodi.tread.v1"},
		{"POST", "/api/v1/inspections", 503, "database"},
		{"GET", "/api/v1/inspections/x/compare", 501, "not implemented"},
		{"GET", "/api/v1/nope", 404, "no such endpoint"},
	}
	for _, c := range cases {
		req, _ := http.NewRequest(c.method, ts.URL+c.path, strings.NewReader("{}"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		_, _ = bufio.NewReader(resp.Body).WriteTo(&sb)
		resp.Body.Close()
		if resp.StatusCode != c.want || !strings.Contains(sb.String(), c.contains) {
			t.Errorf("%s %s: %d %q", c.method, c.path, resp.StatusCode, sb.String())
		}
	}
}

func TestSSEDeliversPublishedEvent(t *testing.T) {
	s, ts := newTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/v1/inspections/abc/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type %q", ct)
	}
	br := bufio.NewReader(resp.Body)
	if _, err := br.ReadString('\n'); err != nil { // ": connected" comment
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"wheel_pos": "RL", "min_mm": 2.6})
	s.Broker.Publish(events.Event{ID: 7, Type: events.TreadMeasured, InspectionID: "abc", Data: data})
	var got strings.Builder
	for !strings.Contains(got.String(), "data: ") {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		got.WriteString(line)
	}
	if !strings.Contains(got.String(), "event: tread.measured") || !strings.Contains(got.String(), `"min_mm":2.6`) {
		t.Fatalf("unexpected stream %q", got.String())
	}
}

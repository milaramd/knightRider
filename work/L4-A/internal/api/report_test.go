package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const briefInput = `{"schema":"rodi.report-input.v1","vehicle":{"plate":"0000 TST"},
 "wheels":{"FL":{"mm":4.8},"FR":{"mm":4.5},"RL":{"mm":2.7},"RR":{"mm":2.9}}}`

func TestReportRenderStateless(t *testing.T) {
	_, ts := newTestServer(t)
	post := func(q string) (*http.Response, string) {
		resp, err := http.Post(ts.URL+"/api/v1/report/render?ref_date=2026-11-28&element=brief"+q, "application/json", strings.NewReader(briefInput))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	resp, body := post("")
	var rep struct {
		Element string `json:"element"`
		Recs    []struct {
			Code string `json:"code"`
		} `json:"recommendations"`
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &rep) != nil || rep.Element != "brief" ||
		len(rep.Recs) != 1 || rep.Recs[0].Code != "AXLE_REAR_REPLACE" {
		t.Fatalf("json: %d %s", resp.StatusCode, body)
	}
	resp, body = post("&format=html&lang=ca")
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(body, "Canviar l&#39;eix posterior") {
		t.Fatalf("html: %d %.200s", resp.StatusCode, body)
	}
	resp, _ = http.Post(ts.URL+"/api/v1/report/render", "application/json", strings.NewReader("{bad"))
	if resp.StatusCode != 400 {
		t.Errorf("bad input -> %d", resp.StatusCode)
	}
	// DB-backed routes answer 503 without a store (not 501 any more).
	for _, p := range []string{"/api/v1/inspections/x/report", "/api/v1/inspections/x/report.pdf", "/api/v1/public/tok/report.html", "/r/tok"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 503 {
			t.Errorf("%s -> %d, want 503", p, resp.StatusCode)
		}
	}
}

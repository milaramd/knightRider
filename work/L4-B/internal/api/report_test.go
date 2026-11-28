package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

// fakeStore implements only what the L4 routes use; the embedded nil
// interface panics on anything else (caught by the logging middleware).
type fakeStore struct {
	store.Store
	token  string
	agg    *store.Aggregate
	saved  []any
	events int
}

func (f *fakeStore) InspectionByToken(_ context.Context, tok string) (*store.Inspection, error) {
	if tok != f.token {
		return nil, errors.New("no rows")
	}
	return &f.agg.Inspection, nil
}
func (f *fakeStore) GetAggregate(_ context.Context, id string) (*store.Aggregate, error) {
	if id != f.agg.ID {
		return nil, errors.New("no rows")
	}
	return f.agg, nil
}
func (f *fakeStore) SaveReport(_ context.Context, _, _ string, data any) (int, error) {
	b, _ := json.Marshal(data)
	f.saved = append(f.saved, data)
	f.agg.Reports["CUSTOMER"] = b
	return len(f.saved), nil
}
func (f *fakeStore) AppendEvent(context.Context, events.Event, string) (int64, error) {
	f.events++
	return int64(f.events), nil
}

const tok = "abcdefghijklmnopqrstuvwxyz" // 26 chars of the base32 alphabet

func newFake() *fakeStore {
	tread := func(mm float64) json.RawMessage {
		t := schema.NewTreadResult("x")
		t.CenterMM = &mm
		b, _ := json.Marshal(t)
		return b
	}
	return &fakeStore{token: tok, agg: &store.Aggregate{
		Inspection: store.Inspection{ID: "11111111-2222-3333-4444-555555555555", Plate: "6494 MGP", PublicToken: tok, StartedAt: time.Now()},
		Tread: map[schema.WheelPos]json.RawMessage{
			schema.FL: tread(4.8), schema.FR: tread(4.5), schema.RL: tread(2.7), schema.RR: tread(2.9)},
		TreadSource: map[schema.WheelPos]string{schema.FL: "GAUGE", schema.FR: "GAUGE", schema.RL: "AUTO", schema.RR: "AUTO"},
		Tyres:       map[schema.WheelPos]json.RawMessage{}, TyreSource: map[schema.WheelPos]string{},
		Reports: map[string]json.RawMessage{},
	}}
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestPublicReportTokenRules(t *testing.T) {
	fs := newFake()
	s := &Server{Store: fs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker(), DemoDir: "../../testdata/l4"}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	// Unknown, malformed and traversal tokens all get the same 404 body.
	var notFound string
	for _, bad := range []string{"zzzzzzzzzzzzzzzzzzzzzzzzzz", "short", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "abcdefghijklmnopqrstuvwxy1",
		"demo-..%2F..%2Fgo.mod", "demo-nope", "11111111-2222-3333-4444-555555555555"} {
		resp, body := get(t, ts.URL+"/api/v1/public/"+bad)
		if resp.StatusCode != 404 {
			t.Errorf("%s: %d", bad, resp.StatusCode)
		}
		if notFound == "" {
			notFound = body
		} else if body != notFound {
			t.Errorf("%s: body differs: %q vs %q", bad, body, notFound)
		}
	}

	resp, body := get(t, ts.URL+"/api/v1/public/"+tok)
	if resp.StatusCode != 200 {
		t.Fatalf("valid token: %d %s", resp.StatusCode, body)
	}
	for k, v := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Robots-Tag": "noindex, nofollow"} {
		if resp.Header.Get(k) != v {
			t.Errorf("header %s = %q", k, resp.Header.Get(k))
		}
	}
	if strings.Contains(body, fs.agg.ID) {
		t.Error("public payload leaks the inspection UUID")
	}
	var pr PublicReport
	if err := json.Unmarshal([]byte(body), &pr); err != nil {
		t.Fatal(err)
	}
	if !pr.Draft || pr.Demo || pr.Report.Axles["rear"].Action != "REPLACE" || pr.PDFURL != nil {
		t.Errorf("draft report: %+v", pr)
	}
	if pr.Report.Wheels[schema.RL].TreadSource != "AUTO" || pr.Report.Wheels[schema.FL].TreadSource != "GAUGE" {
		t.Errorf("sources lost: %+v", pr.Report.Wheels)
	}

	// Finalize freezes it: the public page now serves the stored version.
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/inspections/"+fs.agg.ID+"/finalize", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	fr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var fin struct {
		Version   int    `json:"version"`
		PublicURL string `json:"public_url"`
	}
	_ = json.NewDecoder(fr.Body).Decode(&fin)
	fr.Body.Close()
	if fin.Version != 1 || !strings.HasPrefix(fin.PublicURL, "https://") || !strings.HasSuffix(fin.PublicURL, "/r/"+tok) || fs.events != 1 {
		t.Errorf("finalize: %+v events=%d", fin, fs.events)
	}
	_, body = get(t, ts.URL+"/api/v1/public/"+tok)
	_ = json.Unmarshal([]byte(body), &pr)
	if pr.Draft {
		t.Error("still draft after finalize")
	}

	// No-JS twin and PDF (disabled without Gotenberg).
	resp, body = get(t, ts.URL+"/api/v1/public/"+tok+"/html")
	if resp.StatusCode != 200 || !strings.Contains(body, "Cambiar el eje trasero") {
		t.Errorf("html: %d", resp.StatusCode)
	}
	resp, _ = get(t, ts.URL+"/api/v1/public/"+tok+"/pdf")
	if resp.StatusCode != 501 {
		t.Errorf("pdf without gotenberg: %d", resp.StatusCode)
	}

	// Demo fixtures only when RODI_DEMO_DIR is set.
	resp, body = get(t, ts.URL+"/api/v1/public/demo-01-brief-example")
	if resp.StatusCode != 200 || !strings.Contains(body, `"demo":true`) || !strings.Contains(body, "AXLE_REAR_REPLACE") {
		t.Errorf("demo: %d %s", resp.StatusCode, body)
	}
	s.DemoDir = ""
	if resp, _ = get(t, ts.URL+"/api/v1/public/demo-01-brief-example"); resp.StatusCode != 404 {
		t.Errorf("demo without dir: %d", resp.StatusCode)
	}
}

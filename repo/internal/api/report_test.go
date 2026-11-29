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
	"github.com/marcel/rodi-vision/internal/report/explain"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tyrecode"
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
	for _, p := range []string{"/api/v1/inspections/x/report", "/api/v1/inspections/x/report.pdf"} {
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

// fakeStore implements only what the L4 routes use; the embedded nil
// interface panics on anything else (caught by the logging middleware).
type fakeStore struct {
	store.Store
	token  string
	agg    *store.Aggregate
	saved  []any
	events int
	list   []store.ReportSummary
	limit  int // last limit passed to ListReports
	prev   *store.PreviousReport
	prevQ  []string // plate, excludeID of PreviousCustomerReport calls
	before time.Time
}

func (f *fakeStore) PreviousCustomerReport(_ context.Context, plate, excludeID string, before time.Time) (*store.PreviousReport, error) {
	f.prevQ = append(f.prevQ, plate, excludeID)
	f.before = before
	return f.prev, nil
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
func (f *fakeStore) SaveReport(_ context.Context, _, kind string, data any) (int, error) {
	b, _ := json.Marshal(data)
	f.saved = append(f.saved, data)
	f.agg.Reports[kind] = b
	return len(f.saved), nil
}
func (f *fakeStore) ListReports(_ context.Context, limit int) ([]store.ReportSummary, error) {
	f.limit = limit
	if len(f.list) > limit {
		return f.list[:limit], nil
	}
	return f.list, nil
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
	s := &Server{Store: fs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker(), DemoDir: "../../testdata/l4/inputs"}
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
	resp, body = get(t, ts.URL+"/api/v1/public/"+tok+"/report.html")
	if resp.StatusCode != 200 || !strings.Contains(body, "Cambiar el eje trasero") || !strings.Contains(body, "RODI MOTOR SERVICES") {
		t.Errorf("html: %d", resp.StatusCode)
	}
	resp, _ = get(t, ts.URL+"/api/v1/public/"+tok+"/report.pdf")
	if resp.StatusCode != 503 && resp.StatusCode != 200 { // 503 without Gotenberg/Chrome, 200 with local Chrome
		t.Errorf("pdf: %d", resp.StatusCode)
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

// Optional LLM (option C) runs once at finalize, through the guard: an
// adversarial rephrase is dropped and recorded in the audit.
func TestFinalizeGuardedRephrase(t *testing.T) {
	fs := newFake()
	bad := explain.FuncRephraser(func(_ context.Context, _ string, text string) (string, error) {
		return strings.Replace(text, "2,7", "2,5", 1) + " Michelin.", nil
	})
	s := &Server{Store: fs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker(), Rephraser: bad}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	resp, err := http.Post(ts.URL+"/api/v1/inspections/"+fs.agg.ID+"/finalize", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var fin struct {
		Report schema.Report           `json:"report"`
		Audit  []explain.RephraseAudit `json:"rephrase_audit"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&fin)
	resp.Body.Close()
	if len(fin.Audit) == 0 {
		t.Fatal("no audit")
	}
	for _, a := range fin.Audit {
		if a.Accepted {
			t.Errorf("adversarial rephrase accepted: %+v", a)
		}
	}
	for _, rc := range fin.Report.Recommendations {
		if strings.Contains(rc.TextES, "Michelin") || strings.Contains(rc.TextCA, "Michelin") {
			t.Errorf("leaked: %q", rc.TextES)
		}
	}
}

func TestListReports(t *testing.T) {
	// No DB: 503 like the other DB-backed routes.
	_, bare := newTestServer(t)
	if resp, _ := get(t, bare.URL+"/api/v1/reports"); resp.StatusCode != 503 {
		t.Errorf("no store -> %d, want 503", resp.StatusCode)
	}

	fs := newFake()
	by := "recepcion1"
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	fs.list = []store.ReportSummary{
		{InspectionID: "a", Plate: "1111 AAA", Version: 2, CreatedAt: now, PublicToken: tok, OverallStatus: "CHANGE", SummaryES: "Cambiar el eje trasero", CreatedBy: &by},
		{InspectionID: "b", Plate: "2222 BBB", Version: 1, CreatedAt: now.Add(-time.Hour), PublicToken: "bbbbbbbbbbbbbbbbbbbbbbbbbb", OverallStatus: "OK"},
	}
	s := &Server{Store: fs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker(), PublicBaseURL: "https://rodi.example/"}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp, body := get(t, ts.URL+"/api/v1/reports")
	if resp.StatusCode != 200 || fs.limit != defaultReportLimit {
		t.Fatalf("list: %d limit=%d %s", resp.StatusCode, fs.limit, body)
	}
	var out struct {
		Reports []ReportListItem `json:"reports"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reports) != 2 || out.Reports[0].Plate != "1111 AAA" || out.Reports[0].Version != 2 ||
		out.Reports[0].OverallStatus != "CHANGE" || out.Reports[0].CreatedBy == nil || *out.Reports[0].CreatedBy != by ||
		out.Reports[0].PublicURL != "https://rodi.example/r/"+tok || out.Reports[1].CreatedBy != nil {
		t.Errorf("rows: %+v", out.Reports)
	}
	for _, k := range []string{`"inspection_id"`, `"public_token"`, `"created_at"`, `"summary_es"`, `"public_url"`} {
		if !strings.Contains(body, k) {
			t.Errorf("missing key %s in %s", k, body)
		}
	}

	if resp, _ = get(t, ts.URL+"/api/v1/reports?limit=1"); resp.StatusCode != 200 || fs.limit != 1 {
		t.Errorf("limit=1: %d limit=%d", resp.StatusCode, fs.limit)
	}
	if resp, _ = get(t, ts.URL+"/api/v1/reports?limit=100000"); resp.StatusCode != 200 || fs.limit != maxReportLimit {
		t.Errorf("limit cap: %d limit=%d", resp.StatusCode, fs.limit)
	}
	for _, bad := range []string{"0", "-3", "abc"} {
		if resp, _ = get(t, ts.URL+"/api/v1/reports?limit="+bad); resp.StatusCode != 400 {
			t.Errorf("limit=%s -> %d, want 400", bad, resp.StatusCode)
		}
	}

	// Empty log is an empty array, not null.
	fs.list = nil
	if _, body = get(t, ts.URL+"/api/v1/reports"); !strings.Contains(body, `"reports":[]`) {
		t.Errorf("empty: %s", body)
	}
}

// Finalize adds the wear since the car's previous finalized visit (same
// plate, not this inspection, at least report.MinHistoryDays earlier), and
// the frozen report keeps it. Without an earlier visit: no history key.
func TestFinalizeWearHistory(t *testing.T) {
	fs := newFake()
	s := &Server{Store: fs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker()}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	finalize := func() map[string]json.RawMessage {
		t.Helper()
		resp, err := http.Post(ts.URL+"/api/v1/inspections/"+fs.agg.ID+"/finalize", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Report map[string]json.RawMessage `json:"report"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != 200 {
			t.Fatalf("finalize: %d %v", resp.StatusCode, err)
		}
		return out.Report
	}
	if rep := finalize(); rep["history"] != nil {
		t.Fatalf("history without a previous visit: %s", rep["history"])
	}
	if len(fs.prevQ) != 2 || fs.prevQ[0] != "6494 MGP" || fs.prevQ[1] != fs.agg.ID {
		t.Errorf("lookup args %v", fs.prevQ)
	}
	if d := fs.agg.StartedAt.Sub(fs.before); d != 14*24*time.Hour {
		t.Errorf("lookup gap %v", d)
	}

	prevMM := func(v float64) *float64 { return &v }
	prev := schema.Report{Wheels: map[schema.WheelPos]schema.WheelReport{
		schema.FL: {MinMM: prevMM(5.6)}, schema.RL: {MinMM: prevMM(3.9)}, schema.RR: {}}}
	b, _ := json.Marshal(prev)
	fs.prev = &store.PreviousReport{InspectionID: "old", StartedAt: time.Now().AddDate(0, -8, 0), Data: b}
	var h schema.WearHistory
	if err := json.Unmarshal(finalize()["history"], &h); err != nil {
		t.Fatal(err)
	}
	fl, rl := h.Wheels[schema.FL], h.Wheels[schema.RL]
	if len(h.Wheels) != 2 || fl.DeltaMM != -0.8 || rl.DeltaMM != -1.2 || rl.MMPerMonth == nil || rl.MonthsTo3 != nil || rl.MonthsTo16 == nil {
		t.Fatalf("history: %+v", h)
	}
	// The public page and the document serve the frozen history.
	_, body := get(t, ts.URL+"/api/v1/public/"+tok)
	if !strings.Contains(body, `"history"`) || !strings.Contains(body, "desde la visita del") {
		t.Errorf("public: %s", body)
	}
	if _, body = get(t, ts.URL+"/api/v1/public/"+tok+"/report.html"); !strings.Contains(body, "−1,2 mm desde la visita del") {
		t.Error("html lacks the wear history")
	}
}

// Regression (PR #24 review): the wear interval ends on the inspection's own
// day, not on the day the report is finalized. Inspection taken 270 days ago,
// previous visit 60 days before it, finalized today: days=60, ~0,6 mm/month
// (measured to today it was days=330, "hace 10 meses", 0,11 mm/month).
func TestFinalizeWearHistoryLateFinalize(t *testing.T) {
	fs := newFake()
	fs.agg.StartedAt = time.Now().AddDate(0, 0, -270)
	s := &Server{Store: fs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker()}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	mm := func(v float64) *float64 { return &v }
	setPrev := func(daysBefore int) {
		b, _ := json.Marshal(schema.Report{Wheels: map[schema.WheelPos]schema.WheelReport{
			schema.FL: {MinMM: mm(5.6)}, schema.RL: {MinMM: mm(3.9)}}})
		fs.prev = &store.PreviousReport{InspectionID: "old", StartedAt: fs.agg.StartedAt.AddDate(0, 0, -daysBefore), Data: b}
	}
	finalize := func() schema.WearHistory {
		t.Helper()
		resp, err := http.Post(ts.URL+"/api/v1/inspections/"+fs.agg.ID+"/finalize", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Report struct {
				History *schema.WearHistory `json:"history"`
			} `json:"report"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != 200 || out.Report.History == nil {
			t.Fatalf("finalize: %d %v %+v", resp.StatusCode, err, out.Report.History)
		}
		return *out.Report.History
	}

	setPrev(60)
	h := finalize()
	if h.Days != 60 || !strings.Contains(h.TextES, "(hace 1 mes)") || !strings.Contains(h.TextCA, "(fa 1 mes)") {
		t.Fatalf("interval: days=%d %q %q", h.Days, h.TextES, h.TextCA)
	}
	// 1,2 mm in 60 days = 1,97 months -> 0,61 mm/month; 2,7 mm reaches 1,6 mm in under 2 months.
	rl := h.Wheels[schema.RL]
	if rl.MMPerMonth == nil || *rl.MMPerMonth != 0.61 || rl.MonthsTo16 == nil || rl.MonthsTo16[1] > 2 {
		t.Fatalf("RL rate: %+v %v", rl, rl.MonthsTo16)
	}
	if !strings.Contains(rl.TextES, "0,61 mm al mes") || strings.Contains(rl.TextES, "10 meses") {
		t.Fatalf("RL text: %q", rl.TextES)
	}
	if fl := h.Wheels[schema.FL]; fl.MMPerMonth == nil || *fl.MMPerMonth != 0.41 {
		t.Fatalf("FL rate: %+v", fl)
	}

	// The 60-day rate guard counts to the inspection day too: a visit 20 days
	// before the inspection gives no rate however late the report is built.
	setPrev(20)
	h = finalize()
	if h.Days != 20 || h.Wheels[schema.RL].MMPerMonth != nil || !strings.Contains(h.TextES, "hace 20 días") {
		t.Fatalf("20-day gap: %+v", h)
	}
}

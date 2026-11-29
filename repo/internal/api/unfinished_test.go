package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/store"
)

// unfinishedFake implements only the Home routes (create, list, dismiss).
type unfinishedFake struct {
	store.Store
	rows    []store.UnfinishedInspection
	limit   int
	created []store.NewInspection
}

func (f *unfinishedFake) ListUnfinished(_ context.Context, limit int) ([]store.UnfinishedInspection, error) {
	f.limit = limit
	return f.rows, nil
}

func (f *unfinishedFake) DismissInspection(_ context.Context, id string) error {
	for i, x := range f.rows {
		if x.ID == id {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return store.ErrNotFound
}

func (f *unfinishedFake) CreateInspection(_ context.Context, in store.NewInspection) (*store.Inspection, error) {
	f.created = append(f.created, in)
	return &store.Inspection{ID: "new", Plate: in.Plate, Status: "CAPTURING"}, nil
}

func post(t *testing.T, url, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestUnfinishedListAndDismiss(t *testing.T) {
	// No DB: 503 like the other DB-backed routes.
	_, bare := newTestServer(t)
	if resp, _ := get(t, bare.URL+"/api/v1/inspections?unfinished=1"); resp.StatusCode != 503 {
		t.Errorf("no store list -> %d, want 503", resp.StatusCode)
	}
	if resp, _ := post(t, bare.URL+"/api/v1/inspections/x/dismiss", ""); resp.StatusCode != 503 {
		t.Errorf("no store dismiss -> %d, want 503", resp.StatusCode)
	}

	ana := "Ana"
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	fs := &unfinishedFake{rows: []store.UnfinishedInspection{
		{ID: "a", Plate: "1111 AAA", Status: "CAPTURING", CreatedBy: &ana, StartedAt: now, MediaCount: 3},
		{ID: "b", Plate: "2222 BBB", Status: "REVIEW", StartedAt: now.Add(-time.Hour), MediaCount: 9, HasWalkaround: true},
	}}
	ts := httptest.NewServer((&Server{Store: fs}).Handler())
	defer ts.Close()

	resp, body := get(t, ts.URL+"/api/v1/inspections?unfinished=1")
	if resp.StatusCode != 200 || fs.limit != maxUnfinished || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("list: %d limit=%d %s", resp.StatusCode, fs.limit, body)
	}
	var out struct {
		Inspections []store.UnfinishedInspection `json:"inspections"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Inspections) != 2 || out.Inspections[0].CreatedBy == nil || *out.Inspections[0].CreatedBy != ana ||
		out.Inspections[1].CreatedBy != nil || !out.Inspections[1].HasWalkaround || out.Inspections[0].MediaCount != 3 {
		t.Errorf("rows: %+v", out.Inspections)
	}
	for _, k := range []string{`"id"`, `"plate"`, `"status"`, `"created_by"`, `"started_at"`, `"media_count"`, `"has_walkaround"`} {
		if !strings.Contains(body, k) {
			t.Errorf("missing key %s in %s", k, body)
		}
	}

	// Without the filter there is no general list (yet).
	if resp, _ = get(t, ts.URL+"/api/v1/inspections"); resp.StatusCode != 400 {
		t.Errorf("no filter -> %d, want 400", resp.StatusCode)
	}
	if resp, body = post(t, ts.URL+"/api/v1/inspections/a/dismiss", ""); resp.StatusCode != 204 {
		t.Fatalf("dismiss: %d %s", resp.StatusCode, body)
	}
	if resp, _ = post(t, ts.URL+"/api/v1/inspections/a/dismiss", ""); resp.StatusCode != 404 {
		t.Errorf("dismiss twice -> %d, want 404", resp.StatusCode)
	}
	if _, body = get(t, ts.URL+"/api/v1/inspections?unfinished=1"); strings.Contains(body, "1111 AAA") {
		t.Errorf("dismissed row still listed: %s", body)
	}

	// Empty list is an empty array, not null.
	fs.rows = nil
	if _, body = get(t, ts.URL+"/api/v1/inspections?unfinished=1"); !strings.Contains(body, `"inspections":[]`) {
		t.Errorf("empty: %s", body)
	}
}

func TestCreateInspectionTakesCreatedBy(t *testing.T) {
	fs := &unfinishedFake{}
	ts := httptest.NewServer((&Server{Store: fs}).Handler())
	defer ts.Close()
	if resp, body := post(t, ts.URL+"/api/v1/inspections", `{"plate":"1234 ABC","created_by":"Ana"}`); resp.StatusCode != 201 {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	if len(fs.created) != 1 || fs.created[0].CreatedBy != "Ana" {
		t.Errorf("created_by not passed through: %+v", fs.created)
	}
}

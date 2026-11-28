package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

type finResp struct {
	Version       int            `json:"version"`
	Intake        *schema.Intake `json:"intake"`
	IntakeVersion int            `json:"intake_version"`
	IntakeURL     *string        `json:"intake_url"`
}

func postFinalize(t *testing.T, url string, body []byte) finResp {
	t.Helper()
	resp, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("finalize: %d", resp.StatusCode)
	}
	var f finResp
	if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
		t.Fatal(err)
	}
	return f
}

// Finalize freezes the L5 intake sheet next to the L4 customer report, and
// never invents an empty "sin daños" sheet when there is no intake at all.
func TestFinalizeProducesIntake(t *testing.T) {
	fs := newFake()
	s := &Server{Store: fs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker()}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	url := ts.URL + "/api/v1/inspections/" + fs.agg.ID + "/finalize"

	// 1. No intake anywhere: L4-only finalize, intake null, nothing saved for INTAKE.
	f := postFinalize(t, url, nil)
	if f.Intake != nil || f.IntakeURL != nil || f.IntakeVersion != 0 {
		t.Fatalf("unexpected intake without input: %+v", f)
	}
	if _, ok := fs.agg.Reports["INTAKE"]; ok {
		t.Fatal("INTAKE stored without input")
	}
	if resp, _ := get(t, ts.URL+"/api/v1/inspections/"+fs.agg.ID+"/intake.html"); resp.StatusCode != 404 {
		t.Errorf("intake.html before finalize: %d", resp.StatusCode)
	}

	// 2. Reviewed intake posted by the L5 review UI.
	in := schema.NewIntake("", "walk.mp4")
	in.Damages = append(in.Damages, schema.Damage{N: 7, Part: "BUMPER_FRONT", Side: schema.Side("LEFT"),
		Type: schema.DamageType("SCRATCH"), Status: schema.Confirmed, Source: "MANUAL", Confidence: 1})
	body, _ := json.Marshal(map[string]any{"intake": in})
	f = postFinalize(t, url, body)
	if f.Intake == nil || f.IntakeVersion == 0 || f.IntakeURL == nil {
		t.Fatalf("intake not frozen: %+v", f)
	}
	if f.Intake.Damages[0].N != 1 { // intake.Finalize renumbers
		t.Errorf("not renumbered: n=%d", f.Intake.Damages[0].N)
	}
	if f.Intake.Vehicle.Plate == nil || *f.Intake.Vehicle.Plate != "6494 MGP" {
		t.Errorf("plate not filled from the inspection")
	}
	if _, ok := fs.agg.Reports["CUSTOMER"]; !ok {
		t.Error("customer report not stored alongside")
	}
	resp, html := get(t, ts.URL+*f.IntakeURL)
	if resp.StatusCode != 200 || !strings.Contains(html, "6494 MGP") {
		t.Errorf("intake.html: %d", resp.StatusCode)
	}
	if resp, _ := get(t, ts.URL+"/api/v1/inspections/"+fs.agg.ID+"/intake"); resp.StatusCode != 200 {
		t.Errorf("intake json: %d", resp.StatusCode)
	}

	// 3. Re-finalize without a body: the stored intake is returned, not re-saved.
	n := len(fs.saved)
	f = postFinalize(t, url, nil)
	if f.Intake == nil || f.IntakeVersion != 0 || f.IntakeURL == nil {
		t.Errorf("stored intake not returned: %+v", f)
	}
	if len(fs.saved) != n+1 { // only the CUSTOMER version
		t.Errorf("saved %d new docs, want 1", len(fs.saved)-n)
	}

	// 4. Bad body.
	resp, err := http.Post(url, "application/json", strings.NewReader(`{"intake":{"schema":"nope"}}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("bad intake: %d", resp.StatusCode)
	}
}

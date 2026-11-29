package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

// reviewStore keeps damages in memory on top of the L4 fakeStore.
type reviewStore struct {
	*fakeStore
	damages []schema.Damage
	patches []store.DamagePatch
}

func (r *reviewStore) AddDamage(_ context.Context, _ string, d schema.Damage) (string, bool, error) {
	if d.ClientID != "" {
		for _, x := range r.damages {
			if x.ClientID == d.ClientID {
				return x.ID, false, nil
			}
		}
	}
	d.ID, d.N = fmt.Sprintf("d%d", len(r.damages)+1), len(r.damages)+1
	if d.Status == "" {
		d.Status = schema.Pending
	}
	r.damages = append(r.damages, d)
	return d.ID, true, nil
}
func (r *reviewStore) GetDamage(_ context.Context, _, id string) (*schema.Damage, error) {
	for i := range r.damages {
		if r.damages[i].ID == id {
			d := r.damages[i]
			return &d, nil
		}
	}
	return nil, store.ErrNotFound
}
func (r *reviewStore) PatchDamage(_ context.Context, _, id string, p store.DamagePatch) error {
	for i := range r.damages {
		d := &r.damages[i]
		if d.ID != id {
			continue
		}
		r.patches = append(r.patches, p)
		if p.Part != nil {
			d.Part = *p.Part
		}
		if p.Side != nil {
			d.Side = *p.Side
		}
		if p.Status != nil {
			d.Status = *p.Status
		}
		if p.ZoneLabelES != nil {
			d.ZoneLabelES = *p.ZoneLabelES
		}
		if p.Diagram != nil {
			d.Diagram = p.Diagram
		}
		if p.Evidence != nil && p.Evidence.MediaURL != nil {
			if d.Evidence == nil {
				d.Evidence = &schema.Evidence{}
			}
			d.Evidence.MediaURL = *p.Evidence.MediaURL
		}
		return nil
	}
	return store.ErrNotFound
}
func (r *reviewStore) SetDamageVideo(_ context.Context, _ string, v *schema.DamageVideo) error {
	r.agg.DamageVideo = v
	return nil
}

func reviewServer(t *testing.T) (*httptest.Server, *reviewStore, <-chan events.Event) {
	t.Helper()
	rs := &reviewStore{fakeStore: newFake()}
	s := &Server{Store: rs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker()}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	ch, cancel := s.Broker.Subscribe(rs.agg.ID)
	t.Cleanup(cancel)
	return ts, rs, ch
}

func send(t *testing.T, method, url string, body any) (*http.Response, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp, m
}

func TestAddDamage(t *testing.T) {
	ts, rs, ch := reviewServer(t)
	url := ts.URL + "/api/v1/inspections/" + rs.agg.ID + "/damages"

	resp, m := send(t, "POST", url, map[string]any{"part": "DOOR_FRONT", "side": "LEFT", "type": "DENT",
		"t_start_s": 4.5, "source": "AI", "confidence": 0.2,
		"evidence": map[string]any{"media_url": "/api/v1/blobs/x.jpg"}})
	if resp.StatusCode != 201 {
		t.Fatalf("POST: %d %v", resp.StatusCode, m)
	}
	if m["id"] != "d1" || m["n"] != 1.0 || m["source"] != "MANUAL" || m["status"] != "CONFIRMED" || m["confidence"] != 1.0 {
		t.Errorf("stored damage %v", m)
	}
	d := rs.damages[0]
	if d.ZoneLabelES == "" || d.DescriptionES == "" || d.Diagram == nil || d.Evidence.FrameTS != 4.5 || d.TEndS != 4.5 {
		t.Errorf("derived fields not filled: %+v", d)
	}
	// A tapped diagram point and an explicit status are kept.
	resp, m = send(t, "POST", url, map[string]any{"part": "BONNET", "side": "CENTER", "type": "SCRATCH",
		"status": "PENDING", "diagram": map[string]any{"x": 0.42, "y": 0.11}})
	if resp.StatusCode != 201 || m["status"] != "PENDING" || rs.damages[1].Diagram.X != 0.42 {
		t.Errorf("second: %d %v", resp.StatusCode, m)
	}
	if ev := drain(ch)[events.DamageProposed]; len(ev) != 2 || ev[0]["source"] != "MANUAL" {
		t.Errorf("damage.proposed %v", ev)
	}
	for _, bad := range []map[string]any{
		{"part": "NOPE", "type": "DENT"},
		{"part": "BONNET", "type": "BOOM"},
		{"part": "BONNET", "side": "UP"},
		{"part": "BONNET", "status": "MAYBE"},
	} {
		if resp, _ := send(t, "POST", url, bad); resp.StatusCode != 422 {
			t.Errorf("%v -> %d, want 422", bad, resp.StatusCode)
		}
	}
	if resp, _ := send(t, "POST", ts.URL+"/api/v1/inspections/nope/damages", map[string]any{"part": "BONNET"}); resp.StatusCode != 404 {
		t.Errorf("unknown inspection -> %d", resp.StatusCode)
	}
}

// A POST retried with the same client_id (response lost, review left before it
// answered) returns the stored row: one damage, one damage.proposed.
func TestAddDamageIdempotent(t *testing.T) {
	ts, rs, ch := reviewServer(t)
	url := ts.URL + "/api/v1/inspections/" + rs.agg.ID + "/damages"
	body := map[string]any{"part": "DOOR_FRONT", "side": "LEFT", "type": "DENT", "client_id": "c-123"}
	resp, first := send(t, "POST", url, body)
	if resp.StatusCode != 201 || first["client_id"] != "c-123" {
		t.Fatalf("first POST: %d %v", resp.StatusCode, first)
	}
	resp, again := send(t, "POST", url, body)
	if resp.StatusCode != 200 || again["id"] != first["id"] {
		t.Errorf("retry: %d %v, want 200 with id %v", resp.StatusCode, again, first["id"])
	}
	if len(rs.damages) != 1 {
		t.Errorf("stored %d damages, want 1", len(rs.damages))
	}
	if ev := drain(ch)[events.DamageProposed]; len(ev) != 1 {
		t.Errorf("damage.proposed %d times, want 1", len(ev))
	}
	// Another key is another damage; an oversized key is refused.
	if resp, _ := send(t, "POST", url, map[string]any{"part": "DOOR_FRONT", "client_id": "c-456"}); resp.StatusCode != 201 || len(rs.damages) != 2 {
		t.Errorf("other key: %d, %d damages", resp.StatusCode, len(rs.damages))
	}
	if resp, _ := send(t, "POST", url, map[string]any{"part": "DOOR_FRONT", "client_id": strings.Repeat("x", 65)}); resp.StatusCode != 422 {
		t.Errorf("long key -> %d, want 422", resp.StatusCode)
	}
}

func TestPatchDamageEdits(t *testing.T) {
	ts, rs, ch := reviewServer(t)
	rs.damages = []schema.Damage{{ID: "a", N: 1, Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch, Status: schema.Pending, Source: "AI"}}
	url := ts.URL + "/api/v1/inspections/" + rs.agg.ID + "/damages/a"

	// Moving the damage relabels and re-anchors it; the photo is attached.
	resp, m := send(t, "PATCH", url, map[string]any{"side": "RIGHT", "status": "CONFIRMED",
		"evidence": map[string]any{"media_url": "/api/v1/blobs/p.jpg"}})
	if resp.StatusCode != 200 || m["status"] != "CONFIRMED" || m["side"] != "RIGHT" {
		t.Fatalf("PATCH: %d %v", resp.StatusCode, m)
	}
	p := rs.patches[0]
	if p.ZoneLabelES == nil || *p.ZoneLabelES == "" || p.Diagram == nil {
		t.Errorf("label/diagram not derived: %+v", p)
	}
	if ev, _ := m["evidence"].(map[string]any); ev["media_url"] != "/api/v1/blobs/p.jpg" {
		t.Errorf("evidence %v", m["evidence"])
	}
	if ev := drain(ch)[events.DamageUpdated]; len(ev) != 1 || ev[0]["id"] != "a" {
		t.Errorf("damage.updated %v", ev)
	}
	// A status-only edit touches nothing else.
	if resp, _ := send(t, "PATCH", url, map[string]any{"status": "REJECTED"}); resp.StatusCode != 200 || rs.patches[1].ZoneLabelES != nil {
		t.Errorf("status only: %d %+v", resp.StatusCode, rs.patches[1])
	}
	for _, bad := range []map[string]any{{"part": "NOPE"}, {"type": "BOOM"}, {"status": "MAYBE"},
		{"evidence": map[string]any{"media_url": " "}}} {
		if resp, _ := send(t, "PATCH", url, bad); resp.StatusCode != 422 {
			t.Errorf("%v -> %d, want 422", bad, resp.StatusCode)
		}
	}
	if resp, _ := send(t, "PATCH", ts.URL+"/api/v1/inspections/"+rs.agg.ID+"/damages/zz", map[string]any{"status": "CONFIRMED"}); resp.StatusCode != 404 {
		t.Errorf("unknown damage -> %d", resp.StatusCode)
	}
}

func TestPatchInspectionDamageVideo(t *testing.T) {
	ts, rs, _ := reviewServer(t)
	url := ts.URL + "/api/v1/inspections/" + rs.agg.ID
	if resp, m := send(t, "PATCH", url, map[string]any{"damage_video": map[string]any{"media_url": "/api/v1/blobs/v.mp4", "name": "v.mp4"}}); resp.StatusCode != 200 || m["id"] != rs.agg.ID {
		t.Fatalf("set: %d %v", resp.StatusCode, m)
	}
	if rs.agg.DamageVideo == nil || rs.agg.DamageVideo.Name != "v.mp4" {
		t.Errorf("video not stored: %+v", rs.agg.DamageVideo)
	}
	if resp, _ := send(t, "PATCH", url, map[string]any{"damage_video": nil}); resp.StatusCode != 200 || rs.agg.DamageVideo != nil {
		t.Errorf("remove: %d %+v", resp.StatusCode, rs.agg.DamageVideo)
	}
	for _, bad := range []map[string]any{{}, {"damage_video": map[string]any{"name": "x"}}} {
		if resp, _ := send(t, "PATCH", url, bad); resp.StatusCode != 400 {
			t.Errorf("%v -> %d, want 400", bad, resp.StatusCode)
		}
	}
}

// With no device draft, finalize builds the sheet from the stored review:
// hand-added damages and the damage video in, rejected ones out.
func TestFinalizeFromStoredReview(t *testing.T) {
	ts, rs, _ := reviewServer(t)
	an := schema.NewIntake(rs.agg.ID, "walk.mp4")
	an.Walk.Direction = "CCW"
	b, _ := json.Marshal(an)
	rs.agg.Reports["ANALYSIS"] = b
	for _, d := range []schema.Damage{
		{ID: "a", N: 1, Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch, Status: schema.Confirmed, Source: "AI"},
		{ID: "b", N: 2, Part: "BONNET", Side: schema.Center, Type: schema.Dent, Status: schema.Rejected, Source: "AI"},
		{ID: "c", N: 3, Part: "BUMPER_REAR", Side: schema.Center, Type: schema.Chip, Status: schema.Confirmed, Source: "MANUAL",
			Evidence: &schema.Evidence{MediaURL: "/api/v1/blobs/c.jpg"}},
	} {
		raw, _ := json.Marshal(d)
		rs.agg.Damages = append(rs.agg.Damages, raw)
	}
	rs.agg.DamageVideo = &schema.DamageVideo{MediaURL: "/api/v1/blobs/v.mp4"}
	f := postFinalize(t, ts.URL+"/api/v1/inspections/"+rs.agg.ID+"/finalize", nil)
	if f.Intake == nil || f.IntakeVersion == 0 {
		t.Fatalf("no sheet: %+v", f)
	}
	in := f.Intake
	if len(in.Damages) != 2 || in.Damages[0].ID != "a" || in.Damages[1].ID != "c" || in.Damages[1].Source != "MANUAL" {
		t.Errorf("damages %+v", in.Damages)
	}
	if in.Walk.Direction != "CCW" || in.DamageVideo == nil || in.DamageVideo.MediaURL != "/api/v1/blobs/v.mp4" {
		t.Errorf("walk %+v video %+v", in.Walk, in.DamageVideo)
	}

	// An analysis that found nothing still gives a sheet ("sin daños"), no invention without one.
	rs.agg.Damages, rs.agg.DamageVideo = nil, nil
	delete(rs.agg.Reports, "INTAKE")
	if f := postFinalize(t, ts.URL+"/api/v1/inspections/"+rs.agg.ID+"/finalize", nil); f.Intake == nil || len(f.Intake.Damages) != 0 || f.IntakeVersion == 0 {
		t.Errorf("empty analysis: %+v", f)
	}
}

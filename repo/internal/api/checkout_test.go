package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

// checkoutStore holds several inspections in memory.
type checkoutStore struct {
	store.Store
	aggs  map[string]*store.Aggregate
	saved map[string][]any // inspection id -> saved reports
	plate string           // last ListVehicleInspections plate
}

func (c *checkoutStore) GetAggregate(_ context.Context, id string) (*store.Aggregate, error) {
	if a, ok := c.aggs[id]; ok {
		return a, nil
	}
	return nil, errors.New("no rows")
}
func (c *checkoutStore) SaveReport(_ context.Context, id, kind string, data any) (int, error) {
	b, _ := json.Marshal(data)
	c.aggs[id].Reports[kind] = b
	c.saved[id] = append(c.saved[id], data)
	return len(c.saved[id]), nil
}
func (c *checkoutStore) AppendEvent(context.Context, events.Event, string) (int64, error) {
	return 1, nil
}
func (c *checkoutStore) ListVehicleInspections(_ context.Context, plate string) ([]store.VehicleInspection, error) {
	c.plate = plate
	return nil, nil
}

func aggWith(id, kind string, checkin *string, damages ...schema.Damage) *store.Aggregate {
	a := &store.Aggregate{Inspection: store.Inspection{ID: id, Plate: "1234 ABC", Kind: kind, CheckinID: checkin, StartedAt: time.Now()},
		Reports: map[string]json.RawMessage{}}
	for _, d := range damages {
		b, _ := json.Marshal(d)
		a.Damages = append(a.Damages, b)
	}
	return a
}

func TestCompareInspection(t *testing.T) {
	ciID, coID := "ci", "co"
	scratch := schema.Damage{ID: "x1", N: 1, Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch, Status: schema.Confirmed}
	dent := schema.Damage{ID: "y2", N: 2, Part: "BUMPER_REAR", Side: schema.Center, Type: schema.Dent, Status: schema.Pending}
	gone := schema.Damage{ID: "y3", N: 3, Part: "ROOF", Side: schema.Center, Type: schema.Dent, Status: schema.Rejected}
	cs := &checkoutStore{saved: map[string][]any{}, aggs: map[string]*store.Aggregate{
		ciID:   aggWith(ciID, "CHECKIN", nil),
		coID:   aggWith(coID, "CHECKOUT", &ciID),
		"lone": aggWith("lone", "CHECKOUT", nil),
		"bad":  aggWith("bad", "CHECKOUT", str("nope")),
	}}
	s := &Server{Store: cs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker()}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	cmp := func(id string) (int, map[string]any) {
		resp, m := send(t, "GET", ts.URL+"/api/v1/inspections/"+id+"/compare", nil)
		return resp.StatusCode, m
	}
	for id, want := range map[string][2]any{
		"missing": {404, "NOT_FOUND"}, ciID: {422, "NOT_CHECKOUT"}, "lone": {422, "NO_CHECKIN"},
		"bad": {404, "NO_CHECKIN"}, coID: {422, "NO_WALKAROUND"},
	} {
		if code, m := cmp(id); code != want[0] || m["code"] != want[1] {
			t.Errorf("%s: %d %v, want %v", id, code, m, want)
		}
	}

	// Check-out analysed (ANALYSIS + review rows), check-in not yet: still 422.
	an, _ := json.Marshal(schema.NewIntake(coID, "out.mp4"))
	co := aggWith(coID, "CHECKOUT", &ciID, scratch, dent, gone)
	co.Reports["ANALYSIS"] = an
	cs.aggs[coID] = co
	if code, m := cmp(coID); code != 422 || m["code"] != "NO_CHECKIN_WALKAROUND" {
		t.Errorf("no check-in walk: %d %v", code, m)
	}

	// Check-in with a frozen INTAKE: the scratch was already there, the dent is new.
	sheet := schema.NewIntake(ciID, "in.mp4")
	sheet.Damages = []schema.Damage{scratch}
	b, _ := json.Marshal(sheet)
	cs.aggs[ciID].Reports["INTAKE"] = b
	code, m := cmp(coID)
	if code != 200 || m["schema"] != "rodi.compare.v1" || m["checkin"] != ciID || m["checkout"] != coID {
		t.Fatalf("compare: %d %v", code, m)
	}
	if n, e := len(m["new"].([]any)), len(m["existing"].([]any)); n != 1 || e != 1 {
		t.Errorf("new %d existing %d, want 1/1 (rejected left out): %v", n, e, m)
	}
	if len(cs.saved[coID]) != 1 || cs.aggs[coID].Reports["COMPARE"] == nil {
		t.Error("COMPARE not stored")
	}
}

func TestVehicleInspections(t *testing.T) {
	cs := &checkoutStore{}
	s := &Server{Store: cs, Decoder: tyrecode.NewDecoder(), Broker: events.NewBroker()}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	resp, m := send(t, "GET", ts.URL+"/api/v1/vehicles/1234%20%20abc/inspections", nil)
	if resp.StatusCode != 200 || m["plate"] != "1234 ABC" || cs.plate != "1234 ABC" {
		t.Errorf("%d %v %q", resp.StatusCode, m, cs.plate)
	}
	if l, ok := m["inspections"].([]any); !ok || len(l) != 0 {
		t.Errorf("inspections must be a list: %v", m["inspections"])
	}
}

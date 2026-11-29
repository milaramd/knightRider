package api

import (
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func f(v float64) *float64 { return &v }

func TestManualTread(t *testing.T) {
	r, err := manualTread("x", schema.FL, f(5.2), nil, f(2.4))
	if err != nil {
		t.Fatal(err)
	}
	if *r.MinMM != 2.4 || *r.MeanMM != 3.8 || *r.Status != schema.TreadStatus("CHANGE") || len(r.Zones) != 2 || !r.OK || r.Method != "manual" {
		t.Errorf("%+v", r)
	}
	if _, err := manualTread("x", schema.FL, nil, nil, nil); err == nil {
		t.Error("no depth must fail")
	}
	if _, err := manualTread("x", schema.FL, f(25), nil, nil); err == nil {
		t.Error("25 mm must fail")
	}
}

func TestWithWheel(t *testing.T) {
	b := withWheel(map[string]any{"width_mm": 205}, "RL")
	if string(b) != `{"wheel_pos":"RL","width_mm":205}` {
		t.Errorf("%s", b)
	}
}

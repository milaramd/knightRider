package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

const testIntake = `{"schema":"rodi.intake.v1","level":5,"element":"x","ok":true,"side_convention":"VEHICLE_DRIVER_SEAT",
"video":{"file":"x.mp4"},"walk":{"direction":"CW"},"no_damage_parts":[],
"damages":[{"n":7,"part":"MIRROR","side":"LEFT","zone_label_es":"","type":"CRACK","status":"PENDING","source":"AI","confidence":0.8,"t_start_s":1,"t_end_s":2}]}`

const testReport = `{"schema":"rodi.report.v1","level":4,"element":"x","ok":true,"ref_date":"2026-11-29",
"wheels":{"FL":{"wheel_pos":"FL","status":"OK","min_mm":6}},"axles":{"front":{"status":"OK"}},"overall_status":"OK","recommendations":[]}`

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A report in the argument list must be rejected and leave every file untouched.
func TestFinalizeRejectsNonIntake(t *testing.T) {
	z, err := schema.Zones()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	in := write(t, dir, "x.json", testIntake)
	rep := write(t, dir, "x.report.json", testReport)
	if err := finalizeFiles(z, []string{in, rep}); err == nil {
		t.Fatal("want an error for a rodi.report.v1 file")
	}
	for p, want := range map[string]string{in: testIntake, rep: testReport} {
		got, _ := os.ReadFile(p)
		if !bytes.Equal(got, []byte(want)) {
			t.Errorf("%s changed:\n%s", filepath.Base(p), got)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(left) > 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestFinalizeRewritesIntake(t *testing.T) {
	z, err := schema.Zones()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := write(t, dir, "x.json", testIntake)
	if err := finalizeFiles(z, []string{p}); err != nil {
		t.Fatal(err)
	}
	var got schema.Intake
	b, _ := os.ReadFile(p)
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Damages[0].N != 1 || got.Damages[0].ZoneLabelES == "" || got.SummaryES == "" {
		t.Errorf("not finalized: n=%d label=%q summary=%q", got.Damages[0].N, got.Damages[0].ZoneLabelES, got.SummaryES)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(left) > 0 {
		t.Errorf("temp files left: %v", left)
	}
}

package grade

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/tread"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

func stubDeps() Deps {
	return Deps{Decoder: tyrecode.NewDecoder(), Sidewall: tyrecode.NewSidewallReader("", nil),
		Tread: tread.NewMeasurer("", nil), Report: report.NewEngine(), Intake: intake.NewAnalyzer("")}
}

// Contract: one JSON per element, ok:false + error for failures, numeric keys present as null.
func TestL1OneJSONPerElement(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "codes.txt")
	_ = os.WriteFile(in, []byte("# header\n205/55 R16 91V DOT 3423\n\n195/65R15 91H\n"), 0o644)
	out := filepath.Join(dir, "out")
	sum, err := Run(context.Background(), "l1", Options{In: in, Out: out, RefDate: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)}, stubDeps(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Total != 2 {
		t.Fatalf("total %d", sum.Total)
	}
	b, err := os.ReadFile(filepath.Join(out, "line-0002.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"schema", "element", "ok", "width_mm", "load_kg", "speed_kmh", "dot_week", "dot_year", "age_years"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing key %s in %s", k, b)
		}
	}
	if m["schema"] != "rodi.tyre.v1" || m["element"] != "line-0002" {
		t.Errorf("bad envelope: %s", b)
	}
	if _, err := os.Stat(filepath.Join(out, "_summary.json")); err != nil {
		t.Error(err)
	}
}

func TestL3GroupsZonesAndSubdirs(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"tyre07_inner.jpg", "tyre07_center.jpg", "tyre07_outer.jpg", "single.jpg", "notes.txt"} {
		_ = os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	_ = os.MkdirAll(filepath.Join(dir, "tyre08"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "tyre08", "a.jpg"), []byte("x"), 0o644)
	els, err := DiscoverImages(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, e := range els {
		got[e.ID] = len(e.Images)
	}
	if got["tyre07"] != 3 || got["tyre08"] != 1 || got["single"] != 1 || len(got) != 3 {
		t.Fatalf("groups %v", got)
	}
}

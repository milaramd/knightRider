package l2eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func writeRes(t *testing.T, dir string, r *schema.TyreResult) {
	b, _ := json.Marshal(r)
	if err := os.WriteFile(filepath.Join(dir, r.Element+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScoreCountsInventions(t *testing.T) {
	dir := t.TempDir()
	// t1: everything right
	r1 := schema.NewTyreResult(2, "t1", "ocr+vlm")
	r1.WidthMM, r1.AspectPct, r1.RimIn, r1.Construction = schema.Ptr(205), schema.Ptr(55), schema.Ptr(16.0), schema.Ptr("R")
	r1.LoadIndex, r1.SpeedSymbol = schema.Ptr(91), schema.Ptr("V")
	r1.DOTWeek, r1.DOTYear = schema.Ptr(34), schema.Ptr(2023)
	r1.Candidates = []schema.OCRCandidate{{Text: "size=205/55R16|ls=91V|dot=3423|leg=clear,clear,clear", Variant: "stage:vlm_raw"}}
	writeRes(t, dir, r1)
	// t2: size-only photo; final has no LS but the raw VLM invented 91V
	r2 := schema.NewTyreResult(2, "t2", "ocr+vlm")
	r2.WidthMM, r2.AspectPct, r2.RimIn, r2.Construction = schema.Ptr(205), schema.Ptr(55), schema.Ptr(16.0), schema.Ptr("R")
	r2.Candidates = []schema.OCRCandidate{{Text: "size=205/55R16|ls=91V|dot=-|leg=clear,clear,not_in_image", Variant: "stage:vlm_raw"}}
	writeRes(t, dir, r2)
	// t3: wrong DOT
	r3 := schema.NewTyreResult(2, "t3", "ocr")
	r3.DOTWeek, r3.DOTYear = schema.Ptr(45), schema.Ptr(2021)
	writeRes(t, dir, r3)
	_ = os.WriteFile(filepath.Join(dir, "_summary.json"), []byte(`{}`), 0o644)

	labels := map[string]Label{
		"t1": {Element: "t1", Want: map[string]string{"size": "205/55 R16", "load_speed": "91V", "dot": "DOT EX2T 3423"}},
		"t2": {Element: "t2", Want: map[string]string{"size": "205/55 R16", "load_speed": "-", "dot": "-"}},
		"t3": {Element: "t3", Want: map[string]string{"size": "", "load_speed": "", "dot": "4621"}},
	}
	rep, err := Score(dir, labels)
	if err != nil {
		t.Fatal(err)
	}
	if rep.N != 3 {
		t.Fatalf("n %d", rep.N)
	}
	f := rep.Stages["final"]
	if f["size"].Correct != 2 || f["load_speed"].Correct != 1 || f["load_speed"].Invented != 0 || f["dot"].Wrong != 1 || f["dot"].Correct != 1 {
		t.Errorf("final %+v %+v %+v", *f["size"], *f["load_speed"], *f["dot"])
	}
	raw := rep.Stages["vlm_raw"]["load_speed"]
	if raw.Absent != 1 || raw.Invented != 1 || raw.InventionRate != 1 {
		t.Errorf("vlm_raw ls %+v", *raw)
	}
	if float64(rep.AllExact) != 0.667 {
		t.Errorf("all exact %v", rep.AllExact)
	}
	if _, err := json.Marshal(rep); err != nil { // NaN must serialise
		t.Fatal(err)
	}
	if rep.Text() == "" {
		t.Fatal("empty text")
	}
}

func TestWilson(t *testing.T) {
	ci := Wilson(0, 20) // 0 inventions in 20 probes: still up to ~16%
	if ci[0] != 0 || ci[1] < 0.15 || ci[1] > 0.17 {
		t.Errorf("wilson(0,20)=%v", ci)
	}
	ci = Wilson(5, 50)
	if ci[0] < 0.04 || ci[1] > 0.22 {
		t.Errorf("wilson(5,50)=%v", ci)
	}
}

func TestReadLabels(t *testing.T) {
	p := filepath.Join(t.TempDir(), "l.csv")
	_ = os.WriteFile(p, []byte("element,size,load_speed,dot,notes\n# comment\nt1,205/55 R16,91V,-,x\nt2,,?,3423\n"), 0o644)
	l, err := ReadLabels(p)
	if err != nil {
		t.Fatal(err)
	}
	if l["t1"].Want["dot"] != "-" || l["t2"].Want["load_speed"] != "?" || l["t2"].Want["size"] != "" {
		t.Errorf("%+v", l)
	}
}

func TestSizeSpan(t *testing.T) {
	for in, want := range map[string]int{"205/55 R16 91V": 10, "2O5/55R16": 9, "DOT 3423": 0} {
		if got := sizeSpan(in); got != want {
			t.Errorf("sizeSpan(%q)=%d want %d", in, got, want)
		}
	}
}

package report_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/schema"
)

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

func fixedNow() time.Time { return ref }

func build(t *testing.T, name string, opt report.Options) *schema.Report {
	t.Helper()
	in, err := grade.LoadReportInput(filepath.Join("..", "..", "testdata", "l4", "inputs", name+".json"), ref)
	if err != nil {
		t.Fatal(err)
	}
	in.Element = name
	opt.Now = fixedNow
	r, err := report.NewEngineWith(opt).Build(context.Background(), *in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestL4Cases: every input in testdata/l4/inputs yields exactly the expected
// set of rule codes and the expected overall status.
func TestL4Cases(t *testing.T) {
	b, err := os.ReadFile("../../testdata/l4/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var exp map[string]json.RawMessage
	if err := json.Unmarshal(b, &exp); err != nil {
		t.Fatal(err)
	}
	n := 0
	for name, raw := range exp {
		if strings.HasPrefix(name, "_") {
			continue
		}
		var e struct {
			Overall string   `json:"overall"`
			Codes   []string `json:"codes"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Fatal(err)
		}
		n++
		t.Run(name, func(t *testing.T) {
			r := build(t, name, report.Options{})
			var got []string
			for _, rc := range r.Recommendations {
				got = append(got, rc.Code)
				if rc.TextES == "" || rc.TextCA == "" || strings.Contains(rc.TextES+rc.TextCA, "{") {
					t.Errorf("%s: unrendered text es=%q ca=%q", rc.Code, rc.TextES, rc.TextCA)
				}
				// the template itself always passes the post-filter
				if v := report.Check("es", rc.TextES, rc.TextES); !v.OK {
					t.Errorf("identity rejected: %v", v.Reasons)
				}
				if v := report.Check("ca", rc.TextCA, rc.TextCA); !v.OK {
					t.Errorf("identity rejected (ca): %v", v.Reasons)
				}
			}
			sort.Strings(got)
			want := append([]string(nil), e.Codes...)
			sort.Strings(want)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("codes\n got %v\nwant %v", got, want)
			}
			if string(r.OverallStatus) != e.Overall {
				t.Errorf("overall got %s want %s", r.OverallStatus, e.Overall)
			}
		})
	}
	if n < 6 {
		t.Fatalf("need >= 6 cases, have %d", n)
	}
}

// The brief's own example must say "Cambiar el eje trasero" / "Canviar l'eix posterior".
func TestBriefExample(t *testing.T) {
	r := build(t, "brief_example", report.Options{})
	first := r.Recommendations[0]
	if first.Code != "AXLE_REAR_REPLACE" || !strings.HasPrefix(first.TextES, "Cambiar el eje trasero") || !strings.HasPrefix(first.TextCA, "Canviar l'eix posterior") {
		t.Fatalf("first rec: %+v", first)
	}
	if r.Axles["rear"].Action != "REPLACE" || r.Axles["front"].Action != "NONE" {
		t.Fatalf("axles: %+v", r.Axles)
	}
	if !strings.HasPrefix(r.SummaryES, "Estado general: cambiar. Cambiar el eje trasero") {
		t.Fatalf("summary: %q", r.SummaryES)
	}
	for _, rc := range r.Recommendations {
		if strings.Contains(rc.TextES, "Estimación") != rc.Estimate {
			t.Errorf("%s: estimate flag %v but text %q", rc.Code, rc.Estimate, rc.TextES)
		}
	}
}

// End-to-end with a mock LLM: a faithful rephrase is used, an adversarial one
// is dropped and the template is kept, and the audit says why.
func TestEngineWithMockLLM(t *testing.T) {
	base := build(t, "brief_example", report.Options{})
	var replES, okES string
	var estES string
	for _, rc := range base.Recommendations {
		switch rc.Code {
		case "AXLE_REAR_REPLACE":
			replES = rc.TextES
		case "AXLE_FRONT_OK":
			estES = rc.TextES
		}
	}
	okES = "Le aconsejamos cambiar el eje trasero: el neumático trasero izquierdo tiene 2,7 mm y recomendamos cambiar por debajo de 3 mm. Se cambian los dos neumáticos del mismo eje, a la vez."
	bad := "El eje delantero está perfecto: mínimo 4,5 mm. Le quedan unos 24 meses; le recomendamos neumáticos Michelin."
	mock := report.MapRephraser{replES: okES, estES: bad}
	r := build(t, "brief_example", report.Options{Rephraser: mock})
	for _, rc := range r.Recommendations {
		switch rc.Code {
		case "AXLE_REAR_REPLACE":
			if rc.TextES != okES {
				t.Errorf("good rephrase not used: %q", rc.TextES)
			}
		case "AXLE_FRONT_OK":
			if rc.TextES != estES {
				t.Errorf("bad rephrase leaked: %q", rc.TextES)
			}
		}
	}
	// audit trail
	_, audit, err := report.NewEngineWith(report.Options{Rephraser: mock, Now: fixedNow}).(report.Audited).BuildAudited(context.Background(), mustInput(t, "brief_example"))
	if err != nil {
		t.Fatal(err)
	}
	var rejected int
	for _, a := range audit {
		if a.Candidate == bad {
			rejected++
			if a.Accepted || len(a.Reasons) == 0 {
				t.Errorf("audit: %+v", a)
			}
		}
	}
	if rejected != 1 {
		t.Fatalf("want 1 rejected audit, got %d", rejected)
	}
}

// LLM errors never break the report.
func TestEngineLLMError(t *testing.T) {
	failing := report.FuncRephraser(func(ctx context.Context, lang, text string) (string, error) {
		return "", context.DeadlineExceeded
	})
	a := build(t, "illegal_front", report.Options{})
	b := build(t, "illegal_front", report.Options{Rephraser: failing})
	ja, _ := json.Marshal(a.Recommendations)
	jb, _ := json.Marshal(b.Recommendations)
	if string(ja) != string(jb) {
		t.Fatal("failing LLM changed output")
	}
}

func mustInput(t *testing.T, name string) report.Input {
	in, err := grade.LoadReportInput(filepath.Join("..", "..", "testdata", "l4", "inputs", name+".json"), ref)
	if err != nil {
		t.Fatal(err)
	}
	return *in
}

package explain

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/schema"
)

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

func buildAll(t *testing.T) map[string]*schema.Report {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "..", "..", "testdata", "l4", "inputs", "*.json"))
	if len(files) < 20 {
		t.Fatalf("want >= 20 inputs, got %d", len(files))
	}
	out := map[string]*schema.Report{}
	for _, f := range files {
		in, err := grade.LoadReportInput(f, ref)
		if err != nil {
			t.Fatal(err)
		}
		r, err := report.NewEngine().Build(context.Background(), *in)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = r
	}
	return out
}

// The guard was written against option C's templates; the merged engine uses
// option A's sentences. Every engine sentence must pass its own filter, or a
// faithful LLM rewrite of it could never be accepted.
func TestEngineSentencesPassIdentity(t *testing.T) {
	n := 0
	for name, r := range buildAll(t) {
		for _, rc := range r.Recommendations {
			for lang, s := range map[string]string{"es": rc.TextES, "ca": rc.TextCA} {
				n++
				if v := Check(lang, s, s); !v.OK {
					t.Errorf("%s %s %s: identity rejected %v: %q", name, rc.Code, lang, v.Reasons, s)
				}
			}
		}
	}
	t.Logf("%d sentences checked", n)
}

func brief(t *testing.T) *schema.Report {
	r := buildAll(t)["01-brief-example.json"]
	if r == nil || len(r.Recommendations) != 1 {
		t.Fatalf("brief example: %+v", r)
	}
	return r
}

func TestReportMockLLM(t *testing.T) {
	r := brief(t)
	src := r.Recommendations[0].TextES // "Cambiar el eje trasero: mínimo medido 2,7 mm. ..."
	good := "Cambie el eje trasero: el mínimo medido es 2,7 mm. Por debajo de 3 mm la frenada sobre mojado empeora; se sustituyen los dos neumáticos del eje."
	if !strings.HasPrefix(src, "Cambiar el eje trasero: mínimo medido 2,7 mm.") {
		t.Fatalf("template changed: %q", src)
	}
	bad := strings.Replace(src, "2,7 mm", "2,5 mm", 1) + " Le recomendamos neumáticos Michelin."
	r2 := brief(t)
	audit := Report(context.Background(), MapRephraser{src: good}, r2)
	if r2.Recommendations[0].TextES != good {
		t.Fatalf("faithful rephrase not used: %q (audit %+v)", r2.Recommendations[0].TextES, audit)
	}
	r3 := brief(t)
	audit = Report(context.Background(), MapRephraser{src: bad}, r3)
	if r3.Recommendations[0].TextES != src || audit[0].Accepted || len(audit[0].Reasons) == 0 {
		t.Fatalf("bad rephrase leaked: %q %+v", r3.Recommendations[0].TextES, audit[0])
	}
}

func TestReportLLMErrorIsNoop(t *testing.T) {
	failing := FuncRephraser(func(ctx context.Context, lang, text string) (string, error) {
		return "", context.DeadlineExceeded
	})
	for name, r := range buildAll(t) {
		before, _ := json.Marshal(r.Recommendations)
		Report(context.Background(), failing, r)
		after, _ := json.Marshal(r.Recommendations)
		if string(before) != string(after) {
			t.Fatalf("%s: failing LLM changed output", name)
		}
	}
	if os.Getenv("RODI_LLM_URL") == "" && RephraserFromEnv() != nil {
		t.Fatal("LLM must be disabled by default")
	}
}

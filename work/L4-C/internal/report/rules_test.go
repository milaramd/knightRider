package report

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func f(v float64) *float64 { return &v }

func TestWearPattern(t *testing.T) {
	cases := []struct {
		i, c, o *float64
		want    string
	}{
		{f(5), f(5), f(5), "EVEN"},
		{f(3.4), f(5), f(5), "INNER"}, // 1.6 > 1.5
		{f(3.5), f(5), f(5), "EVEN"},  // exactly 1.5 -> not > 1.5; centre not < 3.5-1
		{f(6), f(4), f(3), "OUTER"},
		{f(6), f(4.9), f(6), "CENTER"},
		{f(6), f(5), f(6), "EVEN"}, // exactly 1.0
		{f(4), f(5.1), f(4), "SHOULDERS"},
		{nil, f(5), f(5), "UNKNOWN"},
	}
	for _, c := range cases {
		if got := WearPattern(c.i, c.c, c.o); got != c.want {
			t.Errorf("%v/%v/%v: got %s want %s", *ptrOr(c.i), *c.c, *c.o, got, c.want)
		}
	}
}

func ptrOr(p *float64) *float64 {
	if p == nil {
		return f(-1)
	}
	return p
}

func TestMonthsToTarget(t *testing.T) {
	p := DefaultEstimateParams()
	cases := []struct {
		mm     float64
		lo, hi int
		ok     bool
	}{
		{4.5, 7, 19, true},  // 1.5/0.21=7.14 -> 7 ; 1.5/0.08=18.75 -> 19
		{3.1, 0, 2, true},   // 0.1/0.21=0.48 -> 0 ; 0.1/0.08=1.25 -> 2
		{8.0, 23, 60, true}, // hi capped at 60 (62.5)
		{3.0, 0, 0, false},
		{2.0, 0, 0, false},
	}
	for _, c := range cases {
		lo, hi, ok := p.MonthsToTarget(c.mm)
		if lo != c.lo || hi != c.hi || ok != c.ok {
			t.Errorf("%.1f: got %d,%d,%v want %d,%d,%v", c.mm, lo, hi, ok, c.lo, c.hi, c.ok)
		}
	}
	p.KmPerMonth = 2000 // heavier use halves the months
	if lo, hi, _ := p.MonthsToTarget(4.5); lo != 3 || hi != 10 {
		t.Errorf("2000 km/month: %d-%d", lo, hi)
	}
}

func TestFmtMM(t *testing.T) {
	for in, want := range map[float64]string{2.7: "2,7", 3: "3", 1.55: "1,6", 0.04: "0", 10.25: "10,3"} {
		if got := fmtMM(in); got != want {
			t.Errorf("%v: %q want %q", in, got, want)
		}
	}
}

func TestWorst(t *testing.T) {
	if worst(schema.OK, schema.Unknown) != schema.Unknown {
		t.Error("OK+UNKNOWN must be UNKNOWN (never call an axle OK on half the data)")
	}
	if worst(schema.Change, schema.Unknown) != schema.Change {
		t.Error("CHANGE+UNKNOWN must stay actionable")
	}
	if worst(schema.Plan, schema.Illegal) != schema.Illegal {
		t.Error("ordering")
	}
}

func sampleReport(t *testing.T, lang string) *schema.Report {
	in := Input{Element: "x", Lang: lang, Wheels: map[schema.WheelPos]WheelInput{}}
	mk := func(i, c, o float64, src string, conf *float64) WheelInput {
		tr := schema.NewTreadResult("w")
		tr.InnerMM, tr.CenterMM, tr.OuterMM, tr.Confidence = f(i), f(c), f(o), conf
		return WheelInput{Tread: tr, TreadSource: src}
	}
	in.Wheels[schema.FL] = mk(3.1, 4.6, 5.2, "AUTO", f(0.7))
	in.Wheels[schema.FR] = mk(4.9, 5.0, 5.1, "GAUGE", nil)
	in.Wheels[schema.RL] = mk(2.7, 2.8, 2.9, "MANUAL", nil)
	plate := "0000 TST"
	in.Vehicle.Plate = &plate
	r, err := NewEngine().Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRenderHTML(t *testing.T) {
	for _, lang := range []string{"es", "ca"} {
		r := sampleReport(t, lang)
		var b bytes.Buffer
		if err := NewRenderer("").HTML(context.Background(), &b, r); err != nil {
			t.Fatal(err)
		}
		h := b.String()
		must := []string{`<svg class="wear"`, `<svg class="car"`, "0000 TST", "3,1", `data-code="ALIGNMENT_CHECK"`, `data-code="AXLE_FRONT_PLAN"`, `class="est"`}
		if lang == "es" {
			must = append(must, "Informe de neumáticos", "medido por IA · confianza media", "medido con profundímetro", "no medido", "Estimación", "más por dentro (alineación)")
		} else {
			must = append(must, "Informe de pneumàtics", "mesurat per IA · confiança mitjana", "Estimació", "Canviar l&#39;eix posterior")
		}
		for _, m := range must {
			if !strings.Contains(h, m) {
				t.Errorf("%s: HTML missing %q", lang, m)
			}
		}
	}
}

func TestPDFGotenberg(t *testing.T) {
	var gotHTML string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/forms/chromium/convert/html" {
			http.Error(w, "path", 404)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		fh := r.MultipartForm.File["files"][0]
		if fh.Filename != "index.html" {
			http.Error(w, "name", 400)
			return
		}
		fd, _ := fh.Open()
		b, _ := io.ReadAll(fd)
		gotHTML = string(b)
		w.Write([]byte("%PDF-1.7 fake"))
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := NewRenderer(srv.URL).PDF(context.Background(), &out, sampleReport(t, "es")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "%PDF") || !strings.Contains(gotHTML, "<svg") {
		t.Fatalf("pdf=%q html len=%d", out.String(), len(gotHTML))
	}
	if err := NewRenderer("").PDF(context.Background(), &out, sampleReport(t, "es")); err == nil {
		t.Fatal("PDF without Gotenberg must error")
	}
}

func TestChatRephraser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Messages []struct{ Role, Content string }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/chat/completions" || len(req.Messages) != 2 || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "bad", 400)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "\"" + strings.ToUpper(req.Messages[1].Content[:1]) + req.Messages[1].Content[1:] + "\""}}}})
	}))
	defer srv.Close()
	c := &ChatRephraser{URL: srv.URL + "/v1", Model: "m", APIKey: "k"}
	out, err := c.Rephrase(context.Background(), "es", "hola")
	if err != nil || out != "Hola" {
		t.Fatalf("%q %v", out, err)
	}
	t.Setenv("RODI_LLM_URL", "")
	if RephraserFromEnv() != nil {
		t.Fatal("LLM must be disabled by default")
	}
}

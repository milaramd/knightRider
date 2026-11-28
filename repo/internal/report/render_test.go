package report

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func briefReport(t *testing.T, lang string) *schema.Report {
	t.Helper()
	plate := "0000 TST"
	r, err := NewEngine().Build(context.Background(), Input{Lang: lang, RefDate: refDate,
		Vehicle: schema.Vehicle{Plate: &plate},
		Wheels:  wheels(p(g(4.8)), p(g(4.5)), p(z(2.7, 3.1, 3.3)), p(auto(2.9, 0.7)))})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func render(t *testing.T, r *schema.Report) string {
	t.Helper()
	var b bytes.Buffer
	if err := NewRendererWith(nil).HTML(context.Background(), &b, r); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestHTMLContent(t *testing.T) {
	h := render(t, briefReport(t, "es"))
	for _, want := range []string{
		"RODI MOTOR SERVICES", "Informe de neumáticos · 0000 TST", "Informe de estado de los neumáticos",
		"28/11/2026", "Cambiar el eje trasero", `data-code="AXLE_REAR_REPLACE"`,
		"medido con profundímetro", "medido por IA · confianza media", "introducido en recepción",
		"@font-face{font-family:'Fira Sans'", "Conformidad del cliente", "IZQ = lado del conductor",
		"Página 3", "@page{size:A4",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	for _, bad := range []string{"ZgotmplZ", "<no value>", "%!", "NaN"} {
		if strings.Contains(h, bad) {
			t.Errorf("HTML contains %q", bad)
		}
	}
	if n := strings.Count(h, `<section class="page`); n != 3 {
		t.Errorf("pages = %d, want 3", n)
	}
}

func TestHTMLCatalan(t *testing.T) {
	h := render(t, briefReport(t, "ca"))
	for _, want := range []string{"Informe d&#39;estat dels pneumàtics", "Canviar l&#39;eix posterior", "Pàgina 1", "Eix posterior: cal canviar", "mesurat amb profundímetre"} {
		if !strings.Contains(h, want) {
			t.Errorf("ca HTML lacks %q", want)
		}
	}
}

func TestHTMLOverflowPage(t *testing.T) {
	// Many caveats: every wheel low-confidence + age + pattern -> continuation page.
	w := func(i, c, o float64, year int) *WheelInput {
		x := withTyre(z(i, c, o), 205, 55, 16, 91, "V", 10, year)
		x.TreadSource = "AUTO"
		conf := 0.3
		x.Tread.Confidence = &conf
		return &x
	}
	r, _ := NewEngine().Build(context.Background(), Input{RefDate: refDate,
		Wheels: wheels(w(3.5, 5.5, 5.6, 2015), w(5.5, 4.0, 5.6, 2017), w(4.4, 6.0, 4.5, 2018), w(6.5, 6.0, 4.6, 2019))})
	v := newView(r)
	if len(v.MoreRecs) == 0 || v.PageDetail != 3 || v.PageSign != 4 {
		t.Fatalf("recs=%d more=%d pages=%d/%d", len(v.Recs), len(v.MoreRecs), v.PageDetail, v.PageSign)
	}
	h := render(t, r)
	if n := strings.Count(h, `<section class="page`); n != 4 || !strings.Contains(h, "Página 4") {
		t.Errorf("pages = %d, want 4 with numbering", n)
	}
	if got := strings.Count(h, `class="rec `); got != len(r.Recommendations) {
		t.Errorf("rendered %d recs, report has %d", got, len(r.Recommendations))
	}
}

func TestHTMLMissingWheel(t *testing.T) {
	r, _ := NewEngine().Build(context.Background(), Input{RefDate: refDate, Wheels: wheels(p(ok6), nil, p(ok6), p(ok6))})
	h := render(t, r)
	if !strings.Contains(h, "sin medir") || !strings.Contains(h, "Sin medir") {
		t.Error("missing wheel not shown as unmeasured")
	}
}

type fakeConv struct{ got []byte }

func (f *fakeConv) Convert(ctx context.Context, html []byte) ([]byte, error) {
	f.got = html
	return []byte("%PDF-fake"), nil
}

func TestPDFUsesPrintView(t *testing.T) {
	fc := &fakeConv{}
	var out bytes.Buffer
	if err := NewRendererWith(fc).PDF(context.Background(), &out, briefReport(t, "es")); err != nil {
		t.Fatal(err)
	}
	if out.String() != "%PDF-fake" || strings.Contains(string(fc.got), "printbtn\" onclick") {
		t.Errorf("pdf=%q, print button present=%v", out.String(), strings.Contains(string(fc.got), "onclick"))
	}
	if err := NewRendererWith(nil).PDF(context.Background(), &out, briefReport(t, "es")); err != ErrNoPDFBackend {
		t.Errorf("nil backend err = %v", err)
	}
}

func TestGotenbergClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/forms/chromium/convert/html" {
			http.Error(w, "bad path", 404)
			return
		}
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		mr := multipart.NewReader(r.Body, params["boundary"])
		fields := map[string]string{}
		var file string
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(part)
			if part.FormName() == "files" {
				file = part.FileName() + ":" + string(b[:15])
			} else {
				fields[part.FormName()] = string(b)
			}
		}
		if file != "index.html:<!DOCTYPE html>" || fields["preferCssPageSize"] != "true" || fields["printBackground"] != "true" {
			http.Error(w, "bad form "+file, 400)
			return
		}
		_, _ = w.Write([]byte("%PDF-1.7 ok"))
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := NewRendererWith(Gotenberg{URL: srv.URL}).PDF(context.Background(), &out, briefReport(t, "es")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "%PDF") {
		t.Errorf("got %q", out.String())
	}
	// Gotenberg down -> chain falls through to the next converter.
	fc := &fakeConv{}
	b, err := chain{Gotenberg{URL: "http://127.0.0.1:1"}, fc}.Convert(context.Background(), []byte("<!DOCTYPE html>"))
	if err != nil || string(b) != "%PDF-fake" {
		t.Errorf("fallback chain: %q %v", b, err)
	}
}

// Real local Chrome (skipped when absent or with -short).
func TestChromePDF(t *testing.T) {
	bin := FindChrome()
	if bin == "" || testing.Short() {
		t.Skip("no chrome")
	}
	var out bytes.Buffer
	if err := NewRendererWith(Chrome{Bin: bin}).PDF(context.Background(), &out, briefReport(t, "es")); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("%PDF")) || out.Len() < 20000 {
		t.Errorf("pdf %d bytes", out.Len())
	}
}

func BenchmarkBuildAndHTML(b *testing.B) {
	t := &testing.T{}
	r := briefReport(t, "es")
	in := Input{RefDate: refDate, Wheels: wheels(p(g(4.8)), p(g(4.5)), p(g(2.7)), p(g(2.9)))}
	for i := 0; i < b.N; i++ {
		_, _ = NewEngine().Build(context.Background(), in)
		_ = NewRendererWith(nil).HTML(context.Background(), io.Discard, r)
	}
}

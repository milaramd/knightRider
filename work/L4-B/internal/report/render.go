package report

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Option B: the primary customer surface is the React page /r/{token}
// (web/src/screens/CustomerReport.tsx) with print CSS. This server-side
// template is the no-JS twin: it is what Gotenberg converts to PDF and what
// /api/v1/public/{token}.html serves to clients without JavaScript. Both are
// built only from rodi.report.v1, so they cannot disagree on content.

//go:embed templates/*.html
var tplFS embed.FS

var ErrPDFDisabled = errors.New("PDF disabled (no Gotenberg URL): use the browser's print on /r/{token}")

var statusLabelES = map[schema.TreadStatus]string{
	schema.OK: "Bien", schema.Plan: "Planificar cambio", schema.Change: "Cambiar",
	schema.Illegal: "Ilegal — no circular", schema.Unknown: "Sin medir",
}

var sourceLabelES = map[string]string{
	"AUTO": "medido por la app", "CORRECTED": "medido por la app y corregido por el técnico",
	"MANUAL": "introducido por el técnico", "GAUGE": "medido con profundímetro", "MISSING": "sin medir",
}

var tpl = template.Must(template.New("report.html").Funcs(template.FuncMap{
	"mm": func(v *float64) string {
		if v == nil {
			return "—"
		}
		return mmES(*v)
	},
	"status": func(s schema.TreadStatus) string { return statusLabelES[s] },
	"source": func(s string) string { return sourceLabelES[s] },
	"lower":  func(s schema.TreadStatus) string { return strings.ToLower(string(s)) },
	"wheel":  func(p schema.WheelPos) string { return wheelNameES[p] },
	"deref": func(s *string) string {
		if s == nil {
			return "—"
		}
		return *s
	},
	"conf": func(c *float64) string {
		if c == nil {
			return ""
		}
		switch {
		case *c >= 0.8:
			return "confianza alta"
		case *c >= 0.5:
			return "confianza media"
		}
		return "confianza baja"
	},
	"wheels": func(r *schema.Report) []schema.WheelReport {
		out := make([]schema.WheelReport, 0, 4)
		for _, p := range schema.WheelPositions {
			out = append(out, r.Wheels[p])
		}
		return out
	},
}).ParseFS(tplFS, "templates/report.html"))

type renderer struct{ pdf *gotenberg }

// NewRenderer: gotenbergURL "" disables PDF (HTML + browser print only).
func NewRenderer(gotenbergURL string) Renderer {
	r := renderer{}
	if gotenbergURL != "" {
		r.pdf = newGotenberg(gotenbergURL)
	}
	return r
}

func (renderer) HTML(ctx context.Context, w io.Writer, r *schema.Report) error {
	if r == nil {
		return fmt.Errorf("nil report")
	}
	return tpl.Execute(w, r)
}

func (x renderer) PDF(ctx context.Context, w io.Writer, r *schema.Report) error {
	if x.pdf == nil {
		return ErrPDFDisabled
	}
	var sb strings.Builder
	if err := x.HTML(ctx, &sb, r); err != nil {
		return err
	}
	return x.pdf.convertHTML(ctx, w, sb.String())
}

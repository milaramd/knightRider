package report

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io"
	"math"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

//go:embed templates/*.html
var tmplFS embed.FS

var pageTmpl = template.Must(template.New("report.html").Funcs(template.FuncMap{
	"mm": func(p *float64) string {
		if p == nil {
			return "—"
		}
		return fmtMM(*p)
	},
}).ParseFS(tmplFS, "templates/report.html"))

type renderer struct{ pdf *Gotenberg }

// NewRenderer: gotenbergURL "" disables PDF (HTML + browser print only).
func NewRenderer(gotenbergURL string) Renderer {
	r := &renderer{}
	if gotenbergURL != "" {
		r.pdf = NewGotenberg(gotenbergURL)
	}
	return r
}

// UI labels (not claims: never rephrased).
var labels = map[string]map[string]string{
	"es": {
		"title": "Informe de neumáticos", "plate": "Matrícula", "vehicle": "Vehículo", "date": "Fecha",
		"overall": "Estado general", "wheels": "Profundidad por rueda", "recs": "Recomendaciones",
		"pattern": "Desgaste", "inner": "Int.", "center": "Centro", "outer": "Ext.", "min": "mín.",
		"legal": "mín. legal 1,6 mm", "change": "cambiar < 3 mm", "estimate": "Estimación",
		"tyre": "Neumático", "age": "años", "legend": "Verde > 4 mm · Ámbar 3–4 mm planificar · Naranja 1,6–3 mm cambiar · Rojo < 1,6 mm ilegal",
		"conv": "IZQ = lado del conductor", "print": "Imprimir / PDF",
		"note": "Las medidas automáticas son orientativas; el taller puede confirmarlas con profundímetro.",
	},
	"ca": {
		"title": "Informe de pneumàtics", "plate": "Matrícula", "vehicle": "Vehicle", "date": "Data",
		"overall": "Estat general", "wheels": "Profunditat per roda", "recs": "Recomanacions",
		"pattern": "Desgast", "inner": "Int.", "center": "Centre", "outer": "Ext.", "min": "mín.",
		"legal": "mín. legal 1,6 mm", "change": "canviar < 3 mm", "estimate": "Estimació",
		"tyre": "Pneumàtic", "age": "anys", "legend": "Verd > 4 mm · Ambre 3–4 mm planificar · Taronja 1,6–3 mm canviar · Vermell < 1,6 mm il·legal",
		"conv": "ESQ = costat del conductor", "print": "Imprimir / PDF",
		"note": "Les mesures automàtiques són orientatives; el taller les pot confirmar amb profundímetre.",
	},
}

var patternLabels = map[string]tmpl{
	"EVEN":      {"uniforme", "uniforme"},
	"INNER":     {"más por dentro (alineación)", "més per dins (alineació)"},
	"OUTER":     {"más por fuera (alineación)", "més per fora (alineació)"},
	"CENTER":    {"más por el centro (presión alta)", "més pel centre (pressió alta)"},
	"SHOULDERS": {"más por los lados (presión baja)", "més pels costats (pressió baixa)"},
	"UNKNOWN":   {"sin datos de 3 zonas", "sense dades de 3 zones"},
}

var sourceLabels = map[string]tmpl{
	"AUTO":      {"medido por IA", "mesurat per IA"},
	"CORRECTED": {"corregido en recepción", "corregit a recepció"},
	"MANUAL":    {"introducido a mano", "introduït a mà"},
	"GAUGE":     {"medido con profundímetro", "mesurat amb profundímetre"},
	"MISSING":   {"no medido", "no mesurat"},
}

var statusColor = map[schema.TreadStatus]string{
	schema.OK: "#2e9d57", schema.Plan: "#e0b000", schema.Change: "#e5731a", schema.Illegal: "#d62828", schema.Unknown: "#9aa0a6",
}

func pick(t tmpl, lang string) string {
	if lang == "ca" {
		return t.ca
	}
	return t.es
}

type wheelView struct {
	W        schema.WheelReport
	Name     string
	Status   string
	Color    string
	Source   string
	Pattern  string
	Diagram  template.HTML
	TyreLine string
}

type recView struct {
	schema.Recommendation
	Text string
}

type pageData struct {
	R       *schema.Report
	L       map[string]string
	Lang    string
	Overall string
	Color   string
	Car     template.HTML
	Wheels  []wheelView
	Recs    []recView
}

func (rr *renderer) HTML(ctx context.Context, w io.Writer, r *schema.Report) error {
	return pageTmpl.Execute(w, buildPage(r))
}

func (rr *renderer) PDF(ctx context.Context, w io.Writer, r *schema.Report) error {
	if rr.pdf == nil {
		return fmt.Errorf("pdf: Gotenberg disabled (set GOTENBERG_URL); use browser print: %w", schema.ErrNotImplemented)
	}
	var sb strings.Builder
	if err := rr.HTML(ctx, &sb, r); err != nil {
		return err
	}
	return rr.pdf.HTMLToPDF(ctx, w, sb.String())
}

func buildPage(r *schema.Report) pageData {
	lang := r.Lang
	if lang != "ca" {
		lang = "es"
	}
	d := pageData{R: r, L: labels[lang], Lang: lang, Overall: pick(statusNames[r.OverallStatus], lang), Color: statusColor[r.OverallStatus]}
	for _, pos := range schema.WheelPositions {
		wr, ok := r.Wheels[pos]
		if !ok {
			wr = schema.WheelReport{WheelPos: pos, Status: schema.Unknown, WearPattern: "UNKNOWN", TreadSource: "MISSING"}
		}
		src := pick(sourceLabels[wr.TreadSource], lang)
		if wr.TreadSource == "AUTO" && wr.TreadConfidence != nil {
			c := *wr.TreadConfidence
			lvl := map[string]tmpl{"h": {"alta", "alta"}, "m": {"media", "mitjana"}, "l": {"baja", "baixa"}}
			k := "l"
			if c >= 0.8 {
				k = "h"
			} else if c >= LowConfidence {
				k = "m"
			}
			src += " · " + pick(tmpl{"confianza ", "confiança "}, lang) + pick(lvl[k], lang)
		}
		v := wheelView{W: wr, Name: capFirst(pick(wheelNames[pos], lang)), Status: pick(statusNames[wr.Status], lang), Color: statusColor[wr.Status],
			Source: src, Pattern: pick(patternLabels[wr.WearPattern], lang), Diagram: WearDiagramSVG(wr, labels[lang])}
		if t := wr.Tyre; t != nil {
			parts := []string{}
			if t.Size != nil {
				parts = append(parts, *t.Size)
			}
			if t.LoadIndex != nil && t.SpeedSymbol != nil {
				parts = append(parts, fmt.Sprintf("%d%s", *t.LoadIndex, *t.SpeedSymbol))
			}
			if t.AgeYears != nil {
				parts = append(parts, fmt.Sprintf("%d %s", *t.AgeYears, labels[lang]["age"]))
			}
			v.TyreLine = strings.Join(parts, " · ")
		}
		d.Wheels = append(d.Wheels, v)
	}
	for _, rc := range r.Recommendations {
		t := rc.TextES
		if lang == "ca" && rc.TextCA != "" {
			t = rc.TextCA
		}
		d.Recs = append(d.Recs, recView{Recommendation: rc, Text: t})
	}
	d.Car = CarSVG(r)
	return d
}

// WearDiagramSVG draws the tread cross-section: three bars (inner, centre,
// outer) on a 0–8 mm scale with the 1.6 mm (legal) and 3 mm (change) lines.
// Bar colour = traffic light of that zone. Missing zone = grey hatched stub.
func WearDiagramSVG(w schema.WheelReport, L map[string]string) template.HTML {
	const W, H, top, base, maxMM = 200.0, 120.0, 10.0, 96.0, 8.0
	y := func(mm float64) float64 { return base - (math.Min(mm, maxMM)/maxMM)*(base-top) }
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="wear" viewBox="0 0 %.0f %.0f" width="%.0f" height="%.0f" role="img" aria-label="%s">`, W, H, W, H, template.HTMLEscapeString(L["pattern"]))
	fmt.Fprintf(&b, `<rect x="20" y="%.1f" width="170" height="%.1f" fill="#f3f4f6" rx="4"/>`, top, base-top)
	zones := []struct {
		v   *float64
		lbl string
	}{{w.InnerMM, L["inner"]}, {w.CenterMM, L["center"]}, {w.OuterMM, L["outer"]}}
	if w.InnerMM == nil && w.OuterMM == nil && w.CenterMM == nil && w.MinMM != nil {
		zones[1].v = w.MinMM
	}
	for i, z := range zones {
		x := 30.0 + float64(i)*55
		if z.v == nil {
			fmt.Fprintf(&b, `<rect x="%.0f" y="%.1f" width="40" height="4" fill="#9aa0a6"/>`, x, base-4)
			fmt.Fprintf(&b, `<text x="%.0f" y="%.1f" font-size="10" text-anchor="middle" fill="#555">—</text>`, x+20, base-8)
		} else {
			yy := y(*z.v)
			col := statusColor[classify(*z.v)]
			fmt.Fprintf(&b, `<rect x="%.0f" y="%.1f" width="40" height="%.1f" fill="%s" rx="2"/>`, x, yy, base-yy, col)
			fmt.Fprintf(&b, `<text x="%.0f" y="%.1f" font-size="11" text-anchor="middle" font-weight="bold">%s</text>`, x+20, yy-2, fmtMM(*z.v))
		}
		fmt.Fprintf(&b, `<text x="%.0f" y="%.0f" font-size="10" text-anchor="middle" fill="#333">%s</text>`, x+20, H-10, template.HTMLEscapeString(z.lbl))
	}
	for _, ln := range []struct {
		mm  float64
		col string
	}{{1.6, "#d62828"}, {3.0, "#e5731a"}} {
		fmt.Fprintf(&b, `<line x1="20" x2="190" y1="%.1f" y2="%.1f" stroke="%s" stroke-dasharray="4 3" stroke-width="1.2"/>`, y(ln.mm), y(ln.mm), ln.col)
		fmt.Fprintf(&b, `<text x="17" y="%.1f" font-size="9" text-anchor="end" fill="%s">%s</text>`, y(ln.mm)+3, ln.col, fmtMM(ln.mm))
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func classify(mm float64) schema.TreadStatus {
	switch {
	case mm < 1.6:
		return schema.Illegal
	case mm < 3.0:
		return schema.Change
	case mm <= 4.0:
		return schema.Plan
	}
	return schema.OK
}

// CarSVG: top view, front up, x=0 is the vehicle's LEFT (driver) side.
func CarSVG(r *schema.Report) template.HTML {
	pos := map[schema.WheelPos][2]float64{schema.FL: {18, 40}, schema.FR: {122, 40}, schema.RL: {18, 150}, schema.RR: {122, 150}}
	var b strings.Builder
	b.WriteString(`<svg class="car" viewBox="-30 0 220 230" width="220" height="230" role="img" aria-label="car">`)
	b.WriteString(`<rect x="35" y="15" width="90" height="200" rx="28" fill="#e8eaed" stroke="#5f6368"/>`)
	b.WriteString(`<rect x="48" y="60" width="64" height="40" rx="6" fill="#cfd8dc"/><polygon points="80,2 72,12 88,12" fill="#5f6368"/>`)
	for _, p := range schema.WheelPositions {
		wr := r.Wheels[p]
		xy := pos[p]
		txt := "—"
		if wr.MinMM != nil {
			txt = fmtMM(*wr.MinMM)
		}
		fmt.Fprintf(&b, `<rect x="%.0f" y="%.0f" width="20" height="40" rx="4" fill="%s"/>`, xy[0], xy[1], statusColor[wr.Status])
		tx := xy[0] - 4
		anchor := "end"
		if xy[0] > 80 {
			tx, anchor = xy[0]+24, "start"
		}
		fmt.Fprintf(&b, `<text x="%.0f" y="%.0f" font-size="11" text-anchor="%s" font-weight="bold">%s</text>`, tx, xy[1]+24, anchor, txt)
		fmt.Fprintf(&b, `<text x="%.0f" y="%.0f" font-size="9" text-anchor="middle" fill="#fff">%s</text>`, xy[0]+10, xy[1]+24, p)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func capFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

package report

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tread"
)

//go:embed templates/*.html assets/fonts/*.woff2
var assets embed.FS

var tpl = template.Must(template.New("customer.html").Funcs(template.FuncMap{
	"mm": func(p *float64) string {
		if p == nil {
			return "—"
		}
		return numES(*p)
	},
}).ParseFS(assets, "templates/*.html"))

// fontCSS inlines Fira Sans (OFL, the face RODI's PDFs use) so the HTML is
// self-contained: same look in Gotenberg, local Chrome and the phone.
var fontCSS = func() template.CSS {
	var b strings.Builder
	for _, w := range []int{300, 400, 600} {
		raw, err := assets.ReadFile(fmt.Sprintf("assets/fonts/fira-sans-latin-%d-normal.woff2", w))
		if err != nil {
			panic(err)
		}
		fmt.Fprintf(&b, "@font-face{font-family:'Fira Sans';font-style:normal;font-weight:%d;font-display:swap;src:url(data:font/woff2;base64,%s) format('woff2');}\n",
			w, base64.StdEncoding.EncodeToString(raw))
	}
	return template.CSS(b.String())
}()

// PDFConverter turns a self-contained HTML document into PDF bytes.
type PDFConverter interface {
	Convert(ctx context.Context, html []byte) ([]byte, error)
}

type renderer struct {
	pdf PDFConverter
}

// NewRenderer: gotenbergURL "" => local headless Chrome/Chromium if found
// (RODI_CHROME overrides the binary); if neither exists PDF() returns
// ErrNoPDFBackend and the customer uses the browser's print (same CSS).
func NewRenderer(gotenbergURL string) Renderer {
	return renderer{pdf: DefaultConverter(gotenbergURL)}
}

// NewRendererWith is for tests / custom backends.
func NewRendererWith(c PDFConverter) Renderer { return renderer{pdf: c} }

func (rd renderer) HTML(ctx context.Context, w io.Writer, r *schema.Report) error {
	return tpl.ExecuteTemplate(w, "customer.html", newView(r))
}

func (rd renderer) PDF(ctx context.Context, w io.Writer, r *schema.Report) error {
	if rd.pdf == nil {
		return ErrNoPDFBackend
	}
	var buf bytes.Buffer
	v := newView(r)
	v.Print = true
	if err := tpl.ExecuteTemplate(&buf, "customer.html", v); err != nil {
		return err
	}
	b, err := rd.pdf.Convert(ctx, buf.Bytes())
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// ---------- view model ----------

type kv struct{ Label, Value string }

type zoneBar struct {
	Label  string
	Text   string
	Y, H   float64 // SVG bar geometry
	Class  string
	Absent bool
}

type wheelView struct {
	Pos, Name, Short   string
	Abbr               string
	Inner, Center, Out string
	Min                string
	Status, StatusText string
	Source             string
	SourceClass        string
	Pattern            string
	Tyre               []kv
	Bars               []zoneBar
	Delta              string  // change since the previous visit ("" = no history column)
	Hist               string  // wear-history sentence for the detail card
	HistEst            bool    // Hist contains an estimate (badge)
	ChipX, ChipY       float64 // top-view diagram
	LabelX, LabelY     float64
	Anchor             string
}

type recView struct {
	Prio, PrioText, Scope, Text, Code string
	Estimate                          bool // text contains an assumption-based estimate (badge)
}

type view struct {
	Print       bool
	Lang        string
	Font        template.CSS
	Title       string
	Subtitle    string
	HeaderRight string
	Footer      string
	Rows        [][2]kv
	Summary     string
	Overall     string
	OverallText string
	Wheels      []wheelView
	HistHead    string // "" = no previous visit: no history column / lines
	Legend      []legendItem
	Front, Rear axleView
	Recs        []recView // page 1
	MoreRecs    []recView // continuation page, only when page 1 would overflow
	PageDetail  int
	PageSign    int
	HasAction   bool // any URGENT/ACTION rec => show accept/decline boxes
	Generated   string
	Element     string
	T           map[string]string
}

type axleView struct{ Status, Text, Diff string }

// legendItem is one traffic-light colour on page 2: the same status word as
// the table and the pills, its depth range and what to do.
type legendItem struct{ Class, Name, Range, Desc string }

var statusText = map[string]map[schema.TreadStatus]string{
	"es": {schema.OK: "Bien", schema.Plan: "Planificar cambio", schema.Change: "Cambiar", schema.Illegal: "Ilegal · no circular", schema.Unknown: "Sin medir"},
	"ca": {schema.OK: "Bé", schema.Plan: "Planificar canvi", schema.Change: "Canviar", schema.Illegal: "Il·legal · no circular", schema.Unknown: "Sense mesurar"},
}

var prioText = map[string]map[string]string{
	"es": {"URGENT": "Urgente", "ACTION": "Recomendado", "ADVICE": "Consejo", "INFO": "Información"},
	"ca": {"URGENT": "Urgent", "ACTION": "Recomanat", "ADVICE": "Consell", "INFO": "Informació"},
}

var patternText = map[string]map[string]string{
	"es": {"EVEN": "Desgaste uniforme", "INNER": "Más desgaste en el interior", "OUTER": "Más desgaste en el exterior",
		"CENTER": "Más desgaste en el centro", "SHOULDERS": "Más desgaste en los laterales", "UNKNOWN": "Patrón de desgaste no evaluado"},
	"ca": {"EVEN": "Desgast uniforme", "INNER": "Més desgast a l'interior", "OUTER": "Més desgast a l'exterior",
		"CENTER": "Més desgast al centre", "SHOULDERS": "Més desgast als laterals", "UNKNOWN": "Patró de desgast no avaluat"},
}

var labels = map[string]map[string]string{
	"es": {
		"title": "Informe de estado de los neumáticos", "subtitle": "Revisión de neumáticos a la entrada en taller",
		"header": "Informe de neumáticos", "footer": "Documento generado a partir de la medición de los neumáticos del vehículo.",
		"plate": "Matrícula", "date": "Fecha del informe", "vehicle": "Vehículo", "order": "Nº de orden", "color": "Color",
		"km": "Kilómetros", "client": "Cliente", "centre": "Centro", "summary": "Resumen", "page": "Página",
		"wheel": "Rueda", "inner": "Int.", "center": "Centro", "outer": "Ext.", "min": "Mínimo", "status": "Estado",
		"depth": "Profundidad del dibujo (mm)", "recs": "Recomendaciones", "detail": "Detalle por rueda",
		"howto": "Cómo leer este informe", "legal": "Mínimo legal 1,6 mm · neumático nuevo ≈ 8 mm",
		"source": "Origen del dato", "size": "Medida", "load": "Índice de carga", "speed": "Código de velocidad",
		"dot": "Fabricación (DOT)", "age": "Antigüedad", "years": "años", "front": "Eje delantero", "rear": "Eje trasero",
		"diff": "diferencia", "side": "IZQ = lado del conductor", "frontlbl": "DELANTE",
		"conf": "Conformidad del cliente", "conftext": "El cliente declara haber sido informado por el personal de Rodi Motor Services del estado de los neumáticos descrito en este informe y de las recomendaciones indicadas.",
		"accept": "Acepto la sustitución recomendada", "decline": "No deseo realizar la sustitución por ahora", "obs": "Observaciones",
		"customer": "Cliente", "reception": "Recepción · Rodi Motor Services", "name": "Nombre y apellidos", "id": "DNI / NIE", "sign": "Firma", "fecha": "Fecha",
		"l_ok": "más de 4 mm", "l_plan": "de 3 a 4 mm", "l_change": "de 1,6 a 3 mm", "l_illegal": "menos de 1,6 mm",
		"d_ok": "Sin acción.", "d_plan": "Legal. Conviene planificar el cambio.", "d_change": "Legal, pero la frenada en mojado empeora. Cambiar.", "d_illegal": "Por debajo del mínimo legal. No circular.",
		"note": "Las cifras indican el dibujo restante en cada zona de la banda de rodadura. El estado de cada rueda lo decide su zona más gastada. Los valores medidos por IA indican su nivel de confianza; los dudosos se confirman con profundímetro.",
		"none": "Sin recomendaciones.", "cont": "continuación", "more": "Continúa en la página siguiente.", "notyre": "Datos del flanco no leídos.", "zones": "Int. = lado interior (hacia el motor), Ext. = lado exterior (visible).",
		"change": "Cambio", "changenote": "Cambio = diferencia del mínimo con la visita anterior.",
	},
	"ca": {
		"title": "Informe d'estat dels pneumàtics", "subtitle": "Revisió de pneumàtics a l'entrada al taller",
		"header": "Informe de pneumàtics", "footer": "Document generat a partir de la mesura dels pneumàtics del vehicle.",
		"plate": "Matrícula", "date": "Data de l'informe", "vehicle": "Vehicle", "order": "Núm. d'ordre", "color": "Color",
		"km": "Quilòmetres", "client": "Client", "centre": "Centre", "summary": "Resum", "page": "Pàgina",
		"wheel": "Roda", "inner": "Int.", "center": "Centre", "outer": "Ext.", "min": "Mínim", "status": "Estat",
		"depth": "Profunditat del dibuix (mm)", "recs": "Recomanacions", "detail": "Detall per roda",
		"howto": "Com llegir aquest informe", "legal": "Mínim legal 1,6 mm · pneumàtic nou ≈ 8 mm",
		"source": "Origen de la dada", "size": "Mida", "load": "Índex de càrrega", "speed": "Codi de velocitat",
		"dot": "Fabricació (DOT)", "age": "Antiguitat", "years": "anys", "front": "Eix davanter", "rear": "Eix posterior",
		"diff": "diferència", "side": "ESQ = costat del conductor", "frontlbl": "DAVANT",
		"conf": "Conformitat del client", "conftext": "El client declara haver estat informat pel personal de Rodi Motor Services de l'estat dels pneumàtics descrit en aquest informe i de les recomanacions indicades.",
		"accept": "Accepto la substitució recomanada", "decline": "No vull fer la substitució de moment", "obs": "Observacions",
		"customer": "Client", "reception": "Recepció · Rodi Motor Services", "name": "Nom i cognoms", "id": "DNI / NIE", "sign": "Signatura", "fecha": "Data",
		"l_ok": "més de 4 mm", "l_plan": "de 3 a 4 mm", "l_change": "d'1,6 a 3 mm", "l_illegal": "menys d'1,6 mm",
		"d_ok": "Cap acció.", "d_plan": "Legal. Convé planificar el canvi.", "d_change": "Legal, però la frenada en mullat empitjora. Canviar.", "d_illegal": "Per sota del mínim legal. No circular.",
		"note": "Les xifres indiquen el dibuix restant a cada zona de la banda de rodolament. L'estat de cada roda el decideix la zona més gastada. Els valors mesurats per IA indiquen el seu nivell de confiança; els dubtosos es confirmen amb profundímetre.",
		"none": "Sense recomanacions.", "cont": "continuació", "more": "Continua a la pàgina següent.", "notyre": "Dades del flanc no llegides.", "zones": "Int. = costat interior (cap al motor), Ext. = costat exterior (visible).",
		"change": "Canvi", "changenote": "Canvi = diferència del mínim amb la visita anterior.",
	},
}

var wheelNameCap = map[string]map[schema.WheelPos]string{
	"es": {schema.FL: "Delantera izquierda", schema.FR: "Delantera derecha", schema.RL: "Trasera izquierda", schema.RR: "Trasera derecha"},
	"ca": {schema.FL: "Davantera esquerra", schema.FR: "Davantera dreta", schema.RL: "Posterior esquerra", schema.RR: "Posterior dreta"},
}

var wheelAbbr = map[string]map[schema.WheelPos]string{
	"es": {schema.FL: "del. izq.", schema.FR: "del. der.", schema.RL: "tras. izq.", schema.RR: "tras. der."},
	"ca": {schema.FL: "dav. esq.", schema.FR: "dav. dreta", schema.RL: "post. esq.", schema.RR: "post. dreta"},
}

// Top-view diagram geometry (viewBox 0 0 220 300, front at the top, x=0 = vehicle LEFT).
var chipPos = map[schema.WheelPos][4]float64{ // chipX, chipY, labelX, labelY
	schema.FL: {58, 82, 38, 76}, schema.FR: {162, 82, 182, 76},
	schema.RL: {58, 226, 38, 220}, schema.RR: {162, 226, 182, 220},
}

func statusClass(s schema.TreadStatus) string { return strings.ToLower(string(s)) }

func sourceBadge(lang string, src string, conf *float64) (string, string) {
	es := lang != "ca"
	pick := func(a, b string) string {
		if es {
			return a
		}
		return b
	}
	switch src {
	case "AUTO":
		lvl := ""
		if conf != nil {
			switch {
			case *conf >= 0.8:
				lvl = pick(" · confianza alta", " · confiança alta")
			case *conf >= 0.5:
				lvl = pick(" · confianza media", " · confiança mitjana")
			default:
				lvl = pick(" · confianza baja", " · confiança baixa")
			}
		}
		cls := "src-ai"
		if conf != nil && *conf < 0.5 {
			cls = "src-low"
		}
		return pick("medido por IA", "mesurat per IA") + lvl, cls
	case "GAUGE":
		return pick("medido con profundímetro", "mesurat amb profundímetre"), "src-gauge"
	case "CORRECTED":
		return pick("IA corregido en recepción", "IA corregit a recepció"), "src-manual"
	case "MANUAL":
		return pick("introducido en recepción", "introduït a recepció"), "src-manual"
	}
	return pick("sin medir", "sense mesurar"), "src-missing"
}

func newView(r *schema.Report) *view {
	lang := r.Lang
	if lang != "ca" {
		lang = "es"
	}
	T := labels[lang]
	str := func(p *string) string {
		if p == nil || *p == "" {
			return ""
		}
		return *p
	}
	plate := str(r.Vehicle.Plate)
	date := r.RefDate
	if t, err := time.Parse("2006-01-02", r.RefDate); err == nil {
		date = t.Format("02/01/2006")
	}
	km := ""
	if r.Vehicle.OdometerKM != nil {
		km = fmt.Sprintf("%s km", thousandsES(*r.Vehicle.OdometerKM))
	}
	v := &view{
		Lang: lang, Font: fontCSS, T: T,
		Title: T["title"], Subtitle: T["subtitle"],
		HeaderRight: strings.TrimSpace(T["header"] + " · " + plate),
		Footer:      T["footer"],
		Rows: [][2]kv{
			{{T["plate"], plate}, {T["date"], date}},
			{{T["vehicle"], str(r.Vehicle.MakeModel)}, {T["order"], str(r.Vehicle.OrderNo)}},
			{{T["color"], str(r.Vehicle.Color)}, {T["km"], km}},
			{{T["client"], ""}, {T["centre"], str(r.Vehicle.Centre)}},
		},
		Summary:     r.SummaryES,
		Overall:     statusClass(r.OverallStatus),
		OverallText: statusText[lang][r.OverallStatus],
		Generated:   r.GeneratedAt,
		Element:     r.Element,
	}
	if plate == "" {
		v.HeaderRight = T["header"]
	}
	if lang == "ca" || v.Summary == "" {
		v.Summary = summaryText(r, lang)
	}
	for _, pos := range schema.WheelPositions {
		w, ok := r.Wheels[pos]
		if !ok {
			w = schema.WheelReport{WheelPos: pos, Status: schema.Unknown, TreadSource: "MISSING", WearPattern: "UNKNOWN"}
		}
		src, cls := sourceBadge(lang, w.TreadSource, w.TreadConfidence)
		cp := chipPos[pos]
		wv := wheelView{
			Pos: string(pos), Name: wheelNameCap[lang][pos], Short: string(pos), Abbr: wheelAbbr[lang][pos],
			Inner: fmtMM(w.InnerMM), Center: fmtMM(w.CenterMM), Out: fmtMM(w.OuterMM), Min: fmtMM(w.MinMM),
			Status: statusClass(w.Status), StatusText: statusText[lang][w.Status],
			Source: src, SourceClass: cls, Pattern: patternText[lang][w.WearPattern],
			ChipX: cp[0], ChipY: cp[1], LabelX: cp[2], LabelY: cp[3], Anchor: "end",
		}
		if pos == schema.FR || pos == schema.RR {
			wv.Anchor = "start"
		}
		if h := r.History; h != nil {
			wv.Delta = "—"
			if ww, ok := h.Wheels[pos]; ok {
				wv.Delta = signedMM(ww.DeltaMM)
				if ww.TyreChanged {
					wv.Delta = map[string]string{"es": "otro neum.", "ca": "altre pneum."}[lang]
				}
				wv.Hist, wv.HistEst = ww.TextES, ww.MMPerMonth != nil
				if lang == "ca" && ww.TextCA != "" {
					wv.Hist = ww.TextCA
				}
			}
		}
		// Bars: inner, centre, outer. Vehicle-left wheels have the outer zone on
		// the diagram's left; we keep a fixed Int/Centro/Ext order for reading.
		for _, z := range []struct {
			l string
			p *float64
		}{{T["inner"], w.InnerMM}, {T["center"], w.CenterMM}, {T["outer"], w.OuterMM}} {
			b := zoneBar{Label: z.l, Text: fmtMM(z.p)}
			if z.p == nil {
				b.Absent = true
			} else {
				h := *z.p / 9.0 * 72 // 0..9 mm -> 0..72 px
				if h > 72 {
					h = 72
				}
				if h < 1.5 {
					h = 1.5
				}
				b.H, b.Y = h, 84-h
				b.Class = statusClass(tread.Classify(*z.p))
			}
			wv.Bars = append(wv.Bars, b)
		}
		if t := w.Tyre; t != nil {
			add := func(l, val string) {
				if val != "" {
					wv.Tyre = append(wv.Tyre, kv{l, val})
				}
			}
			add(T["size"], str(t.Size))
			if t.LoadIndex != nil {
				add(T["load"], fmt.Sprint(*t.LoadIndex))
			}
			add(T["speed"], str(t.SpeedSymbol))
			if t.DOTWeek != nil && t.DOTYear != nil {
				add(T["dot"], fmt.Sprintf("%02d/%d", *t.DOTWeek, *t.DOTYear))
			}
			if t.AgeYears != nil {
				add(T["age"], fmt.Sprintf("%d %s", *t.AgeYears, T["years"]))
			}
		}
		v.Wheels = append(v.Wheels, wv)
	}
	ax := func(k string) axleView {
		a := r.Axles[k]
		av := axleView{Status: statusClass(a.Status), Text: statusText[lang][a.Status]}
		if a.Status == "" {
			av.Status, av.Text = "unknown", statusText[lang][schema.Unknown]
		}
		if a.DiffMM != nil {
			av.Diff = fmt.Sprintf("%s %s mm", T["diff"], numES(*a.DiffMM))
		}
		return av
	}
	if h := r.History; h != nil {
		v.HistHead = h.TextES
		if lang == "ca" && h.TextCA != "" {
			v.HistHead = h.TextCA
		}
	}
	v.Front, v.Rear = ax("front"), ax("rear")
	for _, rc := range r.Recommendations {
		text := rc.TextES
		if lang == "ca" && rc.TextCA != "" {
			text = rc.TextCA
		}
		v.HasAction = v.HasAction || rc.Priority == "URGENT" || rc.Priority == "ACTION"
		v.Recs = append(v.Recs, recView{Prio: strings.ToLower(rc.Priority), PrioText: prioText[lang][rc.Priority], Scope: rc.Scope, Text: text, Code: rc.Code, Estimate: rc.Estimate})
	}
	for _, l := range []struct {
		st  schema.TreadStatus
		key string
	}{{schema.OK, "ok"}, {schema.Plan, "plan"}, {schema.Change, "change"}, {schema.Illegal, "illegal"}} {
		v.Legend = append(v.Legend, legendItem{Class: l.key, Name: statusText[lang][l.st], Range: T["l_"+l.key], Desc: T["d_"+l.key]})
	}
	budget := page1RecBudgetMM
	if v.HistHead != "" {
		budget -= page1HistNoteMM
	}
	v.Recs, v.MoreRecs = splitRecs(v.Recs, budget)
	v.PageDetail, v.PageSign = 2, 3
	if len(v.MoreRecs) > 0 {
		v.PageDetail, v.PageSign = 3, 4
	}
	return v
}

// page1RecBudgetMM is the vertical space left for recommendations on page 1
// (A4 minus header, vehicle table, summary/diagram block and footer). Measured
// on rendered samples; conservative so a rec never runs under the footer.
const page1RecBudgetMM = 50.0

// page1HistNoteMM: the history column note adds up to two lines under the table.
const page1HistNoteMM = 9.0

// splitRecs keeps recs on page 1 while their estimated height fits; the rest
// go to a continuation page. Estimate: ~100 chars per line in the 140 mm text
// column at 10 pt, 5 mm per line, 4.6 mm row padding.
func splitRecs(recs []recView, budget float64) ([]recView, []recView) {
	used := 0.0
	for i, r := range recs {
		lines := (len([]rune(r.Text)) + 99) / 100
		h := 4.6 + 5.0*float64(lines)
		if used+h > budget {
			return recs[:i], recs[i:]
		}
		used += h
	}
	return recs, nil
}

func fmtMM(p *float64) string {
	if p == nil {
		return "—"
	}
	return numES(*p)
}

func thousandsES(n int) string {
	s := fmt.Sprint(n)
	var out []string
	for len(s) > 3 {
		out = append([]string{s[len(s)-3:]}, out...)
		s = s[:len(s)-3]
	}
	out = append([]string{s}, out...)
	return strings.Join(out, ".")
}

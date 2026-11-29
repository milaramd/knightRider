package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/report/explain"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
)

// L4 routes (merged review: engine + RODI-style HTML/PDF from option A,
// public token endpoint + finalize + React page from option B, optional
// guarded LLM rephrase at finalize from option C).
//
//	POST /api/v1/report/render?format=json|html|pdf&lang=&ref_date=&element=  stateless, body = rodi.report-input.v1 (no DB: demo path)
//	GET  /api/v1/inspections/{id}/report[.html|.pdf]   staff: frozen CUSTOMER report, else live draft
//	POST /api/v1/inspections/{id}/finalize             freeze a new CUSTOMER version, emit report.ready, return public_url for the QR
//	GET  /api/v1/reports?limit=50                      staff: finalized CUSTOMER reports, newest first (Informes log)
//	GET  /api/v1/public/{token}                        customer JSON for the React page /r/{token}
//	GET  /api/v1/public/{token}/report.html|.pdf       RODI-style document (print / download)
//
// /r/{token} itself is served by the SPA (web/src/screens/CustomerReport.tsx).
//
// Token rules (option B):
//   - inspections.public_token is 16 random bytes, base32 lower without
//     padding = 26 chars [a-z2-7] (128 bits): enumeration is pointless.
//   - Anything not of that shape is rejected before touching the DB, with the
//     same 404 body as an unknown token (no oracle).
//   - The public payload holds only customer content (no inspection UUID,
//     media, damages or staff); responses are no-store / noindex /
//     no-referrer. TODO(owner): expiry and revocation.

var (
	tokenRe    = regexp.MustCompile(`^[a-z2-7]{26}$`)
	demoTokRe  = regexp.MustCompile(`^demo-([a-z0-9-]{1,48})$`)
	errNoToken = errors.New("informe no encontrado")
)

// PublicReport is the body of GET /api/v1/public/{token} (TS: PublicReport).
type PublicReport struct {
	Schema      string         `json:"schema"` // rodi.public-report.v1
	Report      *schema.Report `json:"report"`
	Draft       bool           `json:"draft"` // not finalized yet: values may still change
	Demo        bool           `json:"demo"`  // built from RODI_DEMO_DIR fixtures, not a real car
	InspectedAt *time.Time     `json:"inspected_at"`
	HTMLURL     string         `json:"html_url"` // RODI-style document (server template)
	PDFURL      *string        `json:"pdf_url"`  // null when no PDF backend (Gotenberg/Chrome)
}

func (s *Server) registerReport(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/report/render", s.renderStateless)
	for _, f := range []string{"", ".html", ".pdf"} {
		f := f
		mux.HandleFunc("GET /api/v1/inspections/{id}/report"+f, s.needDB(func(w http.ResponseWriter, r *http.Request) {
			rep, draft, err := s.customerReport(r.Context(), r.PathValue("id"), r.URL.Query().Get("lang"))
			if err != nil {
				writeErr(w, 404, err)
				return
			}
			w.Header().Set("X-Rodi-Draft", map[bool]string{true: "1", false: "0"}[draft])
			s.writeReport(w, r, rep, f)
		}))
	}
	mux.HandleFunc("POST /api/v1/inspections/{id}/finalize", s.needDB(s.finalize)) // + L5 INTAKE (finalize_intake.go)
	s.registerIntakeDocs(mux)
	mux.HandleFunc("GET /api/v1/reports", s.needDB(s.listReports))
	mux.HandleFunc("GET /api/v1/public/{token}", s.getPublic)
	mux.HandleFunc("GET /api/v1/public/{token}/report.html", s.getPublicDoc(".html"))
	mux.HandleFunc("GET /api/v1/public/{token}/report.pdf", s.getPublicDoc(".pdf"))
}

func publicHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

func (s *Server) engine() report.Engine {
	if s.ReportEngine != nil {
		return s.ReportEngine
	}
	return report.NewEngine()
}

func (s *Server) renderer() report.Renderer {
	if s.ReportRenderer != nil {
		return s.ReportRenderer
	}
	return report.NewRenderer("")
}

// publicReport resolves a token: demo fixture, latest finalized CUSTOMER
// report, or (not finalized yet) a live draft from the current rows.
func (s *Server) publicReport(ctx context.Context, token, lang string) (*PublicReport, error) {
	if m := demoTokRe.FindStringSubmatch(token); m != nil && s.DemoDir != "" {
		f := filepath.Join(s.DemoDir, m[1]+".json")
		if _, err := os.Stat(f); err != nil {
			return nil, errNoToken
		}
		in, err := grade.LoadReportInput(f, time.Now().UTC().Truncate(24*time.Hour))
		if err != nil {
			return nil, err
		}
		grade.DecodeRawTyres(ctx, s.Decoder, in)
		in.Element = token
		if lang != "" {
			in.Lang = lang
		}
		rep, err := s.engine().Build(ctx, *in)
		if err != nil {
			return nil, err
		}
		return &PublicReport{Schema: "rodi.public-report.v1", Report: rep, Demo: true}, nil
	}
	if !tokenRe.MatchString(token) || s.Store == nil {
		return nil, errNoToken
	}
	insp, err := s.Store.InspectionByToken(ctx, token)
	if err != nil {
		return nil, errNoToken
	}
	rep, draft, err := s.customerReport(ctx, insp.ID, lang)
	if err != nil {
		return nil, err
	}
	rep.Element = "" // the element id is the inspection UUID: keep it private
	t := insp.StartedAt
	return &PublicReport{Schema: "rodi.public-report.v1", Report: rep, Draft: draft, InspectedAt: &t}, nil
}

// customerReport returns the latest stored CUSTOMER report, or a live draft.
// lang only changes the rendered document; the JSON carries text_es and text_ca.
func (s *Server) customerReport(ctx context.Context, inspectionID, lang string) (*schema.Report, bool, error) {
	agg, err := s.Store.GetAggregate(ctx, inspectionID)
	if err != nil {
		return nil, false, err
	}
	if b, ok := agg.Reports["CUSTOMER"]; ok {
		var rep schema.Report
		if err := json.Unmarshal(b, &rep); err == nil {
			if lang == "ca" || lang == "es" {
				rep.Lang = lang
			}
			return &rep, false, nil
		}
	}
	rep, err := s.buildFromAggregate(ctx, agg, lang)
	return rep, true, err
}

func (s *Server) buildFromAggregate(ctx context.Context, agg *store.Aggregate, lang string) (*schema.Report, error) {
	plate := agg.Plate
	in, err := report.InputFromStored(agg.ID, schema.Vehicle{Plate: &plate}, report.Stored{
		Tyres: agg.Tyres, Tread: agg.Tread, TyreSource: agg.TyreSource, TreadSource: agg.TreadSource,
	}, time.Now().UTC().Truncate(24*time.Hour))
	if err != nil {
		return nil, err
	}
	if lang != "" {
		in.Lang = lang
	}
	in.Previous = s.previousVisit(ctx, agg)
	// The tread values are from the inspection's own day: the wear interval
	// ends there, not on the (possibly later) day the report is built.
	in.InspectedAt = agg.StartedAt.In(madrid)
	return s.engine().Build(ctx, in)
}

// madrid: visit dates are shown as the workshop's calendar day.
var madrid = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Madrid"); err == nil {
		return l
	}
	return time.UTC
}()

// previousVisit finds the same car's last finalized visit with tread values
// (wear history). A failed lookup never blocks the report: no history then.
func (s *Server) previousVisit(ctx context.Context, agg *store.Aggregate) *report.PreviousVisit {
	if strings.TrimSpace(agg.Plate) == "" {
		return nil
	}
	before := agg.StartedAt.Add(-report.MinHistoryDays * 24 * time.Hour)
	p, err := s.Store.PreviousCustomerReport(ctx, agg.Plate, agg.ID, before)
	if err != nil || p == nil {
		if err != nil && s.Log != nil {
			s.Log.Warn("wear history lookup", "inspection", agg.ID, "err", err)
		}
		return nil
	}
	var prev schema.Report
	if err := json.Unmarshal(p.Data, &prev); err != nil {
		return nil
	}
	return report.PreviousFromReport(p.StartedAt.In(madrid), &prev)
}

func (s *Server) getPublic(w http.ResponseWriter, r *http.Request) {
	publicHeaders(w)
	token := r.PathValue("token")
	pr, err := s.publicReport(r.Context(), token, "")
	if err != nil {
		if !errors.Is(err, errNoToken) && s.Log != nil {
			s.Log.Error("public report", "err", err)
		}
		writeErr(w, http.StatusNotFound, errNoToken)
		return
	}
	pr.HTMLURL = "/api/v1/public/" + token + "/report.html"
	if s.ReportPDF {
		u := "/api/v1/public/" + token + "/report.pdf"
		pr.PDFURL = &u
	}
	writeJSON(w, 200, pr)
}

func (s *Server) getPublicDoc(format string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		publicHeaders(w)
		pr, err := s.publicReport(r.Context(), r.PathValue("token"), r.URL.Query().Get("lang"))
		if err != nil {
			writeErr(w, http.StatusNotFound, errNoToken)
			return
		}
		s.writeReport(w, r, pr.Report, format)
	}
}

// finalize freezes the customer report (new version in `reports`) and returns
// the public link for the Deliver screen's QR. When a Rephraser is configured
// (RODI_LLM_URL), the frozen texts go through the guarded rephrase once here,
// never on page views. It also freezes the L5 intake sheet (kind INTAKE) when a
// reviewed intake is posted or damages exist: see finalize_intake.go.
func (s *Server) finalize(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reviewed, err := readFinalizeBody(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	agg, err := s.Store.GetAggregate(r.Context(), id)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	// A check-out has no tyres and no customer report: it ends with the
	// comparison (COMPARE). Refused so no empty report shows up in Informes.
	if agg.Kind == "CHECKOUT" {
		writeCode(w, 422, finalizeCheckout, fmt.Errorf("inspection %s is a check-out: it ends with the comparison, not a customer report", id))
		return
	}
	rep, err := s.buildFromAggregate(r.Context(), agg, "")
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	var audit []explain.RephraseAudit
	if s.Rephraser != nil {
		audit = explain.Report(r.Context(), s.Rephraser, rep)
	}
	v, err := s.Store.SaveReport(r.Context(), id, "CUSTOMER", rep)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	pub := s.publicURL(r, agg.PublicToken)
	data, _ := json.Marshal(map[string]any{"kind": "CUSTOMER", "version": v, "html_url": pub})
	ev := events.Event{Type: events.ReportReady, InspectionID: id, Data: data}
	if eid, err := s.Store.AppendEvent(r.Context(), ev, "api"); err == nil {
		ev.ID = eid
	}
	if s.Broker != nil {
		s.Broker.Publish(ev)
	}
	// L5: intake sheet next to the customer report (staff document, not public).
	fresh, stored, err := intakeForFinalize(agg, reviewed)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var intakeDoc *schema.Intake
	var intakeVersion int
	var intakeURL *string
	if fresh != nil {
		if intakeVersion, err = s.saveIntake(r.Context(), id, fresh); err != nil {
			writeErr(w, 500, err)
			return
		}
		intakeDoc = fresh
	} else {
		intakeDoc = stored
	}
	if intakeDoc != nil {
		u := "/api/v1/inspections/" + id + "/intake.html"
		intakeURL = &u
	}
	writeJSON(w, 200, map[string]any{"report": rep, "version": v, "public_token": agg.PublicToken,
		"public_url": pub, "rephrase_audit": audit,
		"intake": intakeDoc, "intake_version": intakeVersion, "intake_url": intakeURL})
}

// ReportListItem is one row of GET /api/v1/reports (TS: ReportListItem).
type ReportListItem struct {
	store.ReportSummary
	PublicURL string `json:"public_url"`
}

const (
	defaultReportLimit = 50
	maxReportLimit     = 200
)

// listReports is the staff "Informes" log: latest finalized CUSTOMER report
// per inspection, newest first. ?limit= defaults to 50, capped at 200.
func (s *Server) listReports(w http.ResponseWriter, r *http.Request) {
	limit := defaultReportLimit
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 {
			writeErr(w, 400, errors.New("limit must be a positive integer"))
			return
		}
		limit = min(n, maxReportLimit)
	}
	rows, err := s.Store.ListReports(r.Context(), limit)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	out := make([]ReportListItem, 0, len(rows))
	for _, x := range rows {
		out = append(out, ReportListItem{ReportSummary: x, PublicURL: s.publicURL(r, x.PublicToken)})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"reports": out})
}

// publicURL is what the QR encodes. RODI_PUBLIC_URL (e.g. the cloudflared
// hostname) wins: the receptionist's tailnet name is not reachable from the
// customer's phone.
func (s *Server) publicURL(r *http.Request, token string) string {
	base := strings.TrimRight(s.PublicBaseURL, "/")
	if base == "" {
		proto := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			proto = "https"
		}
		host := r.Header.Get("X-Forwarded-Host")
		if host == "" {
			host = r.Host
		}
		base = proto + "://" + host
	}
	return base + "/r/" + token
}

func (s *Server) renderStateless(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	ref := time.Now().UTC().Truncate(24 * time.Hour)
	if d := r.URL.Query().Get("ref_date"); d != "" {
		if t, err := time.Parse("2006-01-02", d); err == nil {
			ref = t
		}
	}
	// Same parser as rodi-grade, so API and grader read inputs identically.
	in, err := grade.ParseReportInput(body, ref)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	grade.DecodeRawTyres(r.Context(), s.Decoder, in)
	in.Element = grade.SafeID(r.URL.Query().Get("element"))
	if l := r.URL.Query().Get("lang"); l != "" {
		in.Lang = l
	}
	rep, err := s.engine().Build(r.Context(), *in)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	format := "." + r.URL.Query().Get("format")
	if format == ".json" || format == "." {
		format = ""
	}
	s.writeReport(w, r, rep, format)
}

func (s *Server) writeReport(w http.ResponseWriter, r *http.Request, rep *schema.Report, format string) {
	if l := r.URL.Query().Get("lang"); (l == "ca" || l == "es") && format != "" {
		cp := *rep
		cp.Lang = l
		rep = &cp
	}
	switch format {
	case ".html":
		var b bytes.Buffer
		if err := s.renderer().HTML(r.Context(), &b, rep); err != nil {
			writeErr(w, 500, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(b.Bytes())
	case ".pdf":
		var b bytes.Buffer
		if err := s.renderer().PDF(r.Context(), &b, rep); err != nil {
			code := 502
			if errors.Is(err, report.ErrNoPDFBackend) {
				code = 503
			}
			writeErr(w, code, err)
			return
		}
		name := "informe-neumaticos"
		if rep.Vehicle.Plate != nil {
			name += "-" + strings.ReplaceAll(*rep.Vehicle.Plate, " ", "")
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `inline; filename="`+name+`.pdf"`)
		_, _ = w.Write(b.Bytes())
	default:
		writeJSON(w, 200, rep)
	}
}

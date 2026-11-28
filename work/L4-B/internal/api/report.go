package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
)

// L4 routes. The customer page /r/{token} (React) reads GET /api/v1/public/{token}.
//
// Token rules:
//   - inspections.public_token is 16 random bytes (crypto/rand), base32 lower
//     without padding = 26 chars [a-z2-7]. 128 bits: enumeration is pointless,
//     so there is no rate limiter in the scaffold.
//   - Anything that is not exactly that shape is rejected before touching the
//     DB, with the same 404 body as an unknown token (no oracle).
//   - The public payload holds only customer-facing content: no inspection
//     UUID, no media, no damages, no staff names.
//   - Responses are no-store / noindex; the SPA sets referrer=no-referrer so the
//     token never leaks to a third party through the Referer header.
//   - TODO(owner): expiry (e.g. 90 days after finished_at) and revocation.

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
	Demo        bool           `json:"demo"`  // built from testdata/l4 (RODI_DEMO_DIR), not a real car
	InspectedAt *time.Time     `json:"inspected_at"`
	HTMLURL     string         `json:"html_url"` // no-JS twin (server template)
	PDFURL      *string        `json:"pdf_url"`  // null when Gotenberg is not configured
}

func publicHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

func (s *Server) engine() report.Engine {
	if s.Report == nil {
		s.Report = report.NewEngine()
	}
	return s.Report
}

func (s *Server) renderer() report.Renderer {
	if s.Renderer == nil {
		s.Renderer = report.NewRenderer("")
	}
	return s.Renderer
}

// publicReport resolves a token to a report: demo fixture, latest finalized
// CUSTOMER report, or (not finalized yet) a live draft from the current rows.
func (s *Server) publicReport(r *http.Request, token string) (*PublicReport, error) {
	ctx := r.Context()
	if m := demoTokRe.FindStringSubmatch(token); m != nil && s.DemoDir != "" {
		f := filepath.Join(s.DemoDir, m[1]+".json")
		if _, err := os.Stat(f); err != nil {
			return nil, errNoToken
		}
		in, err := grade.LoadReportInputWith(ctx, f, time.Now().UTC(), s.Decoder)
		if err != nil {
			return nil, err
		}
		in.Element = token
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
	rep, draft, err := s.customerReport(r, insp.ID)
	if err != nil {
		return nil, err
	}
	rep.Element = "" // the element id is the inspection UUID: keep it private
	t := insp.StartedAt
	return &PublicReport{Schema: "rodi.public-report.v1", Report: rep, Draft: draft, InspectedAt: &t}, nil
}

// customerReport returns the latest stored CUSTOMER report, or a live draft.
func (s *Server) customerReport(r *http.Request, inspectionID string) (*schema.Report, bool, error) {
	agg, err := s.Store.GetAggregate(r.Context(), inspectionID)
	if err != nil {
		return nil, false, err
	}
	if b, ok := agg.Reports["CUSTOMER"]; ok {
		var rep schema.Report
		if err := json.Unmarshal(b, &rep); err == nil {
			return &rep, false, nil
		}
	}
	rep, err := s.buildFromAggregate(r, agg)
	return rep, true, err
}

func (s *Server) buildFromAggregate(r *http.Request, agg *store.Aggregate) (*schema.Report, error) {
	plate := agg.Plate
	in, err := report.InputFromStored(agg.ID, schema.Vehicle{Plate: &plate}, report.Stored{
		Tyres: agg.Tyres, Tread: agg.Tread, TyreSource: agg.TyreSource, TreadSource: agg.TreadSource,
	}, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return s.engine().Build(r.Context(), in)
}

func (s *Server) getPublic(w http.ResponseWriter, r *http.Request) {
	publicHeaders(w)
	token := r.PathValue("token")
	pr, err := s.publicReport(r, token)
	if err != nil {
		if !errors.Is(err, errNoToken) {
			s.Log.Error("public report", "err", err)
		}
		writeErr(w, http.StatusNotFound, errNoToken)
		return
	}
	pr.HTMLURL = "/api/v1/public/" + token + "/html"
	if s.GotenbergURL != "" {
		u := "/api/v1/public/" + token + "/pdf"
		pr.PDFURL = &u
	}
	writeJSON(w, 200, pr)
}

func (s *Server) getPublicHTML(w http.ResponseWriter, r *http.Request) {
	publicHeaders(w)
	pr, err := s.publicReport(r, r.PathValue("token"))
	if err != nil {
		http.Error(w, errNoToken.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.renderer().HTML(r.Context(), w, pr.Report); err != nil {
		s.Log.Error("render html", "err", err)
	}
}

func (s *Server) getPublicPDF(w http.ResponseWriter, r *http.Request) {
	publicHeaders(w)
	pr, err := s.publicReport(r, r.PathValue("token"))
	if err != nil {
		writeErr(w, http.StatusNotFound, errNoToken)
		return
	}
	s.writePDF(w, r, pr.Report)
}

func (s *Server) writePDF(w http.ResponseWriter, r *http.Request, rep *schema.Report) {
	var buf bytes.Buffer
	if err := s.renderer().PDF(r.Context(), &buf, rep); err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, report.ErrPDFDisabled) {
			code = http.StatusNotImplemented
		}
		writeErr(w, code, err)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `inline; filename="informe-neumaticos.pdf"`)
	_, _ = w.Write(buf.Bytes())
}

// ---------- staff routes ----------

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	rep, draft, err := s.customerReport(r, r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	w.Header().Set("X-Rodi-Draft", map[bool]string{true: "1", false: "0"}[draft])
	writeJSON(w, 200, rep)
}

func (s *Server) getReportPDF(w http.ResponseWriter, r *http.Request) {
	rep, _, err := s.customerReport(r, r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	s.writePDF(w, r, rep)
}

// finalize freezes the customer report (new version in `reports`) and returns
// the public link for the Deliver screen's QR.
// TODO(L5): also render rodi.intake.v1 here (kind INTAKE).
func (s *Server) finalize(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	agg, err := s.Store.GetAggregate(r.Context(), id)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	rep, err := s.buildFromAggregate(r, agg)
	if err != nil {
		writeErr(w, 500, err)
		return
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
	s.Broker.Publish(ev)
	writeJSON(w, 200, map[string]any{"report": rep, "version": v, "public_token": agg.PublicToken, "public_url": pub})
}

// publicURL is what the QR encodes. RODI_PUBLIC_URL (e.g. the cloudflared
// hostname) wins, because the receptionist's tailnet name is not reachable
// from the customer's phone.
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

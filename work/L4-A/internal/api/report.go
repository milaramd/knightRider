package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tread"
)

// L4 routes (option A: server-side html/template, one template for the
// customer page /r/{token} and the PDF).
//
//	POST /api/v1/report/render?format=json|html|pdf   stateless: body = rodi.report-input.v1
//	GET  /api/v1/inspections/{id}/report[.html|.pdf]  from the DB aggregate
//	GET  /api/v1/public/{token}/report[.html|.pdf]    customer, unguessable token
//	GET  /r/{token}                                   customer page (same HTML)
func (s *Server) registerReport(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/report/render", s.renderStateless)
	for _, f := range []string{"", ".html", ".pdf"} {
		f := f
		mux.HandleFunc("GET /api/v1/inspections/{id}/report"+f, s.needDB(func(w http.ResponseWriter, r *http.Request) {
			agg, err := s.Store.GetAggregate(r.Context(), r.PathValue("id"))
			if err != nil {
				writeErr(w, 404, err)
				return
			}
			s.serveReport(w, r, agg, f)
		}))
		mux.HandleFunc("GET /api/v1/public/{token}/report"+f, s.needDB(s.publicReport(f)))
	}
	mux.HandleFunc("GET /r/{token}", s.needDB(s.publicReport(".html")))
}

func (s *Server) publicReport(format string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		in, err := s.Store.InspectionByToken(r.Context(), r.PathValue("token"))
		if err != nil {
			writeErr(w, 404, errors.New("not found"))
			return
		}
		agg, err := s.Store.GetAggregate(r.Context(), in.ID)
		if err != nil {
			writeErr(w, 404, errors.New("not found"))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex")
		s.serveReport(w, r, agg, format)
	}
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

func (s *Server) serveReport(w http.ResponseWriter, r *http.Request, agg *store.Aggregate, format string) {
	in, err := InputFromAggregate(agg)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	in.Lang = r.URL.Query().Get("lang")
	rep, err := s.engine().Build(r.Context(), *in)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.writeReport(w, r, rep, format)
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
	if format == ".json" {
		format = ""
	}
	s.writeReport(w, r, rep, format)
}

func (s *Server) writeReport(w http.ResponseWriter, r *http.Request, rep *schema.Report, format string) {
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

// InputFromAggregate maps the DB aggregate (tread.v1 / tyre.v1 JSONB results)
// to the engine input.
// TODO(store): the aggregate does not expose tread_readings.source / tyres.source;
// until it does, source is inferred from tread.method (manual/gauge => MANUAL/GAUGE).
func InputFromAggregate(agg *store.Aggregate) (*report.Input, error) {
	plate := agg.Plate
	in := &report.Input{
		Element: agg.ID,
		Vehicle: schema.Vehicle{Plate: &plate},
		RefDate: time.Now().UTC().Truncate(24 * time.Hour),
		Wheels:  map[schema.WheelPos]report.WheelInput{},
	}
	for _, pos := range schema.WheelPositions {
		var wi report.WheelInput
		if raw, ok := agg.Tread[pos]; ok && len(raw) > 0 {
			tr := schema.NewTreadResult(string(pos))
			if err := json.Unmarshal(raw, tr); err != nil {
				return nil, err
			}
			tread.Finalize(tr)
			wi.Tread = tr
			switch strings.ToLower(tr.Method) {
			case "manual":
				wi.TreadSource = "MANUAL"
			case "gauge":
				wi.TreadSource = "GAUGE"
			case "corrected":
				wi.TreadSource = "CORRECTED"
			default:
				wi.TreadSource = "AUTO"
			}
		}
		if raw, ok := agg.Tyres[pos]; ok && len(raw) > 0 {
			ty := schema.NewTyreResult(1, string(pos), "")
			if err := json.Unmarshal(raw, ty); err != nil {
				return nil, err
			}
			wi.Tyre, wi.TyreSource = ty, ty.Source
		}
		if wi.Tread != nil || wi.Tyre != nil {
			in.Wheels[pos] = wi
		}
	}
	return in, nil
}

// Package api is the HTTP surface of rodi-api: REST under /api/v1, SSE
// progress, blob serving and the SPA (web/dist) with index.html fallback.
// Router: stdlib net/http ServeMux with Go 1.22 method+wildcard patterns.
package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/calib"
	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/jobs"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/report/explain"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tyrecode"
	"github.com/marcel/rodi-vision/schemas"
)

type Server struct {
	Store   store.Store // nil => DB-backed routes answer 503 (lets the SPA/health run alone)
	Blobs   media.BlobStore
	Broker  *events.Broker
	Queue   jobs.Queue
	Decoder tyrecode.Decoder
	// L4 (nil => report.NewEngine() / report.NewRenderer("") i.e. local Chrome only)
	ReportEngine   report.Engine
	ReportRenderer report.Renderer
	ReportPDF      bool              // a PDF backend exists: advertise pdf_url to the customer page
	PublicBaseURL  string            // RODI_PUBLIC_URL: base of the customer link in the QR
	DemoDir        string            // RODI_DEMO_DIR: serve <dir>/<name>.json as /r/demo-<name>
	Rephraser      explain.Rephraser // RODI_LLM_URL: guarded rephrase at finalize (nil = off)
	StaticDir      string            // built SPA (web/dist)
	Pipeline       Pipeline          // L2/L3/L5 implementations the job handlers call (pipeline.go)
	PlateOCR       PlateOCR          // plate reading on the new-inspection screen (plate.go); nil = 503
	Calib          *calib.Store      // RODI_CALIB_DIR: staff bench captures + zips (calib.go); nil => 503
	Log            *slog.Logger
	Version        string
}

func (s *Server) Handler() http.Handler {
	if s.Log == nil {
		s.Log = slog.Default()
	}
	if s.Broker == nil {
		s.Broker = events.NewBroker()
	}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)

	mux.HandleFunc("GET /api/v1/zones", s.serveSchemaFile("zones.json"))
	mux.HandleFunc("GET /api/v1/schemas/{name}", s.schemaFile)
	mux.HandleFunc("POST /api/v1/decode/tyre", s.decodeTyre)
	mux.HandleFunc("POST /api/v1/plate/read", s.readPlate) // no DB needed: stateless OCR

	mux.HandleFunc("POST /api/v1/inspections", s.needDB(s.createInspection))
	s.registerUnfinished(mux) // Home: unfinished inspections + dismiss (unfinished.go)
	mux.HandleFunc("GET /api/v1/inspections/{id}", s.needDB(s.getInspection))
	mux.HandleFunc("PATCH /api/v1/inspections/{id}", s.needDB(s.patchInspection))
	mux.HandleFunc("POST /api/v1/inspections/{id}/media", s.needDB(s.uploadMedia))
	mux.HandleFunc("GET /api/v1/inspections/{id}/events", s.sse)
	mux.HandleFunc("GET /api/v1/blobs/{name}", s.blob)
	s.registerL5(mux) // L5 option C: stateless review/sheet/compare helpers (l5.go)

	// Level work packages replace these stubs (see LEVEL-BRIEFS.md).
	// Manual entry and review (pipeline.go).
	mux.HandleFunc("PUT /api/v1/inspections/{id}/tyres/{pos}", s.needDB(s.putTyre))  // L1/L2 manual/corrected
	mux.HandleFunc("PUT /api/v1/inspections/{id}/tread/{pos}", s.needDB(s.putTread)) // L3 manual/gauge
	// L5 review (damages.go): hand-added damages and every edit are stored on the server.
	mux.HandleFunc("POST /api/v1/inspections/{id}/damages", s.needDB(s.addDamage))
	mux.HandleFunc("PATCH /api/v1/inspections/{id}/damages/{did}", s.needDB(s.patchDamage))
	// Check-out (checkout.go): a vehicle's inspections and the stored check-in vs check-out compare.
	mux.HandleFunc("GET /api/v1/vehicles/{plate}/inspections", s.needDB(s.vehicleInspections))
	mux.HandleFunc("GET /api/v1/inspections/{id}/compare", s.needDB(s.compareInspection))

	s.registerReport(mux) // L4: report JSON/HTML/PDF + /r/{token}
	s.registerCalib(mux)  // staff bench session: L3 gauge + L2 typed code, zips for the bench tools

	mux.Handle("/", s.spa())
	return s.logging(mux)
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func notImplemented(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusNotImplemented, schema.ErrNotImplemented)
}

func (s *Server) needDB(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Store == nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("database not configured"))
			return
		}
		h(w, r)
	}
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) { w.code = c; w.ResponseWriter.WriteHeader(c) }
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: 200}
		defer func() {
			if rec := recover(); rec != nil {
				s.Log.Error("panic", "path", r.URL.Path, "err", rec)
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
			if !strings.HasPrefix(r.URL.Path, "/assets/") {
				s.Log.Info("http", "method", r.Method, "path", r.URL.Path, "code", sw.code, "ms", time.Since(start).Milliseconds())
			}
		}()
		next.ServeHTTP(sw, r)
	})
}

// ---------- handlers ----------

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"status": "ok", "version": s.Version, "time": time.Now().UTC()})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	checks := map[string]string{"db": "not configured"}
	code := 200
	if s.Store != nil {
		if err := s.Store.Ping(r.Context()); err != nil {
			checks["db"], code = err.Error(), 503
		} else {
			checks["db"] = "ok"
		}
	}
	writeJSON(w, code, checks)
}

func (s *Server) serveSchemaFile(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := schemas.FS.ReadFile(name)
		if err != nil {
			writeErr(w, 404, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}

func (s *Server) schemaFile(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.PathValue("name"))
	if !strings.HasSuffix(name, ".json") {
		name += ".json"
	}
	s.serveSchemaFile(name)(w, r)
}

type decodeReq struct {
	Text    string `json:"text"`
	RefDate string `json:"ref_date"`
}

func (s *Server) decodeTyre(w http.ResponseWriter, r *http.Request) {
	var req decodeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	ref := time.Now().UTC()
	if req.RefDate != "" {
		t, err := time.Parse("2006-01-02", req.RefDate)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		ref = t
	}
	if s.Decoder == nil {
		notImplemented(w, r)
		return
	}
	res, err := s.Decoder.Decode(r.Context(), "api", req.Text, ref)
	if errors.Is(err, schema.ErrNotImplemented) {
		notImplemented(w, r)
		return
	}
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) createInspection(w http.ResponseWriter, r *http.Request) {
	var in store.NewInspection
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeErr(w, 400, err)
		return
	}
	insp, err := s.Store.CreateInspection(r.Context(), in)
	if errors.Is(err, store.ErrInvalid) {
		writeErr(w, 422, err)
		return
	}
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 201, insp)
}

// patchInspection: {"plate": "..."} and/or {"damage_video": {media_url, name} | null}.
// Going back to the plate step edits the same inspection; the review stores or
// removes its single-take video of all the damage.
func (s *Server) patchInspection(w http.ResponseWriter, r *http.Request) {
	var in map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeErr(w, 400, err)
		return
	}
	id := r.PathValue("id")
	rawPlate, hasPlate := in["plate"]
	rawVideo, hasVideo := in["damage_video"]
	if !hasPlate && !hasVideo {
		writeErr(w, 400, errors.New("want plate and/or damage_video"))
		return
	}
	if hasVideo {
		var v *schema.DamageVideo
		if err := json.Unmarshal(rawVideo, &v); err != nil {
			writeErr(w, 400, err)
			return
		}
		if v != nil && strings.TrimSpace(v.MediaURL) == "" {
			writeErr(w, 400, errors.New("damage_video.media_url required (null removes the video)"))
			return
		}
		if err := s.Store.SetDamageVideo(r.Context(), id, v); err != nil {
			s.storeErr(w, err)
			return
		}
		s.emit(r.Context(), id, events.DamageUpdated, map[string]any{"damage_video": v})
	}
	if hasPlate {
		var plate string
		if err := json.Unmarshal(rawPlate, &plate); err != nil {
			writeErr(w, 400, err)
			return
		}
		insp, err := s.Store.SetPlate(r.Context(), id, plate)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, insp)
		return
	}
	agg, err := s.Store.GetAggregate(r.Context(), id)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, agg.Inspection)
}

func (s *Server) getInspection(w http.ResponseWriter, r *http.Request) {
	agg, err := s.Store.GetAggregate(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, agg)
}

// spa serves StaticDir with index.html fallback for client-side routes.
func (s *Server) spa() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.StaticDir == "" {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, 404, errors.New("no such endpoint"))
			return
		}
		p := filepath.Join(s.StaticDir, filepath.FromSlash(path.Clean("/"+r.URL.Path)))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			if strings.Contains(r.URL.Path, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFile(w, r, p)
			return
		}
		index := filepath.Join(s.StaticDir, "index.html")
		if _, err := os.Stat(index); err != nil {
			http.Error(w, "SPA not built: run `make web`", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, index)
	})
}

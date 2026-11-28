package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/schema"
)

// L5 option C helper routes. All stateless (no DB): they serve the output of
// `rodi-grade l5` (RODI_L5_OUT, default out/l5) so the review / sheet /
// compare screens can be demoed before the DB-backed damage routes exist,
// and they render or compare an intake the SPA posts back after review.
//
//	GET  /api/v1/l5/files/{path...}  out/l5 files (intake JSON, keyframes, sheets)
//	GET  /api/v1/l5/videos           [{element, ok, n_keyframes, direction}]
//	POST /api/v1/l5/finalize         rodi.intake.v1 → rodi.intake.v1 (renumber, summary, no_damage_parts)
//	POST /api/v1/l5/sheet?base=URL   rodi.intake.v1 → text/html intake sheet
//	POST /api/v1/l5/compare          {"checkin": intake, "checkout": intake} → rodi.compare.v1
func (s *Server) registerL5(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/l5/files/{path...}", s.l5File)
	mux.HandleFunc("GET /api/v1/l5/videos", s.l5Videos)
	mux.HandleFunc("POST /api/v1/l5/finalize", s.l5Finalize)
	mux.HandleFunc("POST /api/v1/l5/sheet", s.l5Sheet)
	mux.HandleFunc("POST /api/v1/l5/compare", s.l5Compare)
}

func l5Dir() string {
	if d := os.Getenv("RODI_L5_OUT"); d != "" {
		return d
	}
	return "out/l5"
}

func (s *Server) l5File(w http.ResponseWriter, r *http.Request) {
	rel := filepath.FromSlash(r.PathValue("path"))
	if rel == "" || filepath.IsAbs(rel) || strings.Contains(rel, "..") {
		writeErr(w, 400, errors.New("bad path"))
		return
	}
	p := filepath.Join(l5Dir(), filepath.Clean(rel))
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		writeErr(w, 404, errors.New("not found"))
		return
	}
	http.ServeFile(w, r, p)
}

func (s *Server) l5Videos(w http.ResponseWriter, r *http.Request) {
	files, _ := filepath.Glob(filepath.Join(l5Dir(), "*.json"))
	out := []map[string]any{}
	for _, f := range files {
		base := filepath.Base(f)
		if strings.HasPrefix(base, "_") || strings.Count(base, ".") != 1 {
			continue // _summary.json, *.cues.json, *.review-sim.json
		}
		in, err := readIntake(f)
		if err != nil || in.Schema != schema.IntakeV1 {
			continue
		}
		out = append(out, map[string]any{"element": in.Element, "ok": in.OK, "error": in.Error,
			"n_keyframes": len(in.Walk.Keyframes), "direction": in.Walk.Direction})
	}
	writeJSON(w, 200, out)
}

func readIntake(p string) (*schema.Intake, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var in schema.Intake
	return &in, json.Unmarshal(b, &in)
}

func decodeIntake(r io.Reader) (*schema.Intake, error) {
	var in schema.Intake
	if err := json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&in); err != nil {
		return nil, err
	}
	if in.Schema != schema.IntakeV1 {
		return nil, errors.New("not a rodi.intake.v1 document")
	}
	return &in, nil
}

func (s *Server) l5Finalize(w http.ResponseWriter, r *http.Request) {
	in, err := decodeIntake(r.Body)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	z, err := schema.Zones()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	intake.Finalize(z, in)
	writeJSON(w, 200, in)
}

func (s *Server) l5Sheet(w http.ResponseWriter, r *http.Request) {
	in, err := decodeIntake(r.Body)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	z, err := schema.Zones()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	intake.Finalize(z, in)
	sh := intake.NewSheet(l5Dir())
	sh.ImageBase = r.URL.Query().Get("base")
	if sh.ImageBase == "" {
		sh.ImageBase = "/api/v1/l5/files/"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := sh.HTML(r.Context(), w, in); err != nil {
		s.Log.Error("l5 sheet", "err", err)
	}
}

func (s *Server) l5Compare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Checkin  *schema.Intake `json:"checkin"`
		Checkout *schema.Intake `json:"checkout"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&body); err != nil || body.Checkin == nil || body.Checkout == nil {
		writeErr(w, 400, errors.New(`want {"checkin": intake, "checkout": intake}`))
		return
	}
	c, err := intake.NewComparer().Compare(r.Context(), body.Checkin, body.Checkout)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, c)
}

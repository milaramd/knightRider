package api

import (
	"errors"
	"net/http"

	"github.com/marcel/rodi-vision/internal/store"
)

// Home "Recepciones sin terminar":
//
//	GET  /api/v1/inspections?unfinished=1      in-progress inspections, newest first
//	POST /api/v1/inspections/{id}/dismiss       soft-hide one (dismissed_at; nothing deleted)
//
// There is no general inspection list yet, so GET without unfinished=1 is a 400.

const maxUnfinished = 100

func (s *Server) registerUnfinished(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/inspections", s.needDB(s.listUnfinished))
	mux.HandleFunc("POST /api/v1/inspections/{id}/dismiss", s.needDB(s.dismissInspection))
}

func (s *Server) listUnfinished(w http.ResponseWriter, r *http.Request) {
	if v := r.URL.Query().Get("unfinished"); v != "1" && v != "true" {
		writeErr(w, 400, errors.New("only ?unfinished=1 is supported"))
		return
	}
	rows, err := s.Store.ListUnfinished(r.Context(), maxUnfinished)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if rows == nil {
		rows = []store.UnfinishedInspection{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"inspections": rows})
}

func (s *Server) dismissInspection(w http.ResponseWriter, r *http.Request) {
	err := s.Store.DismissInspection(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, 404, errors.New("inspection not found or already dismissed"))
		return
	}
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

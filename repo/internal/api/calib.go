package api

// Staff "Calibración" bench session (web /calibracion): L3 tread photos + depth-gauge
// readings and L2 sidewall photos + the typed code, stored outside inspections in
// RODI_CALIB_DIR (internal/calib) and downloaded as zips the bench tools read as they are:
//
//	GET  /api/v1/calib/summary      progress (rodi.calib summary: l3 + l2)
//	POST /api/v1/calib/l3/photo     multipart: tyre, method, operator, pass, zone, [gauge_mm], [tyre_size], [retake=1], file
//	                                409 if that tyre/method/operator/pass/zone has a photo and retake is not 1
//	POST /api/v1/calib/l3/timing    {tyre, method, operator, pass, seconds, retakes}
//	POST /api/v1/calib/l3/tyre      -> {id}: reserves the next free tyre id (t01, t02, ...)
//	POST /api/v1/calib/l2/element   -> {id}: reserves the next free sidewall id (s01, s02, ...)
//	POST /api/v1/calib/l2           multipart: element, size, load_speed, dot, [notes], [replace=1], file x1..8
//	                                (shot = file stem); 409 if the element was saved before and replace is not 1
//	GET  /api/v1/calib/l3.zip       calib-data/ for rodi-l3-calib / make l3-calib
//	GET  /api/v1/calib/l2.zip       l2-photos/ for rodi-l2bench run

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/calib"
)

const maxCalibUpload = 64 << 20 // one tread photo, or up to 8 sidewall photos

func (s *Server) registerCalib(mux *http.ServeMux) {
	need := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.Calib == nil {
				writeErr(w, http.StatusServiceUnavailable, errors.New("calibration store not configured (RODI_CALIB_DIR)"))
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/calib/summary", need(s.calibSummary))
	mux.HandleFunc("POST /api/v1/calib/l3/photo", need(s.calibL3Photo))
	mux.HandleFunc("POST /api/v1/calib/l3/timing", need(s.calibL3Timing))
	mux.HandleFunc("POST /api/v1/calib/l3/tyre", need(s.calibNewID(func() (string, error) { return s.Calib.NewL3Tyre() })))
	mux.HandleFunc("POST /api/v1/calib/l2/element", need(s.calibNewID(func() (string, error) { return s.Calib.NewL2Element() })))
	mux.HandleFunc("POST /api/v1/calib/l2", need(s.calibL2))
	mux.HandleFunc("GET /api/v1/calib/l3.zip", need(s.calibZip("l3", s.calibL3Zip)))
	mux.HandleFunc("GET /api/v1/calib/l2.zip", need(s.calibZip("l2", s.calibL2Zip)))
}

func (s *Server) calibL3Zip(w http.ResponseWriter) error { return s.Calib.WriteL3Zip(w) }
func (s *Server) calibL2Zip(w http.ResponseWriter) error { return s.Calib.WriteL2Zip(w) }

type calibSummary struct {
	L3 *calib.L3Summary `json:"l3"`
	L2 *calib.L2Summary `json:"l2"`
}

func (s *Server) summary() (*calibSummary, error) {
	l3, err := s.Calib.L3Summary()
	if err != nil {
		return nil, err
	}
	l2, err := s.Calib.L2Summary()
	if err != nil {
		return nil, err
	}
	return &calibSummary{L3: l3, L2: l2}, nil
}

func (s *Server) calibSummary(w http.ResponseWriter, r *http.Request) {
	sum, err := s.summary()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, sum)
}

func calibErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, calib.ErrInvalid):
		writeErr(w, 400, err)
	case errors.Is(err, calib.ErrExists):
		writeErr(w, http.StatusConflict, err)
	default:
		writeErr(w, 500, err)
	}
}

// calibNewID reserves a fresh tyre / sidewall id: two phones never get the same one.
func (s *Server) calibNewID(next func() (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := next()
		if err != nil {
			calibErr(w, err)
			return
		}
		writeJSON(w, 201, map[string]string{"id": id})
	}
}

// parseGauge accepts "4.2" and "4,2"; "" means no reading.
func parseGauge(v string) (*float64, error) {
	v = strings.ReplaceAll(strings.TrimSpace(v), ",", ".")
	if v == "" {
		return nil, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: gauge_mm %q", calib.ErrInvalid, v)
	}
	return &f, nil
}

func (s *Server) calibL3Photo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCalibUpload)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeErr(w, 400, err)
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, fh, err := r.FormFile("file")
	if err != nil {
		writeErr(w, 400, fmt.Errorf("file: %w", err))
		return
	}
	defer f.Close()
	pass, _ := strconv.Atoi(r.FormValue("pass"))
	g, err := parseGauge(r.FormValue("gauge_mm"))
	if err != nil {
		calibErr(w, err)
		return
	}
	p, err := s.Calib.SaveL3Photo(calib.L3Photo{
		Tyre: r.FormValue("tyre"), Method: r.FormValue("method"), Operator: r.FormValue("operator"),
		Pass: pass, Zone: r.FormValue("zone"), GaugeMM: g, Size: r.FormValue("tyre_size"),
		Retake: r.FormValue("retake") == "1",
	}, fh.Filename, f)
	if err != nil {
		calibErr(w, err)
		return
	}
	sum, err := s.summary()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 201, map[string]any{"photo": p, "summary": sum})
}

func (s *Server) calibL3Timing(w http.ResponseWriter, r *http.Request) {
	var t calib.L3Timing
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&t); err != nil {
		writeErr(w, 400, err)
		return
	}
	t, err := s.Calib.SaveL3Timing(t)
	if err != nil {
		calibErr(w, err)
		return
	}
	writeJSON(w, 201, t)
}

func (s *Server) calibL2(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCalibUpload)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeErr(w, 400, err)
		return
	}
	defer r.MultipartForm.RemoveAll()
	var ups []calib.L2Upload
	for _, fh := range r.MultipartForm.File["file"] {
		f, err := fh.Open()
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		defer f.Close()
		ups = append(ups, calib.L2Upload{Shot: strings.TrimSuffix(fh.Filename, filepath.Ext(fh.Filename)), Name: fh.Filename, R: f})
	}
	l, err := s.Calib.SaveL2(calib.L2Sidewall{
		Element: r.FormValue("element"), Size: r.FormValue("size"), LoadSpeed: r.FormValue("load_speed"),
		DOT: r.FormValue("dot"), Notes: r.FormValue("notes"),
	}, ups, r.FormValue("replace") == "1")
	if err != nil {
		calibErr(w, err)
		return
	}
	sum, err := s.summary()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 201, map[string]any{"sidewall": l, "summary": sum})
}

// calibZip streams the archive. Once bytes are out an error can only be logged (the
// client sees a truncated zip, which unzip reports).
func (s *Server) calibZip(level string, write func(http.ResponseWriter) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := fmt.Sprintf("rodi-calib-%s-%s.zip", level, time.Now().Format("20060102-1504"))
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		if err := write(w); err != nil {
			s.Log.Error("calib zip", "level", level, "err", err)
		}
	}
}

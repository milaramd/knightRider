package api

// POST /api/v1/plate/read: read the licence plate from one photo, synchronously,
// so the new-inspection screen can fill the plate field without typing.
// Stateless: the photo goes to the worker's OCR (the same RapidOCR as L2, one fast
// pass via /ocr/plate, or hack-26 when RODI_HACK26_URL routes OCR there) and is
// deleted afterwards.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/plate"
)

// PlateOCR is the OCR the plate reader needs (*infer.Client satisfies it).
type PlateOCR interface {
	OCRPlate(ctx context.Context, img media.Image) (*infer.OCRResponse, error)
}

const (
	maxPlatePhoto = 25 << 20         // a full-resolution phone photo is 3-12 MB
	plateTimeout  = 90 * time.Second // ~3 s on /ocr/plate; an older worker's sidewall fallback takes ~30 s
)

type plateReadResponse struct {
	Candidates []plate.Candidate `json:"candidates"` // best first; empty = nothing plate-shaped
	RawLines   []string          `json:"raw_lines"`
	ElapsedMS  int64             `json:"elapsed_ms"`
}

// readPlate: multipart, field "file" (one image).
func (s *Server) readPlate(w http.ResponseWriter, r *http.Request) {
	if s.PlateOCR == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("plate reader not configured"))
		return
	}
	start := time.Now()
	r.Body = http.MaxBytesReader(w, r.Body, maxPlatePhoto)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var path string
	defer func() {
		if path != "" {
			_ = os.Remove(path)
		}
	}()
	for path == "" {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if part.FormName() != "file" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(part.FileName()))
		if ext == "" || len(ext) > 6 {
			ext = ".jpg"
		}
		f, err := os.CreateTemp("", "rodi-plate-*"+ext)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		path = f.Name()
		_, err = io.Copy(f, part)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if path == "" {
		writeErr(w, http.StatusBadRequest, errors.New("missing file"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), plateTimeout)
	defer cancel()
	ocr, err := s.PlateOCR.OCRPlate(ctx, media.Image{Path: path, Name: "plate" + filepath.Ext(path)})
	if err != nil {
		s.Log.Warn("plate ocr", "err", err)
		writeErr(w, http.StatusBadGateway, errors.New("OCR unavailable: "+err.Error()))
		return
	}
	lines := make([]plate.Line, 0, len(ocr.Lines))
	raw := make([]string, 0, len(ocr.Lines))
	seen := map[string]bool{}
	for _, l := range ocr.Lines {
		lines = append(lines, plate.Line{Text: l.Text, Score: l.Score})
		if !seen[l.Text] { // the OCR repeats lines across variants
			seen[l.Text] = true
			raw = append(raw, l.Text)
		}
	}
	cands := plate.Candidates(lines)
	if cands == nil {
		cands = []plate.Candidate{}
	}
	writeJSON(w, http.StatusOK, plateReadResponse{Candidates: cands, RawLines: raw, ElapsedMS: time.Since(start).Milliseconds()})
}

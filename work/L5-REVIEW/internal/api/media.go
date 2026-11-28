package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/jobs"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/store"
)

const maxUpload = 512 << 20 // 512 MB: a 60 s 1080p walk-around is ~45 MB

// jobFor maps an uploaded media kind to the first pipeline job.
var jobFor = map[media.Kind]jobs.Kind{
	media.KindSidewall:   jobs.KindL2Sidewall,
	media.KindTread:      jobs.KindL3Tread,
	media.KindWalkaround: jobs.KindMediaProbe, // probe/transcode -> l5.frames -> l5.damage
}

// uploadMedia: multipart form, fields: file, kind, wheel_pos?, zone_hint?, quality? (JSON).
func (s *Server) uploadMedia(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	fields := map[string]string{}
	var blob *media.Blob
	var origName, mime string
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		if part.FormName() == "file" {
			origName, mime = part.FileName(), part.Header.Get("Content-Type")
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(origName)), ".")
			if ext == "" {
				ext = "bin"
			}
			b, err := s.Blobs.Put(ctx, part, ext)
			if err != nil {
				writeErr(w, 400, err)
				return
			}
			blob = &b
			continue
		}
		v, _ := io.ReadAll(io.LimitReader(part, 64<<10))
		fields[part.FormName()] = string(v)
	}
	if blob == nil {
		writeErr(w, 400, errors.New("missing file"))
		return
	}
	kind := media.Kind(strings.ToUpper(fields["kind"]))
	m := store.Media{InspectionID: id, Kind: string(kind), SHA256: blob.SHA256, Ext: blob.Ext,
		MIME: mime, Bytes: blob.Size, OriginalName: origName}
	if v := strings.ToUpper(fields["wheel_pos"]); v != "" {
		m.WheelPos = &v
	}
	if v := strings.ToUpper(fields["zone_hint"]); v != "" {
		m.ZoneHint = &v
	}
	if q := fields["quality"]; q != "" && json.Valid([]byte(q)) {
		m.Quality = json.RawMessage(q)
	}

	// Media row + first job in one transaction: no lost jobs.
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	defer tx.Rollback(ctx)
	saved, err := s.Store.AddMedia(ctx, tx, m)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var jobID int64
	if jk, ok := jobFor[kind]; ok && s.Queue != nil {
		if jobID, err = s.Queue.Enqueue(ctx, tx, jk, id, map[string]string{"media_id": saved.ID}); err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.emit(ctx, id, events.MediaStored, saved)
	if jobID != 0 {
		s.emit(ctx, id, events.JobQueued, map[string]any{"job_id": jobID, "kind": jobFor[kind], "media_id": saved.ID})
	}
	writeJSON(w, 201, map[string]any{"media": saved, "job_id": jobID,
		"url": fmt.Sprintf("/api/v1/blobs/%s.%s", saved.SHA256, saved.Ext)})
}

// emit persists an event (for replay) and fans it out to SSE subscribers.
func (s *Server) emit(ctx context.Context, inspectionID, typ string, data any) {
	b, _ := json.Marshal(data)
	e := events.Event{Type: typ, InspectionID: inspectionID, At: time.Now().UTC(), Data: b}
	if s.Store != nil {
		if id, err := s.Store.AppendEvent(ctx, e, "system"); err == nil {
			e.ID = id
		} else {
			s.Log.Warn("append event", "err", err)
		}
	}
	s.Broker.Publish(e)
}

var blobNameRe = regexp.MustCompile(`^([a-f0-9]{64})\.([a-z0-9]{1,8})$`)

func (s *Server) blob(w http.ResponseWriter, r *http.Request) {
	m := blobNameRe.FindStringSubmatch(r.PathValue("name"))
	if m == nil || s.Blobs == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeFile(w, r, s.Blobs.LocalPath(m[1], m[2]))
}

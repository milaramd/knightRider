package api

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
)

// sse streams events for one inspection:
//
//	id: <events.id>\nevent: <type>\ndata: <json>\n\n
//
// On reconnect the browser sends Last-Event-ID and we replay from the DB.
// A comment heartbeat every 15 s keeps tunnels (cloudflared/Tailscale) open.
func (s *Server) sse(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	id := r.PathValue("id")
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch, cancel := s.Broker.Subscribe(id) // subscribe before replay: no gap
	defer cancel()

	var last int64
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		last, _ = strconv.ParseInt(v, 10, 64)
	}
	if s.Store != nil {
		if past, err := s.Store.EventsSince(r.Context(), id, last); err == nil {
			for _, e := range past {
				writeEvent(w, e)
				last = e.ID
			}
		}
	}
	fmt.Fprintf(w, ": connected %s\n\n", time.Now().UTC().Format(time.RFC3339))
	fl.Flush()

	hb := time.NewTicker(15 * time.Second)
	defer hb.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-hb.C:
			fmt.Fprint(w, ": hb\n\n")
			fl.Flush()
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.ID != 0 && e.ID <= last {
				continue // already replayed
			}
			writeEvent(w, e)
			fl.Flush()
		}
	}
}

func writeEvent(w http.ResponseWriter, e events.Event) {
	if e.ID != 0 {
		fmt.Fprintf(w, "id: %d\n", e.ID)
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, e.Data)
}

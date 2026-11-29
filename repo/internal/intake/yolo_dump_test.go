package intake

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
)

// A dump must query the backend even when RODI_REPLAY=1 finds a replay file:
// that file was fetched at the production MinScore/floor and would truncate
// the sweep. The dump records the floor it was actually queried with.
func TestDumpIgnoresReplayAndRecordsFloor(t *testing.T) {
	t.Setenv("RODI_HACK26_URL", "")
	calls := 0
	var sent infer.DamageMeta
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/damage/detect" {
			http.NotFound(w, r)
			return
		}
		calls++
		_ = json.Unmarshal([]byte(r.FormValue("meta")), &sent)
		_ = json.NewEncoder(w).Encode(infer.DamageResponse{Detections: []infer.Detection{
			{Frame: 0, BBox: []float64{0.1, 0.1, 0.1, 0.1}, Type: "SCRATCH", Score: 0.12}}})
	}))
	defer srv.Close()

	dir := t.TempDir()
	frame := filepath.Join(dir, "f0.jpg")
	if err := os.WriteFile(frame, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	frames := []Frame{{Path: frame, T: 0}}
	v := media.Video{Path: filepath.Join(dir, "car.mp4"), Name: "car.mp4"}

	p := NewYOLOProposer(srv.URL)
	p.ReplayDir, p.Replay, p.DumpDir = filepath.Join(dir, "replay"), true, ""
	// Stale replay answer, as an ordinary run at the 0.25 floor writes it.
	stale, _ := json.Marshal(infer.DamageResponse{Detections: []infer.Detection{
		{Frame: 0, BBox: []float64{0.5, 0.5, 0.1, 0.1}, Type: "DENT", Score: 0.9}}})
	if err := os.MkdirAll(p.ReplayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.replayPath(v.Path), stale, 0o644); err != nil {
		t.Fatal(err)
	}

	// Control: without a dump the replay is used and the backend is not called.
	r, err := p.detect(context.Background(), v, frames)
	if err != nil || calls != 0 || len(r.Detections) != 1 || r.Detections[0].Score != 0.9 {
		t.Fatalf("replay without dump: calls=%d r=%+v err=%v", calls, r, err)
	}

	p.DumpDir = filepath.Join(dir, "dump")
	r, err = p.detect(context.Background(), v, frames)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || sent.MinScore != 0 || len(r.Detections) != 1 || r.Detections[0].Score != 0.12 {
		t.Fatalf("dump must query the backend at MinScore 0: calls=%d sent=%+v r=%+v", calls, sent, r)
	}
	// The replay file is left as it was (a dump answer is never cached there).
	if b, _ := os.ReadFile(p.replayPath(v.Path)); string(b) != string(stale) {
		t.Fatalf("dump overwrote the replay cache: %s", b)
	}

	// The dump records the effective floor and backend (no detections: no crops, no embed call).
	if err := p.dump(context.Background(), v, frames, dir, &infer.DamageResponse{}, []float64{0}, []View{LeftV}, 1); err != nil {
		t.Fatal(err)
	}
	c, err := LoadYOLOCache(YOLOCachePath(p.DumpDir, v.Path))
	if err != nil {
		t.Fatal(err)
	}
	if c.DetectFloor == nil || *c.DetectFloor != 0 || c.Backend != "worker" {
		t.Fatalf("floor/backend not recorded: %v %q", c.DetectFloor, c.Backend)
	}
}

package api

// Job handlers: what happens after the receptionist uploads a photo or video.
// Each upload enqueues one job (media.go: jobFor); these handlers run the same
// level code as rodi-grade, store the result and push the SSE event the
// capture screens wait for. Plus the manual-entry routes the screens call when
// a level fails (CLAUDE.md: "If a level fails, we enter its data by hand").

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/jobs"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tread"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

// Pipeline holds the level implementations the job handlers call.
// A nil field means that level's jobs are not registered.
type Pipeline struct {
	Sidewall tyrecode.SidewallReader // L2
	Tread    tread.Measurer          // L3
	Intake   intake.Analyzer         // L5
	L5Out    string                  // keyframes + intake JSON (served by /api/v1/l5/files)
	UseCloud bool                    // L5 hosted VLM allowed (RODI_USE_CLOUD=1)
}

// JobHandlers returns the handlers for the kinds this pipeline can run, split
// into light (L2/L3 photos) and heavy (L5 video) so a walk-around never
// delays the tyre results.
func (s *Server) JobHandlers() (light, heavy map[jobs.Kind]jobs.Handler) {
	light, heavy = map[jobs.Kind]jobs.Handler{}, map[jobs.Kind]jobs.Handler{}
	if s.Pipeline.Sidewall != nil {
		light[jobs.KindL2Sidewall] = s.reportFailure(s.runSidewall)
	}
	if s.Pipeline.Tread != nil {
		light[jobs.KindL3Tread] = s.reportFailure(s.runTread)
	}
	if s.Pipeline.Intake != nil {
		heavy[jobs.KindMediaProbe] = s.reportFailure(s.runWalkaround)
	}
	return light, heavy
}

type mediaPayload struct {
	MediaID string `json:"media_id"`
}

// reportFailure emits job.failed when the last attempt fails, so the screen
// stops waiting and offers manual entry.
func (s *Server) reportFailure(h jobs.Handler) jobs.Handler {
	return func(ctx context.Context, j *jobs.Job) (any, error) {
		res, err := h(ctx, j)
		if err != nil && j.InspectionID != nil && j.Attempt >= j.MaxAttempts {
			var p mediaPayload
			_ = json.Unmarshal(j.Payload, &p)
			s.emit(ctx, *j.InspectionID, events.JobFailed, map[string]any{
				"job_id": j.ID, "kind": j.Kind, "media_id": p.MediaID, "error": err.Error()})
		}
		return res, err
	}
}

// jobMedia loads the job's inspection and the uploaded media row.
func (s *Server) jobMedia(ctx context.Context, j *jobs.Job) (*store.Aggregate, *store.Media, error) {
	if j.InspectionID == nil {
		return nil, nil, errors.New("job has no inspection")
	}
	var p mediaPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.MediaID == "" {
		return nil, nil, fmt.Errorf("bad payload %s", j.Payload)
	}
	agg, err := s.Store.GetAggregate(ctx, *j.InspectionID)
	if err != nil {
		return nil, nil, err
	}
	for i := range agg.Media {
		if agg.Media[i].ID == p.MediaID {
			return agg, &agg.Media[i], nil
		}
	}
	return nil, nil, fmt.Errorf("media %s not found", p.MediaID)
}

// wheelImages returns every photo of one kind for the wheel, oldest first, so
// a second sidewall close-up (size + DOT) is read together with the first.
func (s *Server) wheelImages(agg *store.Aggregate, kind string, pos string) []media.Image {
	var out []media.Image
	for _, m := range agg.Media {
		if m.Kind != kind || m.WheelPos == nil || *m.WheelPos != pos {
			continue
		}
		im := media.Image{Path: s.Blobs.LocalPath(m.SHA256, m.Ext), Name: m.ID + "." + m.Ext}
		if m.ZoneHint != nil {
			im.ZoneHint = *m.ZoneHint
		}
		out = append(out, im)
	}
	return out
}

func (s *Server) runSidewall(ctx context.Context, j *jobs.Job) (any, error) {
	agg, m, err := s.jobMedia(ctx, j)
	if err != nil {
		return nil, err
	}
	if m.WheelPos == nil {
		return nil, errors.New("sidewall photo without wheel_pos")
	}
	pos := *m.WheelPos
	imgs := s.wheelImages(agg, string(media.KindSidewall), pos)
	res, err := s.Pipeline.Sidewall.Read(ctx, agg.ID+"-"+pos, imgs, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if res.Source == "" {
		res.Source = "AUTO"
	}
	if err := s.Store.UpsertTyre(ctx, agg.ID, schema.WheelPos(pos), res, "AUTO"); err != nil {
		return nil, err
	}
	s.emit(ctx, agg.ID, events.TyreDecoded, withWheel(res, pos))
	return map[string]any{"wheel_pos": pos, "ok": res.OK, "images": len(imgs)}, nil
}

func (s *Server) runTread(ctx context.Context, j *jobs.Job) (any, error) {
	agg, m, err := s.jobMedia(ctx, j)
	if err != nil {
		return nil, err
	}
	if m.WheelPos == nil {
		return nil, errors.New("tread photo without wheel_pos")
	}
	pos := schema.WheelPos(*m.WheelPos)
	imgs := s.wheelImages(agg, string(media.KindTread), *m.WheelPos)
	res, err := s.Pipeline.Tread.Measure(ctx, tread.Request{Element: agg.ID + "-" + string(pos), WheelPos: &pos, Images: imgs})
	if err != nil {
		return nil, err
	}
	res.WheelPos = &pos
	if err := s.Store.UpsertTread(ctx, agg.ID, pos, res, "AUTO"); err != nil {
		return nil, err
	}
	s.emit(ctx, agg.ID, events.TreadMeasured, res)
	return map[string]any{"wheel_pos": pos, "ok": res.OK, "images": len(imgs)}, nil
}

func (s *Server) runWalkaround(ctx context.Context, j *jobs.Job) (any, error) {
	agg, m, err := s.jobMedia(ctx, j)
	if err != nil {
		return nil, err
	}
	if m.Kind != string(media.KindWalkaround) {
		return map[string]any{"skipped": m.Kind}, nil
	}
	id := agg.ID
	s.emit(ctx, id, events.JobProgress, map[string]any{"job_id": j.ID, "kind": j.Kind, "progress": 0.05})
	out := s.Pipeline.L5Out
	if out == "" {
		out = l5Dir()
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	video := media.Video{Path: s.Blobs.LocalPath(m.SHA256, m.Ext), Name: m.OriginalName}
	if video.Name == "" {
		video.Name = m.ID + "." + m.Ext
	}
	res, err := s.Pipeline.Intake.Analyze(ctx, video, intake.AnalyzeOptions{
		Element: id, FramesTo: filepath.Join(out, id+"_frames"), UseCloud: s.Pipeline.UseCloud})
	if err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, fmt.Errorf("walk-around analysis failed: %s", res.Error)
	}
	if res.Vehicle.Plate == nil && agg.Plate != "" {
		p := agg.Plate
		res.Vehicle.Plate = &p
	}
	s.emit(ctx, id, events.JobProgress, map[string]any{"job_id": j.ID, "kind": j.Kind, "progress": 0.9})

	// Replace the previous AI proposals, keep what the receptionist reviewed or added.
	if err := s.Store.DeleteAIDamages(ctx, id); err != nil {
		return nil, err
	}
	for i := range res.Damages {
		d := res.Damages[i]
		d.Status, d.Source = schema.Pending, "AI"
		did, err := s.Store.AddDamage(ctx, id, d)
		if err != nil {
			return nil, err
		}
		res.Damages[i].ID = did
		s.emit(ctx, id, events.DamageProposed, res.Damages[i])
	}
	// The intake file makes the keyframes servable (/api/v1/l5/files) and the
	// inspection selectable in the check-in/check-out comparison.
	if b, err := json.MarshalIndent(res, "", "  "); err == nil {
		if err := os.WriteFile(filepath.Join(out, id+".json"), b, 0o644); err != nil {
			s.Log.Warn("write intake", "err", err)
		}
	}
	if _, err := s.Store.SaveReport(ctx, id, "INTAKE", res); err != nil {
		return nil, err
	}
	s.emit(ctx, id, events.IntakeReady, map[string]any{"element": id, "damages": len(res.Damages),
		"direction": res.Walk.Direction, "keyframes": len(res.Walk.Keyframes)})
	return map[string]any{"damages": len(res.Damages)}, nil
}

// withWheel adds wheel_pos to a rodi.tyre.v1 event (SidewallCapture filters on it).
func withWheel(v any, pos string) json.RawMessage {
	b, _ := json.Marshal(v)
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return b
	}
	m["wheel_pos"] = pos
	b, _ = json.Marshal(m)
	return b
}

// ---------- manual entry (the capture screens' fallback) ----------

func wheelParam(r *http.Request) (schema.WheelPos, error) {
	p := schema.WheelPos(strings.ToUpper(r.PathValue("pos")))
	for _, w := range schema.WheelPositions {
		if p == w {
			return p, nil
		}
	}
	return "", fmt.Errorf("bad wheel position %q", r.PathValue("pos"))
}

func manualSource(src string) string {
	switch strings.ToUpper(src) {
	case "CORRECTED":
		return "CORRECTED"
	case "GAUGE":
		return "GAUGE"
	}
	return "MANUAL"
}

// PUT /api/v1/inspections/{id}/tyres/{pos}  {text, source}
func (s *Server) putTyre(w http.ResponseWriter, r *http.Request) {
	pos, err := wheelParam(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var req struct {
		Text   string `json:"text"`
		Source string `json:"source"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		writeErr(w, 400, errors.New("text required"))
		return
	}
	id := r.PathValue("id")
	src := manualSource(req.Source)
	if src == "GAUGE" {
		src = "MANUAL" // tyres has no GAUGE source
	}
	res, err := s.Decoder.Decode(r.Context(), id+"-"+string(pos), req.Text, time.Now().UTC())
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	res.Source = src
	if err := s.Store.UpsertTyre(r.Context(), id, pos, res, src); err != nil {
		s.storeErr(w, err)
		return
	}
	s.emit(r.Context(), id, events.TyreDecoded, withWheel(res, string(pos)))
	writeJSON(w, 200, withWheel(res, string(pos)))
}

// PUT /api/v1/inspections/{id}/tread/{pos}  {inner_mm, center_mm, outer_mm, source}
func (s *Server) putTread(w http.ResponseWriter, r *http.Request) {
	pos, err := wheelParam(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var req struct {
		InnerMM  *float64 `json:"inner_mm"`
		CenterMM *float64 `json:"center_mm"`
		OuterMM  *float64 `json:"outer_mm"`
		Source   string   `json:"source"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	res, err := manualTread(r.PathValue("id")+"-"+string(pos), pos, req.InnerMM, req.CenterMM, req.OuterMM)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	id := r.PathValue("id")
	if err := s.Store.UpsertTread(r.Context(), id, pos, res, manualSource(req.Source)); err != nil {
		s.storeErr(w, err)
		return
	}
	s.emit(r.Context(), id, events.TreadMeasured, res)
	writeJSON(w, 200, res)
}

// manualTread builds rodi.tread.v1 from hand-entered zone depths (any subset).
func manualTread(element string, pos schema.WheelPos, inner, center, outer *float64) (*schema.TreadResult, error) {
	res := schema.NewTreadResult(element)
	res.WheelPos = &pos
	res.Method = "manual"
	res.InnerMM, res.CenterMM, res.OuterMM = inner, center, outer
	var sum, mn float64
	n := 0
	mn = math.Inf(1)
	for _, z := range []struct {
		zone schema.Zone
		v    *float64
	}{{schema.ZoneInner, inner}, {schema.ZoneCenter, center}, {schema.ZoneOuter, outer}} {
		if z.v == nil {
			continue
		}
		if math.IsNaN(*z.v) || *z.v < 0 || *z.v > 20 {
			return nil, fmt.Errorf("%s: %.1f mm out of range 0-20", z.zone, *z.v)
		}
		one := 1.0
		res.Zones = append(res.Zones, schema.ZoneReading{Zone: z.zone, MM: z.v, Confidence: &one, ZoneAssignedBy: "manual"})
		sum += *z.v
		mn = math.Min(mn, *z.v)
		n++
	}
	if n == 0 {
		return nil, errors.New("at least one of inner_mm, center_mm, outer_mm")
	}
	mean := math.Round(sum/float64(n)*10) / 10
	st := tread.Classify(mn)
	one := 1.0
	res.MeanMM, res.MinMM, res.Status, res.Confidence = &mean, &mn, &st, &one
	res.OK = true
	return res, nil
}

// PATCH /api/v1/inspections/{id}/damages/{did}  {status | part | side | type | description_es | merge_into}
func (s *Server) patchDamage(w http.ResponseWriter, r *http.Request) {
	var p store.DamagePatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&p); err != nil {
		writeErr(w, 400, err)
		return
	}
	id, did := r.PathValue("id"), r.PathValue("did")
	p.Actor = "receptionist"
	if err := s.Store.PatchDamage(r.Context(), id, did, p); err != nil {
		s.storeErr(w, err)
		return
	}
	s.emit(r.Context(), id, events.DamageUpdated, map[string]any{"id": did, "patch": p})
	writeJSON(w, 200, map[string]any{"id": did, "ok": true})
}

func (s *Server) storeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, err)
	case strings.Contains(err.Error(), "violates check constraint"),
		strings.Contains(err.Error(), "violates foreign key"),
		strings.Contains(err.Error(), "invalid input syntax"):
		writeErr(w, 422, err)
	default:
		writeErr(w, 500, err)
	}
}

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

	"github.com/jackc/pgx/v5"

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
		light[jobs.KindL2Sidewall] = s.mediaJob(s.runSidewall)
	}
	if s.Pipeline.Tread != nil {
		light[jobs.KindL3Tread] = s.mediaJob(s.runTread)
	}
	if s.Pipeline.Intake != nil {
		heavy[jobs.KindMediaProbe] = s.mediaJob(s.runWalkaround)
	}
	return light, heavy
}

type mediaPayload struct {
	MediaID string `json:"media_id"`
}

// mediaHandler runs one job on its uploaded media (loaded by mediaJob).
type mediaHandler func(ctx context.Context, j *jobs.Job, agg *store.Aggregate, m *store.Media) (any, error)

// mediaJob loads the job's inspection and media, skips a job superseded by a
// later one of the same kind for the same wheel (that one reads the newer
// photos), and emits job.failed when the job gives up for good, so the screen
// stops waiting and offers manual entry. A superseded job never emits it.
func (s *Server) mediaJob(h mediaHandler) jobs.Handler {
	return func(ctx context.Context, j *jobs.Job) (any, error) {
		agg, m, err := s.jobMedia(ctx, j)
		if err == nil {
			if newer, _ := s.Store.HasNewerJob(ctx, agg.ID, string(j.Kind), j.ID, m.WheelPos); newer {
				return map[string]any{"superseded": true}, nil
			}
			var res any
			if res, err = h(ctx, j, agg, m); err == nil {
				return res, nil
			}
		}
		if j.InspectionID == nil || (j.Attempt < j.MaxAttempts && !jobs.IsPermanent(err)) {
			return nil, err
		}
		ectx := context.WithoutCancel(ctx) // the job's own context may have timed out
		var p mediaPayload
		_ = json.Unmarshal(j.Payload, &p)
		if m != nil {
			if newer, _ := s.Store.HasNewerJob(ectx, *j.InspectionID, string(j.Kind), j.ID, m.WheelPos); newer {
				return nil, err
			}
		}
		s.emit(ectx, *j.InspectionID, events.JobFailed, map[string]any{
			"job_id": j.ID, "kind": j.Kind, "media_id": p.MediaID, "error": err.Error()})
		return nil, err
	}
}

// jobMedia loads the job's inspection and the uploaded media row. A job whose
// payload, inspection or media is missing can never succeed: Permanent.
func (s *Server) jobMedia(ctx context.Context, j *jobs.Job) (*store.Aggregate, *store.Media, error) {
	if j.InspectionID == nil {
		return nil, nil, jobs.Permanent(errors.New("job has no inspection"))
	}
	var p mediaPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.MediaID == "" {
		return nil, nil, jobs.Permanent(fmt.Errorf("bad payload %s", j.Payload))
	}
	agg, err := s.Store.GetAggregate(ctx, *j.InspectionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, jobs.Permanent(fmt.Errorf("inspection %s not found", *j.InspectionID))
	}
	if err != nil {
		return nil, nil, err
	}
	for i := range agg.Media {
		if agg.Media[i].ID == p.MediaID {
			return agg, &agg.Media[i], nil
		}
	}
	return nil, nil, jobs.Permanent(fmt.Errorf("media %s not found", p.MediaID))
}

// wheelMedia returns the wheel's photos of one kind, oldest first.
func wheelMedia(agg *store.Aggregate, kind media.Kind, pos string) []store.Media {
	var out []store.Media
	for _, m := range agg.Media {
		if m.Kind == string(kind) && m.WheelPos != nil && *m.WheelPos == pos {
			out = append(out, m)
		}
	}
	return out
}

// sidewallMedia: the two most recent sidewall photos (size + DOT close-ups),
// so a retake replaces the old shot instead of piling up.
func sidewallMedia(all []store.Media) []store.Media {
	return all[max(0, len(all)-2):]
}

// treadMedia: one tread capture. When the newest photo has a zone hint, the
// newest photo of each zone; otherwise the newest run of hint-less photos
// (an upload of existing files). At most 3, oldest first.
func treadMedia(all []store.Media) []store.Media {
	if len(all) == 0 {
		return nil
	}
	hinted := all[len(all)-1].ZoneHint != nil
	seen := map[string]bool{}
	var out []store.Media
	for i := len(all) - 1; i >= 0 && len(out) < 3; i-- {
		m := all[i]
		if hinted {
			if m.ZoneHint == nil || seen[*m.ZoneHint] {
				continue
			}
			seen[*m.ZoneHint] = true
		} else if m.ZoneHint != nil {
			break // an older, zone-guided capture
		}
		out = append([]store.Media{m}, out...)
	}
	return out
}

// images turns media rows into level inputs (oldest first) and returns the id
// of the newest one, which the result event carries so a screen can tell the
// read of its latest photo from an older one. The original file name is kept
// as the image name: methods and zones encoded in it survive.
func (s *Server) images(ms []store.Media) ([]media.Image, string) {
	out := make([]media.Image, 0, len(ms))
	newest := ""
	for _, m := range ms {
		im := media.Image{Path: s.Blobs.LocalPath(m.SHA256, m.Ext), Name: m.OriginalName}
		if im.Name == "" {
			im.Name = m.ID + "." + m.Ext
		}
		if m.ZoneHint != nil {
			im.ZoneHint = *m.ZoneHint
		}
		out = append(out, im)
		newest = m.ID
	}
	return out, newest
}

// kept tells the screen its photo was processed but the stored result stays
// (a manual entry, or a better earlier read): no tyre.decoded/tread.measured.
func (s *Server) kept(ctx context.Context, j *jobs.Job, pos, mediaID string) {
	s.emit(ctx, *j.InspectionID, events.JobProgress, map[string]any{"job_id": j.ID, "kind": j.Kind,
		"media_id": mediaID, "wheel_pos": pos, "progress": 1, "kept": true})
}

func (s *Server) runSidewall(ctx context.Context, j *jobs.Job, agg *store.Aggregate, m *store.Media) (any, error) {
	if m.WheelPos == nil {
		return nil, jobs.Permanent(errors.New("sidewall photo without wheel_pos"))
	}
	pos := *m.WheelPos
	imgs, newest := s.images(sidewallMedia(wheelMedia(agg, media.KindSidewall, pos)))
	res, err := s.Pipeline.Sidewall.Read(ctx, agg.ID+"-"+pos, imgs, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if !res.OK && res.Error == tyrecode.ErrNoReader {
		return nil, errors.New(res.Error) // outage: retry, then job.failed
	}
	if res.Source == "" {
		res.Source = "AUTO"
	}
	written, err := s.Store.UpsertTyre(ctx, agg.ID, schema.WheelPos(pos), res, "AUTO")
	if err != nil {
		return nil, err
	}
	if written {
		s.emit(ctx, agg.ID, events.TyreDecoded, withFields(res, map[string]any{
			"wheel_pos": pos, "media_id": newest, "job_id": j.ID}))
	} else {
		s.kept(ctx, j, pos, newest)
	}
	return map[string]any{"wheel_pos": pos, "ok": res.OK, "images": len(imgs), "stored": written}, nil
}

func (s *Server) runTread(ctx context.Context, j *jobs.Job, agg *store.Aggregate, m *store.Media) (any, error) {
	if m.WheelPos == nil {
		return nil, jobs.Permanent(errors.New("tread photo without wheel_pos"))
	}
	pos := schema.WheelPos(*m.WheelPos)
	imgs, newest := s.images(treadMedia(wheelMedia(agg, media.KindTread, *m.WheelPos)))
	res, err := s.Pipeline.Tread.Measure(ctx, tread.Request{Element: agg.ID + "-" + string(pos), WheelPos: &pos, Images: imgs})
	if err != nil {
		return nil, err // worker unreachable or erroring: retry, then job.failed
	}
	res.WheelPos = &pos
	written, err := s.Store.UpsertTread(ctx, agg.ID, pos, res, "AUTO")
	if err != nil {
		return nil, err
	}
	if written {
		s.emit(ctx, agg.ID, events.TreadMeasured, withFields(res, map[string]any{"media_id": newest, "job_id": j.ID}))
	} else {
		s.kept(ctx, j, string(pos), newest)
	}
	return map[string]any{"wheel_pos": pos, "ok": res.OK, "images": len(imgs), "stored": written}, nil
}

func (s *Server) runWalkaround(ctx context.Context, j *jobs.Job, agg *store.Aggregate, m *store.Media) (any, error) {
	if m.Kind != string(media.KindWalkaround) {
		return map[string]any{"skipped": m.Kind}, nil
	}
	id := agg.ID
	progress := func(p float64) {
		s.emit(ctx, id, events.JobProgress, map[string]any{"job_id": j.ID, "kind": j.Kind, "media_id": m.ID, "progress": p})
	}
	progress(0.05)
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
	progress(0.9)

	// Replace the previous AI proposals in one transaction; what the
	// receptionist reviewed or added stays and is not proposed again.
	for i := range res.Damages {
		res.Damages[i].Status, res.Damages[i].Source = schema.Pending, "AI"
	}
	ids, err := s.Store.ReplaceAIDamages(ctx, id, res.Damages)
	if err != nil {
		return nil, err
	}
	proposed := 0
	for i, did := range ids {
		res.Damages[i].ID = did
		if did != "" {
			proposed++
			s.emit(ctx, id, events.DamageProposed, res.Damages[i])
		}
	}
	// The intake file makes the keyframes servable (/api/v1/l5/files) and the
	// inspection selectable in the check-in/check-out comparison.
	if b, err := json.MarshalIndent(res, "", "  "); err == nil {
		if err := os.WriteFile(filepath.Join(out, id+".json"), b, 0o644); err != nil {
			s.Log.Warn("write intake", "err", err)
		}
	}
	// Raw analysis (keyframes, sectors, direction) for the review screen. Not
	// INTAKE: that kind is only the reviewed sheet frozen at finalize.
	if _, err := s.Store.SaveReport(ctx, id, "ANALYSIS", res); err != nil {
		return nil, err
	}
	s.emit(ctx, id, events.IntakeReady, map[string]any{"element": id, "job_id": j.ID, "media_id": m.ID,
		"damages": proposed, "direction": res.Walk.Direction, "keyframes": len(res.Walk.Keyframes)})
	return map[string]any{"damages": proposed, "detected": len(res.Damages)}, nil
}

// withWheel adds wheel_pos to a rodi.tyre.v1 event (SidewallCapture filters on it).
func withWheel(v any, pos string) json.RawMessage {
	return withFields(v, map[string]any{"wheel_pos": pos})
}

// withFields adds keys to a JSON object event payload.
func withFields(v any, kv map[string]any) json.RawMessage {
	b, _ := json.Marshal(v)
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return b
	}
	for k, x := range kv {
		m[k] = x
	}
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
	now := time.Now().UTC()
	res, err := s.Decoder.Decode(r.Context(), id+"-"+string(pos), req.Text, now)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	if !res.OK {
		writeErr(w, 422, fmt.Errorf("no tyre code found in %q", req.Text))
		return
	}
	agg, err := s.Store.GetAggregate(r.Context(), id)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	// Typing only the size keeps the DOT read from the photo (and vice versa).
	var prev schema.TyreResult
	if b, ok := agg.Tyres[pos]; ok && json.Unmarshal(b, &prev) == nil {
		if text := mergeTyreText(req.Text, res, &prev); text != req.Text {
			if m, err := s.Decoder.Decode(r.Context(), id+"-"+string(pos), text, now); err == nil && m.OK {
				res = m
			}
		}
	}
	res.Source = src
	written, err := s.Store.UpsertTyre(r.Context(), id, pos, res, src)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if written {
		s.emit(r.Context(), id, events.TyreDecoded, withWheel(res, string(pos)))
	}
	writeJSON(w, 200, withWheel(res, string(pos)))
}

// mergeTyreText completes a hand-typed code with the groups it lacks from the
// stored result's normalized text ("<size> <load/speed> <flags> DOT <code>"):
// the size+service part when neither was typed, the DOT when none was typed.
func mergeTyreText(typed string, res, prev *schema.TyreResult) string {
	if prev == nil || prev.Normalized == nil {
		return typed
	}
	head, dot := strings.TrimSpace(*prev.Normalized), ""
	if i := strings.Index(head, "DOT "); i >= 0 {
		head, dot = strings.TrimSpace(head[:i]), head[i:]
	}
	out := typed
	if head != "" && res.WidthMM == nil && res.LoadIndex == nil && res.SpeedSymbol == nil {
		out = head + " " + out
	}
	if dot != "" && res.DOTWeek == nil && res.DOTYear == nil && !strings.Contains(strings.ToUpper(typed), "DOT") {
		out += " " + dot
	}
	return out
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
	written, err := s.Store.UpsertTread(r.Context(), id, pos, res, manualSource(req.Source))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if written {
		s.emit(r.Context(), id, events.TreadMeasured, res)
	}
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

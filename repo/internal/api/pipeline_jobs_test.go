package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

// pipeStore adds the job-handler store calls to the L4 fakeStore.
type pipeStore struct {
	*fakeStore
	written  bool // what UpsertTyre/UpsertTread report
	newer    bool // HasNewerJob
	upserts  int
	tyre     *schema.TyreResult
	replaced []schema.Damage
	ids      []string
}

func (p *pipeStore) UpsertTyre(_ context.Context, _ string, pos schema.WheelPos, r *schema.TyreResult, _ string) (bool, error) {
	p.upserts++
	p.tyre = r
	return p.written, nil
}
func (p *pipeStore) UpsertTread(context.Context, string, schema.WheelPos, *schema.TreadResult, string) (bool, error) {
	p.upserts++
	return p.written, nil
}
func (p *pipeStore) HasNewerJob(context.Context, string, string, int64, *string) (bool, error) {
	return p.newer, nil
}
func (p *pipeStore) ReplaceAIDamages(_ context.Context, _ string, ds []schema.Damage) ([]string, error) {
	p.replaced = ds
	return p.ids, nil
}

type fakeReader struct {
	res  *schema.TyreResult
	got  []media.Image
	read int
}

func (f *fakeReader) Read(_ context.Context, el string, imgs []media.Image, _ time.Time) (*schema.TyreResult, error) {
	f.read++
	f.got = imgs
	r := *f.res
	return &r, nil
}

type fakeMeasurer struct{ err error }

func (f fakeMeasurer) Measure(context.Context, tread.Request) (*schema.TreadResult, error) {
	return nil, f.err
}

type fakeAnalyzer struct{ res *schema.Intake }

func (f fakeAnalyzer) Analyze(context.Context, media.Video, intake.AnalyzeOptions) (*schema.Intake, error) {
	return f.res, nil
}

func str(s string) *string { return &s }

// pipeServer: inspection with three FL sidewall photos and one FR, a walk-around video.
func pipeServer(t *testing.T) (*Server, *pipeStore, <-chan events.Event) {
	t.Helper()
	fs := newFake()
	fs.agg.Media = []store.Media{
		{ID: "m1", Kind: "SIDEWALL", WheelPos: str("FL"), SHA256: strings.Repeat("a", 64), Ext: "jpg"},
		{ID: "m2", Kind: "SIDEWALL", WheelPos: str("FL"), SHA256: strings.Repeat("b", 64), Ext: "jpg", OriginalName: "FL-size.jpg"},
		{ID: "m3", Kind: "SIDEWALL", WheelPos: str("FL"), SHA256: strings.Repeat("c", 64), Ext: "jpg", OriginalName: "FL-dot.jpg"},
		{ID: "m4", Kind: "SIDEWALL", WheelPos: str("FR"), SHA256: strings.Repeat("d", 64), Ext: "jpg"},
		{ID: "v1", Kind: "WALKAROUND", SHA256: strings.Repeat("e", 64), Ext: "mp4", OriginalName: "walk.mp4"},
		{ID: "t1", Kind: "TREAD", WheelPos: str("FL"), SHA256: strings.Repeat("f", 64), Ext: "jpg"},
	}
	ps := &pipeStore{fakeStore: fs, written: true}
	blobs, err := media.NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: ps, Blobs: blobs, Broker: events.NewBroker(), Decoder: tyrecode.NewDecoder()}
	s.Handler() // sets Log
	ch, cancel := s.Broker.Subscribe(fs.agg.ID)
	t.Cleanup(cancel)
	return s, ps, ch
}

func job(s *Server, kind jobs.Kind, mediaID string, attempt int) *jobs.Job {
	id := s.Store.(*pipeStore).agg.ID
	return &jobs.Job{ID: 42, Kind: kind, InspectionID: &id, Payload: json.RawMessage(`{"media_id":"` + mediaID + `"}`),
		Attempt: attempt, MaxAttempts: 3}
}

// drain returns the events published so far, keyed by type.
func drain(ch <-chan events.Event) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for {
		select {
		case e := <-ch:
			var m map[string]any
			_ = json.Unmarshal(e.Data, &m)
			out[e.Type] = append(out[e.Type], m)
		default:
			return out
		}
	}
}

func okTyre() *schema.TyreResult {
	r := schema.NewTyreResult(2, "x", "ocr")
	w := 205
	r.WidthMM, r.OK = &w, true
	return r
}

func TestSidewallJobEvents(t *testing.T) {
	s, ps, ch := pipeServer(t)
	rd := &fakeReader{res: okTyre()}
	s.Pipeline.Sidewall = rd
	light, _ := s.JobHandlers()
	h := light[jobs.KindL2Sidewall]

	if _, err := h(context.Background(), job(s, jobs.KindL2Sidewall, "m3", 1)); err != nil {
		t.Fatal(err)
	}
	// Only the two latest FL photos, by their original names.
	if len(rd.got) != 2 || rd.got[0].Name != "FL-size.jpg" || rd.got[1].Name != "FL-dot.jpg" {
		t.Errorf("images %+v", rd.got)
	}
	ev := drain(ch)
	d := ev[events.TyreDecoded]
	if len(d) != 1 || d[0]["media_id"] != "m3" || d[0]["wheel_pos"] != "FL" || d[0]["job_id"] != float64(42) {
		t.Fatalf("tyre.decoded %v", ev)
	}

	// Upsert skipped (manual or better result kept): no tyre.decoded, a "kept" progress instead.
	ps.written = false
	if _, err := h(context.Background(), job(s, jobs.KindL2Sidewall, "m3", 1)); err != nil {
		t.Fatal(err)
	}
	ev = drain(ch)
	if len(ev[events.TyreDecoded]) != 0 || len(ev[events.JobProgress]) != 1 || ev[events.JobProgress][0]["kept"] != true {
		t.Fatalf("skipped upsert emitted %v", ev)
	}
}

func TestSidewallOutageRetriesThenFails(t *testing.T) {
	s, ps, ch := pipeServer(t)
	down := schema.NewTyreResult(2, "x", "ocr")
	down.Error = tyrecode.ErrNoReader
	s.Pipeline.Sidewall = &fakeReader{res: down}
	light, _ := s.JobHandlers()
	h := light[jobs.KindL2Sidewall]

	if _, err := h(context.Background(), job(s, jobs.KindL2Sidewall, "m3", 1)); err == nil || jobs.IsPermanent(err) {
		t.Fatalf("outage must be a retryable error: %v", err)
	}
	if ev := drain(ch); len(ev) != 0 || ps.upserts != 0 {
		t.Fatalf("outage stored or emitted: %v upserts=%d", ev, ps.upserts)
	}
	if _, err := h(context.Background(), job(s, jobs.KindL2Sidewall, "m3", 3)); err == nil {
		t.Fatal("want error")
	}
	f := drain(ch)[events.JobFailed]
	if len(f) != 1 || f[0]["job_id"] != float64(42) || f[0]["media_id"] != "m3" {
		t.Fatalf("job.failed %v", f)
	}

	// Superseded by a later job for the wheel: skipped, and never job.failed.
	ps.newer = true
	rd := s.Pipeline.Sidewall.(*fakeReader)
	before := rd.read
	if res, err := h(context.Background(), job(s, jobs.KindL2Sidewall, "m3", 3)); err != nil || rd.read != before {
		t.Fatalf("superseded job ran: %v %v", res, err)
	}
	if ev := drain(ch); len(ev) != 0 {
		t.Fatalf("superseded job emitted %v", ev)
	}
}

func TestPermanentJobErrors(t *testing.T) {
	s, _, ch := pipeServer(t)
	s.Pipeline.Sidewall = &fakeReader{res: okTyre()}
	s.Pipeline.Tread = fakeMeasurer{err: errors.New("worker down")}
	light, _ := s.JobHandlers()

	_, err := light[jobs.KindL2Sidewall](context.Background(), job(s, jobs.KindL2Sidewall, "nope", 1))
	if !jobs.IsPermanent(err) {
		t.Fatalf("missing media: %v", err)
	}
	if f := drain(ch)[events.JobFailed]; len(f) != 1 || f[0]["media_id"] != "nope" {
		t.Fatalf("permanent failure must report at once: %v", f)
	}
	// Worker errors retry (no job.failed before the last attempt).
	_, err = light[jobs.KindL3Tread](context.Background(), job(s, jobs.KindL3Tread, "t1", 1))
	if err == nil || jobs.IsPermanent(err) {
		t.Fatalf("worker error: %v", err)
	}
	if ev := drain(ch); len(ev) != 0 {
		t.Fatalf("emitted %v", ev)
	}
}

func TestTreadMedia(t *testing.T) {
	m := func(id, hint string) store.Media {
		x := store.Media{ID: id}
		if hint != "" {
			x.ZoneHint = &hint
		}
		return x
	}
	ids := func(ms []store.Media) string {
		var s []string
		for _, x := range ms {
			s = append(s, x.ID)
		}
		return strings.Join(s, ",")
	}
	// Retake of CENTER: the newest per zone, older hint-less photos dropped.
	got := treadMedia([]store.Media{m("a", ""), m("b", "INNER"), m("c", "CENTER"), m("d", "OUTER"), m("e", "CENTER")})
	if ids(got) != "b,d,e" {
		t.Errorf("hinted: %s", ids(got))
	}
	// Newest capture without hints: only that run, at most 3.
	got = treadMedia([]store.Media{m("a", "INNER"), m("b", ""), m("c", ""), m("d", ""), m("e", "")})
	if ids(got) != "c,d,e" {
		t.Errorf("hint-less: %s", ids(got))
	}
	if got := sidewallMedia([]store.Media{m("a", "")}); ids(got) != "a" {
		t.Errorf("one sidewall: %s", ids(got))
	}
}

func TestWalkaroundStoresAnalysisNotIntake(t *testing.T) {
	s, ps, ch := pipeServer(t)
	res := schema.NewIntake("x", "walk.mp4")
	res.OK = true
	res.Damages = []schema.Damage{{Part: "DOOR_FRONT", Side: schema.Left, Type: schema.Scratch},
		{Part: "HOOD", Side: schema.Center, Type: schema.Dent}}
	s.Pipeline.Intake = fakeAnalyzer{res: res}
	s.Pipeline.L5Out = t.TempDir()
	ps.ids = []string{"d1", ""} // second matches a reviewed damage
	_, heavy := s.JobHandlers()
	if _, err := heavy[jobs.KindMediaProbe](context.Background(), job(s, jobs.KindMediaProbe, "v1", 1)); err != nil {
		t.Fatal(err)
	}
	if _, ok := ps.agg.Reports["INTAKE"]; ok {
		t.Error("raw analysis stored as INTAKE")
	}
	if _, ok := ps.agg.Reports["ANALYSIS"]; !ok {
		t.Error("analysis not stored")
	}
	if len(ps.replaced) != 2 || ps.replaced[0].Status != schema.Pending || ps.replaced[0].Source != "AI" {
		t.Errorf("replaced %+v", ps.replaced)
	}
	ev := drain(ch)
	if len(ev[events.DamageProposed]) != 1 || ev[events.DamageProposed][0]["id"] != "d1" {
		t.Errorf("damage.proposed %v", ev[events.DamageProposed])
	}
	r := ev[events.IntakeReady]
	if len(r) != 1 || r[0]["job_id"] != float64(42) || r[0]["media_id"] != "v1" || r[0]["damages"] != float64(1) {
		t.Errorf("intake.ready %v", r)
	}
	for _, p := range ev[events.JobProgress] {
		if p["media_id"] != "v1" || p["job_id"] != float64(42) {
			t.Errorf("job.progress %v", p)
		}
	}
}

func TestPutTyreRejectsAndMerges(t *testing.T) {
	s, ps, ch := pipeServer(t)
	prev, _ := s.Decoder.Decode(context.Background(), "x", "195/65 R15 91H DOT 3423", time.Now())
	b, _ := json.Marshal(prev)
	ps.agg.Tyres[schema.FL] = b
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	put := func(text string) (int, map[string]any) {
		body, _ := json.Marshal(map[string]string{"text": text, "source": "MANUAL"})
		req, _ := http.NewRequest("PUT", ts.URL+"/api/v1/inspections/"+ps.agg.ID+"/tyres/fl", strings.NewReader(string(body)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	if code, _ := put("HELLO"); code != 422 || ps.upserts != 0 {
		t.Fatalf("garbage: %d, upserts %d", code, ps.upserts)
	}
	if ev := drain(ch); len(ev) != 0 {
		t.Fatalf("garbage emitted %v", ev)
	}
	// Only the size typed: the DOT read from the photo stays.
	code, m := put("205/55 R16 91V")
	if code != 200 || m["width_mm"] != float64(205) || m["dot_week"] != float64(34) || m["dot_year"] != float64(2023) {
		t.Fatalf("merge: %d %v", code, m)
	}
	if ps.tyre == nil || ps.tyre.Source != "MANUAL" || *ps.tyre.WidthMM != 205 || ps.tyre.DOTWeek == nil {
		t.Errorf("stored %+v", ps.tyre)
	}
	// Only a DOT typed: the size stays.
	if _, m = put("DOT 1220"); m["width_mm"] != float64(195) || m["dot_year"] != float64(2020) {
		t.Errorf("dot only: %v", m)
	}
	if len(drain(ch)[events.TyreDecoded]) != 2 {
		t.Error("manual entries must emit tyre.decoded")
	}
}

func TestIntakeForFinalizeFromRows(t *testing.T) {
	fs := newFake()
	an := schema.NewIntake(fs.agg.ID, "walk.mp4")
	an.Walk.Direction = "CW"
	b, _ := json.Marshal(an)
	fs.agg.Reports["ANALYSIS"] = b
	for _, d := range []schema.Damage{
		{ID: "a", Part: "HOOD", Status: schema.Confirmed}, {ID: "b", Part: "ROOF", Status: schema.Rejected},
		{ID: "c", Part: "DOOR_FRONT", Status: schema.Pending}} {
		raw, _ := json.Marshal(d)
		fs.agg.Damages = append(fs.agg.Damages, raw)
	}
	fresh, stored, err := intakeForFinalize(fs.agg, nil)
	if err != nil || stored != nil || fresh == nil {
		t.Fatalf("%v %v %v", fresh, stored, err)
	}
	if fresh.Walk.Direction != "CW" || fresh.Video.File != "walk.mp4" {
		t.Errorf("walk/video not from the analysis: %+v %+v", fresh.Walk, fresh.Video)
	}
	if len(fresh.Damages) != 2 || fresh.Damages[0].ID != "a" || fresh.Damages[1].ID != "c" {
		t.Errorf("damages %+v (rejected must be left out)", fresh.Damages)
	}
}

// A device draft saved before a re-analysis: its deleted proposals (dead ids)
// and old walk must not reach the frozen sheet; hand-added damages stay and
// stored proposals the draft never saw are added.
func TestIntakeForFinalizeReconcilesReviewed(t *testing.T) {
	fs := newFake()
	an := schema.NewIntake(fs.agg.ID, "second.mp4")
	an.Walk.Direction = "CCW"
	b, _ := json.Marshal(an)
	fs.agg.Reports["ANALYSIS"] = b
	for _, d := range []schema.Damage{
		{ID: "kept", Part: "HOOD", Status: schema.Confirmed}, {ID: "new1", Part: "ROOF", Status: schema.Pending},
		{ID: "rej", Part: "TRUNK", Status: schema.Rejected}} {
		raw, _ := json.Marshal(d)
		fs.agg.Damages = append(fs.agg.Damages, raw)
	}
	g := "G1"
	rev := schema.NewIntake(fs.agg.ID, "first.mp4")
	rev.Walk.Direction = "CW"
	rev.Damages = []schema.Damage{
		{ID: "old1", Part: "DOOR_FRONT", Status: schema.Pending, GroupID: &g},
		{ID: "kept", Part: "HOOD", Status: schema.Confirmed, GroupID: &g, DescriptionES: "edited"},
		{ID: "old2", Part: "BUMPER_REAR", Status: schema.Pending},
		{Part: "MIRROR", Status: schema.Confirmed, Source: "MANUAL"},
	}
	fresh, _, err := intakeForFinalize(fs.agg, rev)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range fresh.Damages {
		got = append(got, d.ID+":"+d.Part)
	}
	if want := "kept:HOOD :MIRROR new1:ROOF"; strings.Join(got, " ") != want {
		t.Errorf("damages %v, want %s", got, want)
	}
	if fresh.Damages[0].DescriptionES != "edited" || fresh.Damages[0].GroupID != nil {
		t.Errorf("draft copy of a surviving row must win, lone group cleared: %+v", fresh.Damages[0])
	}
	if fresh.Walk.Direction != "CCW" || fresh.Video.File != "second.mp4" {
		t.Errorf("walk/video not from the latest analysis: %+v %+v", fresh.Walk, fresh.Video)
	}
}

// A hand-added damage whose POST was stored but whose answer never reached the
// draft (review left, response lost) is still id-less in the draft: its
// client_id makes it the stored row, not a second damage.
func TestIntakeForFinalizeMatchesClientID(t *testing.T) {
	fs := newFake()
	for _, d := range []schema.Damage{
		{ID: "d1", Part: "DOOR_FRONT", Status: schema.Confirmed, Source: "MANUAL", ClientID: "k1"},
		{ID: "d2", Part: "HOOD", Status: schema.Rejected, Source: "MANUAL", ClientID: "k3"}} {
		raw, _ := json.Marshal(d)
		fs.agg.Damages = append(fs.agg.Damages, raw)
	}
	rev := schema.NewIntake(fs.agg.ID, "walk.mp4")
	rev.Damages = []schema.Damage{
		{Part: "DOOR_FRONT", Status: schema.Confirmed, Source: "MANUAL", ClientID: "k1", DescriptionES: "draft"},
		{Part: "ROOF", Status: schema.Confirmed, Source: "MANUAL", ClientID: "k2"}, // never stored: stays
	}
	fresh, _, err := intakeForFinalize(fs.agg, rev)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range fresh.Damages {
		got = append(got, d.ID+":"+d.Part)
	}
	if want := "d1:DOOR_FRONT :ROOF"; strings.Join(got, " ") != want {
		t.Errorf("damages %v, want %s (one DOOR_FRONT)", got, want)
	}
	if fresh.Damages[0].DescriptionES != "draft" {
		t.Errorf("the draft's copy of the matched row must win: %+v", fresh.Damages[0])
	}
}

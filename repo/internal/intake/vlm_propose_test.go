package intake

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/vlm"
)

// fakeVLM answers every request with fn (in-memory vlm.Provider).
type fakeVLM struct {
	fn    func(req vlm.Request) (any, error)
	calls int
}

func (f *fakeVLM) Name() string  { return "fake" }
func (f *fakeVLM) Model() string { return "fake-1" }
func (f *fakeVLM) Extract(_ context.Context, req vlm.Request) (*vlm.Response, error) {
	f.calls++
	v, err := f.fn(req)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(v)
	return &vlm.Response{Provider: "fake", Model: "fake-1", JSON: b}, nil
}

func TestMapSide(t *testing.T) {
	cases := []struct {
		part, view string
		cx         float64
		hint       string
		want       schema.Side
	}{
		{"BUMPER_FRONT", "FRONT", 0.2, "", schema.Right}, // car faces camera: screen-left = vehicle right
		{"BUMPER_FRONT", "FRONT", 0.8, "", schema.Left},
		{"BUMPER_FRONT", "FRONT", 0.5, "", schema.Center},
		{"BUMPER_REAR", "REAR", 0.2, "", schema.Left}, // car faces away: screen-left = vehicle left
		{"TAILLIGHT", "REAR", 0.9, "", schema.Right},
		{"DOOR_FRONT", "LEFT", 0.9, "", schema.Left},
		{"BUMPER_FRONT", "FRONT_RIGHT", 0.1, "", schema.Right},
		{"BONNET", "FRONT_LEFT", 0.9, "", schema.Center},
		{"HEADLIGHT", "FRONT", 0.5, "BOTH", schema.Both},
		{"FENDER_FRONT", "FRONT", 0.5, "", schema.Both},
		{"DOOR_REAR", "", 0.3, "", schema.Both},
	}
	for _, c := range cases {
		if got := MapSide(c.part, c.view, c.cx, c.hint); got != c.want {
			t.Errorf("MapSide(%s,%s,%.1f,%s)=%s want %s", c.part, c.view, c.cx, c.hint, got, c.want)
		}
	}
}

func TestPHashAndShift(t *testing.T) {
	w, h := 64, 48
	a := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a[y*w+x] = byte((x * 7 % 64) * 4)
		}
	}
	b := make([]byte, w*h) // a shifted right by 3 px
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			b[y*w+x] = a[y*w+max(0, x-3)]
		}
	}
	if s := profileShift(colProfile(a, w, h), colProfile(b, w, h), 10); s < 2.5 || s > 3.5 {
		t.Errorf("shift %.2f, want ~3", s)
	}
	c := make([]byte, w*h)
	for i := range c {
		c[i] = byte((i / w) * 5)
	}
	if d := bits.OnesCount64(pHash(a, w, h) ^ pHash(c, w, h)); d < 10 {
		t.Errorf("different images pHash distance only %d", d)
	}
	if laplacianVar(a, w, h) <= laplacianVar(c, w, h) {
		t.Errorf("textured image should be sharper than a ramp")
	}
}

func TestSelectKeyframesClampAndDedup(t *testing.T) {
	var st []FrameStat
	for i := 0; i < 300; i++ { // 50 s at 6 fps, constant pan
		st = append(st, FrameStat{Idx: i, T: float64(i) / 6, Sharpness: float64(100 + i%7), PHash: uint64(i) * 0x9E3779B97F4A7C15, ShiftX: 2})
	}
	if sel := SelectKeyframes(st, 50, SampleOptions{}); len(sel) != 40 { // 50 s * 0.8, inside [24,60]
		t.Errorf("selected %d, want 40", len(sel))
	}
	for i := range st {
		st[i].PHash = 42 // all identical -> dedup collapses
	}
	if sel := SelectKeyframes(st, 50, SampleOptions{}); len(sel) != 1 {
		t.Errorf("identical frames should collapse to 1, got %d", len(sel))
	}
}

func TestGroupKeyframes(t *testing.T) {
	var kfs []SampledFrame
	for i := 0; i < 20; i++ {
		kfs = append(kfs, SampledFrame{FrameStat: FrameStat{T: float64(i)}})
	}
	n := 0
	for _, g := range GroupKeyframes(kfs, nil, GroupOptions{}) {
		if len(g.Frames) < 2 || len(g.Frames) > 8 {
			t.Errorf("group size %d", len(g.Frames))
		}
		n += len(g.Frames)
	}
	if n != 20 {
		t.Errorf("grouped %d of 20", n)
	}
}

func TestDedupVLM(t *testing.T) {
	mk := func(part string, side schema.Side, tt float64, grp int, amb bool, conf float64) VLMCandidate {
		return VLMCandidate{DamageObs: DamageObs{Part: part, Confidence: conf}, Side: side, T: tt, Group: grp, SideAmbiguous: amb}
	}
	cl := DedupVLM([]VLMCandidate{
		mk("BUMPER_FRONT", schema.Left, 10, 2, false, .6),
		mk("BUMPER_FRONT", schema.Left, 12, 3, false, .7),
		mk("BUMPER_FRONT", schema.Right, 12, 3, false, .5), // other side: separate
		mk("FENDER_FRONT", schema.Both, 30, 7, true, .5),   // ambiguous: joins the sided cluster
		mk("FENDER_FRONT", schema.Left, 31, 7, false, .6),
		mk("BUMPER_FRONT", schema.Left, 40, 10, false, .6), // far in time and batches: separate
	}, MergeGapS)
	if len(cl) != 4 {
		t.Fatalf("clusters %d: %+v", len(cl), cl)
	}
	if cl[0].Members != 2 || cl[0].Conf != 0.8 {
		t.Errorf("merged cluster %+v", cl[0])
	}
	for _, c := range cl {
		if c.Best.Part == "FENDER_FRONT" && (c.Side != schema.Left || c.Members != 2) {
			t.Errorf("ambiguous side not resolved: %+v", c)
		}
	}
}

func writeSolidJPEG(p string) error {
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.Gray{128}}, image.Point{}, draw.Src)
	return saveJPEG(p, img, 80)
}

// The schema follows the internal/vlm structured-output rules, and model
// output is validated (unknown part dropped, ranges clamped, enums repaired).
func TestDamageSchemaAndValidation(t *testing.T) {
	var walk func(path string, v any)
	walk = func(path string, v any) {
		m, ok := v.(map[string]any)
		if !ok {
			return
		}
		for _, k := range []string{"minimum", "maximum", "minItems", "maxItems", "minLength", "oneOf"} {
			if _, bad := m[k]; bad {
				t.Errorf("%s: unsupported keyword %s", path, k)
			}
		}
		if m["type"] == "object" {
			if m["additionalProperties"] != false {
				t.Errorf("%s: additionalProperties must be false", path)
			}
			props, _ := m["properties"].(map[string]any)
			req, _ := m["required"].([]string)
			if len(req) != len(props) {
				t.Errorf("%s: all %d properties must be required, got %d", path, len(props), len(req))
			}
			for k, p := range props {
				walk(path+"."+k, p)
			}
		}
		if it, ok := m["items"]; ok {
			walk(path+"[]", it)
		}
	}
	walk("$", damageSchema())

	dir := t.TempDir()
	p := filepath.Join(dir, "f.jpg")
	if err := writeSolidJPEG(p); err != nil {
		t.Fatal(err)
	}
	fv := &fakeVLM{fn: func(req vlm.Request) (any, error) {
		if req.SchemaName != DamageSchemaName || len(req.Images) != 2 || !strings.HasPrefix(req.Images[1].Label, "frame 1 (t=") {
			t.Errorf("unexpected request %s %d", req.SchemaName, len(req.Images))
		}
		return map[string]any{"damages": []map[string]any{
			{"frame": 1, "part": "DOOR_FRONT", "screen_side": "SCREEN_LEFT", "type": "SCRATCH", "bbox": []float64{0.9, 0.2, 0.5, 0.1}, "confidence": 1.7, "description_es": "Rayada"},
			{"frame": 5, "part": "DOOR_FRONT", "screen_side": "SCREEN_LEFT", "type": "SCRATCH", "bbox": []float64{0, 0, 1, 1}, "confidence": .5},
			{"frame": 0, "part": "WINDSCREEN", "screen_side": "CENTER", "type": "CRACK", "bbox": []float64{0, 0, 1, 1}, "confidence": .5},
			{"frame": 0, "part": "HEADLIGHT", "screen_side": "LEFTISH", "type": "YELLOW", "bbox": []float64{0, 0, 0, 0}, "confidence": .5},
		}}, nil
	}}
	pr := &VLMProposer{Provider: fv}
	got, warns, err := pr.detectDamages(context.Background(), []vlmFrame{{0, 1, p}, {1, 2, p}}, "LEFT")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(warns) != 2 {
		t.Fatalf("kept %d warns %v", len(got), warns)
	}
	if got[0].Confidence != 1 || got[0].BBox[2] > 0.1000001 {
		t.Errorf("not clamped: %+v", got[0])
	}
	if got[1].Type != "OTHER" || got[1].ScreenSide != "CENTER" || got[1].BBox != [4]float64{0, 0, 1, 1} {
		t.Errorf("not sanitised: %+v", got[1])
	}
}

// Record once with a provider, then replay offline: same proposals, no calls.
func TestVLMRecordReplay(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.jpg")
	if err := writeSolidJPEG(p); err != nil {
		t.Fatal(err)
	}
	fv := &fakeVLM{fn: func(req vlm.Request) (any, error) {
		return map[string]any{"damages": []map[string]any{{"frame": 0, "part": "MIRROR", "screen_side": "CENTER", "position": "",
			"type": "SCRATCH", "bbox": []float64{.4, .4, .2, .2}, "confidence": .6, "severity": "LOW", "description_es": "Rayada", "rationale": ""}}}, nil
	}}
	fx := filepath.Join(dir, "fx")
	rec := &vlm.Recorder{Inner: fv, Dir: fx}
	frames := []vlmFrame{{0, 3, p}}
	a, _, err := (&VLMProposer{Provider: rec}).detectDamages(context.Background(), frames, "LEFT")
	if err != nil || len(a) != 1 {
		t.Fatalf("record: %v %v", err, a)
	}
	rp := &vlm.Replayer{Dir: fx, ModelID: fv.Model()}
	b, _, err := (&VLMProposer{Provider: rp}).detectDamages(context.Background(), frames, "LEFT")
	if err != nil || len(b) != 1 || b[0].Part != "MIRROR" {
		t.Fatalf("replay: %v %v", err, b)
	}
	if _, _, err := (&VLMProposer{Provider: rp}).detectDamages(context.Background(), frames, "RIGHT"); err == nil {
		t.Errorf("a different prompt must miss the fixture")
	}
	if fv.calls != 1 {
		t.Errorf("provider called %d times", fv.calls)
	}
}

// Env gating: nothing configured => no proposer; RODI_L5_PROPOSER=vlm with a
// hosted provider but no RODI_USE_CLOUD => a proposer that reports the error.
func TestProposersFromEnv(t *testing.T) {
	for _, k := range []string{"RODI_L5_PROPOSER", "RODI_USE_CLOUD", "RODI_VLM_PROVIDER", "RODI_VLM_REPLAY", "ANTHROPIC_API_KEY"} {
		t.Setenv(k, "")
	}
	if ps := ProposersFromEnv(""); len(ps) != 0 {
		t.Errorf("default must be no proposers, got %d", len(ps))
	}
	t.Setenv("RODI_L5_PROPOSER", "vlm")
	t.Setenv("RODI_VLM_PROVIDER", "anthropic")
	ps := ProposersFromEnv("")
	if len(ps) != 1 {
		t.Fatalf("want 1 proposer")
	}
	if _, err := ps[0].Propose(context.Background(), ProposeInput{}); err == nil || !strings.Contains(err.Error(), "RODI_USE_CLOUD") {
		t.Errorf("hosted VLM without the cloud gate must fail loudly, got %v", err)
	}
	t.Setenv("RODI_L5_PROPOSER", "vlm,yolo")
	if ps := ProposersFromEnv("http://127.0.0.1:1"); len(ps) != 2 || ps[1].Name() != "yolo" {
		t.Errorf("vlm,yolo: %d", len(ps))
	}
}

// End to end on a synthetic video: replayed cues are not needed — a fake cue
// source puts the whole clip on the LEFT flank, the fake VLM reports one
// centred scratch, and the analyzer must emit one PENDING/AI LEFT damage with
// evidence paths relative to the output dir.
type fixedCues struct{ c *Cues }

func (f fixedCues) Cues(context.Context, string) (*Cues, error) { return f.c, nil }

func TestAnalyzeSyntheticVideoWithVLM(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	vid := filepath.Join(dir, "syn.mp4")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=8:size=320x240:rate=25",
		"-pix_fmt", "yuv420p", vid).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot synthesise: %v %s", err, out)
	}
	// Left flank for 8 s: no plate, no red, walking clockwise => flank views;
	// the lap model's θ0 search then decides LEFT vs RIGHT only by the
	// quiet-flank bonus, so pin the view through a 1-sector track instead.
	c := &Cues{DurationS: 8, FPS: 25, Width: 320, Height: 240, SampleFPS: 4}
	for i := 0; i < 32; i++ {
		f := 0.0
		c.Samples = append(c.Samples, CueSample{T: float64(i) / 4, Sharpness: 100, FlowDX: &f})
	}
	fv := &fakeVLM{fn: func(req vlm.Request) (any, error) {
		return map[string]any{"damages": []DamageObs{{Frame: 0, Part: "DOOR_FRONT", ScreenSide: "CENTER", Type: "SCRATCH",
			BBox: [4]float64{.4, .4, .2, .2}, Confidence: .7, DescriptionES: "Rayada"}}}, nil
	}}
	a := &WalkAnalyzer{Cues: fixedCues{c}, Params: DefaultViewParams(), PerSector: 1, ExtractFrame: true, SaveCues: true,
		Proposers: []Proposer{&pinnedView{inner: &VLMProposer{Provider: fv, Sample: SampleOptions{MinFrames: 6}}, view: LeftV}}}
	out := filepath.Join(dir, "out")
	res, err := a.Analyze(context.Background(), media.Video{Path: vid, Name: "syn.mp4"}, AnalyzeOptions{Element: "syn", FramesTo: filepath.Join(out, "syn_frames")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || len(res.Damages) != 1 || fv.calls == 0 {
		t.Fatalf("ok=%v damages=%d calls=%d notes=%v", res.OK, len(res.Damages), fv.calls, res.Notes)
	}
	d := res.Damages[0]
	if d.Side != schema.Left || d.Status != schema.Pending || d.Source != "AI" || d.Diagram == nil || d.ZoneLabelES == "" || d.N != 1 {
		t.Errorf("damage %+v", d)
	}
	if d.Evidence == nil || !strings.HasPrefix(d.Evidence.CropPath, "syn_frames/vlm/crops/") {
		t.Fatalf("evidence %+v", d.Evidence)
	}
	if _, err := os.Stat(filepath.Join(out, d.Evidence.CropPath)); err != nil {
		t.Errorf("crop missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "syn.timings.json")); err != nil {
		t.Errorf("timings missing: %v", err)
	}
}

// pinnedView overrides the view track (test helper).
type pinnedView struct {
	inner Proposer
	view  View
}

func (p *pinnedView) Name() string { return p.inner.Name() }
func (p *pinnedView) Propose(ctx context.Context, in ProposeInput) (*Proposals, error) {
	tr := &ViewTrack{}
	for t := 0.0; t <= in.DurationS; t += 0.25 {
		tr.T = append(tr.T, t)
		tr.Views = append(tr.Views, p.view)
	}
	in.Track = tr
	return p.inner.Propose(ctx, in)
}

// The oracle drives the merged pipeline on real GT: with perfect damage
// answers every LEFT/RIGHT item it reports must land on the right flank or
// on BOTH (unknown), never on the opposite flank, given the replayed views.
func TestOracleNeverFlipsFlank(t *testing.T) {
	for _, v := range []string{"angel", "bea", "elisenda", "jordi", "sergi"} {
		gt, err := LoadGT(filepath.Join("..", "..", "testdata", "l5", v+".gt.json"))
		if err != nil {
			t.Fatal(err)
		}
		l, err := LoadViewLabels(filepath.Join("..", "..", "testdata", "l5", v+".views.json"))
		if err != nil {
			t.Fatal(err)
		}
		c, err := LoadCues(filepath.Join("..", "..", "testdata", "l5", "cues", v+".cues.json"))
		if err != nil {
			t.Fatal(err)
		}
		tr := InferViews(c, DefaultViewParams())
		o := &OracleVLM{GT: gt, Labels: l}
		for _, it := range gt.Items {
			if it.Side != schema.Left && it.Side != schema.Right {
				continue
			}
			for _, r := range it.TRanges {
				for tt := r[0]; tt <= r[1]; tt += 0.5 {
					tv, ok := o.trueView(tt)
					if !ok || !partVisibleIn(it.Part, tv) {
						continue
					}
					cx, hint, ok := oracleScreen(it.Part, it.Side, tv)
					if !ok {
						continue
					}
					pv, _ := tr.ViewAt(tt)
					got := MapSide(it.Part, pv.String(), cx, hint)
					if (got == schema.Left || got == schema.Right) && got != it.Side {
						t.Errorf("%s #%d %s at %.1fs: true view %s, predicted %s -> %s, GT %s", v, it.NTxt, it.Part, tt, tv, pv, got, it.Side)
					}
				}
			}
		}
	}
}

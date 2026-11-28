package intake

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math/bits"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

func TestViewFromObsAllViews(t *testing.T) {
	// ObsForView is the inverse; also check the corner geometry explicitly.
	for _, v := range ViewRing {
		if got := ViewFromObs(ObsForView(v)); got != v {
			t.Errorf("%s -> %s", v, got)
		}
	}
	cases := []struct {
		o    ViewObs
		want string
	}{
		// sergi 7.3 s: steering wheel visible, front toward screen-left => LEFT
		{ViewObs{EndVisible: "NONE", FlankVisible: true, FrontDirection: "SCREEN_LEFT"}, "LEFT"},
		// bea 7.2 s: grille screen-right, wheel screen-left => FRONT_RIGHT
		{ViewObs{EndVisible: "FRONT", FlankVisible: true, FrontDirection: "SCREEN_RIGHT"}, "FRONT_RIGHT"},
		// sergi 5.2 s: rear face screen-right, flank screen-left => front toward screen-left => REAR_LEFT
		{ViewObs{EndVisible: "REAR", FlankVisible: true, FrontDirection: "SCREEN_LEFT"}, "REAR_LEFT"},
		{ViewObs{EndVisible: "NONE", Closeup: true}, ViewUnknown},
		{ViewObs{EndVisible: "NONE", FlankVisible: true, FrontDirection: "UNKNOWN"}, ViewUnknown},
	}
	for _, c := range cases {
		if got := ViewFromObs(c.o); got != c.want {
			t.Errorf("%+v -> %s, want %s", c.o, got, c.want)
		}
	}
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
		{"DOOR_REAR", ViewUnknown, 0.3, "", schema.Both},
	}
	for _, c := range cases {
		if got := MapSide(c.part, c.view, c.cx, c.hint); got != c.want {
			t.Errorf("MapSide(%s,%s,%.1f,%s)=%s want %s", c.part, c.view, c.cx, c.hint, got, c.want)
		}
	}
}

func TestSmoothViews(t *testing.T) {
	obs := []string{"LEFT", "LEFT", "RIGHT", "LEFT", ViewUnknown, ViewUnknown, "FRONT_LEFT", "FRONT"}
	conf := []float64{.9, .9, .6, .9, 0, 0, .9, .9}
	got := SmoothViews(obs, conf)
	if got[2] != "LEFT" {
		t.Errorf("isolated RIGHT between LEFTs not corrected: %v", got)
	}
	for i, v := range got {
		if v == ViewUnknown {
			t.Errorf("frame %d left unknown: %v", i, got)
		}
	}
	if WalkDirection(got) != "CW" { // LEFT -> FRONT_LEFT -> FRONT is clockwise from above
		t.Errorf("direction %s for %v", WalkDirection(got), got)
	}
	if d := WalkDirection([]string{"RIGHT", "FRONT_RIGHT", "FRONT", "FRONT_LEFT"}); d != "CCW" {
		t.Errorf("jordi-like walk: %s", d)
	}
	if v := SmoothViews([]string{ViewUnknown, ViewUnknown}, []float64{0, 0}); v[0] != ViewUnknown {
		t.Errorf("no observations should stay UNKNOWN, got %v", v)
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
	if d := bits.OnesCount64(pHash(a, w, h) ^ pHash(a, w, h)); d != 0 {
		t.Errorf("same image pHash distance %d", d)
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
	sel := SelectKeyframes(st, 50, SampleOptions{})
	if len(sel) != 40 { // 50 s * 0.8 = 40, inside [24,60]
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
	var kfs []Keyframe
	for i := 0; i < 20; i++ {
		kfs = append(kfs, Keyframe{FrameStat: FrameStat{T: float64(i), PHash: 0}})
	}
	gs := GroupKeyframes(kfs, nil, GroupOptions{})
	n := 0
	for _, g := range gs {
		if len(g.Frames) < 2 || len(g.Frames) > 8 {
			t.Errorf("group size %d", len(g.Frames))
		}
		n += len(g.Frames)
	}
	if n != 20 {
		t.Errorf("grouped %d of 20", n)
	}
}

func TestDedup(t *testing.T) {
	mk := func(part string, side schema.Side, tt float64, grp int, amb bool, conf float64) Candidate {
		return Candidate{DamageObs: DamageObs{Part: part, Confidence: conf}, Side: side, T: tt, Group: grp, SideAmbiguous: amb}
	}
	cl := Dedup([]Candidate{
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

func TestEvaluate(t *testing.T) {
	gt := &GroundTruth{Video: "x", DurationS: 60, Items: []GTItem{
		{NTxt: 1, Part: "BUMPER_FRONT", Side: schema.Left, TRanges: [][2]float64{{10, 12}}, PDFStatus: schema.Ptr("CONFIRMED"), GTConfidence: 1},
		{NTxt: 2, Part: "HEADLIGHT", Side: schema.Both, TRanges: [][2]float64{{20, 30}}, GTConfidence: 1},
		{NTxt: 3, Part: "SILL", AltParts: []string{"DOOR_REAR"}, Side: schema.Right, TRanges: [][2]float64{{40, 42}}, GTConfidence: .6},
	}}
	d := func(n int, part string, side schema.Side, a, b, c float64) schema.Damage {
		return schema.Damage{N: n, Part: part, Side: side, TStartS: a, TEndS: b, Confidence: c, Status: schema.Pending}
	}
	pred := &schema.Intake{Damages: []schema.Damage{
		d(1, "BUMPER_FRONT", schema.Left, 13.5, 14, .9), // within the ±2 s tolerance
		d(2, "HEADLIGHT", schema.Right, 25, 26, .8),     // GT BOTH: any side
		d(3, "HEADLIGHT", schema.Left, 25, 26, .7),      // duplicate
		d(4, "DOOR_REAR", schema.Left, 41, 41, .6),      // wrong side -> FP, side checked & wrong
		d(5, "ROOF", schema.Center, 5, 6, .5),           // FP
	}}
	m, err := Evaluate(gt, pred)
	if err != nil {
		t.Fatal(err)
	}
	if m.Matched != 2 || m.Duplicates != 1 || m.FalsePositives != 2 {
		t.Errorf("TP %d dup %d FP %d", m.Matched, m.Duplicates, m.FalsePositives)
	}
	if m.Recall != 0.667 || m.RecallConfirmed != 1 || m.Precision != 0.5 {
		t.Errorf("recall %.3f rc %.3f precision %.3f", m.Recall, m.RecallConfirmed, m.Precision)
	}
	if m.SideChecked != 4 || m.SideCorrect != 3 {
		t.Errorf("side %d/%d", m.SideCorrect, m.SideChecked)
	}
}

func TestClaudeVLMValidation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.jpg")
	if err := writeSolidJPEG(p); err != nil {
		t.Fatal(err)
	}
	mc := &MockCaller{Fn: func(req ToolRequest) (any, error) {
		if req.Tool != "report_damages" || len(req.Images) != 2 || !strings.HasPrefix(req.Images[1].Label, "frame 1 (t=") {
			t.Errorf("unexpected request %s %d", req.Tool, len(req.Images))
		}
		return map[string]any{"damages": []map[string]any{
			{"frame": 1, "part": "DOOR_FRONT", "screen_side": "SCREEN_LEFT", "type": "SCRATCH", "bbox": []float64{0.9, 0.2, 0.5, 0.1}, "confidence": 1.7, "description_es": "Rayada"},
			{"frame": 5, "part": "DOOR_FRONT", "screen_side": "SCREEN_LEFT", "type": "SCRATCH", "bbox": []float64{0, 0, 1, 1}, "confidence": .5},
			{"frame": 0, "part": "WINDSCREEN", "screen_side": "CENTER", "type": "CRACK", "bbox": []float64{0, 0, 1, 1}, "confidence": .5},
			{"frame": 0, "part": "HEADLIGHT", "screen_side": "LEFTISH", "type": "YELLOW", "bbox": []float64{0, 0, 0, 0}, "confidence": .5},
		}}, nil
	}}
	v := &ClaudeVLM{Caller: mc}
	got, warns, err := v.DetectDamages(context.Background(), []FrameRef{{0, 1, p}, {1, 2, p}}, "LEFT")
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

// writeSolidJPEG writes a tiny grey JPEG for tests.
func writeSolidJPEG(p string) error {
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.Gray{128}}, image.Point{}, draw.Src)
	return saveJPEG(p, img, 80)
}

func TestAnthropicCallerWire(t *testing.T) {
	var seen map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "k" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("bad request %s %v", r.URL.Path, r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &seen)
		io.WriteString(w, `{"content":[{"type":"text","text":"ok"},{"type":"tool_use","name":"report_views","input":{"frames":[]}}],"stop_reason":"tool_use"}`)
	}))
	defer srv.Close()
	t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
	c := NewAnthropicCaller("k", "")
	out, err := c.CallTool(context.Background(), ToolRequest{Tool: "report_views", Schema: viewSchema, Prompt: "p", Images: []ToolImage{{Label: "frame 0 (t=0.0s)", JPEG: []byte{1, 2}}}})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"frames":[]}` {
		t.Errorf("tool input %s", out)
	}
	tc, _ := seen["tool_choice"].(map[string]any)
	if tc["type"] != "tool" || tc["name"] != "report_views" || seen["model"] != DefaultModel {
		t.Errorf("request body %v", seen)
	}
}

func TestCallerGatingAndReplay(t *testing.T) {
	t.Setenv("RODI_REPLAY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	if c, _ := CallerFromEnv(true); c != nil {
		t.Error("no key: must not create a cloud caller")
	}
	t.Setenv("ANTHROPIC_API_KEY", "k")
	if c, _ := CallerFromEnv(false); c != nil {
		t.Error("key but RODI_USE_CLOUD!=1: must not create a cloud caller")
	}
	dir := t.TempDir()
	inner := &MockCaller{Fn: func(ToolRequest) (any, error) { return map[string]any{"frames": []any{}}, nil }}
	rec := NewCacheCaller(inner, dir, "m")
	req := ToolRequest{Tool: "report_views", Prompt: "p", Images: []ToolImage{{JPEG: []byte{9}}}}
	if _, err := rec.CallTool(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	rep := NewCacheCaller(nil, dir, "m")
	if _, err := rep.CallTool(context.Background(), req); err != nil {
		t.Errorf("replay hit failed: %v", err)
	}
	req.Prompt = "other"
	if _, err := rep.CallTool(context.Background(), req); err == nil {
		t.Error("replay miss must error")
	}
}

// TestAnalyzeSyntheticVideo runs the whole Go chain on an ffmpeg test pattern
// with a mock VLM (skipped without ffmpeg).
func TestAnalyzeSyntheticVideo(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	vid := filepath.Join(dir, "syn.mp4")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=8:size=320x240:rate=25",
		"-pix_fmt", "yuv420p", vid).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot synthesise: %v %s", err, out)
	}
	mc := &MockCaller{Fn: func(req ToolRequest) (any, error) {
		switch req.Tool {
		case "report_views":
			var fr []ViewObs
			for i := range req.Images {
				o := ObsForView("LEFT")
				o.Frame = i
				fr = append(fr, o)
			}
			return map[string]any{"frames": fr}, nil
		default:
			return map[string]any{"damages": []DamageObs{{Frame: 0, Part: "DOOR_FRONT", ScreenSide: "CENTER", Type: "SCRATCH",
				BBox: [4]float64{.4, .4, .2, .2}, Confidence: .7, DescriptionES: "Rayada"}}}, nil
		}
	}}
	a := &VLMAnalyzer{VLM: &ClaudeVLM{Caller: mc}, Sample: SampleOptions{MinFrames: 6}}
	res, err := a.Analyze(context.Background(), media.Video{Path: vid, Name: "syn.mp4"}, AnalyzeOptions{Element: "syn", FramesTo: filepath.Join(dir, "f")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || len(res.Damages) != 1 {
		t.Fatalf("ok=%v damages=%d notes=%v", res.OK, len(res.Damages), res.Notes)
	}
	d := res.Damages[0]
	if d.Side != schema.Left || d.Status != schema.Pending || d.Source != "AI" || d.Diagram == nil || d.ZoneLabelES == "" {
		t.Errorf("damage %+v", d)
	}
	if _, err := os.Stat(d.Evidence.CropPath); err != nil {
		t.Errorf("crop missing: %v", err)
	}
	if len(res.Walk.Sectors) != 1 || res.Walk.Sectors[0].View != "LEFT" {
		t.Errorf("sectors %+v", res.Walk.Sectors)
	}
	// no VLM configured -> still OK, no damages, a note
	t.Setenv("RODI_USE_CLOUD", "")
	t.Setenv("RODI_REPLAY", "")
	res2, err := (&VLMAnalyzer{Sample: SampleOptions{MinFrames: 6}}).Analyze(context.Background(), media.Video{Path: vid, Name: "syn.mp4"}, AnalyzeOptions{Element: "syn", FramesTo: filepath.Join(dir, "g")})
	if err != nil || !res2.OK || len(res2.Damages) != 0 || len(res2.Notes) == 0 {
		t.Errorf("no-VLM path: %v %+v", err, res2)
	}
}

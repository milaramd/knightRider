package intake

// SampledFrame sampling (L5 option A, stage 1). Pure Go around the ffmpeg/ffprobe
// binaries: no cgo, no OpenCV.
//
//  pass 1: ffmpeg decodes at AnalysisFPS, scaled to a small grayscale raster
//          piped as rawvideo. Per frame we compute
//            - sharpness  = variance of the 3x3 Laplacian (blur gate)
//            - pHash      = 64-bit DCT perceptual hash (dedup)
//            - shift      = signed horizontal pan vs previous frame, from
//                           column-profile alignment (cheap "flow")
//  select: the walk is cut into windows of equal *progress* (half time, half
//          cumulative |pan|), so standing still does not produce extra frames;
//          the sharpest frame of each window is taken, then near-duplicates
//          (pHash Hamming distance < PHashMinDist to the last kept) are dropped.
//  pass 2: one ffmpeg run writes the selected frames as full-resolution JPEGs
//          (long edge capped at MaxLongEdge, autorotated).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

type SampleOptions struct {
	AnalysisFPS  float64 // decode rate for pass 1 (default 6)
	AnalysisW    int     // width of the analysis raster (default 160, height keeps aspect)
	MinFrames    int     // default 24
	MaxFrames    int     // default 60
	FramesPerSec float64 // target keyframes per second of video before clamping (default 0.8)
	PHashMinDist int     // drop a candidate closer than this to the previous kept frame (default 6)
	MaxLongEdge  int     // pass-2 JPEG long edge cap (default 1280; Claude downsizes above ~1568)
	OutDir       string  // where keyframe JPEGs go; "" = analysis only
}

func (o *SampleOptions) defaults() {
	if o.AnalysisFPS <= 0 {
		o.AnalysisFPS = 6
	}
	if o.AnalysisW <= 0 {
		o.AnalysisW = 160
	}
	if o.MinFrames <= 0 {
		o.MinFrames = 24
	}
	if o.MaxFrames <= 0 {
		o.MaxFrames = 60
	}
	if o.FramesPerSec <= 0 {
		o.FramesPerSec = 0.8
	}
	if o.PHashMinDist <= 0 {
		o.PHashMinDist = 6
	}
	if o.MaxLongEdge <= 0 {
		o.MaxLongEdge = 1280
	}
}

// FrameStat is one pass-1 analysis frame.
type FrameStat struct {
	Idx       int     `json:"idx"` // index in the AnalysisFPS stream
	T         float64 `json:"t_s"`
	Sharpness float64 `json:"sharpness"`
	PHash     uint64  `json:"phash"`
	ShiftX    float64 `json:"shift_x"` // pixels of the analysis raster, + = scene moved right
}

// SampledFrame is a selected frame.
type SampledFrame struct {
	FrameStat
	Path   string `json:"path,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ProbeVideo reads duration/fps/display size (rotation applied) with ffprobe.
func ProbeVideo(ctx context.Context, path string) (schema.VideoMeta, error) {
	vm := schema.VideoMeta{File: filepath.Base(path)}
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,avg_frame_rate,duration:stream_side_data=rotation:format=duration",
		"-of", "json", path).Output()
	if err != nil {
		return vm, fmt.Errorf("ffprobe: %w", err)
	}
	var p struct {
		Streams []struct {
			Width        int    `json:"width"`
			Height       int    `json:"height"`
			AvgFrameRate string `json:"avg_frame_rate"`
			Duration     string `json:"duration"`
			SideData     []struct {
				Rotation float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return vm, fmt.Errorf("ffprobe json: %w", err)
	}
	if len(p.Streams) == 0 {
		return vm, fmt.Errorf("ffprobe: no video stream in %s", path)
	}
	s := p.Streams[0]
	w, h := s.Width, s.Height
	for _, sd := range s.SideData {
		if r := math.Mod(math.Abs(sd.Rotation), 180); r == 90 {
			w, h = h, w
		}
	}
	vm.Width, vm.Height = &w, &h
	if fps := parseRate(s.AvgFrameRate); fps > 0 {
		vm.FPS = schema.Ptr(math.Round(fps*100) / 100)
	}
	d := s.Duration
	if d == "" || d == "N/A" {
		d = p.Format.Duration
	}
	if v, err := strconv.ParseFloat(d, 64); err == nil {
		vm.DurationS = schema.Ptr(math.Round(v*100) / 100)
	}
	return vm, nil
}

func parseRate(r string) float64 {
	n, d, ok := strings.Cut(r, "/")
	if !ok {
		v, _ := strconv.ParseFloat(r, 64)
		return v
	}
	a, _ := strconv.ParseFloat(n, 64)
	b, _ := strconv.ParseFloat(d, 64)
	if b == 0 {
		return 0
	}
	return a / b
}

// AnalyzeFrames runs pass 1. dispW/dispH are the display dimensions.
func AnalyzeFrames(ctx context.Context, path string, dispW, dispH int, o SampleOptions) ([]FrameStat, error) {
	o.defaults()
	w := o.AnalysisW
	h := int(math.Round(float64(w)*float64(dispH)/float64(dispW)/2)) * 2
	if h <= 0 {
		return nil, fmt.Errorf("bad display size %dx%d", dispW, dispH)
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-i", path,
		"-vf", fmt.Sprintf("fps=%g,scale=%d:%d:flags=area,format=gray", o.AnalysisFPS, w, h),
		"-f", "rawvideo", "-pix_fmt", "gray", "pipe:1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	r := bufio.NewReaderSize(stdout, w*h*4)
	buf := make([]byte, w*h)
	var prevProfile []float64
	var stats []FrameStat
	for i := 0; ; i++ {
		if _, err := io.ReadFull(r, buf); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			return nil, err
		}
		prof := colProfile(buf, w, h)
		fs := FrameStat{Idx: i, T: math.Round(float64(i)/o.AnalysisFPS*1000) / 1000,
			Sharpness: laplacianVar(buf, w, h), PHash: pHash(buf, w, h)}
		if prevProfile != nil {
			fs.ShiftX = profileShift(prevProfile, prof, w/6)
		}
		prevProfile = prof
		stats = append(stats, fs)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if len(stats) == 0 {
		return nil, fmt.Errorf("ffmpeg decoded no frames from %s", path)
	}
	return stats, nil
}

// SelectKeyframes picks keyframes from pass-1 stats (pure, unit-tested).
func SelectKeyframes(stats []FrameStat, durationS float64, o SampleOptions) []FrameStat {
	o.defaults()
	if len(stats) == 0 {
		return nil
	}
	target := int(math.Round(durationS * o.FramesPerSec))
	target = max(o.MinFrames, min(o.MaxFrames, target))
	if target > len(stats) {
		target = len(stats)
	}
	// progress = 0.5*time + 0.5*cumulative |pan|, both normalised to [0,1].
	cum := make([]float64, len(stats))
	for i := 1; i < len(stats); i++ {
		cum[i] = cum[i-1] + math.Abs(stats[i].ShiftX)
	}
	total := cum[len(cum)-1]
	prog := make([]float64, len(stats))
	for i := range stats {
		p := float64(i) / float64(max(1, len(stats)-1))
		if total > 0 {
			p = 0.5*p + 0.5*cum[i]/total
		}
		prog[i] = p
	}
	var picked []FrameStat
	lo := 0
	for k := 0; k < target; k++ {
		hiP := float64(k+1) / float64(target)
		hi := lo
		for hi < len(stats) && (prog[hi] < hiP || hi == lo) {
			hi++
		}
		if k == target-1 {
			hi = len(stats)
		}
		if lo >= len(stats) {
			break
		}
		best := lo
		for i := lo; i < hi; i++ {
			// penalise frames taken mid-pan (motion blur not always caught by the Laplacian)
			if score(stats[i]) > score(stats[best]) {
				best = i
			}
		}
		picked = append(picked, stats[best])
		lo = hi
	}
	// pHash dedup against the last kept frame.
	out := picked[:0:0]
	for _, f := range picked {
		if len(out) > 0 && bits.OnesCount64(out[len(out)-1].PHash^f.PHash) < o.PHashMinDist {
			if score(f) > score(out[len(out)-1]) {
				out[len(out)-1] = f
			}
			continue
		}
		out = append(out, f)
	}
	return out
}

func score(f FrameStat) float64 { return f.Sharpness / (1 + 0.15*math.Abs(f.ShiftX)) }

// ExtractKeyframes runs pass 2: one ffmpeg invocation writes kf_<idx>.jpg.
func ExtractKeyframes(ctx context.Context, path string, sel []FrameStat, o SampleOptions) ([]SampledFrame, error) {
	o.defaults()
	if o.OutDir == "" {
		return nil, fmt.Errorf("ExtractKeyframes: no OutDir")
	}
	if err := os.MkdirAll(o.OutDir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(o.OutDir, ".pass2-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	var terms []string
	for _, f := range sel {
		terms = append(terms, fmt.Sprintf("eq(n\\,%d)", f.Idx))
	}
	// The select expression can get long; ffmpeg handles a few hundred terms fine.
	vf := fmt.Sprintf("fps=%g,select='%s',scale='if(gt(iw,ih),min(%d,iw),-2)':'if(gt(iw,ih),-2,min(%d,ih))'",
		o.AnalysisFPS, strings.Join(terms, "+"), o.MaxLongEdge, o.MaxLongEdge)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-y", "-i", path,
		"-vf", vf, "-fps_mode", "passthrough", "-q:v", "3", filepath.Join(tmp, "%04d.jpg"))
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg pass2: %w: %s", err, strings.TrimSpace(string(out)))
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "*.jpg"))
	sort.Strings(files)
	if len(files) != len(sel) {
		return nil, fmt.Errorf("ffmpeg pass2 wrote %d frames, expected %d", len(files), len(sel))
	}
	kfs := make([]SampledFrame, len(sel))
	for i, f := range sel {
		dst := filepath.Join(o.OutDir, fmt.Sprintf("kf_%04d_t%06.2f.jpg", f.Idx, f.T))
		if err := os.Rename(files[i], dst); err != nil {
			return nil, err
		}
		kfs[i] = SampledFrame{FrameStat: f, Path: dst}
		if w, h, err := jpegSize(dst); err == nil {
			kfs[i].Width, kfs[i].Height = w, h
		}
	}
	return kfs, nil
}

// ---------- pixel helpers (8-bit gray, row-major) ----------

func laplacianVar(p []byte, w, h int) float64 {
	var sum, sum2 float64
	n := 0
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			c := int(p[y*w+x])
			l := int(p[y*w+x-1]) + int(p[y*w+x+1]) + int(p[(y-1)*w+x]) + int(p[(y+1)*w+x]) - 4*c
			v := float64(l)
			sum += v
			sum2 += v * v
			n++
		}
	}
	if n == 0 {
		return 0
	}
	m := sum / float64(n)
	return sum2/float64(n) - m*m
}

func colProfile(p []byte, w, h int) []float64 {
	prof := make([]float64, w)
	for y := 0; y < h; y++ {
		row := p[y*w : (y+1)*w]
		for x, v := range row {
			prof[x] += float64(v)
		}
	}
	// remove mean + use gradient so global brightness changes don't read as motion
	g := make([]float64, w)
	for x := 1; x < w; x++ {
		g[x] = (prof[x] - prof[x-1]) / float64(h)
	}
	return g
}

// profileShift returns the shift s (|s|<=maxS) minimising mean |a[x] - b[x+s]|,
// i.e. positive when content moved right between a and b. Sub-pixel by parabola.
func profileShift(a, b []float64, maxS int) float64 {
	n := len(a)
	cost := make([]float64, 2*maxS+1)
	for s := -maxS; s <= maxS; s++ {
		var c float64
		cnt := 0
		for x := 0; x < n; x++ {
			xb := x + s
			if xb < 0 || xb >= n {
				continue
			}
			c += math.Abs(a[x] - b[xb])
			cnt++
		}
		if cnt == 0 {
			cost[s+maxS] = math.Inf(1)
		} else {
			cost[s+maxS] = c / float64(cnt)
		}
	}
	bi := 0
	for i := range cost {
		if cost[i] < cost[bi] {
			bi = i
		}
	}
	off := 0.0
	if bi > 0 && bi < len(cost)-1 {
		l, c, r := cost[bi-1], cost[bi], cost[bi+1]
		if d := l - 2*c + r; d > 0 {
			off = 0.5 * (l - r) / d
		}
	}
	return float64(bi-maxS) + off
}

// pHash: 32x32 box-resampled grayscale -> 2D DCT-II -> top-left 8x8 (minus DC)
// thresholded at the median.
func pHash(p []byte, w, h int) uint64 {
	const N = 32
	var px [N][N]float64
	for y := 0; y < N; y++ {
		y0, y1 := y*h/N, max(y*h/N+1, (y+1)*h/N)
		for x := 0; x < N; x++ {
			x0, x1 := x*w/N, max(x*w/N+1, (x+1)*w/N)
			var s float64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					s += float64(p[yy*w+xx])
				}
			}
			px[y][x] = s / float64((y1-y0)*(x1-x0))
		}
	}
	var cosT [8][N]float64
	for u := 0; u < 8; u++ {
		for x := 0; x < N; x++ {
			cosT[u][x] = math.Cos(float64(2*x+1) * float64(u) * math.Pi / (2 * N))
		}
	}
	var tmp [8][N]float64 // rows transformed
	for u := 0; u < 8; u++ {
		for y := 0; y < N; y++ {
			var s float64
			for x := 0; x < N; x++ {
				s += px[y][x] * cosT[u][x]
			}
			tmp[u][y] = s
		}
	}
	var coef [64]float64
	for v := 0; v < 8; v++ {
		for u := 0; u < 8; u++ {
			var s float64
			for y := 0; y < N; y++ {
				s += tmp[u][y] * cosT[v][y]
			}
			coef[v*8+u] = s
		}
	}
	vals := append([]float64(nil), coef[1:]...)
	sort.Float64s(vals)
	med := vals[len(vals)/2]
	var hsh uint64
	for i := 0; i < 64; i++ {
		if coef[i] > med {
			hsh |= 1 << uint(i)
		}
	}
	return hsh
}

// FrameRun is the offline part of the pipeline (stages 1+2): probe, keyframes,
// batches. It is persisted as <FramesTo>/keyframes.json for the review UI.
type FrameRun struct {
	Video     schema.VideoMeta `json:"video"`
	Analysed  int              `json:"analysed_frames"`
	Keyframes []SampledFrame   `json:"keyframes"`
	Groups    []Group          `json:"groups"`
	PanTotal  float64          `json:"pan_total_px"`
	TimingsMS map[string]int64 `json:"timings_ms"`
	stats     []FrameStat
}

// SampleVideo runs probe -> pass 1 -> select -> pass 2 -> grouping.
func SampleVideo(ctx context.Context, path string, so SampleOptions, gopt GroupOptions) (*FrameRun, error) {
	so.defaults()
	run := &FrameRun{TimingsMS: map[string]int64{}}
	t0 := nowMS()
	vm, err := ProbeVideo(ctx, path)
	if err != nil {
		return nil, err
	}
	run.Video = vm
	run.TimingsMS["probe"] = nowMS() - t0
	if vm.Width == nil || vm.Height == nil {
		return nil, fmt.Errorf("unknown video size")
	}
	t0 = nowMS()
	stats, err := AnalyzeFrames(ctx, path, *vm.Width, *vm.Height, so)
	if err != nil {
		return nil, err
	}
	run.stats, run.Analysed = stats, len(stats)
	run.TimingsMS["pass1_analyse"] = nowMS() - t0
	for _, s := range stats {
		run.PanTotal += math.Abs(s.ShiftX)
	}
	dur := float64(len(stats)) / so.AnalysisFPS
	if vm.DurationS != nil {
		dur = *vm.DurationS
	}
	t0 = nowMS()
	sel := SelectKeyframes(stats, dur, so)
	run.TimingsMS["select"] = nowMS() - t0
	t0 = nowMS()
	if so.OutDir != "" {
		run.Keyframes, err = ExtractKeyframes(ctx, path, sel, so)
		if err != nil {
			return nil, err
		}
	} else {
		for _, s := range sel {
			run.Keyframes = append(run.Keyframes, SampledFrame{FrameStat: s})
		}
	}
	run.TimingsMS["pass2_extract"] = nowMS() - t0
	t0 = nowMS()
	run.Groups = GroupKeyframes(run.Keyframes, PanBetween(stats, run.Keyframes), gopt)
	run.TimingsMS["group"] = nowMS() - t0
	return run, nil
}

package intake

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Frame is one sampled frame on disk.
type Frame struct {
	Path string
	T    float64 // seconds from the start
}

// ExtractFrames samples the video at a fixed rate (ByteTrack needs a steady
// cadence, so no keyframe selection here) with the long side capped.
func ExtractFrames(ctx context.Context, video, dir string, fps float64, maxSide int) ([]Frame, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	old, _ := filepath.Glob(filepath.Join(dir, "f_*.jpg"))
	for _, f := range old {
		_ = os.Remove(f)
	}
	vf := fmt.Sprintf("fps=%g,scale='if(gte(iw,ih),min(%d,iw),-2)':'if(gte(iw,ih),-2,min(%d,ih))'", fps, maxSide, maxSide)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-i", video, "-vf", vf, "-q:v", "3",
		filepath.Join(dir, "f_%05d.jpg"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	files, _ := filepath.Glob(filepath.Join(dir, "f_*.jpg"))
	sort.Strings(files)
	frames := make([]Frame, len(files))
	for i, f := range files {
		// fps filter emits frame k at t = k/fps (first at 0).
		frames[i] = Frame{Path: f, T: math.Round(float64(i)/fps*1000) / 1000}
	}
	if len(frames) == 0 {
		return nil, fmt.Errorf("ffmpeg produced no frames from %s", video)
	}
	return frames, nil
}

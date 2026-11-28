package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Probe reads video metadata with ffprobe. Width/height are as displayed
// (rotation applied), because ffmpeg auto-rotates the frames we extract.
func Probe(ctx context.Context, path string) (schema.VideoMeta, error) {
	meta := schema.VideoMeta{File: filepath.Base(path)}
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,avg_frame_rate:stream_tags=rotate:stream_side_data=rotation:format=duration",
		"-of", "json", path).Output()
	if err != nil {
		return meta, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	var pr struct {
		Streams []struct {
			Width, Height int
			AvgFrameRate  string `json:"avg_frame_rate"`
			Tags          map[string]string
			SideData      []map[string]any `json:"side_data_list"`
		}
		Format struct{ Duration string }
	}
	if err := json.Unmarshal(out, &pr); err != nil {
		return meta, err
	}
	if d, err := strconv.ParseFloat(pr.Format.Duration, 64); err == nil {
		meta.DurationS = schema.Ptr(math.Round(d*100) / 100)
	}
	if len(pr.Streams) > 0 {
		s := pr.Streams[0]
		w, h := s.Width, s.Height
		rot := 0.0
		if r, ok := s.Tags["rotate"]; ok {
			rot, _ = strconv.ParseFloat(r, 64)
		}
		for _, sd := range s.SideData {
			if r, ok := sd["rotation"].(float64); ok {
				rot = r
			}
		}
		if int(math.Abs(rot))%180 == 90 {
			w, h = h, w
		}
		meta.Width, meta.Height = schema.Ptr(w), schema.Ptr(h)
		if num, den, ok := strings.Cut(s.AvgFrameRate, "/"); ok {
			n, _ := strconv.ParseFloat(num, 64)
			dd, _ := strconv.ParseFloat(den, 64)
			if dd > 0 {
				meta.FPS = schema.Ptr(math.Round(n/dd*100) / 100)
			}
		}
	}
	return meta, nil
}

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

// CropEvidence cuts the damage box (plus margin) out of a frame and writes a
// JPEG crop. Returns the crop path.
func CropEvidence(framePath, outPath string, box Rect, margin float64) error {
	f, err := os.Open(framePath)
	if err != nil {
		return err
	}
	img, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		return err
	}
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	mx, my := box.W*margin, box.H*margin
	x0 := int(math.Max(0, (box.X-mx)*W))
	y0 := int(math.Max(0, (box.Y-my)*H))
	x1 := int(math.Min(W, (box.X+box.W+mx)*W))
	y1 := int(math.Min(H, (box.Y+box.H+my)*H))
	if x1-x0 < 4 || y1-y0 < 4 {
		return fmt.Errorf("crop too small")
	}
	sub, ok := img.(interface {
		SubImage(r image.Rectangle) image.Image
	})
	if !ok {
		return fmt.Errorf("image type %T cannot be cropped", img)
	}
	crop := sub.SubImage(image.Rect(x0+b.Min.X, y0+b.Min.Y, x1+b.Min.X, y1+b.Min.Y))
	out, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer out.Close()
	return jpeg.Encode(out, crop, &jpeg.Options{Quality: 90})
}

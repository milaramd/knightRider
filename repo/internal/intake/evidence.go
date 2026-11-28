package intake

// Evidence crops, VLM thumbnails and contact sheets. stdlib image only.

import (
	"bytes"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
)

func jpegSize(path string) (int, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	c, err := jpeg.DecodeConfig(f)
	if err != nil {
		return 0, 0, err
	}
	return c.Width, c.Height, nil
}

func loadJPEG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return jpeg.Decode(f)
}

func saveJPEG(path string, img image.Image, q int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: q}); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// CropBox converts a normalised bbox (x,y,w,h) to a padded pixel rectangle,
// at least minPx on each side, clamped to the image.
func CropBox(b [4]float64, w, h int, pad float64, minPx int) image.Rectangle {
	cx := (b[0] + b[2]/2) * float64(w)
	cy := (b[1] + b[3]/2) * float64(h)
	bw := math.Max(float64(minPx), b[2]*float64(w)*(1+2*pad))
	bh := math.Max(float64(minPx), b[3]*float64(h)*(1+2*pad))
	r := image.Rect(int(cx-bw/2), int(cy-bh/2), int(cx+bw/2), int(cy+bh/2))
	// shift inside rather than shrink, so small boxes near edges keep context
	if r.Min.X < 0 {
		r = r.Add(image.Pt(-r.Min.X, 0))
	}
	if r.Min.Y < 0 {
		r = r.Add(image.Pt(0, -r.Min.Y))
	}
	if r.Max.X > w {
		r = r.Add(image.Pt(w-r.Max.X, 0))
	}
	if r.Max.Y > h {
		r = r.Add(image.Pt(0, h-r.Max.Y))
	}
	return r.Intersect(image.Rect(0, 0, w, h))
}

// WriteCrop cuts bbox out of the overview frame and writes dst.
func WriteCrop(overview, dst string, bbox [4]float64) error {
	img, err := loadJPEG(overview)
	if err != nil {
		return err
	}
	b := img.Bounds()
	r := CropBox(bbox, b.Dx(), b.Dy(), 0.25, 96).Add(b.Min)
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return saveJPEG(dst, out, 90)
}

// resizeArea is a box-filter downscale (no upscaling).
func resizeArea(src image.Image, maxLong int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	s := float64(maxLong) / float64(max(w, h))
	if s >= 1 {
		return src
	}
	nw, nh := max(1, int(float64(w)*s)), max(1, int(float64(h)*s))
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src) // one fast conversion, then direct Pix access
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, max(y*h/nh+1, (y+1)*h/nh)
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, max(x*w/nw+1, (x+1)*w/nw)
			var r, g, bl, n uint32
			for yy := y0; yy < y1; yy++ {
				row := rgba.Pix[yy*rgba.Stride:]
				for xx := x0; xx < x1; xx++ {
					r += uint32(row[4*xx])
					g += uint32(row[4*xx+1])
					bl += uint32(row[4*xx+2])
					n++
				}
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return dst
}

// ThumbJPEG returns a downscaled JPEG (for VLM view classification).
func ThumbJPEG(path string, maxLong int) ([]byte, error) {
	if w, h, err := jpegSize(path); err == nil && max(w, h) <= maxLong {
		return os.ReadFile(path) // already small enough: send the keyframe bytes as-is
	}
	img, err := loadJPEG(path)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, resizeArea(img, maxLong), &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

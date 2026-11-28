package intake

// Evidence crops, VLM thumbnails and contact sheets. stdlib image only.

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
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

// ContactSheet tiles keyframes (cols per row, each cell maxLong px) with a
// frame-number bar, for the review UI and for humans checking sectors.
func ContactSheet(paths []string, labels []string, dst string, cols, cell int) error {
	if len(paths) == 0 {
		return fmt.Errorf("no frames")
	}
	thumbs := make([]image.Image, len(paths))
	cw, ch := 0, 0
	for i, p := range paths {
		img, err := loadJPEG(p)
		if err != nil {
			return err
		}
		thumbs[i] = resizeArea(img, cell)
		cw = max(cw, thumbs[i].Bounds().Dx())
		ch = max(ch, thumbs[i].Bounds().Dy())
	}
	rows := (len(paths) + cols - 1) / cols
	const bar = 12
	out := image.NewRGBA(image.Rect(0, 0, cols*cw, rows*(ch+bar)))
	draw.Draw(out, out.Bounds(), &image.Uniform{color.RGBA{30, 30, 30, 255}}, image.Point{}, draw.Src)
	for i, t := range thumbs {
		x, y := (i%cols)*cw, (i/cols)*(ch+bar)
		draw.Draw(out, image.Rect(x, y+bar, x+cw, y+bar+ch), t, t.Bounds().Min, draw.Src)
		if i < len(labels) {
			drawDigits(out, x+2, y+2, labels[i])
		}
	}
	return saveJPEG(dst, out, 85)
}

// drawDigits renders [0-9.:] with a 3x5 bitmap font scaled x2 (no font deps).
func drawDigits(img *image.RGBA, x, y int, s string) {
	font := map[rune][5]uint8{
		'0': {7, 5, 5, 5, 7}, '1': {2, 6, 2, 2, 7}, '2': {7, 1, 7, 4, 7}, '3': {7, 1, 7, 1, 7},
		'4': {5, 5, 7, 1, 1}, '5': {7, 4, 7, 1, 7}, '6': {7, 4, 7, 5, 7}, '7': {7, 1, 1, 1, 1},
		'8': {7, 5, 7, 5, 7}, '9': {7, 5, 7, 1, 7}, '.': {0, 0, 0, 0, 2}, ':': {0, 2, 0, 2, 0},
		' ': {}, '#': {5, 7, 5, 7, 5}, 's': {3, 4, 2, 1, 6},
	}
	yellow := color.RGBA{255, 220, 0, 255}
	for _, r := range s {
		g := font[r]
		for row := 0; row < 5; row++ {
			for col := 0; col < 3; col++ {
				if g[row]&(4>>col) != 0 {
					img.Set(x+col*2, y+row*2, yellow)
					img.Set(x+col*2+1, y+row*2, yellow)
					img.Set(x+col*2, y+row*2+1, yellow)
					img.Set(x+col*2+1, y+row*2+1, yellow)
				}
			}
		}
		x += 8
	}
}

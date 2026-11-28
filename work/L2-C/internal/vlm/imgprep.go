package vlm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png" // decoder registration
	"os"
)

// MaxEdge is the long-edge size we send. Claude downsizes anything above
// ~1568 px anyway (more pixels = more tokens, no extra detail), and local
// Qwen-VL gets slow above that. Zoom crops are where the detail comes from.
const MaxEdge = 1568

// LoadImage decodes a JPEG/PNG file and applies the EXIF orientation so the
// model sees the photo upright (phones store portrait shots rotated + a tag).
func LoadImage(path string) (image.Image, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return applyOrientation(img, exifOrientation(b)), nil
}

// RectN is a rectangle in normalised [0,1] coordinates of the source image.
type RectN struct{ X, Y, W, H float64 }

// Crop returns the sub-image for r (clamped), as a new RGBA.
func Crop(img image.Image, r RectN) image.Image {
	b := img.Bounds()
	x0 := b.Min.X + int(clamp01(r.X)*float64(b.Dx()))
	y0 := b.Min.Y + int(clamp01(r.Y)*float64(b.Dy()))
	x1 := b.Min.X + int(clamp01(r.X+r.W)*float64(b.Dx()))
	y1 := b.Min.Y + int(clamp01(r.Y+r.H)*float64(b.Dy()))
	if x1-x0 < 2 || y1-y0 < 2 {
		return image.NewRGBA(image.Rect(0, 0, 2, 2))
	}
	dst := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	draw.Draw(dst, dst.Bounds(), img, image.Pt(x0, y0), draw.Src)
	return dst
}

// Fit scales img so that its long edge is at most maxEdge (box filter when
// shrinking) and, when upscale>1, enlarges small crops (bilinear) up to
// maxEdge as well. Zoom crops are upscaled so thin embossed strokes span
// more vision-encoder patches.
func Fit(img image.Image, maxEdge int, upscale bool) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	long := max(w, h)
	if long == maxEdge || (long < maxEdge && !upscale) {
		return img
	}
	s := float64(maxEdge) / float64(long)
	if upscale && s > 3 {
		s = 3
	}
	nw, nh := max(1, int(float64(w)*s+0.5)), max(1, int(float64(h)*s+0.5))
	if s < 1 {
		return boxDown(img, nw, nh)
	}
	return bilinear(img, nw, nh)
}

// EncodeJPEG encodes at quality 90 (embossed text survives; ~150–400 kB at 1568 px).
func EncodeJPEG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FillRect paints r (normalised) with colour c. Used by the hallucination
// probe to erase text regions.
func FillRect(img image.Image, r RectN, c color.Color) image.Image {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	rr := image.Rect(int(clamp01(r.X)*float64(b.Dx())), int(clamp01(r.Y)*float64(b.Dy())),
		int(clamp01(r.X+r.W)*float64(b.Dx())), int(clamp01(r.Y+r.H)*float64(b.Dy())))
	draw.Draw(dst, rr, &image.Uniform{c}, image.Point{}, draw.Src)
	return dst
}

// MeanGray returns the mean luminance of img as a gray colour (rubber tone).
func MeanGray(img image.Image) color.Gray {
	b := img.Bounds()
	var sum, n uint64
	step := max(1, max(b.Dx(), b.Dy())/256)
	for y := b.Min.Y; y < b.Max.Y; y += step {
		for x := b.Min.X; x < b.Max.X; x += step {
			g := color.GrayModel.Convert(img.At(x, y)).(color.Gray)
			sum += uint64(g.Y)
			n++
		}
	}
	if n == 0 {
		return color.Gray{Y: 40}
	}
	return color.Gray{Y: uint8(sum / n)}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func boxDown(src image.Image, nw, nh int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	rgba := toRGBA(src)
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy0, sy1 := y*h/nh, max((y+1)*h/nh, y*h/nh+1)
		for x := 0; x < nw; x++ {
			sx0, sx1 := x*w/nw, max((x+1)*w/nw, x*w/nw+1)
			var r, g, bl, n uint32
			for sy := sy0; sy < sy1; sy++ {
				off := sy*rgba.Stride + sx0*4
				for sx := sx0; sx < sx1; sx++ {
					r += uint32(rgba.Pix[off])
					g += uint32(rgba.Pix[off+1])
					bl += uint32(rgba.Pix[off+2])
					off += 4
					n++
				}
			}
			o := y*dst.Stride + x*4
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return dst
}

func bilinear(src image.Image, nw, nh int) image.Image {
	rgba := toRGBA(src)
	w, h := rgba.Bounds().Dx(), rgba.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		fy := (float64(y)+0.5)*float64(h)/float64(nh) - 0.5
		y0 := int(fy)
		if fy < 0 {
			y0, fy = 0, 0
		}
		y1 := min(y0+1, h-1)
		dy := fy - float64(y0)
		for x := 0; x < nw; x++ {
			fx := (float64(x)+0.5)*float64(w)/float64(nw) - 0.5
			x0 := int(fx)
			if fx < 0 {
				x0, fx = 0, 0
			}
			x1 := min(x0+1, w-1)
			dx := fx - float64(x0)
			o := y*dst.Stride + x*4
			for c := 0; c < 3; c++ {
				p00 := float64(rgba.Pix[y0*rgba.Stride+x0*4+c])
				p01 := float64(rgba.Pix[y0*rgba.Stride+x1*4+c])
				p10 := float64(rgba.Pix[y1*rgba.Stride+x0*4+c])
				p11 := float64(rgba.Pix[y1*rgba.Stride+x1*4+c])
				v := p00*(1-dx)*(1-dy) + p01*dx*(1-dy) + p10*(1-dx)*dy + p11*dx*dy
				dst.Pix[o+c] = uint8(v + 0.5)
			}
			dst.Pix[o+3] = 255
		}
	}
	return dst
}

func toRGBA(src image.Image) *image.RGBA {
	if r, ok := src.(*image.RGBA); ok && r.Bounds().Min == (image.Point{}) {
		return r
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

// exifOrientation returns the EXIF orientation tag (1..8) of a JPEG, or 1.
func exifOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return 1
		}
		marker := b[i+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan / end
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		seg := b[i+4 : min(len(b), i+2+segLen)]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + segLen
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	ifd := int(bo.Uint32(t[4:8]))
	if ifd+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[ifd : ifd+2]))
	for k := 0; k < n; k++ {
		e := ifd + 2 + 12*k
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:e+2]) == 0x0112 {
			v := int(bo.Uint16(t[e+8 : e+10]))
			if v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// applyOrientation handles the common phone cases (1, 3, 6, 8); mirrored
// orientations (2, 4, 5, 7) are rare from cameras and left as-is.
func applyOrientation(img image.Image, o int) image.Image {
	if o != 3 && o != 6 && o != 8 {
		return img
	}
	src := toRGBA(img)
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	var dst *image.RGBA
	if o == 3 {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 3:
				dx, dy = w-1-x, h-1-y
			case 6: // rotate 90° clockwise
				dx, dy = h-1-y, x
			case 8: // rotate 90° counter-clockwise
				dx, dy = y, w-1-x
			}
			so := y*src.Stride + x*4
			do := dy*dst.Stride + dx*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

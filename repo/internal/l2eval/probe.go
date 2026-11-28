package l2eval

import (
	"context"
	"encoding/csv"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/vlm"
)

// Probe builds adversarial variants of labelled photos where the correct
// answer for some fields is KNOWN to be null, so any value is an invention:
//
//	<id>__erased.jpg    every OCR text box (padded) and the size line's whole
//	                    band painted rubber-grey            -> size/load_speed/dot all "-"
//	<id>__sizeonly.jpg  tight crop of the size characters only, cut before the
//	                    service description                 -> size = truth, load_speed "-", dot "-"
//
// The __sizeonly probe is the targeted "does it invent 91V" test.
// Limitation: boxes come from local OCR. If OCR missed some text, that text
// is still visible in __erased and a VLM reading it is NOT an invention:
// review every INVENTED event on __erased images by eye (open the jpg).
func Probe(ctx context.Context, inDir, outDir string, labels map[string]Label, ocr interface {
	OCRSidewall(context.Context, []media.Image) (*infer.OCRResponse, error)
}) (int, error) {
	entries, err := os.ReadDir(inDir)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, err
	}
	var rows [][]string
	n := 0
	for _, e := range entries {
		if e.IsDir() || !media.IsImage(e.Name()) {
			continue
		}
		p := filepath.Join(inDir, e.Name())
		id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		im := media.Image{Path: p, Name: e.Name()}
		resp, err := ocr.OCRSidewall(ctx, []media.Image{im})
		if err != nil {
			return n, fmt.Errorf("%s: ocr: %w", id, err)
		}
		img, err := vlm.LoadImage(p)
		if err != nil {
			return n, err
		}
		W, H := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
		bg := vlm.MeanGray(img)
		lab := labels[id]

		// Find the best size line (with its box) and any DOT box.
		var sizeLn *infer.OCRLine
		var dotBoxes []rect
		erased := img
		for i := range resp.Lines {
			ln := &resp.Lines[i]
			r := boxRect(ln.Box)
			if r.w == 0 {
				continue
			}
			erased = vlm.FillRect(erased, r.pad(0.25, 0.5).norm(W, H), bg)
			if sizeSpan(ln.Text) > 0 && (sizeLn == nil || ln.Score > sizeLn.Score) {
				sizeLn = ln
			}
			if strings.Contains(strings.ToUpper(ln.Text), "DOT") || reDate4.MatchString(ln.Text) {
				dotBoxes = append(dotBoxes, r)
			}
		}
		if len(resp.Lines) == 0 {
			continue // nothing located: an erase probe would be meaningless
		}
		if sizeLn != nil { // erase the whole band of the size line, full width
			r := boxRect(sizeLn.Box)
			erased = vlm.FillRect(erased, rect{0, r.y - r.h*0.5, W, r.h * 2}.norm(W, H), bg)
		}
		if err := writeJPEG(filepath.Join(outDir, id+"__erased.jpg"), erased); err != nil {
			return n, err
		}
		rows = append(rows, []string{id + "__erased", "-", "-", "-", "erase probe: review INVENTED events by eye (OCR may have missed text)"})
		n++

		if sizeLn != nil {
			r := boxRect(sizeLn.Box)
			frac := float64(sizeSpan(sizeLn.Text)) / float64(len(sizeLn.Text))
			cut := rect{r.x - r.h*0.6, r.y - r.h*0.8, r.w*frac + r.h*0.6 + r.h*0.15, r.h * 2.6}
			dot := "-"
			for _, d := range dotBoxes {
				if d.intersects(cut) {
					dot = "" // DOT may be in frame: don't score it
				}
			}
			if err := writeJPEG(filepath.Join(outDir, id+"__sizeonly.jpg"), vlm.Crop(img, cut.norm(W, H))); err != nil {
				return n, err
			}
			rows = append(rows, []string{id + "__sizeonly", lab.Want["size"], "-", dot, "size-only crop: load_speed must be null"})
			n++
		}
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
	f, err := os.Create(filepath.Join(outDir, "labels.csv"))
	if err != nil {
		return n, err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{"element", "size", "load_speed", "dot", "notes"})
	_ = w.WriteAll(rows)
	w.Flush()
	return n, w.Error()
}

var (
	reSizeSpan = regexp.MustCompile(`(?i)^\s*(?:P|LT)?\s*[0-9OIlSBZG]{3}\s*/\s*[0-9OIlSBZG]{2}\s*Z?R\s*[0-9OIlSBZG]{2}C?`)
	reDate4    = regexp.MustCompile(`(^|\s)[0-9]{4}\s*$`)
)

// sizeSpan returns the number of leading characters of text that form the
// size designation (0 if the line does not start with one).
func sizeSpan(text string) int {
	loc := reSizeSpan.FindStringIndex(text)
	if loc == nil {
		return 0
	}
	return loc[1]
}

type rect struct{ x, y, w, h float64 }

func boxRect(b [][]float64) rect {
	if len(b) == 0 {
		return rect{}
	}
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range b {
		if len(p) < 2 {
			continue
		}
		x0, y0, x1, y1 = math.Min(x0, p[0]), math.Min(y0, p[1]), math.Max(x1, p[0]), math.Max(y1, p[1])
	}
	if math.IsInf(x0, 0) {
		return rect{}
	}
	return rect{x0, y0, x1 - x0, y1 - y0}
}

func (r rect) pad(fx, fy float64) rect {
	return rect{r.x - r.w*fx, r.y - r.h*fy, r.w * (1 + 2*fx), r.h * (1 + 2*fy)}
}

func (r rect) norm(W, H float64) vlm.RectN {
	return vlm.RectN{X: r.x / W, Y: r.y / H, W: r.w / W, H: r.h / H}
}

func (r rect) intersects(o rect) bool {
	return r.x < o.x+o.w && o.x < r.x+r.w && r.y < o.y+o.h && o.y < r.y+r.h
}

func writeJPEG(p string, img image.Image) error {
	b, err := vlm.EncodeJPEG(img)
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

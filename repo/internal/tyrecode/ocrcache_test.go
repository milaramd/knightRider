package tyrecode

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
)

// fakeWorker answers each image with one line "<name>-text" and records what it was sent.
// Names follow infer.Client.postFiles: Name, else the path's base name.
type fakeWorker struct {
	calls  [][]string
	fail   bool
	lowRes func(name string) bool // nil: every image is LOW_RESOLUTION
	extra  []string               // warnings about no image, appended to every response
}

func (f *fakeWorker) OCRSidewall(_ context.Context, images []media.Image) (*infer.OCRResponse, error) {
	var names []string
	rsp := &infer.OCRResponse{Timings: map[string]float64{"total": 10}}
	for _, im := range images {
		name := im.Name
		if name == "" {
			name = filepath.Base(im.Path)
		}
		names = append(names, name)
		rsp.Lines = append(rsp.Lines, infer.OCRLine{Text: name + "-text", Score: 0.9, Variant: "flat@0", Image: name})
		rsp.Geometry = append(rsp.Geometry, infer.OCRGeometry{Image: name})
		if f.lowRes == nil || f.lowRes(name) {
			rsp.Warnings = append(rsp.Warnings, "LOW_RESOLUTION:"+name)
		}
	}
	rsp.Warnings = append(rsp.Warnings, f.extra...)
	f.calls = append(f.calls, names)
	if f.fail {
		return nil, errors.New("down")
	}
	return rsp, nil
}

func TestPhotoCacheSendsOnlyNewPhotos(t *testing.T) {
	w := &fakeWorker{}
	c := NewPhotoCache(w, 0)
	size := media.Image{Path: "/blobs/aa.jpg", Name: "FL-size.jpg"}
	dot := media.Image{Path: "/blobs/bb.jpg", Name: "FL-dot.jpg"}

	if _, err := c.OCRSidewall(context.Background(), []media.Image{size}); err != nil {
		t.Fatal(err)
	}
	rsp, err := c.OCRSidewall(context.Background(), []media.Image{size, dot})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.calls) != 2 || len(w.calls[1]) != 1 || w.calls[1][0] != "FL-dot.jpg" {
		t.Fatalf("worker calls = %v, want the DOT photo alone the second time", w.calls)
	}
	if len(rsp.Lines) != 2 || rsp.Lines[0].Text != "FL-size.jpg-text" || rsp.Lines[1].Text != "FL-dot.jpg-text" {
		t.Fatalf("lines = %+v, want both photos in order", rsp.Lines)
	}
	if len(rsp.Geometry) != 2 || len(rsp.Warnings) != 2 || rsp.Timings["cached_images"] != 1 {
		t.Fatalf("geometry %d, warnings %v, timings %v", len(rsp.Geometry), rsp.Warnings, rsp.Timings)
	}
}

func TestPhotoCacheRenamesReusedLines(t *testing.T) {
	w := &fakeWorker{}
	c := NewPhotoCache(w, 0)
	_, _ = c.OCRSidewall(context.Background(), []media.Image{{Path: "/blobs/aa.jpg", Name: "a.jpg"}})
	rsp, _ := c.OCRSidewall(context.Background(), []media.Image{{Path: "/blobs/aa.jpg", Name: "b.jpg"}})
	if len(w.calls) != 1 || rsp.Lines[0].Image != "b.jpg" || rsp.Geometry[0].Image != "b.jpg" {
		t.Fatalf("calls %v, lines %+v", w.calls, rsp.Lines)
	}
}

func TestPhotoCacheKeepsNothingOnError(t *testing.T) {
	w := &fakeWorker{fail: true}
	c := NewPhotoCache(w, 0)
	im := media.Image{Path: "/blobs/aa.jpg", Name: "a.jpg"}
	if _, err := c.OCRSidewall(context.Background(), []media.Image{im}); err == nil {
		t.Fatal("want the worker error")
	}
	w.fail = false
	if _, err := c.OCRSidewall(context.Background(), []media.Image{im}); err != nil || len(w.calls) != 2 {
		t.Fatalf("err %v, calls %v: a failed read must be retried", err, w.calls)
	}
}

func TestPhotoCacheRepeatedNamesPassThrough(t *testing.T) {
	w := &fakeWorker{}
	c := NewPhotoCache(w, 0)
	ims := []media.Image{{Path: "/blobs/aa.jpg", Name: "x.jpg"}, {Path: "/blobs/bb.jpg", Name: "x.jpg"}}
	_, _ = c.OCRSidewall(context.Background(), ims)
	_, _ = c.OCRSidewall(context.Background(), ims)
	if len(w.calls) != 2 || len(w.calls[1]) != 2 {
		t.Fatalf("calls %v: repeated names cannot be split, so nothing is cached", w.calls)
	}
}

func TestPhotoCacheEvicts(t *testing.T) {
	w := &fakeWorker{}
	c := NewPhotoCache(w, 1)
	a := media.Image{Path: "/a", Name: "a"}
	b := media.Image{Path: "/b", Name: "b"}
	_, _ = c.OCRSidewall(context.Background(), []media.Image{a})
	_, _ = c.OCRSidewall(context.Background(), []media.Image{b})
	_, _ = c.OCRSidewall(context.Background(), []media.Image{a})
	if len(w.calls) != 3 {
		t.Fatalf("calls %v: with room for one photo, a must have been evicted", w.calls)
	}
}

func TestPhotoCacheNoTextWarning(t *testing.T) {
	c := NewPhotoCache(emptyWorker{}, 0)
	rsp, err := c.OCRSidewall(context.Background(), []media.Image{{Path: "/a", Name: "a"}})
	if err != nil || len(rsp.Lines) != 0 || len(rsp.Warnings) != 1 || rsp.Warnings[0] != noText {
		t.Fatalf("rsp %+v err %v", rsp, err)
	}
}

// hack26Like answers in the hack-26 adapter's format (hack26.go): its warnings name no image
// the worker's way, and it never adds NO_TEXT_DETECTED.
type hack26Like struct{}

func (hack26Like) OCRSidewall(_ context.Context, images []media.Image) (*infer.OCRResponse, error) {
	return &infer.OCRResponse{
		Lines:    []infer.OCRLine{{Text: "205/55R16", Image: images[0].Name}},
		Warnings: []string{"hack26: blurry", "hack26: b.heic skipped: cannot fit it under 10 MB"},
	}, nil
}

func TestOCRCacheForBypassesHack26(t *testing.T) {
	t.Setenv("RODI_L2_OCR_CACHE", "")
	t.Setenv("RODI_HACK26_URL", "http://127.0.0.1:1")
	t.Setenv("RODI_HACK26_CAPS", "")
	cli := infer.New("http://127.0.0.1:1")
	if cli.Backend(infer.CapOCR) != "hack26" {
		t.Fatalf("backend %q: OCR should go to hack-26 by default", cli.Backend(infer.CapOCR))
	}
	if got := OCRCacheFor(cli); got != OCRClient(cli) {
		t.Fatalf("OCRCacheFor = %T, want the hack-26 client itself (uncached)", got)
	}

	// Even if wrapped, its warnings must survive as the backend sent them.
	ims := []media.Image{{Path: "/blobs/aa.jpg", Name: "a.jpg"}, {Path: "/blobs/bb.heic", Name: "b.heic"}}
	plain, _ := hack26Like{}.OCRSidewall(context.Background(), ims)
	cached, err := NewPhotoCache(hack26Like{}, 0).OCRSidewall(context.Background(), ims)
	if err != nil || !reflect.DeepEqual(cached.Warnings, plain.Warnings) {
		t.Fatalf("cached warnings %q, uncached %q (err %v)", cached.Warnings, plain.Warnings, err)
	}
}

func TestOCRCacheForDisableEnv(t *testing.T) {
	t.Setenv("RODI_HACK26_URL", "")
	t.Setenv("RODI_L2_OCR_CACHE", "")
	cli := infer.New("http://127.0.0.1:1")
	if _, ok := OCRCacheFor(cli).(*PhotoCache); !ok {
		t.Fatal("worker backend: want the cache by default")
	}
	t.Setenv("RODI_L2_OCR_CACHE", "0")
	if got := OCRCacheFor(cli); got != OCRClient(cli) {
		t.Fatalf("RODI_L2_OCR_CACHE=0: got %T, want the client itself", got)
	}
}

func TestPhotoCacheKeepsCallWarnings(t *testing.T) {
	w := &fakeWorker{extra: []string{"OCR_ENGINE_FALLBACK"}}
	c := NewPhotoCache(w, 0)
	a := media.Image{Path: "/blobs/aa.jpg", Name: "a.jpg"}
	rsp, _ := c.OCRSidewall(context.Background(), []media.Image{a})
	if want := []string{"LOW_RESOLUTION:a.jpg", "OCR_ENGINE_FALLBACK"}; !reflect.DeepEqual(rsp.Warnings, want) {
		t.Fatalf("warnings %q, want %q", rsp.Warnings, want)
	}
	// Fully cached: the worker was not asked, so its call warning is not replayed.
	rsp, _ = c.OCRSidewall(context.Background(), []media.Image{a})
	if want := []string{"LOW_RESOLUTION:a.jpg"}; len(w.calls) != 1 || !reflect.DeepEqual(rsp.Warnings, want) {
		t.Fatalf("calls %v, warnings %q, want %q", w.calls, rsp.Warnings, want)
	}
}

func TestPhotoCacheEmptyName(t *testing.T) {
	w := &fakeWorker{}
	c := NewPhotoCache(w, 0)
	im := media.Image{Path: "/blobs/aa.jpg"}
	first, _ := c.OCRSidewall(context.Background(), []media.Image{im})
	again, _ := c.OCRSidewall(context.Background(), []media.Image{im})
	for _, rsp := range []*infer.OCRResponse{first, again} {
		if len(rsp.Lines) != 1 || rsp.Lines[0].Image != "aa.jpg" || len(rsp.Geometry) != 1 ||
			!reflect.DeepEqual(rsp.Warnings, []string{"LOW_RESOLUTION:aa.jpg"}) {
			t.Fatalf("rsp %+v: an empty Name must fall back to the path's base name", rsp)
		}
	}
	if len(w.calls) != 1 {
		t.Fatalf("calls %v", w.calls)
	}
}

func TestPhotoCacheExactWarningName(t *testing.T) {
	w := &fakeWorker{lowRes: func(n string) bool { return n == "x:a.jpg" }}
	c := NewPhotoCache(w, 0)
	a := media.Image{Path: "/blobs/aa.jpg", Name: "a.jpg"}
	xa := media.Image{Path: "/blobs/xa.jpg", Name: "x:a.jpg"}
	rsp, _ := c.OCRSidewall(context.Background(), []media.Image{a, xa})
	if want := []string{"LOW_RESOLUTION:x:a.jpg"}; !reflect.DeepEqual(rsp.Warnings, want) {
		t.Fatalf("warnings %q, want %q", rsp.Warnings, want)
	}
	if rsp, _ = c.OCRSidewall(context.Background(), []media.Image{a}); len(rsp.Warnings) != 0 {
		t.Fatalf("a.jpg alone: warnings %q, want none (x:a.jpg's warning is not a.jpg's)", rsp.Warnings)
	}
	if rsp, _ = c.OCRSidewall(context.Background(), []media.Image{xa}); !reflect.DeepEqual(rsp.Warnings, []string{"LOW_RESOLUTION:x:a.jpg"}) {
		t.Fatalf("x:a.jpg alone: warnings %q", rsp.Warnings)
	}
}

type emptyWorker struct{}

func (emptyWorker) OCRSidewall(context.Context, []media.Image) (*infer.OCRResponse, error) {
	return &infer.OCRResponse{Warnings: []string{noText}}, nil
}

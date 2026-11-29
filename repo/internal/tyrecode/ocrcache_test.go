package tyrecode

import (
	"context"
	"errors"
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
)

// fakeWorker answers each image with one line "<name>-text" and records what it was sent.
type fakeWorker struct {
	calls [][]string
	fail  bool
}

func (f *fakeWorker) OCRSidewall(_ context.Context, images []media.Image) (*infer.OCRResponse, error) {
	var names []string
	rsp := &infer.OCRResponse{Timings: map[string]float64{"total": 10}}
	for _, im := range images {
		names = append(names, im.Name)
		rsp.Lines = append(rsp.Lines, infer.OCRLine{Text: im.Name + "-text", Score: 0.9, Variant: "flat@0", Image: im.Name})
		rsp.Geometry = append(rsp.Geometry, infer.OCRGeometry{Image: im.Name})
		rsp.Warnings = append(rsp.Warnings, "LOW_RESOLUTION:"+im.Name)
	}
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

type emptyWorker struct{}

func (emptyWorker) OCRSidewall(context.Context, []media.Image) (*infer.OCRResponse, error) {
	return &infer.OCRResponse{Warnings: []string{noText}}, nil
}

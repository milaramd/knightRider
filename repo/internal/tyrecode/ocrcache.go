package tyrecode

import (
	"container/list"
	"context"
	"strings"
	"sync"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
)

// PhotoCache wraps an OCRClient and remembers the worker's reading of each photo.
//
// Each sidewall job re-reads every photo of its wheel (MEDIDA, then MEDIDA+DOT), so
// without it the DOT job runs the ~15 s OCR ensemble on the MEDIDA photo a second time.
// The worker reads each image independently (ocr.py: geometry, unwrap and the direct ensemble
// are per image), so one image's lines, geometry and warnings can be split off a batch
// response and reused. Keys are image paths: the API's blobs are content-addressed (sha256),
// so a path never changes content. Only successful readings are kept; LRU-bounded.
type PhotoCache struct {
	next OCRClient
	max  int

	mu    sync.Mutex
	ll    *list.List // front = most recent; values are *photoEntry
	byKey map[string]*list.Element
}

type photoEntry struct {
	key      string
	lines    []infer.OCRLine // Image as the worker returned it; rewritten on reuse
	geometry []infer.OCRGeometry
	warnings []string // per-image warnings only (UNDECODABLE_IMAGE:<name>, LOW_RESOLUTION:<name>)
}

// NewPhotoCache keeps up to max photo readings (max <= 0: 512).
func NewPhotoCache(next OCRClient, max int) *PhotoCache {
	if max <= 0 {
		max = 512
	}
	return &PhotoCache{next: next, max: max, ll: list.New(), byKey: map[string]*list.Element{}}
}

const noText = "NO_TEXT_DETECTED"

func (c *PhotoCache) OCRSidewall(ctx context.Context, images []media.Image) (*infer.OCRResponse, error) {
	hits := make([]*photoEntry, len(images))
	var todo []media.Image
	names := map[string]int{}
	for i, im := range images {
		names[im.Name]++
		if e := c.get(im.Path); e != nil {
			hits[i] = e
		} else {
			todo = append(todo, im)
		}
	}
	// A batch response is split by image name: with a repeated name it cannot be.
	for _, n := range names {
		if n > 1 {
			return c.next.OCRSidewall(ctx, images)
		}
	}

	fresh := map[string]*photoEntry{}
	timings := map[string]float64{}
	if len(todo) > 0 {
		rsp, err := c.next.OCRSidewall(ctx, todo)
		if err != nil {
			return nil, err
		}
		for k, v := range rsp.Timings {
			timings[k] = v
		}
		for _, im := range todo {
			e := split(rsp, im)
			fresh[im.Name] = e
			c.put(e)
		}
	}

	out := &infer.OCRResponse{Lines: []infer.OCRLine{}, Timings: timings, Warnings: []string{}}
	for i, im := range images {
		e := hits[i]
		if e == nil {
			e = fresh[im.Name]
		} else {
			out.Timings["cached_images"]++
		}
		for _, l := range e.lines {
			l.Image = im.Name
			out.Lines = append(out.Lines, l)
		}
		for _, g := range e.geometry {
			g.Image = im.Name
			out.Geometry = append(out.Geometry, g)
		}
		out.Warnings = append(out.Warnings, e.warnings...)
	}
	if len(out.Lines) == 0 {
		out.Warnings = append(out.Warnings, noText)
	}
	return out, nil
}

// split takes one image's share of a batch response (timings stay with the batch: they are
// only reported, never used to decide anything).
func split(rsp *infer.OCRResponse, im media.Image) *photoEntry {
	e := &photoEntry{key: im.Path}
	for _, l := range rsp.Lines {
		if l.Image == im.Name {
			e.lines = append(e.lines, l)
		}
	}
	for _, g := range rsp.Geometry {
		if g.Image == im.Name {
			e.geometry = append(e.geometry, g)
		}
	}
	for _, w := range rsp.Warnings {
		if strings.HasSuffix(w, ":"+im.Name) {
			e.warnings = append(e.warnings, w)
		}
	}
	return e
}

func (c *PhotoCache) get(key string) *photoEntry {
	if key == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.byKey[key]
	if !ok {
		return nil
	}
	c.ll.MoveToFront(el)
	return el.Value.(*photoEntry)
}

func (c *PhotoCache) put(e *photoEntry) {
	if e.key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byKey[e.key]; ok {
		el.Value = e
		c.ll.MoveToFront(el)
		return
	}
	c.byKey[e.key] = c.ll.PushFront(e)
	for c.ll.Len() > c.max {
		old := c.ll.Back()
		c.ll.Remove(old)
		delete(c.byKey, old.Value.(*photoEntry).key)
	}
}

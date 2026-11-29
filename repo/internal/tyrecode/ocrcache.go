package tyrecode

import (
	"container/list"
	"context"
	"os"
	"path/filepath"
	"slices"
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
//
// It only understands our worker's response format: wire it with OCRCacheFor, which leaves
// other backends (hack-26) uncached. The cache lives as long as the API process and cannot
// see the worker's OCR settings (RODI_OCR_*, RODI_L2_MODE, ...: /health does not report
// them), so after changing them restart the API, or run it with RODI_L2_OCR_CACHE=0.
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

// OCRCacheFor puts a PhotoCache in front of cli only when our worker answers OCR
// (cli.Backend(CapOCR) == "worker") and RODI_L2_OCR_CACHE is not "0". Otherwise cli is
// returned as is, so the hack-26 path is exactly the uncached one.
func OCRCacheFor(cli *infer.Client) OCRClient {
	if cli.Backend(infer.CapOCR) != "worker" || os.Getenv("RODI_L2_OCR_CACHE") == "0" {
		return cli
	}
	return NewPhotoCache(cli, 0)
}

const noText = "NO_TEXT_DETECTED"

// Per-image warning prefixes of the worker (ocr.py read_sidewall: f"{PREFIX}:{name}").
var imageWarnings = []string{"UNDECODABLE_IMAGE", "LOW_RESOLUTION"}

// warningImage returns the image a worker warning is about, or false when it is not a
// per-image warning. The name is everything after the first colon (the prefixes have none),
// so "LOW_RESOLUTION:x:a.jpg" is about "x:a.jpg", never "a.jpg".
func warningImage(w string) (string, bool) {
	prefix, name, ok := strings.Cut(w, ":")
	if !ok || !slices.Contains(imageWarnings, prefix) {
		return "", false
	}
	return name, true
}

// photoName is the name the worker sees: infer.Client.postFiles sends Name, else the
// path's base name.
func photoName(im media.Image) string {
	if im.Name != "" {
		return im.Name
	}
	return filepath.Base(im.Path)
}

func (c *PhotoCache) OCRSidewall(ctx context.Context, images []media.Image) (*infer.OCRResponse, error) {
	hits := make([]*photoEntry, len(images))
	var todo []media.Image
	names := map[string]int{}
	for i, im := range images {
		names[photoName(im)]++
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
	var callWarnings []string // this call's warnings that belong to no image: kept, never cached
	if len(todo) > 0 {
		rsp, err := c.next.OCRSidewall(ctx, todo)
		if err != nil {
			return nil, err
		}
		for k, v := range rsp.Timings {
			timings[k] = v
		}
		sent := map[string]bool{}
		for _, im := range todo {
			e := split(rsp, im)
			fresh[photoName(im)] = e
			sent[photoName(im)] = true
			c.put(e)
		}
		for _, w := range rsp.Warnings {
			if w == noText {
				continue // recomputed below over all images, as the worker does over its batch
			}
			if name, ok := warningImage(w); ok && sent[name] {
				continue // in that photo's entry
			}
			callWarnings = append(callWarnings, w)
		}
	}

	out := &infer.OCRResponse{Lines: []infer.OCRLine{}, Timings: timings, Warnings: []string{}}
	for i, im := range images {
		name := photoName(im)
		e := hits[i]
		if e == nil {
			e = fresh[name]
		} else {
			out.Timings["cached_images"]++
		}
		for _, l := range e.lines {
			l.Image = name
			out.Lines = append(out.Lines, l)
		}
		for _, g := range e.geometry {
			g.Image = name
			out.Geometry = append(out.Geometry, g)
		}
		for _, w := range e.warnings { // a reused photo's warnings carry the name it had then
			prefix, _, _ := strings.Cut(w, ":")
			out.Warnings = append(out.Warnings, prefix+":"+name)
		}
	}
	out.Warnings = append(out.Warnings, callWarnings...)
	// ocr.py: `if not lines: warnings.append("NO_TEXT_DETECTED")`, then dedupe keeping order.
	if len(out.Lines) == 0 {
		out.Warnings = append(out.Warnings, noText)
	}
	out.Warnings = dedupe(out.Warnings)
	return out, nil
}

func dedupe(ws []string) []string {
	seen := map[string]bool{}
	out := ws[:0]
	for _, w := range ws {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// split takes one image's share of a batch response (timings stay with the batch: they are
// only reported, never used to decide anything).
func split(rsp *infer.OCRResponse, im media.Image) *photoEntry {
	name := photoName(im)
	e := &photoEntry{key: im.Path}
	for _, l := range rsp.Lines {
		if l.Image == name {
			e.lines = append(e.lines, l)
		}
	}
	for _, g := range rsp.Geometry {
		if g.Image == name {
			e.geometry = append(e.geometry, g)
		}
	}
	for _, w := range rsp.Warnings {
		if n, ok := warningImage(w); ok && n == name {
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

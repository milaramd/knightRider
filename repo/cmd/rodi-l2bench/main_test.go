package main

import (
	"testing"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
)

func TestCachedOCRKeyedByBackend(t *testing.T) {
	ims := []media.Image{{Path: "/x/t1.jpg", Name: "t1.jpg"}}
	t.Setenv("RODI_HACK26_URL", "")
	w := &cachedOCR{live: infer.New("http://worker")}
	t.Setenv("RODI_HACK26_URL", "http://hack26")
	t.Setenv("RODI_HACK26_CAPS", "ocr")
	h := &cachedOCR{live: infer.New("http://worker")}
	if w.key(ims) != CacheKey(ims) || h.key(ims) != CacheKey(ims)+".hack26" {
		t.Errorf("keys %q %q", w.key(ims), h.key(ims))
	}
}

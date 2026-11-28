package tyrecode

import (
	"context"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
)

type fakeOCR struct{ resp infer.OCRResponse }

func (f fakeOCR) OCRSidewall(ctx context.Context, _ []media.Image) (*infer.OCRResponse, error) {
	r := f.resp
	return &r, nil
}

var ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

func TestShimScorer(t *testing.T) {
	s := shimScorer{}
	cases := []struct {
		in       string
		w, a     int
		rim      float64
		li       int
		sp       string
		wk, yr   int
		minScore float64
	}{
		{"205/55R16 91V", 205, 55, 16, 91, "V", 0, 0, 0.75},
		{"2O5/55 R16 9IV", 205, 55, 16, 91, "V", 0, 0, 0.6},    // OCR confusions in digit slots
		{"205155R16 91V", 205, 55, 16, 91, "V", 0, 0, 0.75},    // slash read as 1
		{"DOT XXXX XXXX 3423", 0, 0, 0, 0, "", 34, 2023, 0.25}, // DOT only
		{"225/45ZR17 94Y DOT A1B2 C3D4 0819", 225, 45, 17, 94, "Y", 8, 2019, 1.0},
	}
	for _, c := range cases {
		r, sc := s.Score(c.in, ref)
		if sc < c.minScore-1e-9 {
			t.Errorf("%q: score %.2f < %.2f", c.in, sc, c.minScore)
		}
		if c.w != 0 && (r.WidthMM == nil || *r.WidthMM != c.w || *r.AspectPct != c.a || *r.RimIn != c.rim) {
			t.Errorf("%q: bad size %+v", c.in, r)
		}
		if c.li != 0 && (r.LoadIndex == nil || *r.LoadIndex != c.li || *r.SpeedSymbol != c.sp) {
			t.Errorf("%q: bad load/speed", c.in)
		}
		if c.wk != 0 && (r.DOTWeek == nil || *r.DOTWeek != c.wk || *r.DOTYear != c.yr) {
			t.Errorf("%q: bad DOT", c.in)
		}
	}
	// rejects: invalid width, future DOT
	if r, _ := s.Score("207/55R16", ref); r.WidthMM != nil {
		t.Error("width 207 must be rejected")
	}
	if r, _ := s.Score("DOT 4827", ref); r.DOTWeek != nil {
		t.Error("future DOT (2027) must be rejected")
	}
}

func TestVoteJoinsAndVotes(t *testing.T) {
	lines := []infer.OCRLine{
		// unwrap variant: size split over two detections, joined by the reader
		{Text: "205/55R16", Score: 0.95, Variant: "unwrap:flat:out#0", Image: "a.jpg"},
		{Text: "91V", Score: 0.9, Variant: "unwrap:flat:out#0", Image: "a.jpg"},
		{Text: "DOT AB1C DE2F 3423", Score: 0.8, Variant: "unwrap:flat:out#2", Image: "a.jpg"},
		// a second variant agrees on size, a noisy one disagrees
		{Text: "205/55R16 91V", Score: 0.9, Variant: "unwrap:inv:out#0", Image: "a.jpg"},
		{Text: "205/65R16", Score: 0.4, Variant: "direct:flat", Image: "a.jpg"},
	}
	rd := newSidewallReader(fakeOCR{infer.OCRResponse{Lines: lines}}, NewDecoder())
	res, err := rd.Read(context.Background(), "t1", []media.Image{{Path: "a.jpg", Name: "a.jpg"}}, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || *res.WidthMM != 205 || *res.AspectPct != 55 || *res.RimIn != 16 {
		t.Fatalf("size: %+v", res)
	}
	if res.LoadIndex == nil || *res.LoadIndex != 91 || *res.LoadKG != 615 || *res.SpeedKMH != 240 {
		t.Fatalf("load/speed: %+v", res)
	}
	if res.DOTWeek == nil || *res.DOTWeek != 34 || *res.DOTYear != 2023 || *res.AgeYears != 3 {
		t.Fatalf("dot: %+v", res)
	}
	if res.FieldsConfidence["size"] <= 0 || res.FieldsConfidence["size"] > 1 {
		t.Fatalf("size confidence %v", res.FieldsConfidence)
	}
	if res.Level != 2 || res.Source != "ocr" {
		t.Fatal("envelope")
	}
}

func TestVoteNothingRead(t *testing.T) {
	rd := newSidewallReader(fakeOCR{infer.OCRResponse{Lines: []infer.OCRLine{{Text: "MICHELIN", Score: 0.9}}}}, NewDecoder())
	res, err := rd.Read(context.Background(), "t2", []media.Image{{Path: "x", Name: "x"}}, ref)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.WidthMM != nil || res.Confidence == nil || *res.Confidence != 0 {
		t.Fatalf("expected ok=false with nulls, got %+v", res)
	}
}

func TestDOTNotFromLoadSpeed(t *testing.T) {
	// "100T" misread as "1007" after the DOT must not become DOT week 10 / 2007
	r, _ := shimScorer{}.Score("DOT D9Y6 2618 RODITYRE 185/60R15 1007", ref)
	if r.DOTWeek == nil || *r.DOTWeek != 26 || *r.DOTYear != 2018 {
		t.Fatalf("got %+v", r.DOTRaw)
	}
}

package tyrecode

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/infer"
)

var l2ref = time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

func TestInterimScorer(t *testing.T) {
	sc := interimScorer{}
	cases := []struct {
		in       string
		size, ls string
		dot      string
		minScore float64
		maxScore float64
	}{
		{"205/55 R16 91V DOT XXXX XXXX 3423", "205/55 R16", "91V", "3423", 0.99, 1},
		{"205/55R1691V", "205/55 R16", "91V", "", 0.74, 0.76},
		{"2O5/55 R16", "205/55 R16", "", "", 0.4, 0.5}, // repaired O->0
		{"91V", "", "91V", "", 0.24, 0.26},
		{"DOT EX2N 4C3T 3423", "", "", "3423", 0.24, 0.26},
		{"DOT 3427", "", "", "", 0, 0.01}, // future: rejected, penalised
		{"TUBELESS", "", "", "", 0, 0},
		{"225/45 ZR17 94W XL", "225/45 ZR17", "94W", "", 0.74, 0.76},
		{"215/65 R16C 109/107R", "215/65 R16C", "109/107R", "", 0.74, 0.76},
		{"215170R16.77V", "215/70 R16", "77V", "", 0.6, 0.7}, // "/" read as "1"
		{"207/55 R16 91V", "", "91V", "", 0.2, 0.26},         // width not multiple of 5 -> no size
		{"205/55 R16 91X", "205/55 R16", "", "", 0.3, 0.5},   // X not a speed symbol
	}
	for _, c := range cases {
		r, s := sc.Score(c.in, l2ref)
		if got := sizeKey(r); got != c.size {
			t.Errorf("%q size %q want %q", c.in, got, c.size)
		}
		if got := lsKey(r); got != c.ls {
			t.Errorf("%q ls %q want %q", c.in, got, c.ls)
		}
		gotDot := ""
		if r.DOTRaw != nil {
			gotDot = *r.DOTRaw
		}
		if gotDot != c.dot {
			t.Errorf("%q dot %q want %q", c.in, gotDot, c.dot)
		}
		if s < c.minScore || s > c.maxScore {
			t.Errorf("%q score %.3f not in [%.2f,%.2f]", c.in, s, c.minScore, c.maxScore)
		}
	}
	r, _ := sc.Score("205/55 R16 91V DOT XXXX XXXX 3423", l2ref)
	if *r.LoadKG != 615 || *r.SpeedKMH != 240 || *r.ManufacturedOn != "2023-08-21" || *r.AgeYears != 3 {
		t.Errorf("brief example decoded wrong: %+v", r)
	}
}

func TestVoteSidewall(t *testing.T) {
	L := func(text string, score float64, variant, img string) infer.OCRLine {
		return infer.OCRLine{Text: text, Score: score, Variant: variant, Image: img}
	}
	lines := []infer.OCRLine{
		// size photo: three variants agree, one misreads, plus a distractor
		L("205/55 R16 91V", 0.9, "flat@0+row", "size.jpg"),
		L("205/55R16 91V", 0.8, "inv@4+row", "size.jpg"),
		L("205/56 R16 91V", 0.7, "emboss@0+row", "size.jpg"), // 56 rejected by grammar -> only 91V votes
		L("205/65 R16 9IV", 0.6, "tophat@-4+row", "size.jpg"),
		L("TUBELESS", 0.95, "flat@0", "size.jpg"),
		// DOT photo: date in a separate oval box + one full line
		L("3423", 0.9, "flat@0", "dot.jpg"),
		L("3423", 0.85, "inv@0", "dot.jpg"),
		L("DOT EX2N 4C3T 3428", 0.5, "emboss@4+row", "dot.jpg"),
	}
	res, dbg := VoteSidewall(context.Background(), "t1", lines, interimScorer{}, NewDecoder(), l2ref)
	if !res.OK || dbg.Size.Value != "205/55 R16" || dbg.LoadSpeed.Value != "91V" || dbg.DOT.Value != "3423" {
		t.Fatalf("vote wrong: ok=%v %+v %+v %+v", res.OK, dbg.Size, dbg.LoadSpeed, dbg.DOT)
	}
	if *res.WidthMM != 205 || *res.LoadKG != 615 || *res.DOTYear != 2023 || *res.AgeYears != 3 {
		t.Errorf("decoded wrong: %+v", res)
	}
	if res.FieldsConfidence["size"] < 0.4 || res.FieldsConfidence["load_speed"] < 0.9 || res.FieldsConfidence["dot"] < 0.6 {
		t.Errorf("fields_confidence %+v", res.FieldsConfidence)
	}
	if res.Level != 2 || res.Source != "ocr" || len(res.Candidates) == 0 {
		t.Errorf("envelope wrong: level=%d source=%s cands=%d", res.Level, res.Source, len(res.Candidates))
	}

	// curved DOT line: only a right-hand tile carries the date, another line saw "DOT"
	res, dbg = VoteSidewall(context.Background(), "t4", []infer.OCRLine{
		L("DOTT8H7", 0.9, "flat@0#t0", "dot.jpg"),
		L("8HAK3417", 0.9, "flat@0#t2", "dot.jpg"),
		L("8HAK 3417", 0.9, "inv@0#t2", "dot.jpg"),
		L("2023", 0.9, "flat@0", "size.jpg"), // bare 4 digits elsewhere: half weight, single support
	}, interimScorer{}, NewDecoder(), l2ref)
	if dbg.DOT == nil || dbg.DOT.Value != "3417" || *res.DOTYear != 2017 {
		t.Errorf("tile DOT vote: %+v", dbg.DOT)
	}

	// nothing readable -> ok=false, all numeric fields null, warnings say why
	res, _ = VoteSidewall(context.Background(), "t2", []infer.OCRLine{L("RADIAL", 0.9, "flat@0", "a.jpg")}, interimScorer{}, NewDecoder(), l2ref)
	if res.OK || res.WidthMM != nil || res.DOTYear != nil || !slices.Contains(res.Warnings, "SIZE_UNREAD") {
		t.Errorf("empty vote: %+v", res)
	}

	// single weak variant -> value kept but flagged low confidence
	res, _ = VoteSidewall(context.Background(), "t3", []infer.OCRLine{L("195/65 R15", 0.6, "flat@0", "a.jpg")}, interimScorer{}, NewDecoder(), l2ref)
	if !res.OK || !slices.Contains(res.Warnings, "LOW_CONFIDENCE_SIZE") {
		t.Errorf("weak vote should warn: %+v", res.Warnings)
	}
}

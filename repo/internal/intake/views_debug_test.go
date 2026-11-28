package intake

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Debug helpers (skipped by default):
//
//	DUMP=<video> go test ./internal/intake -run Dump -v : per-second labels vs predictions
//
// SWEEP=1 go test ./internal/intake -run Sweep -v : parameter sensitivity.
func TestSweepViewParams(t *testing.T) {
	if os.Getenv("SWEEP") == "" {
		t.Skip("set SWEEP=1")
	}
	type data struct {
		c *Cues
		l *ViewLabels
	}
	var ds []data
	for _, v := range sampleVideos {
		c, _ := LoadCues(filepath.Join("../../testdata/l5/cues", v+".cues.json"))
		l, _ := LoadViewLabels(filepath.Join("../../testdata/l5", v+".views.json"))
		ds = append(ds, data{c, l})
	}
	run := func(name string, p ViewParams) {
		var sf, ok, fl int
		per := ""
		for _, d := range ds {
			m := EvaluateViews(d.l, InferViews(d.c, p))
			sf += m.SideFrames
			ok += int(m.SideAccuracy*float64(m.SideFrames) + 0.5)
			fl += m.SideFlips
			per += fmt.Sprintf(" %.2f", m.SideAccuracy)
		}
		fmt.Printf("%-22s side=%.3f flips=%3d  per-video:%s\n", name, float64(ok)/float64(sf), fl, per)
	}
	d := DefaultViewParams()
	run("default", d)
	for _, x := range []float64{0, 0.5, 2} {
		p := d
		p.WRed = x
		run(fmt.Sprintf("WRed=%.1f", x), p)
	}
	for _, x := range []float64{1.5, 4} {
		p := d
		p.WPlate = x
		run(fmt.Sprintf("WPlate=%.1f", x), p)
	}
	for _, x := range []float64{300, 360} {
		p := d
		p.LapDeg = x
		run(fmt.Sprintf("LapDeg=%.0f", x), p)
	}
	for _, x := range []float64{0, 1} {
		p := d
		p.WSideQuiet = x
		run(fmt.Sprintf("WSideQuiet=%.1f", x), p)
	}
	for _, x := range []float64{0.0003, 0.003} {
		p := d
		p.PlateRedRef = x
		run(fmt.Sprintf("PlateRedRef=%.4f", x), p)
	}
	for _, x := range []float64{0.2, 3} {
		p := d
		p.WKPrior = x
		run(fmt.Sprintf("WKPrior=%.1f", x), p)
	}
	p := d
	p.KMin, p.KMax = 1, 1
	run("k fixed (nominal)", p)
}

func TestDumpViews(t *testing.T) {
	v := os.Getenv("DUMP")
	if v == "" {
		t.Skip()
	}
	c, _ := LoadCues(filepath.Join("../../testdata/l5/cues", v+".cues.json"))
	l, _ := LoadViewLabels(filepath.Join("../../testdata/l5", v+".views.json"))
	tr := InferViews(c, DefaultViewParams())
	fmt.Println("theta0", tr.Theta0, "k", tr.KDegPerUnit)
	for s := 0.0; s <= c.DurationS; s++ {
		g, ok := l.LabelAt(s)
		gs := "-"
		if ok {
			gs = g.String()
		}
		p, _ := tr.ViewAt(s)
		mark := ""
		if ok && p.Side() != g.Side() {
			mark = " <-- side"
		}
		fmt.Printf("%4.0f %-12s %-12s%s\n", s, gs, p, mark)
	}
}

package intake

import (
	"context"
	"testing"

	"github.com/marcel/rodi-vision/internal/media"
)

type nopProposer struct{ name string }

func (n nopProposer) Name() string { return n.name }
func (nopProposer) Propose(context.Context, ProposeInput) (*Proposals, error) {
	return &Proposals{}, nil
}

// The walk-around analysis reports each stage in order with a growing
// fraction, so the screen never sits on a frozen 5 % for the whole minute.
func TestAnalyzeReportsProgress(t *testing.T) {
	c := &Cues{DurationS: 8, FPS: 25, Width: 320, Height: 240, SampleFPS: 4}
	for i := 0; i < 32; i++ {
		f := 0.0
		c.Samples = append(c.Samples, CueSample{T: float64(i) / 4, Sharpness: 100, FlowDX: &f})
	}
	a := &WalkAnalyzer{Cues: fixedCues{c}, Params: DefaultViewParams(), PerSector: 1,
		Proposers: []Proposer{nopProposer{"a"}, nopProposer{"b"}}}
	var stages []string
	last := -1.0
	_, err := a.Analyze(context.Background(), media.Video{Path: "x.mp4", Name: "x.mp4"}, AnalyzeOptions{Element: "x",
		Progress: func(stage string, p float64) {
			if p <= last || p < 0 || p >= 1 {
				t.Errorf("progress %v after %v", p, last)
			}
			last = p
			stages = append(stages, stage)
		}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{StageCues, StageKeyframes, StageProposals, StageProposals}
	if len(stages) != len(want) {
		t.Fatalf("stages %v, want %v", stages, want)
	}
	for i := range want {
		if stages[i] != want[i] {
			t.Errorf("stages %v, want %v", stages, want)
		}
	}
}

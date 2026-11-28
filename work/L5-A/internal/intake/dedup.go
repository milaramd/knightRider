package intake

// Dedup of per-frame candidates into damages: same part + same vehicle side
// + (time gap <= MergeGapS from the cluster's end, or same/adjacent batch).
// Consequence: two distinct damages on the same part+side close in time
// become one item (elisenda #1/#2) — the reviewer splits it if needed. Support from several
// frames raises confidence a little (a reflection rarely survives a viewpoint
// change; real damage does).

import (
	"math"
	"sort"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Candidate is a DamageObs placed in the vehicle frame and on the timeline.
type Candidate struct {
	DamageObs
	Side      schema.Side
	View      string
	T         float64
	FramePath string
	KF        int
	Group     int // batch index; candidates from adjacent batches may merge
	// SideAmbiguous: MapSide returned BOTH because the geometry could not decide
	// (flank part dead-centre in an end view, unknown view), not because the VLM
	// said both. Such a candidate merges into a sided cluster of the same part.
	SideAmbiguous bool
}

type Cluster struct {
	Best      Candidate // highest-confidence member (evidence, text)
	Members   int
	TStart    float64
	TEnd      float64
	Conf      float64
	LastGrp   int
	Side      schema.Side // cluster side (may differ from Best.Side after resolving an ambiguous one)
	Ambiguous bool
}

const MergeGapS = 4.0

func Dedup(cands []Candidate, gap float64) []Cluster {
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].T < cands[j].T })
	var out []Cluster
	for _, c := range cands {
		merged := false
		for i := range out {
			cl := &out[i]
			sideOK := cl.Side == c.Side || (c.SideAmbiguous && cl.Side != schema.Center) || (cl.Ambiguous && c.Side != schema.Center)
			if cl.Best.Part == c.Part && sideOK && (c.T-cl.TEnd <= gap || c.Group-cl.LastGrp <= 1) {
				if cl.Ambiguous && !c.SideAmbiguous {
					cl.Side, cl.Ambiguous = c.Side, false
				}
				cl.Members++
				cl.LastGrp = max(cl.LastGrp, c.Group)
				cl.TEnd = math.Max(cl.TEnd, c.T)
				cl.TStart = math.Min(cl.TStart, c.T)
				if c.Confidence > cl.Best.Confidence {
					cl.Best = c
				}
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, Cluster{Best: c, Members: 1, TStart: c.T, TEnd: c.T, LastGrp: c.Group, Side: c.Side, Ambiguous: c.SideAmbiguous})
		}
	}
	for i := range out {
		cl := &out[i]
		cl.Conf = math.Min(0.95, cl.Best.Confidence+0.1*float64(cl.Members-1))
		cl.Conf = math.Round(cl.Conf*100) / 100
	}
	return out
}

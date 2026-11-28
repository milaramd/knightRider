package intake

import (
	"fmt"
	"math"
	"sort"

	"github.com/marcel/rodi-vision/internal/schema"
)

// TrackDedupParams tunes candidate merging. ByteTrack loses ids on occlusion and
// the walk often passes the same corner twice (e.g. elisenda returns to the
// front), so the same physical damage shows up as several tracks.
type TrackDedupParams struct {
	MaxGapS     float64 // same part/side/type within this gap => same damage
	EmbSameType float64 // cosine >= this (same part/side/type) => same damage at any time gap
	EmbAnyType  float64 // cosine >= this (same part/side) => same spot, types disagree
	GroupGapS   float64 // best-evidence frames within this many seconds, adjacent parts, same side => one incident
	MaxDamages  int     // keep the most confident N (receptionist budget < 3 min)
}

var DefaultTrackDedup = TrackDedupParams{MaxGapS: 3, EmbSameType: 0.85, EmbAnyType: 0.92, GroupGapS: 3, MaxDamages: 20}

// Dedup merges candidates that describe the same damage (union-find) and
// returns one merged candidate per damage, ordered by first appearance.
func DedupTracks(cs []TrackCandidate, p TrackDedupParams) []TrackCandidate {
	n := len(cs)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			a, b := cs[i], cs[j]
			if a.Part != b.Part || a.Side != b.Side {
				continue
			}
			cos := Cosine(a.Embedding, b.Embedding)
			sameType := a.Type == b.Type
			if (sameType && (timeGap(a, b) <= p.MaxGapS || cos >= p.EmbSameType)) || cos >= p.EmbAnyType {
				parent[find(i)] = find(j)
			}
		}
	}
	groups := map[int][]TrackCandidate{}
	for i, c := range cs {
		r := find(i)
		groups[r] = append(groups[r], c)
	}
	out := make([]TrackCandidate, 0, len(groups))
	for _, g := range groups {
		out = append(out, mergeCandidates(g))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Confidence() > out[j].Confidence() })
	if p.MaxDamages > 0 && len(out) > p.MaxDamages {
		out = out[:p.MaxDamages]
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TStart != out[j].TStart {
			return out[i].TStart < out[j].TStart
		}
		return out[i].Part < out[j].Part
	})
	return out
}

func timeGap(a, b TrackCandidate) float64 {
	if a.TEnd < b.TStart {
		return b.TStart - a.TEnd
	}
	if b.TEnd < a.TStart {
		return a.TStart - b.TEnd
	}
	return 0
}

// mergeCandidates keeps the strongest member's evidence and type, widens the
// time range and sums frame counts.
func mergeCandidates(g []TrackCandidate) TrackCandidate {
	sort.Slice(g, func(i, j int) bool { return g[i].Confidence() > g[j].Confidence() })
	m := g[0]
	for _, c := range g[1:] {
		m.TStart = math.Min(m.TStart, c.TStart)
		m.TEnd = math.Max(m.TEnd, c.TEnd)
		m.NFrames += c.NFrames
		m.PartConf = math.Max(m.PartConf, c.PartConf)
		if m.Position == nil {
			m.Position = c.Position
		}
	}
	return m
}

// adjacent parts that one impact typically spans (elisenda G1: rear bumper
// corner + quarter panel + tailgate).
var adjacent = map[[2]string]bool{}

func init() {
	pairs := [][2]string{
		{"BUMPER_REAR", "QUARTER_REAR"}, {"BUMPER_REAR", "TAILLIGHT"}, {"BUMPER_REAR", "TAILGATE"},
		{"BUMPER_FRONT", "FENDER_FRONT"}, {"BUMPER_FRONT", "HEADLIGHT"}, {"BUMPER_FRONT", "BONNET"},
		{"DOOR_FRONT", "DOOR_REAR"}, {"DOOR_FRONT", "FENDER_FRONT"}, {"DOOR_REAR", "QUARTER_REAR"},
		{"DOOR_FRONT", "SILL"}, {"DOOR_REAR", "SILL"}, {"QUARTER_REAR", "TAILLIGHT"},
		{"FENDER_FRONT", "HEADLIGHT"}, {"WHEEL_FRONT", "RIM_FRONT"}, {"WHEEL_REAR", "RIM_REAR"},
	}
	for _, p := range pairs {
		adjacent[p] = true
		adjacent[[2]string{p[1], p[0]}] = true
	}
}

// sameIncident uses the best-evidence times, not the spans: after dedup a span
// can cover the whole walk (the same corner filmed twice).
func sameIncident(a, b TrackCandidate, gap float64) bool {
	if math.Abs(a.BestT-b.BestT) > gap {
		return false
	}
	sideOK := a.Side == b.Side || a.Side == schema.Center || b.Side == schema.Center
	return sideOK && (a.Part == b.Part || adjacent[[2]string{a.Part, b.Part}])
}

// GroupIDs proposes group ids ("G1", ...) for damages that look like one
// incident. Returns nil entries for singletons. The receptionist can merge or
// split in the review UI; this only pre-fills.
func GroupIDs(cs []TrackCandidate, gap float64) []*string {
	n := len(cs)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if sameIncident(cs[i], cs[j], gap) {
				parent[find(i)] = find(j)
			}
		}
	}
	size := map[int]int{}
	for i := range cs {
		size[find(i)]++
	}
	ids := map[int]string{}
	out := make([]*string, n)
	for i := range cs {
		r := find(i)
		if size[r] < 2 {
			continue
		}
		if _, ok := ids[r]; !ok {
			ids[r] = fmt.Sprintf("G%d", len(ids)+1)
		}
		out[i] = schema.Ptr(ids[r])
	}
	return out
}

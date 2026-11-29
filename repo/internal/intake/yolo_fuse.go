package intake

import (
	"math"
	"sort"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/schema"
)

// FuseParams tunes track -> candidate fusion.
type FuseParams struct {
	MinFrames   int     // persistence: a track must be seen in >= MinFrames frames ...
	SoloScore   float64 // ... unless one detection is at least this confident
	MinScore    float64 // detections below this are ignored
	LinkIoU     float64 // fallback IoU linker for untracked detections (track_id 0)
	LinkMaxGapF int     // max frame gap the fallback linker bridges
	MinBoxArea  float64 // detections whose box covers less of the frame (w*h, normalised) are ignored
}

var DefaultFuse = FuseParams{MinFrames: 2, SoloScore: 0.75, MinScore: 0.25, LinkIoU: 0.3, LinkMaxGapF: 2}

// TrackCandidate is one persistent damage track, located in the vehicle frame.
type TrackCandidate struct {
	Track     int
	Class     string // raw damage-model class
	Type      schema.DamageType
	Part      string
	Side      schema.Side
	Position  *string
	PartConf  float64
	Score     float64 // mean of the top-3 detection scores
	NFrames   int
	TStart    float64
	TEnd      float64
	BestFrame int
	BestT     float64 // time of BestFrame (s)
	BestBox   Rect
	Embedding []float32
}

// Confidence is a heuristic, not a calibrated probability: detector score,
// damped when the track is short or the part assignment is weak. Calibrate
// against the GT videos once real weights exist.
func (c TrackCandidate) Confidence() float64 {
	persist := math.Min(1, 0.55+0.15*float64(c.NFrames))
	part := 0.7 + 0.3*math.Min(1, c.PartConf)
	return math.Round(math.Min(0.95, c.Score*persist*part)*100) / 100
}

// FuseInput bundles what the worker returned plus the smoothed view path.
type FuseInput struct {
	Detections []infer.Detection
	Parts      map[int][]infer.PartSeg // by frame index
	Geom       []FrameGeom             // by frame index
	Path       []View                  // smoothed view, by frame index
	FrameT     []float64               // seconds, by frame index

	loc map[locKey]located // optional Locate memo (offline sweep: params never change it)
}

type locKey struct {
	frame      int
	x, y, w, h float64
}

type located struct {
	part string
	side schema.Side
	pos  *string
	conf float64
}

func keyOf(d infer.Detection) locKey {
	b := RectFrom(d.BBox)
	return locKey{d.Frame, b.X, b.Y, b.W, b.H}
}

// MemoizeLocate precomputes Locate for every detection, so repeated Fuse calls
// on the same input (parameter sweeps) skip the polygon work.
func (in *FuseInput) MemoizeLocate() {
	in.loc = make(map[locKey]located, len(in.Detections))
	for _, d := range in.Detections {
		if d.Frame >= 0 && d.Frame < len(in.FrameT) {
			in.loc[keyOf(d)] = in.locate(d)
		}
	}
}

func (in *FuseInput) locate(d infer.Detection) located {
	if l, ok := in.loc[keyOf(d)]; ok {
		return l
	}
	v := Front
	if d.Frame < len(in.Path) {
		v = in.Path[d.Frame]
	}
	var g FrameGeom
	if d.Frame < len(in.Geom) {
		g = in.Geom[d.Frame]
	}
	part, side, pos, pc := Locate(RectFrom(d.BBox), in.Parts[d.Frame], g, v)
	return located{part, side, pos, pc}
}

// Fuse groups detections into tracks, applies the persistence filter, and
// votes part/side per track.
func Fuse(in FuseInput, p FuseParams) []TrackCandidate {
	dets := make([]infer.Detection, 0, len(in.Detections))
	for _, d := range in.Detections {
		if d.Score >= p.MinScore && d.Frame >= 0 && d.Frame < len(in.FrameT) && RectFrom(d.BBox).Area() >= p.MinBoxArea {
			dets = append(dets, d)
		}
	}
	tracks := groupTracks(dets, p)
	var out []TrackCandidate
	for id, tr := range tracks {
		sort.Slice(tr, func(i, j int) bool { return tr[i].Frame < tr[j].Frame })
		frames := map[int]bool{}
		maxS := 0.0
		for _, d := range tr {
			frames[d.Frame] = true
			maxS = math.Max(maxS, d.Score)
		}
		if len(frames) < p.MinFrames && maxS < p.SoloScore {
			continue
		}
		c := TrackCandidate{Track: id, NFrames: len(frames), TStart: in.FrameT[tr[0].Frame], TEnd: in.FrameT[tr[len(tr)-1].Frame]}
		type key struct {
			part string
			side schema.Side
		}
		votes := map[key]float64{}
		posVote := map[key]*string{}
		pconf := map[key]float64{}
		clsVote := map[string]float64{}
		scores := make([]float64, 0, len(tr))
		bestArea := -1.0
		for _, d := range tr {
			box := RectFrom(d.BBox)
			l := in.locate(d)
			pos, pc := l.pos, l.conf
			k := key{l.part, l.side}
			w := d.Score * (0.5 + pc)
			votes[k] += w
			pconf[k] = math.Max(pconf[k], pc)
			if pos != nil {
				posVote[k] = pos
			}
			cls := d.Class
			if cls == "" {
				cls = d.Type
			}
			clsVote[cls] += d.Score
			scores = append(scores, d.Score)
			// Best evidence frame: confident and large, mild preference for centred boxes.
			centre := 1 - math.Abs(box.CX()-0.5)
			if a := d.Score * math.Sqrt(box.Area()) * (0.5 + centre); a > bestArea {
				bestArea, c.BestFrame, c.BestBox, c.BestT = a, d.Frame, box, in.FrameT[d.Frame]
			}
		}
		bk, bw := key{}, -1.0
		for k, w := range votes {
			if w > bw || (w == bw && k.part < bk.part) {
				bk, bw = k, w
			}
		}
		c.Part, c.Side, c.Position, c.PartConf = bk.part, bk.side, posVote[bk], pconf[bk]
		bc, bcs := "", -1.0
		for k, s := range clsVote {
			if s > bcs || (s == bcs && k < bc) {
				bc, bcs = k, s
			}
		}
		c.Class, c.Type = bc, damageTypeFor(bc)
		if c.Part == "RIM_FRONT" && bc == "tire_flat" {
			c.Part = "WHEEL_FRONT"
		} else if c.Part == "RIM_REAR" && bc == "tire_flat" {
			c.Part = "WHEEL_REAR"
		}
		sort.Sort(sort.Reverse(sort.Float64Slice(scores)))
		if len(scores) > 3 {
			scores = scores[:3]
		}
		for _, s := range scores {
			c.Score += s / float64(len(scores))
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TStart != out[j].TStart {
			return out[i].TStart < out[j].TStart
		}
		return out[i].Track < out[j].Track
	})
	return out
}

// groupTracks uses worker ByteTrack ids when present; untracked detections
// (track_id 0) are linked greedily by IoU over small frame gaps.
func groupTracks(dets []infer.Detection, p FuseParams) map[int][]infer.Detection {
	tracks := map[int][]infer.Detection{}
	var loose []infer.Detection
	maxID := 0
	for _, d := range dets {
		if d.TrackID > 0 {
			tracks[d.TrackID] = append(tracks[d.TrackID], d)
			if d.TrackID > maxID {
				maxID = d.TrackID
			}
		} else {
			loose = append(loose, d)
		}
	}
	sort.SliceStable(loose, func(i, j int) bool { return loose[i].Frame < loose[j].Frame })
	type open struct {
		id    int
		last  infer.Detection
		class string
	}
	var active []*open
	next := maxID + 1
	for _, d := range loose {
		var best *open
		bestIoU := p.LinkIoU
		for _, o := range active {
			gap := d.Frame - o.last.Frame
			if gap <= 0 || gap > p.LinkMaxGapF || o.class != d.Class+d.Type {
				continue
			}
			if iou := RectFrom(d.BBox).IoU(RectFrom(o.last.BBox)); iou >= bestIoU {
				best, bestIoU = o, iou
			}
		}
		if best == nil {
			best = &open{id: next, class: d.Class + d.Type}
			next++
			active = append(active, best)
		}
		best.last = d
		tracks[best.id] = append(tracks[best.id], d)
	}
	return tracks
}

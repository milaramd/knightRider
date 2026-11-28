package intake

import (
	"context"
	"math"
	"sort"

	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/schema"
)

// CropEmbedder embeds evidence crops (DINOv2 in the worker). Returned vectors
// align with the input paths; a nil vector means "could not embed".
type CropEmbedder func(ctx context.Context, paths []string) ([][]float32, error)

// WorkerEmbedder adapts the worker's /embed endpoint.
func WorkerEmbedder(c *infer.Client) CropEmbedder {
	return func(ctx context.Context, paths []string) ([][]float32, error) {
		imgs := make([]media.Image, len(paths))
		for i, p := range paths {
			imgs[i] = media.Image{Path: p}
		}
		r, err := c.Embed(ctx, imgs)
		if err != nil {
			return nil, err
		}
		return r.Vectors, nil
	}
}

// EmbeddingComparer matches check-out damages to check-in damages by
// (part, side) + type + crop-embedding similarity. Without an embedder it
// degrades to part/side/type matching.
type EmbeddingComparer struct {
	Embed    CropEmbedder
	MinScore float64 // default 0.6
}

func NewEmbeddingComparer(e CropEmbedder) Comparer { return &EmbeddingComparer{Embed: e} }

func (c *EmbeddingComparer) embedAll(ctx context.Context, ds []schema.Damage) [][]float32 {
	out := make([][]float32, len(ds))
	if c.Embed == nil {
		return out
	}
	var paths []string
	var idx []int
	for i, d := range ds {
		if d.Evidence != nil && d.Evidence.CropPath != "" {
			paths = append(paths, d.Evidence.CropPath)
			idx = append(idx, i)
		}
	}
	if len(paths) == 0 {
		return out
	}
	vs, err := c.Embed(ctx, paths)
	if err != nil || len(vs) != len(paths) {
		return out // degrade silently to geometry-only matching
	}
	for k, i := range idx {
		out[i] = vs[k]
	}
	return out
}

// PairScore is the match score between a check-in and a check-out damage
// (0 = incompatible). Exported for tests and for the review UI tooltip.
func PairScore(a, b schema.Damage, cos float64, haveEmb bool) float64 {
	sameSide := a.Side == b.Side
	switch {
	case a.Part == b.Part && sameSide:
	case adjacent[[2]string{a.Part, b.Part}] && sameSide:
	default:
		return 0
	}
	s := 0.45
	if a.Part == b.Part {
		s += 0.1
	}
	if a.Type == b.Type {
		s += 0.1
	}
	if haveEmb {
		s += 0.35 * math.Max(0, cos)
	} else {
		s += 0.15 // no visual evidence either way
	}
	return math.Round(s*1000) / 1000
}

func (c *EmbeddingComparer) Compare(ctx context.Context, in, out *schema.Intake) (*schema.Compare, error) {
	res := &schema.Compare{Schema: schema.CompareV1, OK: true, Checkin: in.Element, Checkout: out.Element,
		New: []schema.CompareItem{}, Existing: []schema.CompareItem{}, NotSeen: []schema.CompareItem{}}
	live := func(ds []schema.Damage) []schema.Damage {
		var r []schema.Damage
		for _, d := range ds {
			if d.Status != schema.Rejected {
				r = append(r, d)
			}
		}
		return r
	}
	a, b := live(in.Damages), live(out.Damages)
	ea, eb := c.embedAll(ctx, a), c.embedAll(ctx, b)
	minScore := c.MinScore
	if minScore == 0 {
		minScore = 0.6
	}
	type pair struct {
		i, j int
		s    float64
	}
	var pairs []pair
	for i := range a {
		for j := range b {
			have := ea[i] != nil && eb[j] != nil
			if s := PairScore(a[i], b[j], Cosine(ea[i], eb[j]), have); s >= minScore {
				pairs = append(pairs, pair{i, j, s})
			}
		}
	}
	sort.Slice(pairs, func(x, y int) bool {
		if pairs[x].s != pairs[y].s {
			return pairs[x].s > pairs[y].s
		}
		if pairs[x].i != pairs[y].i {
			return pairs[x].i < pairs[y].i
		}
		return pairs[x].j < pairs[y].j
	})
	usedA, usedB := map[int]bool{}, map[int]bool{}
	frame := func(d schema.Damage) *string {
		if d.Evidence == nil || d.Evidence.CropPath == "" {
			return nil
		}
		return schema.Ptr(d.Evidence.CropPath)
	}
	for _, p := range pairs {
		if usedA[p.i] || usedB[p.j] {
			continue
		}
		usedA[p.i], usedB[p.j] = true, true
		da, db := a[p.i], b[p.j]
		res.Existing = append(res.Existing, schema.CompareItem{
			CheckinN: schema.Ptr(da.N), CheckoutN: schema.Ptr(db.N), Part: db.Part, Side: db.Side, Type: db.Type,
			MatchScore: schema.Ptr(p.s), CheckinFrame: frame(da), CheckoutFrame: frame(db), Status: schema.Pending,
		})
	}
	for j, db := range b {
		if !usedB[j] {
			res.New = append(res.New, schema.CompareItem{CheckoutN: schema.Ptr(db.N), Part: db.Part, Side: db.Side,
				Type: db.Type, CheckoutFrame: frame(db), Status: schema.Pending})
		}
	}
	for i, da := range a {
		if !usedA[i] {
			res.NotSeen = append(res.NotSeen, schema.CompareItem{CheckinN: schema.Ptr(da.N), Part: da.Part, Side: da.Side,
				Type: da.Type, CheckinFrame: frame(da), Status: schema.Pending})
		}
	}
	return res, nil
}

package intake

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

// ---------- proposal dedup ----------

// DedupProposals merges machine proposals that describe the same thing:
// same part and side, time intervals closer than gapS. The kept item takes
// the max confidence and the union of the time ranges. Pure function.
func DedupProposals(in []schema.Damage, gapS float64) []schema.Damage {
	ds := append([]schema.Damage(nil), in...)
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].TStartS < ds[j].TStartS })
	var out []schema.Damage
	for _, d := range ds {
		merged := false
		for k := range out {
			o := &out[k]
			if o.Part == d.Part && o.Side == d.Side && d.TStartS <= o.TEndS+gapS && d.TEndS >= o.TStartS-gapS {
				if d.Confidence > o.Confidence {
					o.Confidence, o.Type, o.Evidence = d.Confidence, d.Type, d.Evidence
				}
				o.TStartS = minf(o.TStartS, d.TStartS)
				o.TEndS = maxf(o.TEndS, d.TEndS)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, d)
		}
	}
	return out
}

// ---------- review state machine ----------

var ErrNoDamage = errors.New("no such damage")

func find(in *schema.Intake, n int) (*schema.Damage, error) {
	for i := range in.Damages {
		if in.Damages[i].N == n {
			return &in.Damages[i], nil
		}
	}
	return nil, fmt.Errorf("%w: #%d", ErrNoDamage, n)
}

// SetStatus applies a receptionist decision. CONFIRMED is only ever set here
// (a human action), never by an analyzer.
func SetStatus(in *schema.Intake, n int, st schema.DamageStatus) error {
	d, err := find(in, n)
	if err != nil {
		return err
	}
	switch st {
	case schema.Pending, schema.Confirmed, schema.Rejected:
		d.Status = st
		return nil
	}
	return fmt.Errorf("bad status %q", st)
}

// Merge puts damage src into the same incident group as dst ("los puntos 1
// a 3 corresponden a un mismo golpe"). Items are not deleted: the sheet lists
// each point and the summary names the group.
func Merge(in *schema.Intake, src, dst int) error {
	if src == dst {
		return errors.New("merge into itself")
	}
	s, err := find(in, src)
	if err != nil {
		return err
	}
	d, err := find(in, dst)
	if err != nil {
		return err
	}
	if d.GroupID == nil {
		if s.GroupID != nil {
			d.GroupID = s.GroupID
		} else {
			d.GroupID = schema.Ptr(nextGroupID(in))
		}
	}
	old := s.GroupID
	for i := range in.Damages { // pull src's whole group along
		x := &in.Damages[i]
		if x.N == s.N || (old != nil && x.GroupID != nil && *x.GroupID == *old) {
			x.GroupID = schema.Ptr(*d.GroupID)
		}
	}
	return nil
}

// Unmerge removes a damage from its group (a group of one is dissolved).
func Unmerge(in *schema.Intake, n int) error {
	d, err := find(in, n)
	if err != nil {
		return err
	}
	if d.GroupID == nil {
		return nil
	}
	g := *d.GroupID
	d.GroupID = nil
	var left []*schema.Damage
	for i := range in.Damages {
		if x := &in.Damages[i]; x.GroupID != nil && *x.GroupID == g {
			left = append(left, x)
		}
	}
	if len(left) == 1 {
		left[0].GroupID = nil
	}
	return nil
}

func nextGroupID(in *schema.Intake) string {
	used := map[string]bool{}
	for _, d := range in.Damages {
		if d.GroupID != nil {
			used[*d.GroupID] = true
		}
	}
	for k := 1; ; k++ {
		if g := fmt.Sprintf("G%d", k); !used[g] {
			return g
		}
	}
}

// Renumber orders the sheet like RODI's: incident groups first (in time
// order of their first item), then single items in time order; REJECTED
// items go last. N is 1-based and stable for the printed sheet.
func Renumber(in *schema.Intake) {
	first := map[string]float64{}
	for _, d := range in.Damages {
		if d.GroupID != nil {
			if t, ok := first[*d.GroupID]; !ok || d.TStartS < t {
				first[*d.GroupID] = d.TStartS
			}
		}
	}
	// key: (rejected, anchor time, singles after groups on ties, group id, own time)
	type k struct {
		rej    int
		anchor float64
		single int
		group  string
		t      float64
	}
	key := func(d schema.Damage) k {
		r := 0
		if d.Status == schema.Rejected {
			r = 1
		}
		if d.GroupID != nil {
			return k{r, first[*d.GroupID], 0, *d.GroupID, d.TStartS}
		}
		return k{r, d.TStartS, 1, "", d.TStartS}
	}
	sort.SliceStable(in.Damages, func(i, j int) bool {
		a, b := key(in.Damages[i]), key(in.Damages[j])
		switch {
		case a.rej != b.rej:
			return a.rej < b.rej
		case a.anchor != b.anchor:
			return a.anchor < b.anchor
		case a.single != b.single:
			return a.single < b.single
		case a.group != b.group:
			return a.group < b.group
		}
		return a.t < b.t
	})
	for i := range in.Damages {
		in.Damages[i].N = i + 1
	}
}

// ---------- manual add (tap on keyframe or diagram) ----------

// ManualDamage builds a receptionist-added damage. Status starts PENDING
// ("Pendiente de verificar"); the receptionist confirms with one more tap.
// tapX/tapY are the tap position on the keyframe ([0,1]); they become the
// evidence bbox so the sheet can circle the spot.
func ManualDamage(z *schema.ZoneCatalog, tz TapZone, typ schema.DamageType, t float64, kf *schema.Keyframe, tapX, tapY float64) (schema.Damage, error) {
	if _, ok := z.Part(tz.Part); !ok {
		return schema.Damage{}, fmt.Errorf("unknown part %q", tz.Part)
	}
	if _, ok := z.DamageTypes[string(typ)]; !ok {
		return schema.Damage{}, fmt.Errorf("unknown type %q", typ)
	}
	d := schema.Damage{Part: tz.Part, Side: tz.Side, Type: typ, Status: schema.Pending, Source: "MANUAL",
		Confidence: 1, TStartS: t, TEndS: t}
	if tz.Position != "" {
		d.Position = schema.Ptr(tz.Position)
	}
	FillDerived(z, &d)
	if kf != nil {
		d.Evidence = &schema.Evidence{FrameTS: kf.T, OverviewPath: kf.Path,
			BBox: []float64{clamp(tapX-0.08, 0, 0.84), clamp(tapY-0.05, 0, 0.9), 0.16, 0.1}}
	}
	return d, nil
}

// FillDerived sets zone_label_es, description (if empty) and the diagram point.
func FillDerived(z *schema.ZoneCatalog, d *schema.Damage) {
	pos := ""
	if d.Position != nil {
		pos = *d.Position
	}
	if l, err := z.Label(d.Part, d.Side, pos); err == nil {
		d.ZoneLabelES = l
	}
	if d.DescriptionES == "" {
		d.DescriptionES = z.DamageTypes[string(d.Type)]
	}
	if a, ok := z.Anchor(d.Part, d.Side); ok {
		d.Diagram = &a
	}
}

// ---------- coverage and summary ----------

var groupOfPart = map[string]string{
	"BUMPER_FRONT": "front", "HEADLIGHT": "front", "BONNET": "front", "WINDSHIELD": "front",
	"REAR_WINDOW": "rear", "TAILGATE": "rear", "TAILLIGHT": "rear", "BUMPER_REAR": "rear",
	"FENDER_FRONT": "flank", "WHEEL_FRONT": "flank", "RIM_FRONT": "flank", "MIRROR": "flank",
	"DOOR_FRONT": "flank", "SIDE_WINDOW": "flank", "SILL": "flank", "DOOR_REAR": "flank",
	"QUARTER_REAR": "flank", "FUEL_FLAP": "flank", "WHEEL_REAR": "flank", "RIM_REAR": "flank",
	"ROOF_EDGE": "flank",
}

// coveredGroups returns which of front/rear/LEFT/RIGHT the walk saw for at
// least minS seconds (corners count half for each neighbour).
func coveredGroups(w schema.Walk, minS float64) map[string]bool {
	secs := map[string]float64{}
	for _, s := range w.Sectors {
		d := s.TEnd - s.TStart
		v, ok := ParseView(s.View)
		if !ok {
			continue
		}
		switch v {
		case Front:
			secs["front"] += d
		case Rear:
			secs["rear"] += d
		case LeftV:
			secs["LEFT"] += d
		case RightV:
			secs["RIGHT"] += d
		case FrontLeft:
			secs["front"] += d / 2
			secs["LEFT"] += d / 2
		case FrontRight:
			secs["front"] += d / 2
			secs["RIGHT"] += d / 2
		case RearLeft:
			secs["rear"] += d / 2
			secs["LEFT"] += d / 2
		case RearRight:
			secs["rear"] += d / 2
			secs["RIGHT"] += d / 2
		}
	}
	out := map[string]bool{}
	for k, v := range secs {
		out[k] = v >= minS
	}
	return out
}

// Finalize renumbers, computes no_damage_parts from coverage (only parts in
// areas the video actually showed, and with no non-rejected damage) and
// writes the RODI-style summary. Call it after the review, not before: with
// no review, "sin daños" would be a claim nobody checked.
func Finalize(z *schema.ZoneCatalog, in *schema.Intake) {
	Renumber(in)
	for i := range in.Damages {
		FillDerived(z, &in.Damages[i])
	}
	cov := coveredGroups(in.Walk, 1.5)
	damaged := map[string]bool{} // part|side
	for _, d := range in.Damages {
		if d.Status != schema.Rejected {
			damaged[d.Part+"|"+string(d.Side)] = true
			damaged[d.Part] = true
		}
	}
	in.NoDamageParts = []string{}
	for _, p := range z.Parts {
		g, ok := groupOfPart[p.Part]
		if !ok || damaged[p.Part] {
			continue
		}
		seen := false
		switch g {
		case "front", "rear":
			seen = cov[g]
		case "flank":
			seen = cov["LEFT"] && cov["RIGHT"]
		}
		if seen {
			in.NoDamageParts = append(in.NoDamageParts, p.Part)
		}
	}
	in.SummaryES = Summary(z, in)
	if !in.OK && in.Error != "" {
		// A failed walkaround saw nothing: never claim "no damage" for it.
		// (NewIntake starts with ok=false, so the error is what marks a failure.)
		in.SummaryES = FailedSummary(in.Error)
	}
	var missing []string
	for _, g := range []struct{ k, es string }{{"front", "frontal"}, {"LEFT", "lateral izquierdo"}, {"rear", "trasera"}, {"RIGHT", "lateral derecho"}} {
		if !cov[g.k] {
			missing = append(missing, g.es)
		}
	}
	if len(missing) > 0 {
		in.Notes = appendUnique(in.Notes, "Zonas no cubiertas por el vídeo: "+joinES(missing)+".")
	}
}

// FailedSummary is the "Resumen" of an intake whose analysis failed (ok=false).
func FailedSummary(reason string) string {
	if reason = strings.TrimSpace(reason); reason == "" {
		return "No se ha podido analizar la vuelta 360°. Hay que repetir la grabación."
	}
	return "No se ha podido analizar la vuelta 360°: " + strings.TrimSuffix(reason, ".") + ". Hay que repetir la grabación."
}

// Summary writes the "Resumen" paragraph in RODI's wording.
func Summary(z *schema.ZoneCatalog, in *schema.Intake) string {
	var live []schema.Damage
	pending := 0
	for _, d := range in.Damages {
		if d.Status == schema.Rejected {
			continue
		}
		live = append(live, d)
		if d.Status == schema.Pending {
			pending++
		}
	}
	if len(live) == 0 {
		return "No se han detectado desperfectos en el exterior del vehículo."
	}
	var b strings.Builder
	if len(live) == 1 {
		b.WriteString("Se ha detectado 1 desperfecto en el exterior del vehículo.")
	} else {
		fmt.Fprintf(&b, "Se han detectado %d desperfectos en el exterior del vehículo.", len(live))
	}
	groups := map[string][]schema.Damage{}
	var order []string
	for _, d := range live {
		if d.GroupID == nil {
			continue
		}
		if _, ok := groups[*d.GroupID]; !ok {
			order = append(order, *d.GroupID)
		}
		groups[*d.GroupID] = append(groups[*d.GroupID], d)
	}
	for _, g := range order {
		ds := groups[g]
		if len(ds) < 2 {
			continue
		}
		fmt.Fprintf(&b, " Los puntos %s corresponden a un mismo golpe en %s.", pointsES(ds), areaES(ds))
	}
	if pending > 0 {
		b.WriteString(" Los puntos marcados como pendiente de verificar se revisarán junto al cliente antes de firmar.")
	}
	return b.String()
}

func pointsES(ds []schema.Damage) string {
	ns := make([]int, len(ds))
	for i, d := range ds {
		ns[i] = d.N
	}
	sort.Ints(ns)
	contiguous := ns[len(ns)-1]-ns[0] == len(ns)-1
	if contiguous && len(ns) > 2 {
		return fmt.Sprintf("%d a %d", ns[0], ns[len(ns)-1])
	}
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	return joinES(s)
}

func areaES(ds []schema.Damage) string {
	g := map[string]int{}
	side := map[schema.Side]int{}
	for _, d := range ds {
		g[groupOfPart[d.Part]]++
		side[d.Side]++
	}
	zone := "la zona lateral"
	switch {
	case g["rear"] > 0 && g["front"] == 0:
		zone = "la zona trasera"
	case g["front"] > 0 && g["rear"] == 0:
		zone = "la zona delantera"
	}
	switch {
	case side[schema.Right] > 0 && side[schema.Left] == 0:
		zone += " derecha"
	case side[schema.Left] > 0 && side[schema.Right] == 0:
		zone += " izquierda"
	}
	return zone
}

func joinES(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " y " + xs[len(xs)-1]
}

func appendUnique(xs []string, s string) []string {
	for _, x := range xs {
		if x == s {
			return xs
		}
	}
	return append(xs, s)
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

package intake

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func dmg(n int, part string, side schema.Side, t float64, st schema.DamageStatus) schema.Damage {
	return schema.Damage{N: n, Part: part, Side: side, Type: schema.Dent, Status: st, Source: "MANUAL", TStartS: t, TEndS: t + 1}
}

// elisenda-like intake: one rear-right incident split in 3 points + 2 singles.
func sampleIntake() *schema.Intake {
	in := schema.NewIntake("elisenda", "elisenda.mp4")
	in.Walk.Sectors = []schema.Sector{{View: "FRONT_LEFT", TStart: 0, TEnd: 4}, {View: "LEFT", TStart: 4, TEnd: 16},
		{View: "REAR", TStart: 16, TEnd: 24}, {View: "RIGHT", TStart: 24, TEnd: 35}, {View: "FRONT", TStart: 35, TEnd: 42}}
	in.Damages = []schema.Damage{
		dmg(1, "TAILGATE", schema.Center, 21, schema.Pending),
		dmg(2, "BUMPER_REAR", schema.Right, 22, schema.Confirmed),
		dmg(3, "BUMPER_REAR", schema.Right, 23, schema.Confirmed),
		dmg(4, "QUARTER_REAR", schema.Right, 25, schema.Confirmed),
		dmg(5, "RIM_FRONT", schema.Right, 44, schema.Pending),
		dmg(6, "DOOR_FRONT", schema.Left, 8, schema.Pending),
	}
	return in
}

func TestMergeRenumberSummary(t *testing.T) {
	z, _ := schema.Zones()
	in := sampleIntake()
	if err := SetStatus(in, 6, schema.Rejected); err != nil {
		t.Fatal(err)
	}
	for _, src := range []int{3, 4} {
		if err := Merge(in, src, 2); err != nil {
			t.Fatal(err)
		}
	}
	Finalize(z, in)
	got := []string{}
	for _, d := range in.Damages {
		got = append(got, d.Part)
	}
	want := "TAILGATE BUMPER_REAR BUMPER_REAR QUARTER_REAR RIM_FRONT DOOR_FRONT" // time order, group kept together
	if strings.Join(got, " ") != want {
		t.Fatalf("order %v, want %s", got, want)
	}
	if in.Damages[5].Status != schema.Rejected || in.Damages[5].N != 6 {
		t.Errorf("rejected item must go last")
	}
	for _, s := range []string{"Se han detectado 5 desperfectos", "Los puntos 2 a 4 corresponden a un mismo golpe en la zona trasera derecha", "pendiente de verificar"} {
		if !strings.Contains(in.SummaryES, s) {
			t.Errorf("summary %q lacks %q", in.SummaryES, s)
		}
	}
	if in.Damages[1].ZoneLabelES != "Paragolpes trasero derecha" || in.Damages[1].Diagram == nil {
		t.Errorf("derived fields: %+v", in.Damages[1])
	}
	// The rejected left door does not count: the left flank is "sin daños".
	if !strings.Contains(noDamageES(z, in), "lateral izquierdo") {
		t.Errorf("no-damage text: %s", noDamageES(z, in))
	}
	if err := Unmerge(in, 3); err != nil {
		t.Fatal(err)
	}
	if in.Damages[2].GroupID != nil || in.Damages[1].GroupID == nil {
		t.Errorf("unmerge: %+v", in.Damages[:3])
	}
}

func TestSetStatusAndMergeErrors(t *testing.T) {
	in := sampleIntake()
	if err := SetStatus(in, 99, schema.Confirmed); err == nil {
		t.Error("want error for unknown damage")
	}
	if err := SetStatus(in, 1, "DONE"); err == nil {
		t.Error("want error for bad status")
	}
	if err := Merge(in, 1, 1); err == nil {
		t.Error("want error for self-merge")
	}
}

func TestDedupProposals(t *testing.T) {
	ps := []schema.Damage{
		{Part: "BUMPER_REAR", Side: schema.Right, TStartS: 22, TEndS: 23, Confidence: 0.3},
		{Part: "BUMPER_REAR", Side: schema.Right, TStartS: 24, TEndS: 25, Confidence: 0.6, Type: schema.Crack},
		{Part: "BUMPER_REAR", Side: schema.Left, TStartS: 24, TEndS: 25, Confidence: 0.6},
		{Part: "BUMPER_REAR", Side: schema.Right, TStartS: 40, TEndS: 41, Confidence: 0.5},
	}
	out := DedupProposals(ps, 3)
	if len(out) != 3 {
		t.Fatalf("got %d, want 3: %+v", len(out), out)
	}
	if out[0].TStartS != 22 || out[0].TEndS != 25 || out[0].Confidence != 0.6 || out[0].Type != schema.Crack {
		t.Errorf("merged item %+v", out[0])
	}
}

func TestManualDamage(t *testing.T) {
	z, _ := schema.Zones()
	kf := &schema.Keyframe{T: 25.2, View: "REAR_RIGHT", Path: "e_frames/f_025200.jpg"}
	d, err := ManualDamage(z, ZoneFromTap(RearRight, 0.2, 0.8), schema.Dent, 25.2, kf, 0.2, 0.8)
	if err != nil {
		t.Fatal(err)
	}
	if d.Part != "BUMPER_REAR" || d.Side != schema.Right || d.Status != schema.Pending || d.Source != "MANUAL" {
		t.Errorf("%+v", d)
	}
	if d.ZoneLabelES != "Paragolpes trasero, esquina derecha" || d.Evidence == nil || len(d.Evidence.BBox) != 4 {
		t.Errorf("label/evidence: %q %+v", d.ZoneLabelES, d.Evidence)
	}
	if _, err := ManualDamage(z, TapZone{Part: "NOPE"}, schema.Dent, 0, nil, 0, 0); err == nil {
		t.Error("want error on unknown part")
	}
}

func TestEvaluateRule(t *testing.T) {
	gt, err := LoadGT(filepath.Join("../../testdata/l5", "elisenda.gt.json"))
	if err != nil {
		t.Fatal(err)
	}
	in := schema.NewIntake("elisenda", "elisenda.mp4")
	in.Damages = []schema.Damage{
		dmg(1, "BUMPER_REAR", schema.Right, 24, schema.Pending),  // can match 3 GT items (#1,#2 and #4 via alt part), counts once (one-to-one)
		dmg(2, "RIM_FRONT", schema.Left, 46, schema.Pending),     // wrong side
		dmg(3, "BONNET", schema.Center, 38, schema.Pending),      // FP
		dmg(4, "TAILGATE", schema.Center, 21.5, schema.Rejected), // ignored
	}
	m, err := Evaluate(gt, in)
	if err != nil {
		t.Fatal(err)
	}
	if m.GTItems != 6 || m.Predicted != 3 || m.Matched != 1 || m.Duplicates != 0 || m.Precision != 0.333 {
		t.Errorf("%+v", m)
	}
	if m.PartTimeMatched != 5 || m.SideCorrect != 3 { // GT #3 is BUMPER_REAR/CENTER: part+time hit, side miss
		t.Errorf("side accounting %+v", m)
	}
	if m.RecallConfirmed != 0.333 { // GT CONFIRMED = #1,#2,#4 (txt numbering); one prediction covers one item
		t.Errorf("recall confirmed %v", m.RecallConfirmed)
	}
}

func TestCompare(t *testing.T) {
	z, _ := schema.Zones()
	ci := sampleIntake()
	co := sampleIntake()
	co.Element = "elisenda-out"
	co.Damages = append(co.Damages[:1], co.Damages[2:]...) // #2 not seen at check-out
	co.Damages = append(co.Damages, dmg(7, "MIRROR", schema.Left, 10, schema.Pending))
	for _, in := range []*schema.Intake{ci, co} {
		for i := range in.Damages {
			FillDerived(z, &in.Damages[i])
		}
	}
	c, err := NewComparer().Compare(context.Background(), ci, co)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.New) != 1 || c.New[0].Part != "MIRROR" || c.New[0].Status != schema.Pending {
		t.Errorf("new %+v", c.New)
	}
	if len(c.Existing) != 5 || len(c.NotSeen) != 1 {
		t.Errorf("existing %d not_seen %d", len(c.Existing), len(c.NotSeen))
	}
}

func TestSheetHTML(t *testing.T) {
	z, _ := schema.Zones()
	in := sampleIntake()
	in.Vehicle.Plate = schema.Ptr("6494 MGP")
	_ = Merge(in, 3, 2)
	in.Damages[1].Evidence = &schema.Evidence{FrameTS: 22, OverviewPath: "e_frames/f_022000.jpg", BBox: []float64{0.6, 0.6, 0.1, 0.1}}
	Finalize(z, in)
	var b bytes.Buffer
	if err := NewSheet(".").HTML(context.Background(), &b, in); err != nil {
		t.Fatal(err)
	}
	h := b.String()
	for _, s := range []string{"Informe de estado del vehículo", "6494 MGP", "Pendiente de verificar", "Confirmado",
		"Detalle de los desperfectos", "Conformidad del cliente", "Sin daños apreciables en:", "IZQ = lado conductor",
		"e_frames/f_022000.jpg", "Página 4"} {
		if !strings.Contains(h, s) {
			t.Errorf("sheet lacks %q", s)
		}
	}
	if err := (&Sheet{}).PDF(context.Background(), &b, in); err == nil {
		t.Error("PDF without Gotenberg must fail loudly")
	}
}

// A failed intake (ok=false) must keep its failure reason as the summary,
// also when the sheet finalizes it again.
func TestFinalizeFailedIntakeSummary(t *testing.T) {
	z, _ := schema.Zones()
	in := schema.NewIntake("short", "short.mp4")
	in.OK = false
	in.Error = "Vídeo demasiado corto (6 s)"
	for i := 0; i < 2; i++ {
		Finalize(z, in)
		if !strings.Contains(in.SummaryES, "Vídeo demasiado corto (6 s)") || strings.Contains(in.SummaryES, "desperfectos") {
			t.Fatalf("pass %d: summary %q", i+1, in.SummaryES)
		}
		if len(in.NoDamageParts) != 0 {
			t.Fatalf("pass %d: no_damage_parts %v on a failed intake", i+1, in.NoDamageParts)
		}
	}
}

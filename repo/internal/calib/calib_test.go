package calib

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/grade"
	"github.com/marcel/rodi-vision/internal/l2eval"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/tread"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	s.now = func() time.Time { n++; return time.Date(2026, 11, 29, 10, 0, n, 0, time.UTC) }
	return s
}

func ptr(v float64) *float64 { return &v }

func jpeg(tag string) io.Reader { return strings.NewReader("\xff\xd8 fake jpeg " + tag) }

func mustL3(t *testing.T, s *Store, p L3Photo, name string) {
	t.Helper()
	if _, err := s.SaveL3Photo(p, name, jpeg(p.Tyre+p.Zone)); err != nil {
		t.Fatal(err)
	}
}

// unzip extracts an archive into a fresh directory, as a person would after downloading it.
func unzip(t *testing.T, b []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, f := range zr.File {
		if strings.Contains(f.Name, "..") || strings.HasPrefix(f.Name, "/") {
			t.Fatalf("unsafe path %q", f.Name)
		}
		p := filepath.Join(dir, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestL3ZipReadByBenchLoaders(t *testing.T) {
	s := newStore(t)
	// t01: stick pass 1 by "Anna Pérez" (3 zones, gauge each), a retake of CENTER, and a card
	// pass by marcel that re-reads the gauge on INNER only. t02: one zone without a reading.
	for _, z := range Zones {
		mustL3(t, s, L3Photo{Tyre: "t01", Method: "stick", Operator: "Anna Pérez", Pass: 1, Zone: z, GaugeMM: ptr(4.1), Size: "205/55 R16"}, "x.jpg")
	}
	mustL3(t, s, L3Photo{Tyre: "t01", Method: "stick", Operator: "Anna Pérez", Pass: 1, Zone: "center", GaugeMM: ptr(4.3), Retake: true}, "retake.png")
	mustL3(t, s, L3Photo{Tyre: "t01", Method: "card", Operator: "marcel", Pass: 1, Zone: "INNER", GaugeMM: ptr(4.2)}, "a.jpg")
	mustL3(t, s, L3Photo{Tyre: "t01", Method: "card", Operator: "marcel", Pass: 2, Zone: "INNER"}, "b.jpg")
	mustL3(t, s, L3Photo{Tyre: "t02", Method: "coin", Operator: "marcel", Pass: 1, Zone: "OUTER"}, "c.jpg")
	if _, err := s.SaveL3Timing(L3Timing{Tyre: "t01", Method: "stick", Operator: "Anna Pérez", Pass: 1, Seconds: 41.26, Retakes: 1}); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := s.WriteL3Zip(&buf); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(unzip(t, buf.Bytes()), L3Root)

	// labels.csv, through the same parser rodi-l3-calib uses.
	f, err := os.Open(filepath.Join(data, "labels.csv"))
	if err != nil {
		t.Fatal(err)
	}
	labels, err := tread.ParseLabels(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]tread.Label{}
	for _, l := range labels {
		got[l.Tyre+"|"+string(l.Zone)] = l
	}
	if len(labels) != 3 { // t02 has no gauge reading: no row (ParseLabels rejects empty rows)
		t.Fatalf("labels: %+v", labels)
	}
	in := got["t01|"+string(schema.ZoneInner)]
	if len(in.Readings) != 2 || math.Abs(in.GaugeMM-4.15) > 1e-9 || in.Size != "205/55 R16" {
		t.Errorf("INNER label %+v", in)
	}
	if c := got["t01|"+string(schema.ZoneCenter)]; len(c.Readings) != 1 || c.GaugeMM != 4.3 {
		t.Errorf("CENTER label (retake must replace the reading) %+v", c)
	}

	// timing.csv, through the same parser.
	f, err = os.Open(filepath.Join(data, "timing.csv"))
	if err != nil {
		t.Fatal(err)
	}
	tm, err := tread.ParseTiming(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if st := tm[tread.MethodStick]; st.N != 1 || math.Abs(st.Seconds-41.3) > 1e-9 || st.Retakes != 1 {
		t.Errorf("timing %+v", tm)
	}

	// Photo folders, through the walker rodi-l3-calib sends to the worker.
	ss, err := tread.BenchSessions(data)
	if err != nil {
		t.Fatal(err)
	}
	type key struct{ tyre, method, op string }
	want := map[key][]string{
		{"t01", "card", "marcel"}:      {"p1_inner.jpg", "p2_inner.jpg"},
		{"t01", "stick", "anna_perez"}: {"p1_center.png", "p1_inner.jpg", "p1_outer.jpg"},
		{"t02", "coin", "marcel"}:      {"p1_outer.jpg"},
	}
	if len(ss) != len(want) {
		t.Fatalf("sessions %+v", ss)
	}
	for _, se := range ss {
		w := want[key{se.Tyre, se.Method, se.Operator}]
		var names []string
		for _, im := range se.Images {
			names = append(names, im.Name)
			if im.ZoneHint == "" || string(tread.ZoneFromFilename(im.Name)) != im.ZoneHint {
				t.Errorf("%s: zone hint %q", im.Name, im.ZoneHint)
			}
		}
		if strings.Join(names, ",") != strings.Join(w, ",") {
			t.Errorf("%s/%s/%s: images %v, want %v", se.Tyre, se.Method, se.Operator, names, w)
		}
	}

	sum, err := s.L3Summary()
	if err != nil {
		t.Fatal(err)
	}
	if sum.Photos != 6 || len(sum.Tyres) != 2 || sum.Labelled != 3 || sum.Timed != 1 {
		t.Errorf("summary %+v", sum)
	}
	for _, m := range sum.Methods {
		if m.Method == "stick" && (m.TyresComplete != 1 || m.Zones["CENTER"] != 1) {
			t.Errorf("stick stats %+v", m)
		}
		if m.Method == "card" && (m.Tyres != 1 || m.TyresComplete != 0) {
			t.Errorf("card stats %+v", m)
		}
	}
}

func TestL3EmptyZipHasLabelsHeader(t *testing.T) {
	s := newStore(t)
	var buf bytes.Buffer
	if err := s.WriteL3Zip(&buf); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(unzip(t, buf.Bytes()), L3Root, "labels.csv"))
	if err != nil || !strings.HasPrefix(string(b), "tyre_id,zone,gauge1_mm") {
		t.Fatalf("labels %q %v", b, err)
	}
}

func TestL3Validation(t *testing.T) {
	s := newStore(t)
	bad := []L3Photo{
		{Tyre: "../x", Method: "stick", Operator: "a", Pass: 1, Zone: "INNER"},
		{Tyre: "t01", Method: "laser", Operator: "a", Pass: 1, Zone: "INNER"},
		{Tyre: "t01", Method: "stick", Operator: "  ", Pass: 1, Zone: "INNER"},
		{Tyre: "t01", Method: "stick", Operator: "a", Pass: 0, Zone: "INNER"},
		{Tyre: "t01", Method: "stick", Operator: "a", Pass: 1, Zone: "side"},
		{Tyre: "t01", Method: "stick", Operator: "a", Pass: 1, Zone: "INNER", GaugeMM: ptr(45)},
	}
	for _, p := range bad {
		if _, err := s.SaveL3Photo(p, "x.jpg", jpeg("")); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: err %v", p, err)
		}
	}
}

func TestL2ZipReadByBenchLoaders(t *testing.T) {
	s := newStore(t)
	up := func(shot string) L2Upload { return L2Upload{Shot: shot, Name: "IMG_1.JPG", R: jpeg(shot)} }
	if _, err := s.SaveL2(L2Sidewall{Element: "s01", Size: "205/55 r16", LoadSpeed: "91v", DOT: "3423"}, []L2Upload{up("size"), up("dot")}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveL2(L2Sidewall{Element: "s02", Size: "195/65 R15", LoadSpeed: "?", DOT: "-", Notes: "DOT, not in frame"}, []L2Upload{up("size")}, false); err != nil {
		t.Fatal(err)
	}
	// Re-saving s01 replaces its photos and label (explicit replace).
	if _, err := s.SaveL2(L2Sidewall{Element: "s01", Size: "205/55 R16", LoadSpeed: "94V", DOT: "3423"}, []L2Upload{up("whole")}, true); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := s.WriteL2Zip(&buf); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(unzip(t, buf.Bytes()), L2Root)
	labels, err := l2eval.ReadLabels(filepath.Join(in, "labels.csv"))
	if err != nil {
		t.Fatal(err)
	}
	els, err := grade.DiscoverImages(in, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(els) != 2 || len(labels) != 2 {
		t.Fatalf("elements %+v labels %+v", els, labels)
	}
	for _, e := range els {
		if _, ok := labels[e.ID]; !ok {
			t.Errorf("element %s has no label (rodi-l2bench would skip it)", e.ID)
		}
	}
	if len(els[0].Images) != 1 || els[0].Images[0].Name != "s01-1-whole.jpg" {
		t.Errorf("s01 images %+v", els[0].Images)
	}
	if l := labels["s01"]; l.Want["load_speed"] != "94V" || l.Want["size"] != "205/55 R16" {
		t.Errorf("s01 label %+v", l)
	}
	if l := labels["s02"]; l.Want["dot"] != "-" || l.Want["load_speed"] != "?" || l.Notes != "DOT, not in frame" {
		t.Errorf("s02 label %+v", l)
	}
	sum, err := s.L2Summary()
	if err != nil || sum.Elements != 2 || sum.Photos != 2 {
		t.Errorf("summary %+v %v", sum, err)
	}
}

// Two phones both on s01: the second save must not delete the first one's photos.
func TestL2SaveOntoExistingNeedsReplace(t *testing.T) {
	s := newStore(t)
	up := func(shot string) L2Upload { return L2Upload{Shot: shot, Name: "a.jpg", R: jpeg(shot)} }
	if _, err := s.SaveL2(L2Sidewall{Element: "s01", Size: "205/55 R16"}, []L2Upload{up("size"), up("dot")}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveL2(L2Sidewall{Element: "s01", Size: "195/65 R15"}, []L2Upload{up("size")}, false); !errors.Is(err, ErrExists) {
		t.Fatalf("second save onto s01: err %v, want ErrExists", err)
	}
	sum, _ := s.L2Summary()
	if sum.Elements != 1 || sum.Photos != 2 || sum.Items[0].Size != "205/55 R16" {
		t.Errorf("first sidewall was touched: %+v", sum)
	}
	if _, err := s.SaveL2(L2Sidewall{Element: "s01", Size: "195/65 R15"}, []L2Upload{up("size")}, true); err != nil {
		t.Fatal(err)
	}
	if sum, _ = s.L2Summary(); sum.Photos != 1 || sum.Items[0].Size != "195/65 R15" {
		t.Errorf("replace: %+v", sum)
	}
}

func TestIDReservation(t *testing.T) {
	s := newStore(t)
	// Two phones asking at once get different ids, and ids already used are skipped.
	mustL3(t, s, L3Photo{Tyre: "t03", Method: "stick", Operator: "a", Pass: 1, Zone: "INNER", GaugeMM: ptr(5)}, "x.jpg")
	ids := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := s.NewL3Tyre()
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			ids[id] = true
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(ids) != 8 || !ids["t04"] || !ids["t11"] || ids["t03"] {
		t.Errorf("tyre ids %v", ids)
	}
	// A reserved id is never handed out again, even if no photo was taken with it (restart too).
	s2, _ := New(s.Dir)
	if id, _ := s2.NewL3Tyre(); id != "t12" {
		t.Errorf("after restart: %s", id)
	}

	a, _ := s.NewL2Element()
	b, _ := s.NewL2Element()
	if a != "s01" || b != "s02" {
		t.Errorf("element ids %s %s", a, b)
	}
	if _, err := s.SaveL2(L2Sidewall{Element: "s07"}, []L2Upload{{Shot: "size", Name: "a.jpg", R: jpeg("")}}, false); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.NewL2Element(); c != "s08" {
		t.Errorf("after a typed s07: %s", c)
	}
}

// Retaking a tread photo without typing the reading again keeps the reading of that groove.
func TestL3RetakeKeepsReading(t *testing.T) {
	s := newStore(t)
	p := L3Photo{Tyre: "t01", Method: "stick", Operator: "Anna", Pass: 1, Zone: "INNER", GaugeMM: ptr(4.2), Size: "205/55 R16"}
	mustL3(t, s, p, "a.jpg")
	retake := p
	retake.GaugeMM, retake.Size, retake.Retake = nil, "", true
	mustL3(t, s, retake, "b.png") // another extension, too
	sum, err := s.L3Summary()
	if err != nil {
		t.Fatal(err)
	}
	if sum.Photos != 1 || sum.Labelled != 1 || len(sum.Tyres) != 1 || sum.Tyres[0].Size != "205/55 R16" {
		t.Fatalf("summary after retake %+v", sum)
	}
	if g := sum.Tyres[0].Gauge["INNER"]; len(g) != 1 || g[0] != 4.2 {
		t.Errorf("INNER readings %v", g)
	}
	photos, _, _ := s.l3State()
	var buf bytes.Buffer
	if err := WriteLabelsCSV(&buf, photos); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "t01,INNER,4.2,") {
		t.Errorf("labels.csv lost the reading:\n%s", buf.String())
	}
	// A second retake (still no reading) keeps it too; a retake WITH a reading corrects it.
	mustL3(t, s, retake, "c.jpg")
	fix := retake
	fix.GaugeMM = ptr(4.4)
	mustL3(t, s, fix, "d.jpg")
	if sum, _ = s.L3Summary(); len(sum.Tyres[0].Gauge["INNER"]) != 1 || sum.Tyres[0].Gauge["INNER"][0] != 4.4 {
		t.Errorf("corrected reading %v", sum.Tyres[0].Gauge)
	}
}

// Two phones under the same operator name on the same pass: the second first-shot of a groove
// is refused instead of overwriting the first one's photo; only an explicit retake replaces it.
func TestL3FirstShotDoesNotOverwrite(t *testing.T) {
	s := newStore(t)
	a := L3Photo{Tyre: "t01", Method: "coin", Operator: "Anna", Pass: 1, Zone: "INNER", GaugeMM: ptr(4.2)}
	mustL3(t, s, a, "a.jpg")
	b := a
	b.GaugeMM = ptr(6.0)
	_, err := s.SaveL3Photo(b, "b.png", jpeg("other phone"))
	if !errors.Is(err, ErrExists) || !strings.Contains(err.Error(), "ya tiene foto") {
		t.Fatalf("second first shot: err %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(s.l3(), "photos", "t01", "coin", "anna", "p1_inner.jpg")); !strings.Contains(string(got), "t01INNER") {
		t.Errorf("first photo was overwritten: %q", got)
	}
	if sum, _ := s.L3Summary(); sum.Tyres[0].Gauge["INNER"][0] != 4.2 {
		t.Errorf("refused upload changed the reading: %v", sum.Tyres[0].Gauge)
	}
	// Another pass, zone or operator is a different photo; a retake replaces on purpose.
	c := a
	c.Zone = "CENTER"
	mustL3(t, s, c, "c.jpg")
	b.Retake = true
	mustL3(t, s, b, "b.png")
	if sum, _ := s.L3Summary(); sum.Tyres[0].Gauge["INNER"][0] != 6.0 {
		t.Errorf("retake reading: %v", sum.Tyres[0].Gauge)
	}
}

func TestSlugAndNextID(t *testing.T) {
	for in, want := range map[string]string{
		" Anna Pérez-Núñez ": "anna_perez-nunez",
		"Zoë":                "zoe",
		"Jörg Ångström":      "jorg_angstrom",
		"Paral·lel":          "parallel",
		"Ça va":              "ca_va",
	} {
		if g := Slug(in); g != want {
			t.Errorf("Slug(%q) = %q, want %q", in, g, want)
		}
	}
	if g := NextID("t", []string{"t01", "t09", "x99", "T10b"}); g != "t10" {
		t.Errorf("next %q", g)
	}
	if g := NextID("s", nil); g != "s01" {
		t.Errorf("next %q", g)
	}
}

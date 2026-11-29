package calib

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// L3Photo is one uploaded tread photo of the bench (one line of l3/captures.jsonl).
type L3Photo struct {
	Tyre     string   `json:"tyre"`
	Method   string   `json:"method"`   // stick | coin | card
	Operator string   `json:"operator"` // folder name (Slug)
	Pass     int      `json:"pass"`     // 1..
	Zone     string   `json:"zone"`     // INNER | CENTER | OUTER
	GaugeMM  *float64 `json:"gauge_mm,omitempty"`
	Size     string   `json:"tyre_size,omitempty"`
	File     string   `json:"file"` // relative to l3/photos
	At       string   `json:"at"`
	// Retake: the operator chose to replace that groove's photo. Without it, a photo already
	// stored under the same tyre/method/operator/pass/zone is refused (ErrExists).
	Retake bool `json:"retake,omitempty"`
}

func (p L3Photo) key() string {
	return fmt.Sprintf("%s|%s|%s|%d|%s", p.Tyre, p.Method, p.Operator, p.Pass, p.Zone)
}

// L3Timing is one finished pass (one line of l3/timing.jsonl) -> timing.csv.
type L3Timing struct {
	Tyre     string  `json:"tyre"`
	Method   string  `json:"method"`
	Operator string  `json:"operator"`
	Pass     int     `json:"pass"`
	Seconds  float64 `json:"seconds"`
	Retakes  int     `json:"retakes"`
	At       string  `json:"at"`
}

func (s *Store) l3() string { return filepath.Join(s.Dir, "l3") }

// NormalizeL3 validates and normalises the identifying fields (operator becomes its Slug).
func NormalizeL3(p *L3Photo) error {
	p.Tyre = strings.TrimSpace(p.Tyre)
	if err := checkID("tyre", p.Tyre); err != nil {
		return err
	}
	if p.Method = normMethod(p.Method); p.Method == "" {
		return invalid("method: stick, coin or card")
	}
	if p.Operator = Slug(p.Operator); p.Operator == "" {
		return invalid("operator: a name is required")
	}
	if p.Pass < 1 || p.Pass > 99 {
		return invalid("pass: 1..99")
	}
	if p.Zone = normZone(p.Zone); p.Zone == "" {
		return invalid("zone: INNER, CENTER or OUTER")
	}
	if p.GaugeMM != nil {
		g := math.Round(*p.GaugeMM*100) / 100
		if math.IsNaN(g) || g < 0 || g >= 30 {
			return invalid("gauge_mm: 0..30 mm")
		}
		p.GaugeMM = &g
	}
	p.Size = strings.TrimSpace(p.Size)
	if len(p.Size) > 40 || strings.ContainsAny(p.Size, "\n\r") {
		return invalid("tyre_size too long")
	}
	return nil
}

// SaveL3Photo stores the photo at <tyre>/<method>/<operator>/p<pass>_<zone>.<ext> (a retake
// replaces it) and appends its record. name is the upload's file name (for the extension).
// A first shot (not p.Retake) onto a groove that already has a photo answers ErrExists: two
// phones under the same operator name on the same pass would otherwise overwrite each other.
func (s *Store) SaveL3Photo(p L3Photo, name string, r io.Reader) (L3Photo, error) {
	if err := NormalizeL3(&p); err != nil {
		return p, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(p.Tyre, p.Method, p.Operator)
	stem := fmt.Sprintf("p%d_%s", p.Pass, strings.ToLower(p.Zone))
	p.File = filepath.ToSlash(filepath.Join(dir, stem+imageExt(name)))
	abs := filepath.Join(s.l3(), "photos", filepath.FromSlash(p.File))
	olds, _ := filepath.Glob(filepath.Join(s.l3(), "photos", dir, stem+".*"))
	if len(olds) > 0 && !p.Retake {
		return p, existsErr{fmt.Sprintf("%s · %s · %s · pasada %d · surco %s ya tiene foto, quizá de otro móvil con el mismo operador. "+
			"Usa otro nombre de operador, o toca el surco para repetir su foto.", p.Tyre, p.Method, p.Operator, p.Pass, p.Zone)}
	}
	if err := writeFileAtomic(abs, r); err != nil {
		return p, err
	}
	// A retake with another extension must not leave the old photo behind (two images per zone).
	for _, o := range olds {
		if o != abs {
			_ = os.Remove(o)
		}
	}
	p.At = s.now().UTC().Format(time.RFC3339)
	return p, appendJSONL(filepath.Join(s.l3(), "captures.jsonl"), p)
}

// SaveL3Timing appends one pass timing.
func (s *Store) SaveL3Timing(t L3Timing) (L3Timing, error) {
	p := L3Photo{Tyre: t.Tyre, Method: t.Method, Operator: t.Operator, Pass: t.Pass, Zone: "INNER"}
	if err := NormalizeL3(&p); err != nil {
		return t, err
	}
	if t.Seconds <= 0 || t.Seconds > 3600 || math.IsNaN(t.Seconds) {
		return t, invalid("seconds: 0..3600")
	}
	if t.Retakes < 0 {
		t.Retakes = 0
	}
	t.Tyre, t.Method, t.Operator = p.Tyre, p.Method, p.Operator
	t.Seconds = math.Round(t.Seconds*10) / 10
	s.mu.Lock()
	defer s.mu.Unlock()
	t.At = s.now().UTC().Format(time.RFC3339)
	return t, appendJSONL(filepath.Join(s.l3(), "timing.jsonl"), t)
}

// NewL3Tyre hands out the next free tyre id ("t01", "t02", ...), never the same one twice, so
// two phones starting a new tyre at once get different ids.
func (s *Store) NewL3Tyre() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, err := readJSONL[L3Photo](filepath.Join(s.l3(), "captures.jsonl"))
	if err != nil {
		return "", err
	}
	var ids []string
	for _, r := range recs {
		ids = append(ids, r.Tyre)
	}
	return s.reserveID(filepath.Join(s.l3(), "tyres.jsonl"), "t", ids)
}

// l3State: the latest record per photo (whose file still exists) and the latest timing per pass.
// A retake uploaded without a gauge reading (or tyre size) keeps the one of the line it
// replaces: the reading belongs to the groove, not to the picture, and a blurry photo retaken
// must not drop it from labels.csv. A retake WITH a reading replaces it (a corrected typo).
func (s *Store) l3State() ([]L3Photo, []L3Timing, error) {
	recs, err := readJSONL[L3Photo](filepath.Join(s.l3(), "captures.jsonl"))
	if err != nil {
		return nil, nil, err
	}
	latest := map[string]int{}
	for i, r := range recs {
		if j, ok := latest[r.key()]; ok {
			if recs[i].GaugeMM == nil {
				recs[i].GaugeMM = recs[j].GaugeMM
			}
			if recs[i].Size == "" {
				recs[i].Size = recs[j].Size
			}
		}
		latest[r.key()] = i
	}
	var photos []L3Photo
	for i, r := range recs {
		if latest[r.key()] != i {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.l3(), "photos", filepath.FromSlash(r.File))); err != nil {
			continue
		}
		photos = append(photos, r)
	}
	tims, err := readJSONL[L3Timing](filepath.Join(s.l3(), "timing.jsonl"))
	if err != nil {
		return nil, nil, err
	}
	lt := map[string]int{}
	key := func(t L3Timing) string { return fmt.Sprintf("%s|%s|%s|%d", t.Tyre, t.Method, t.Operator, t.Pass) }
	for i, t := range tims {
		lt[key(t)] = i
	}
	var timing []L3Timing
	for i, t := range tims {
		if lt[key(t)] == i {
			timing = append(timing, t)
		}
	}
	return photos, timing, nil
}

// gaugeReadings: tyre -> zone -> readings in capture order (one per photo that carried one).
func gaugeReadings(photos []L3Photo) map[string]map[string][]float64 {
	out := map[string]map[string][]float64{}
	for _, p := range photos {
		if p.GaugeMM == nil {
			continue
		}
		if out[p.Tyre] == nil {
			out[p.Tyre] = map[string][]float64{}
		}
		out[p.Tyre][p.Zone] = append(out[p.Tyre][p.Zone], *p.GaugeMM)
	}
	return out
}

func tyreSizes(photos []L3Photo) map[string]string {
	out := map[string]string{}
	for _, p := range photos {
		if p.Size != "" {
			out[p.Tyre] = p.Size
		}
	}
	return out
}

// WriteLabelsCSV writes labels.csv as tread.ParseLabels reads it: one row per tyre x zone with
// at least one gauge reading, gauge1_mm..gaugeN_mm (N = the most readings of any row).
func WriteLabelsCSV(w io.Writer, photos []L3Photo) error {
	g := gaugeReadings(photos)
	sizes := tyreSizes(photos)
	n := 3
	for _, zs := range g {
		for _, v := range zs {
			n = max(n, len(v))
		}
	}
	cw := csv.NewWriter(w)
	head := []string{"tyre_id", "zone"}
	for i := 1; i <= n; i++ {
		head = append(head, fmt.Sprintf("gauge%d_mm", i))
	}
	_ = cw.Write(append(head, "tyre_size", "notes"))
	for _, t := range sortedKeys(g) {
		for _, z := range Zones {
			v := g[t][z]
			if len(v) == 0 {
				continue
			}
			row := []string{t, z}
			for i := 0; i < n; i++ {
				c := ""
				if i < len(v) {
					c = fmtMM(v[i])
				}
				row = append(row, c)
			}
			_ = cw.Write(append(row, sizes[t], ""))
		}
	}
	cw.Flush()
	return cw.Error()
}

// WriteTimingCSV writes timing.csv as tread.ParseTiming reads it (one row per pass).
func WriteTimingCSV(w io.Writer, timing []L3Timing) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"tyre_id", "method", "operator", "seconds", "retakes", "notes"})
	for _, t := range timing {
		_ = cw.Write([]string{t.Tyre, t.Method, t.Operator, strconv.FormatFloat(t.Seconds, 'f', 1, 64),
			strconv.Itoa(t.Retakes), fmt.Sprintf("pass %d", t.Pass)})
	}
	cw.Flush()
	return cw.Error()
}

// ---------- summary ----------

type L3Session struct {
	Method   string   `json:"method"`
	Operator string   `json:"operator"`
	Pass     int      `json:"pass"`
	Zones    []string `json:"zones"` // zones with a photo, protocol order
	Seconds  *float64 `json:"seconds,omitempty"`
}

type L3Tyre struct {
	ID       string               `json:"id"`
	Size     string               `json:"tyre_size,omitempty"`
	Gauge    map[string][]float64 `json:"gauge"` // zone -> readings
	Sessions []L3Session          `json:"sessions"`
	LastAt   string               `json:"last_at"`
}

type L3MethodStats struct {
	Method        string         `json:"method"`
	Photos        int            `json:"photos"`
	Tyres         int            `json:"tyres"`          // tyres with any photo of this method
	TyresComplete int            `json:"tyres_complete"` // tyres with a full pass (3 zones) of this method
	Zones         map[string]int `json:"zones"`          // photos per zone
}

type L3Summary struct {
	Photos    int             `json:"photos"`
	Labelled  int             `json:"labelled_zones"` // tyre x zone rows in labels.csv
	Timed     int             `json:"timed_passes"`
	LastAt    string          `json:"last_at,omitempty"`
	Last      *L3Photo        `json:"last,omitempty"`
	Methods   []L3MethodStats `json:"methods"`
	Tyres     []L3Tyre        `json:"tyres"`
	Operators []string        `json:"operators"`
}

// NextID: prefix + (highest prefixNN + 1), two digits at least ("t01", "t02", ...).
func NextID(prefix string, ids []string) string {
	re := regexp.MustCompile(`^(?i)` + regexp.QuoteMeta(prefix) + `(\d+)$`)
	hi := 0
	for _, id := range ids {
		if m := re.FindStringSubmatch(id); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > hi {
				hi = n
			}
		}
	}
	return fmt.Sprintf("%s%02d", prefix, hi+1)
}

func (s *Store) L3Summary() (*L3Summary, error) {
	s.mu.Lock()
	photos, timing, err := s.l3State()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	sum := &L3Summary{Photos: len(photos), Timed: len(timing), Methods: []L3MethodStats{}, Tyres: []L3Tyre{}, Operators: []string{}}
	g := gaugeReadings(photos)
	sizes := tyreSizes(photos)
	for _, zs := range g {
		sum.Labelled += len(zs)
	}
	tyres := map[string]*L3Tyre{}
	sessions := map[string]map[string]*L3Session{} // tyre -> method|operator|pass
	ops := map[string]bool{}
	for i := range photos {
		p := photos[i]
		t := tyres[p.Tyre]
		if t == nil {
			t = &L3Tyre{ID: p.Tyre, Size: sizes[p.Tyre], Gauge: g[p.Tyre]}
			if t.Gauge == nil {
				t.Gauge = map[string][]float64{}
			}
			tyres[p.Tyre] = t
			sessions[p.Tyre] = map[string]*L3Session{}
		}
		if p.At > t.LastAt {
			t.LastAt = p.At
		}
		k := fmt.Sprintf("%s|%s|%03d", p.Method, p.Operator, p.Pass)
		ss := sessions[p.Tyre][k]
		if ss == nil {
			ss = &L3Session{Method: p.Method, Operator: p.Operator, Pass: p.Pass}
			sessions[p.Tyre][k] = ss
		}
		ss.Zones = append(ss.Zones, p.Zone)
		ops[p.Operator] = true
		if p.At >= sum.LastAt {
			sum.LastAt, sum.Last = p.At, &photos[i]
		}
	}
	for _, t := range timing {
		k := fmt.Sprintf("%s|%s|%03d", t.Method, t.Operator, t.Pass)
		if ss := sessions[t.Tyre][k]; ss != nil {
			sec := t.Seconds
			ss.Seconds = &sec
		}
	}
	stats := map[string]*L3MethodStats{}
	for _, m := range Methods {
		stats[m] = &L3MethodStats{Method: m, Zones: map[string]int{"INNER": 0, "CENTER": 0, "OUTER": 0}}
	}
	for _, id := range sortedKeys(tyres) {
		t := tyres[id]
		anyM, fullM := map[string]bool{}, map[string]bool{}
		for _, k := range sortedKeys(sessions[id]) {
			ss := sessions[id][k]
			sort.Slice(ss.Zones, func(i, j int) bool { return zoneIdx(ss.Zones[i]) < zoneIdx(ss.Zones[j]) })
			t.Sessions = append(t.Sessions, *ss)
			st := stats[ss.Method]
			st.Photos += len(ss.Zones)
			for _, z := range ss.Zones {
				st.Zones[z]++
			}
			anyM[ss.Method] = true
			if len(ss.Zones) == len(Zones) {
				fullM[ss.Method] = true
			}
		}
		for m := range anyM {
			stats[m].Tyres++
		}
		for m := range fullM {
			stats[m].TyresComplete++
		}
		sum.Tyres = append(sum.Tyres, *t)
	}
	for _, m := range Methods {
		sum.Methods = append(sum.Methods, *stats[m])
	}
	sum.Operators = sortedKeys(ops)
	return sum, nil
}

func zoneIdx(z string) int {
	for i, x := range Zones {
		if x == z {
			return i
		}
	}
	return len(Zones)
}

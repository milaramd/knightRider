package calib

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// L2Sidewall is one labelled sidewall (one line of l2/labels.jsonl): the photos of ONE tyre
// plus the code a human typed from it. Cell values follow internal/l2eval: the value readable in
// THESE photos, "-" = not in the photos, "?" = in the photo but illegible, "" = not scored.
type L2Sidewall struct {
	Element   string   `json:"element"`
	Size      string   `json:"size"`
	LoadSpeed string   `json:"load_speed"`
	DOT       string   `json:"dot"`
	Notes     string   `json:"notes,omitempty"`
	Files     []string `json:"files"` // relative to l2/photos
	At        string   `json:"at"`
}

// L2Upload is one photo of a sidewall: Shot names it ("size", "dot", ...), Name gives the extension.
type L2Upload struct {
	Shot string
	Name string
	R    io.Reader
}

func (s *Store) l2() string { return filepath.Join(s.Dir, "l2") }

func cleanCell(v string) (string, error) {
	v = strings.ToUpper(strings.Join(strings.Fields(v), " "))
	if len(v) > 60 {
		return v, invalid("label too long")
	}
	return v, nil
}

// SaveL2 stores the photos under <element>/ (replacing any earlier photos of that element)
// and appends the label record.
func (s *Store) SaveL2(l L2Sidewall, ups []L2Upload) (L2Sidewall, error) {
	l.Element = strings.TrimSpace(l.Element)
	if err := checkID("element", l.Element); err != nil {
		return l, err
	}
	if len(ups) == 0 {
		return l, invalid("at least one photo")
	}
	if len(ups) > 8 {
		return l, invalid("at most 8 photos")
	}
	var err error
	for _, c := range []*string{&l.Size, &l.LoadSpeed, &l.DOT} {
		if *c, err = cleanCell(*c); err != nil {
			return l, err
		}
	}
	l.Notes = strings.Join(strings.Fields(l.Notes), " ")
	if len(l.Notes) > 200 {
		l.Notes = l.Notes[:200]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.l2(), "photos", l.Element)
	tmp := dir + ".new"
	_ = os.RemoveAll(tmp)
	l.Files = nil
	for i, u := range ups {
		shot := Slug(u.Shot)
		if shot == "" {
			shot = fmt.Sprint(i + 1)
		}
		name := fmt.Sprintf("%s-%d-%s%s", l.Element, i+1, shot, imageExt(u.Name))
		if err := writeFileAtomic(filepath.Join(tmp, name), u.R); err != nil {
			_ = os.RemoveAll(tmp)
			return l, err
		}
		l.Files = append(l.Files, l.Element+"/"+name)
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return l, err
	}
	l.At = s.now().UTC().Format(time.RFC3339)
	return l, appendJSONL(filepath.Join(s.l2(), "labels.jsonl"), l)
}

func (s *Store) l2State() ([]L2Sidewall, error) {
	recs, err := readJSONL[L2Sidewall](filepath.Join(s.l2(), "labels.jsonl"))
	if err != nil {
		return nil, err
	}
	latest := map[string]int{}
	for i, r := range recs {
		latest[r.Element] = i
	}
	var out []L2Sidewall
	for i, r := range recs {
		if latest[r.Element] != i {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.l2(), "photos", r.Element)); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// WriteL2LabelsCSV writes labels.csv as l2eval.ReadLabels reads it.
func WriteL2LabelsCSV(w io.Writer, ls []L2Sidewall) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"element", "size", "load_speed", "dot", "notes"})
	for _, l := range ls {
		_ = cw.Write([]string{l.Element, l.Size, l.LoadSpeed, l.DOT, l.Notes})
	}
	cw.Flush()
	return cw.Error()
}

type L2Summary struct {
	Elements    int          `json:"elements"`
	Photos      int          `json:"photos"`
	NextElement string       `json:"next_element"`
	LastAt      string       `json:"last_at,omitempty"`
	Items       []L2Sidewall `json:"items"`
}

func (s *Store) L2Summary() (*L2Summary, error) {
	s.mu.Lock()
	ls, err := s.l2State()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	sum := &L2Summary{Elements: len(ls), Items: []L2Sidewall{}}
	var ids []string
	for _, l := range ls {
		sum.Photos += len(l.Files)
		ids = append(ids, l.Element)
		if l.At > sum.LastAt {
			sum.LastAt = l.At
		}
		sum.Items = append(sum.Items, l)
	}
	sum.NextElement = NextID("s", ids)
	return sum, nil
}

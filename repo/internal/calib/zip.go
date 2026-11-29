package calib

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"
)

// Top folders of the archives: `unzip l3.zip` gives calib-data/ (the default of
// `make l3-calib`), `unzip l2.zip` gives l2-photos/ (rodi-l2bench run --in l2-photos).
const (
	L3Root = "calib-data"
	L2Root = "l2-photos"
)

func zipBytes(zw *zip.Writer, name string, b []byte, mod time.Time) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: mod})
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// zipFile stores one file from disk (no deflate: JPEGs don't shrink).
func zipFile(zw *zip.Writer, name, src string) error {
	f, err := os.Open(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil // replaced by a retake while the archive was being written
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: st.ModTime()})
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

// WriteL3Zip streams calib-data/{labels.csv,timing.csv,<tyre>/<method>/<operator>/p<pass>_<zone>.jpg}.
// timing.csv is only written when a pass was timed.
func (s *Store) WriteL3Zip(w io.Writer) error {
	s.mu.Lock()
	photos, timing, err := s.l3State()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	now := s.now()
	zw := zip.NewWriter(w)
	var lb bytes.Buffer
	if err := WriteLabelsCSV(&lb, photos); err != nil {
		return err
	}
	if err := zipBytes(zw, L3Root+"/labels.csv", lb.Bytes(), now); err != nil {
		return err
	}
	if len(timing) > 0 {
		var tb bytes.Buffer
		if err := WriteTimingCSV(&tb, timing); err != nil {
			return err
		}
		if err := zipBytes(zw, L3Root+"/timing.csv", tb.Bytes(), now); err != nil {
			return err
		}
	}
	for _, p := range photos {
		src := filepath.Join(s.l3(), "photos", filepath.FromSlash(p.File))
		if err := zipFile(zw, path.Join(L3Root, p.File), src); err != nil {
			return err
		}
	}
	return zw.Close()
}

// WriteL2Zip streams l2-photos/{labels.csv,<element>/<photos>}.
func (s *Store) WriteL2Zip(w io.Writer) error {
	s.mu.Lock()
	ls, err := s.l2State()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	var lb bytes.Buffer
	if err := WriteL2LabelsCSV(&lb, ls); err != nil {
		return err
	}
	if err := zipBytes(zw, L2Root+"/labels.csv", lb.Bytes(), s.now()); err != nil {
		return err
	}
	for _, l := range ls {
		for _, f := range l.Files {
			src := filepath.Join(s.l2(), "photos", filepath.FromSlash(f))
			if err := zipFile(zw, path.Join(L2Root, f), src); err != nil {
				return err
			}
		}
	}
	return zw.Close()
}

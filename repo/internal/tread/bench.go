package tread

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/marcel/rodi-vision/internal/media"
)

// BenchSession is one bench folder calib-data/<tyre>/<method>/<operator>/ with its photos.
// rodi-l3-calib sends each session to the worker in one request.
type BenchSession struct {
	Tyre     string
	Method   string // folder label as written (card, stick, coin, ...); see MethodFromLabel
	Operator string
	Dir      string
	Images   []media.Image // ZoneHint from the file name (p1_inner.jpg -> INNER)
}

// IsBenchImage: the photo extensions the bench reads.
func IsBenchImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".heic":
		return true
	}
	return false
}

// BenchSessions walks the bench layout <root>/<tyre>/<method>/<operator>/<pass>_<zone>.jpg.
// Files directly under root (labels.csv, timing.csv, raw.csv) are ignored. Sessions are sorted
// by tyre, method, operator; images by name. Empty folders are skipped.
func BenchSessions(root string) ([]BenchSession, error) {
	tyres, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []BenchSession
	for _, t := range tyres {
		if !t.IsDir() {
			continue
		}
		mdirs, _ := os.ReadDir(filepath.Join(root, t.Name()))
		for _, md := range mdirs {
			if !md.IsDir() {
				continue
			}
			odirs, _ := os.ReadDir(filepath.Join(root, t.Name(), md.Name()))
			for _, od := range odirs {
				if !od.IsDir() {
					continue
				}
				dir := filepath.Join(root, t.Name(), md.Name(), od.Name())
				files, _ := os.ReadDir(dir)
				s := BenchSession{Tyre: t.Name(), Method: md.Name(), Operator: od.Name(), Dir: dir}
				for _, f := range files {
					if f.IsDir() || !IsBenchImage(f.Name()) {
						continue
					}
					z := ZoneFromFilename(f.Name())
					s.Images = append(s.Images, media.Image{Path: filepath.Join(dir, f.Name()), Name: f.Name(), ZoneHint: string(z)})
				}
				if len(s.Images) == 0 {
					continue
				}
				sort.Slice(s.Images, func(i, j int) bool { return s.Images[i].Name < s.Images[j].Name })
				out = append(out, s)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Tyre != b.Tyre {
			return a.Tyre < b.Tyre
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		return a.Operator < b.Operator
	})
	return out, nil
}

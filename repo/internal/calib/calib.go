// Package calib stores the staff "Calibración" captures (bench session with real tyres and
// the depth gauge) outside inspections, and exports them in exactly the layouts the bench
// tools read:
//
//	l3.zip -> calib-data/labels.csv, calib-data/timing.csv,
//	          calib-data/<tyre>/<method>/<operator>/p<pass>_<zone>.jpg   (rodi-l3-calib --data calib-data)
//	l2.zip -> l2-photos/labels.csv, l2-photos/<element>/<files>          (rodi-l2bench run --in l2-photos)
//
// On disk (RODI_CALIB_DIR, default ./data/calib, git-ignored with data/):
//
//	l3/photos/<tyre>/<method>/<operator>/p<pass>_<zone>.<ext>   the bench layout itself
//	l3/captures.jsonl   one line per uploaded photo (gauge reading, tyre size); a retake appends
//	                    a new line and the latest line per photo wins
//	                    (a retake without a reading keeps the reading of the line it replaces)
//	l3/timing.jsonl     one line per finished pass (seconds, retakes)
//	l3/tyres.jsonl      one line per tyre id handed out by NewL3Tyre (never handed out twice)
//	l2/photos/<element>/<files>
//	l2/labels.jsonl     one line per saved sidewall; the latest per element wins
//	l2/elements.jsonl   one line per element id handed out by NewL2Element
//
// Append-only JSON lines keep every typed value; nothing needs a database.
package calib

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Store is a directory of calibration captures. Safe for concurrent use in one process.
type Store struct {
	Dir string
	mu  sync.Mutex
	now func() time.Time
}

func New(dir string) (*Store, error) {
	for _, d := range []string{"l3/photos", "l2/photos"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return nil, err
		}
	}
	return &Store{Dir: dir, now: time.Now}, nil
}

var (
	idRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)
	slugBadRe = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// Methods are the bench reference objects (folder labels read by tread.MethodFromLabel).
var Methods = []string{"stick", "coin", "card"}

// Zones in protocol order; the folder file names use the lower-case form.
var Zones = []string{"INNER", "CENTER", "OUTER"}

// ErrInvalid wraps every validation error (HTTP 400).
var ErrInvalid = errors.New("invalid")

// ErrExists: saving onto an element that already has a saved label, without replace (HTTP 409).
var ErrExists = errors.New("exists")

// existsErr is an ErrExists whose text is shown as it is to the operator (Spanish).
type existsErr struct{ msg string }

func (e existsErr) Error() string { return e.msg }
func (e existsErr) Unwrap() error { return ErrExists }

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Slug turns an operator name into a folder name: "Anna Pérez" -> "anna_perez", "Jörg" -> "jorg".
// Same rule as slug() in web/src/calib/logic.ts: lower case, "l·l" -> "ll", Unicode NFD with
// the combining marks dropped, spaces -> "_", anything but [a-z0-9_-] dropped, max 32.
func Slug(s string) string {
	s = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "l·l", "ll")
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.M, r) {
			return -1
		}
		if r == ' ' {
			return '_'
		}
		return r
	}, norm.NFD.String(s))
	s = strings.Trim(slugBadRe.ReplaceAllString(s, ""), "_-")
	if len(s) > 32 {
		s = s[:32]
	}
	return s
}

func checkID(kind, id string) error {
	if !idRe.MatchString(id) {
		return invalid("%s %q: letters, digits, _ or - (max 32)", kind, id)
	}
	return nil
}

func normZone(z string) string {
	switch strings.ToUpper(strings.TrimSpace(z)) {
	case "INNER", "I":
		return "INNER"
	case "CENTER", "CENTRE", "C":
		return "CENTER"
	case "OUTER", "O":
		return "OUTER"
	}
	return ""
}

func normMethod(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	for _, x := range Methods {
		if m == x {
			return m
		}
	}
	return ""
}

// imageExt keeps the upload's extension when the bench reads it, else .jpg (.heif -> .heic,
// the same container, which tread.IsBenchImage reads).
func imageExt(name string) string {
	switch e := strings.ToLower(filepath.Ext(name)); e {
	case ".jpg", ".jpeg", ".png", ".webp", ".heic":
		return e
	case ".heif":
		return ".heic"
	}
	return ".jpg"
}

// idRecord is one id handed out by NewL3Tyre / NewL2Element.
type idRecord struct {
	ID string `json:"id"`
	At string `json:"at"`
}

// reserveID appends prefix + (highest id in use or handed out + 1) to path. Caller holds s.mu.
func (s *Store) reserveID(path, prefix string, inUse []string) (string, error) {
	recs, err := readJSONL[idRecord](path)
	if err != nil {
		return "", err
	}
	for _, r := range recs {
		inUse = append(inUse, r.ID)
	}
	id := NextID(prefix, inUse)
	return id, appendJSONL(path, idRecord{ID: id, At: s.now().UTC().Format(time.RFC3339)})
}

// ---------- JSON lines ----------

func appendJSONL(path string, v any) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(v)
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func readJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var v T
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			continue // a torn last line after a crash: skip it
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

func writeFileAtomic(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".up-*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func fmtMM(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

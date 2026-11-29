// Package media holds media descriptors and the content-addressed blob store.
// Layout on disk: <root>/<sha[0:2]>/<sha>.<ext>. Derivatives (frames, crops,
// debug overlays) are blobs too; their lineage lives in the media table.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Kind string

const (
	KindSidewall   Kind = "SIDEWALL"
	KindTread      Kind = "TREAD"
	KindWalkaround Kind = "WALKAROUND"
	KindFrame      Kind = "FRAME"
	KindCrop       Kind = "CROP"
	KindDebug      Kind = "DEBUG"
	KindPlate      Kind = "PLATE"
	KindDamage     Kind = "DAMAGE" // photo/video of one damage added by hand in the L5 review
)

// Image is an image handed to a level implementation. Path is a local file.
type Image struct {
	Path     string `json:"path"`
	Name     string `json:"name"`                // original file name (grading) or media id
	ZoneHint string `json:"zone_hint,omitempty"` // INNER|CENTER|OUTER for L3, "" if unknown
}

// Video is a walk-around video on local disk.
type Video struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// Blob is a stored object.
type Blob struct {
	SHA256 string
	Ext    string
	Size   int64
	Path   string
}

// BlobStore abstracts media storage. FSStore is the only implementation for
// the weekend; S3/MinIO would be a second implementation, not a refactor.
type BlobStore interface {
	Put(ctx context.Context, r io.Reader, ext string) (Blob, error)
	Open(ctx context.Context, sha, ext string) (io.ReadCloser, error)
	LocalPath(sha, ext string) string
}

type FSStore struct{ Root string }

var (
	extRe = regexp.MustCompile(`^[a-z0-9]{1,8}$`)
	shaRe = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func NewFSStore(root string) (*FSStore, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return &FSStore{Root: root}, nil
}

func cleanExt(ext string) (string, error) {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if !extRe.MatchString(ext) {
		return "", fmt.Errorf("invalid extension %q", ext)
	}
	return ext, nil
}

func (s *FSStore) LocalPath(sha, ext string) string {
	return filepath.Join(s.Root, sha[:2], sha+"."+ext)
}

func (s *FSStore) Put(ctx context.Context, r io.Reader, ext string) (Blob, error) {
	ext, err := cleanExt(ext)
	if err != nil {
		return Blob{}, err
	}
	tmp, err := os.CreateTemp(s.Root, ".upload-*")
	if err != nil {
		return Blob{}, err
	}
	defer os.Remove(tmp.Name()) // no-op after successful rename
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Blob{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	dst := s.LocalPath(sum, ext)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return Blob{}, err
	}
	if _, err := os.Stat(dst); err == nil {
		return Blob{SHA256: sum, Ext: ext, Size: n, Path: dst}, nil // dedup
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return Blob{}, err
	}
	return Blob{SHA256: sum, Ext: ext, Size: n, Path: dst}, nil
}

func (s *FSStore) Open(ctx context.Context, sha, ext string) (io.ReadCloser, error) {
	ext, err := cleanExt(ext)
	if err != nil {
		return nil, err
	}
	if !shaRe.MatchString(sha) {
		return nil, errors.New("invalid sha256")
	}
	return os.Open(s.LocalPath(sha, ext))
}

// IsImage / IsVideo classify by extension (grading input discovery).
func IsImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".heic", ".heif", ".bmp", ".tif", ".tiff":
		return true
	}
	return false
}

func IsVideo(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".mov", ".webm", ".mkv", ".m4v", ".avi", ".3gp":
		return true
	}
	return false
}

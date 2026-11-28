package media

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestFSStorePutDedupOpen(t *testing.T) {
	s, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, err := s.Put(ctx, strings.NewReader("hello"), ".JPG")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Put(ctx, strings.NewReader("hello"), "jpg")
	if err != nil {
		t.Fatal(err)
	}
	if a.SHA256 != b.SHA256 || a.Path != b.Path {
		t.Fatalf("expected dedup, got %v vs %v", a, b)
	}
	rc, err := s.Open(ctx, a.SHA256, "jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if string(got) != "hello" {
		t.Fatalf("got %q", got)
	}
	if _, err := s.Put(ctx, strings.NewReader("x"), "../../etc"); err == nil {
		t.Fatal("expected invalid extension error")
	}
}

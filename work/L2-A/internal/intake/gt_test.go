package intake

import (
	"path/filepath"
	"testing"
)

func TestGroundTruthFilesValid(t *testing.T) {
	files, err := filepath.Glob("../../testdata/l5/*.gt.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 5 {
		t.Fatalf("expected 5 GT files, got %d", len(files))
	}
	for _, f := range files {
		gt, err := LoadGT(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := gt.Validate(); err != nil {
			t.Error(err)
		}
	}
}

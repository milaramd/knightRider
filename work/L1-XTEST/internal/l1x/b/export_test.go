package b

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestExportNoise(t *testing.T) {
	p := os.Getenv("XT_OUT")
	if p == "" {
		t.Skip()
	}
	_, corpus := noisyCorpus(t)
	f, _ := os.Create(p)
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, c := range corpus {
		in := !strings.HasPrefix(c.tf, "OOM")
		_ = enc.Encode(map[string]any{"set": "B-noise", "id": c.id, "truth": c.base, "text": c.text, "tag": c.tf, "in_model": in})
	}
}

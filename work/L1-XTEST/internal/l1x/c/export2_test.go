package c

import (
	"encoding/json"
	"os"
	"testing"
)

func TestExportAdv(t *testing.T) {
	p := os.Getenv("XT_OUT")
	if p == "" {
		t.Skip()
	}
	f, _ := os.Create(p)
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, c := range adversarial {
		_ = enc.Encode(map[string]any{"input": c.in, "canonical": c.want, "warn": c.warn})
	}
}

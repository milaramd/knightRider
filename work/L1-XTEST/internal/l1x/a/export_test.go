package a

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestExportNoise(t *testing.T) {
	p := os.Getenv("XT_OUT")
	if p == "" {
		t.Skip()
	}
	inv := map[byte]byte{'0': 'O', '1': 'I', '5': 'S', '8': 'B', '2': 'Z', '6': 'G', '7': 'T'}
	b, _ := os.ReadFile("../../../testdata/l1/cases.json")
	var cs l1Cases
	_ = json.Unmarshal(b, &cs)
	f, _ := os.Create(p)
	defer f.Close()
	enc := json.NewEncoder(f)
	n := 0
	for _, c := range cs.Cases {
		for i := 0; i < len(c.Input); i++ {
			l, ok := inv[c.Input[i]]
			if !ok {
				continue
			}
			n++
			_ = enc.Encode(map[string]any{"set": "A-ocr1", "id": fmt.Sprintf("a%04d", n), "truth": c.Input, "text": c.Input[:i] + string(l) + c.Input[i+1:], "tag": "digit->letter x1", "in_model": true})
		}
	}
}

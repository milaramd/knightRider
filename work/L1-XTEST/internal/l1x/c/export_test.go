package c

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
)

func TestExportNoise(t *testing.T) {
	p := os.Getenv("XT_OUT")
	if p == "" {
		t.Skip()
	}
	truths := evalTruths(t)
	rng := rand.New(rand.NewSource(42)) // same seed/order as TestCandidateRankingEval
	f, _ := os.Create(p)
	defer f.Close()
	enc := json.NewEncoder(f)
	n := 0
	for _, lv := range []int{1, 2, 3, 4} {
		for _, tr := range truths {
			for v := 0; v < 10; v++ {
				nz, ops, in := noisy(rng, tr, lv)
				n++
				_ = enc.Encode(map[string]any{"set": "C-noise", "id": fmt.Sprintf("c%04d", n), "truth": tr, "text": nz,
					"tag": fmt.Sprintf("N%d %s", lv, map[bool]string{true: "in-model", false: "out-of-model"}[in]), "in_model": in, "ops": strings.Join(ops, ",")})
			}
		}
	}
}

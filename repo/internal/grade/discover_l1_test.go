package grade

import (
	"os"
	"path/filepath"
	"testing"
)

// L1 input layouts the grader might send (ARCHITECTURE §10 Q3/Q4 still open).
func TestDiscoverL1Layouts(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name, body string
		ids        []string
		texts      []string
	}{
		{"arr-str.json", `["205/55 R16 91V", "195/65R15 91H"]`, []string{"item-0001", "item-0002"}, []string{"205/55 R16 91V", "195/65R15 91H"}},
		{"arr-obj.json", `[{"id":"a","text":"205/55 R16 91V"},{"code":"195/65R15 91H"},{"id":7,"input":"DOT 3423"}]`,
			[]string{"a", "item-0002", "7"}, []string{"205/55 R16 91V", "195/65R15 91H", "DOT 3423"}},
		{"wrapped.json", `{"ref_date":"2026-11-28","cases":[{"id":"brief","input":"205/55 R16 91V DOT XXXX XXXX 3423","expect":{}}]}`,
			[]string{"brief"}, []string{"205/55 R16 91V DOT XXXX XXXX 3423"}},
		{"single.json", `{"id":"one","text":"205/55 R16 91V"}`, []string{"one"}, []string{"205/55 R16 91V"}},
		{"lines.jsonl", "{\"id\":\"x1\",\"text\":\"205/55 R16 91V\"}\n{\"id\":\"x2\",\"text\":\"DOT 3423\"}\n", []string{"x1", "x2"}, []string{"205/55 R16 91V", "DOT 3423"}},
		{"plain.json", "205/55 R16 91V\n# comment\n\n195/65R15 91H\n", nil, nil}, // .json that is not JSON: rejected below
		{"plain.txt", "\xef\xbb\xbf205/55 R16 91V\n# comment\n\n195/65R15 91H\n", []string{"line-0001", "line-0004"}, []string{"205/55 R16 91V", "195/65R15 91H"}},
		{"noext", "205/55 R16 91V\n", []string{"line-0001"}, []string{"205/55 R16 91V"}},
		{"json-in.txt", `["205/55 R16 91V"]`, []string{"item-0001"}, []string{"205/55 R16 91V"}},
	}
	for _, c := range cases {
		els, err := DiscoverL1(write(c.name, c.body))
		if c.ids == nil {
			// plain text inside .json: read one code per line
			if err != nil || len(els) != 2 || els[0].Text != "205/55 R16 91V" {
				t.Errorf("%s: %v %+v", c.name, err, els)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if len(els) != len(c.ids) {
			t.Errorf("%s: got %d elements %+v", c.name, len(els), els)
			continue
		}
		for i := range els {
			if els[i].ID != c.ids[i] || els[i].Text != c.texts[i] {
				t.Errorf("%s[%d]: got %q/%q want %q/%q", c.name, i, els[i].ID, els[i].Text, c.ids[i], c.texts[i])
			}
		}
	}
	// a directory skips non-L1 files
	sub := filepath.Join(dir, "d")
	_ = os.MkdirAll(sub, 0o755)
	_ = os.WriteFile(filepath.Join(sub, "README.md"), []byte("# not a code\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sub, "tyre-fl.txt"), []byte("205/55 R16 91V\n"), 0o644)
	els, err := DiscoverL1(sub)
	if err != nil || len(els) != 1 || els[0].ID != "tyre-fl" {
		t.Errorf("dir: %v %+v", err, els)
	}
}

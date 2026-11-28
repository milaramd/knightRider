package tyrecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

func TestISOWeekMondayAndAge(t *testing.T) {
	ref := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		code       string
		want       string
		wantYears  int
		wantMonths int
	}{
		{"3423", "2023-08-21", 3, 39}, // brief example: "setmana 34 de 2023: 3 anys"
		{"4521", "2021-11-08", 5, 60},
		{"0123", "2023-01-02", 3, 46},
		{"2219", "2019-05-27", 7, 90},
		{"5320", "2020-12-28", 5, 71},
	}
	for _, c := range cases {
		w, y, err := DOTDate(c.code)
		if err != nil {
			t.Fatal(err)
		}
		m, err := ISOWeekMonday(y, w)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Format("2006-01-02"); got != c.want {
			t.Errorf("%s: monday %s want %s", c.code, got, c.want)
		}
		yy, mm := Age(m, ref)
		if yy != c.wantYears || mm != c.wantMonths {
			t.Errorf("%s: age %d/%d want %d/%d", c.code, yy, mm, c.wantYears, c.wantMonths)
		}
	}
	if _, err := ISOWeekMonday(2023, 53); err == nil {
		t.Error("2023 has 52 ISO weeks; week 53 must fail")
	}
}

func TestTables(t *testing.T) {
	if LoadIndexKG[91] != 615 || SpeedKMH["V"] != 240 { // both from the brief slide
		t.Fatal("brief example values broken")
	}
	for li := 60; li <= 126; li++ {
		if _, ok := LoadIndexKG[li]; !ok {
			t.Errorf("missing LI %d", li)
		}
		if li > 60 && LoadIndexKG[li] <= LoadIndexKG[li-1] {
			t.Errorf("LI table not increasing at %d", li)
		}
	}
}

type l1Cases struct {
	RefDate string `json:"ref_date"`
	Cases   []struct {
		ID              string         `json:"id"`
		Input           string         `json:"input"`
		Expect          map[string]any `json:"expect"`
		FlagsInclude    []string       `json:"flags_include"`
		WarningsInclude []string       `json:"warnings_include"`
	} `json:"cases"`
}

// TestL1Cases runs testdata/l1/cases.json against the current Decoder.
// Skips while the decoder is the scaffold stub.
func TestL1Cases(t *testing.T) { runCaseFile(t, "../../testdata/l1/cases.json") }

// TestL1HardCases runs the adversarial set added by option A.
func TestL1HardCases(t *testing.T) { runCaseFile(t, "../../testdata/l1/hard_cases.json") }

func runCaseFile(t *testing.T, path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cs l1Cases
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	ref, _ := time.Parse("2006-01-02", cs.RefDate)
	dec := NewDecoder()
	for _, c := range cs.Cases {
		t.Run(c.ID, func(t *testing.T) {
			res, err := dec.Decode(context.Background(), c.ID, c.Input, ref)
			if errors.Is(err, schema.ErrNotImplemented) {
				t.Skip("decoder not implemented yet")
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(res)
			var got map[string]any
			_ = json.Unmarshal(raw, &got)
			for k, want := range c.Expect {
				if fmt.Sprint(got[k]) != fmt.Sprint(want) {
					t.Errorf("%s: got %v want %v", k, got[k], want)
				}
			}
			for _, f := range c.FlagsInclude {
				if !slices.Contains(res.Flags, f) {
					t.Errorf("flags %v missing %s", res.Flags, f)
				}
			}
			for _, w := range c.WarningsInclude {
				if !slices.Contains(res.Warnings, w) {
					t.Errorf("warnings %v missing %s", res.Warnings, w)
				}
			}
		})
	}
}

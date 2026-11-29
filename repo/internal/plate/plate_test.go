package plate

import (
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"1234 bcd":   "1234BCD",
		" 1234-BCD ": "1234BCD",
		"1234.BCD":   "1234BCD",
		"E·1234 BCD": "E1234BCD",
		"b-1234-xy":  "B1234XY",
		"ÑAÑO 12":    "AO12", // non-ASCII letters never appear on a plate
		"":           "",
		"  -- . ":    "",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCandidatesBest(t *testing.T) {
	cases := []struct {
		name  string
		lines []Line
		want  string // best plate, "" = none
	}{
		{"clean", []Line{{"1234 BCD", 0.98}}, "1234 BCD"},
		{"no space", []Line{{"6494MGP", 0.95}}, "6494 MGP"},
		{"dash", []Line{{"6494-MGP", 0.95}}, "6494 MGP"},
		{"dots", []Line{{"6494.MGP", 0.95}}, "6494 MGP"},
		{"lowercase", []Line{{"6494 mgp", 0.9}}, "6494 MGP"},
		{"EU band glued", []Line{{"E6494MGP", 0.93}}, "6494 MGP"},
		{"EU band spaced", []Line{{"E 6494 MGP", 0.93}}, "6494 MGP"},
		{"EU band own line", []Line{{"E", 0.6}, {"6494 MGP", 0.94}}, "6494 MGP"},
		{"O read for 0", []Line{{"2O19 KLM", 0.9}}, "2019 KLM"},
		{"I read for 1", []Line{{"I234 BCD", 0.9}}, "1234 BCD"},
		{"B read for 8", []Line{{"B8B8 JKL", 0.9}}, "8888 JKL"},
		{"too many fixes", []Line{{"BBBB JKL", 0.9}}, ""}, // 4 guessed digits: not a reading
		{"S read for 5", []Line{{"S555 FGH", 0.9}}, "5555 FGH"},
		{"8 read for B", []Line{{"1234 8CD", 0.9}}, "1234 BCD"},
		{"0 read for D", []Line{{"1234 BC0", 0.9}}, "1234 BCD"},
		{"5 read for S", []Line{{"9876 5TV", 0.9}}, "9876 STV"},
		{"vowel O read for D", []Line{{"4321 OFG", 0.9}}, "4321 DFG"},
		{"bar read for 1", []Line{{"|234 BCD", 0.9}}, "1234 BCD"},
		{"tail glued to next token", []Line{{"AUTO 12 3456 XYZ", 0.9}}, "3456 XYZ"},
		{"split over two lines", []Line{{"1234", 0.95}, {"BCD", 0.9}}, "1234 BCD"},
		{"split reversed order", []Line{{"BCD", 0.9}, {"1234", 0.95}}, "1234 BCD"},
		{"frame text around", []Line{{"AUTOS LLEIDA", 0.97}, {"0772 LXK", 0.9}, {"www.autoslleida.es", 0.8}}, "0772 LXK"},
		{"provincial", []Line{{"L-1234-AB", 0.9}}, "L 1234 AB"},
		{"provincial two-letter", []Line{{"GC 4567 X", 0.9}}, "GC 4567 X"},
		{"provincial with E", []Line{{"E B 1234 XY", 0.9}}, "B 1234 XY"},
		{"not a province", []Line{{"QQ 1234 AB", 0.9}}, ""},
		{"tyre code is not a plate", []Line{{"205/55 R16 91V", 0.95}}, ""},
		{"DOT code is not a plate", []Line{{"DOT 4B2X 3423", 0.95}}, ""},
		{"too short", []Line{{"123 BC", 0.95}}, ""},
		{"vowels and Q everywhere", []Line{{"AEIOU QQQ", 0.95}}, ""},
		{"empty", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Candidates(c.lines)
			if c.want == "" {
				if len(got) != 0 {
					t.Fatalf("want none, got %+v", got)
				}
				return
			}
			if len(got) == 0 || got[0].Plate != c.want {
				t.Fatalf("best = %+v, want %q", got, c.want)
			}
			if got[0].Confidence <= 0 || got[0].Confidence > 1 {
				t.Fatalf("confidence out of range: %+v", got[0])
			}
		})
	}
}

func TestCandidatesFormat(t *testing.T) {
	if got := Candidates([]Line{{"1234 BCD", 0.9}}); got[0].Format != FormatCurrent {
		t.Errorf("format = %q", got[0].Format)
	}
	if got := Candidates([]Line{{"M-1234-AB", 0.9}}); got[0].Format != FormatProvincial {
		t.Errorf("format = %q", got[0].Format)
	}
}

func TestFixesCostConfidence(t *testing.T) {
	clean := Candidates([]Line{{"1234 BCD", 0.9}})[0].Confidence
	one := Candidates([]Line{{"I234 BCD", 0.9}})[0].Confidence
	two := Candidates([]Line{{"I234 8CD", 0.9}})[0].Confidence
	if !(clean > one && one > two) {
		t.Errorf("confidence should drop with each fix: %v %v %v", clean, one, two)
	}
}

func TestCleanReadingBeatsNoisyOne(t *testing.T) {
	// The exact reading must rank first even when a noisier variant scored a bit higher.
	got := Candidates([]Line{{"1234 BCD", 0.88}, {"I234 BCD", 0.92}})
	if got[0].Plate != "1234 BCD" {
		t.Fatalf("best = %+v", got)
	}
	if len(got) != 1 {
		t.Errorf("both readings are the same plate, want one candidate: %+v", got)
	}
}

func TestAmbiguousKeepsAlternatives(t *testing.T) {
	// Two different plates of similar score: both stay, best first.
	got := Candidates([]Line{{"1234 BCD", 0.9}, {"1284 BCD", 0.85}})
	if len(got) != 2 || got[0].Plate != "1234 BCD" || got[1].Plate != "1284 BCD" {
		t.Fatalf("got %+v", got)
	}
}

func TestEmbeddedPlateIsDiscounted(t *testing.T) {
	alone := Candidates([]Line{{"1234 BCD", 0.9}})[0].Confidence
	inside := Candidates([]Line{{"X1234BCDX", 0.9}})
	if len(inside) == 0 || inside[0].Plate != "1234 BCD" {
		t.Fatalf("got %+v", inside)
	}
	if inside[0].Confidence >= alone {
		t.Errorf("embedded %v should score below standalone %v", inside[0].Confidence, alone)
	}
}

func TestWeakCandidatesDropped(t *testing.T) {
	got := Candidates([]Line{{"1234 BCD", 0.95}, {"9999 ZZZ", 0.3}})
	for _, c := range got {
		if c.Plate == "9999 ZZZ" {
			t.Errorf("weak candidate kept: %+v", got)
		}
	}
}

func TestManyLinesBounded(t *testing.T) {
	var lines []Line
	for range 200 {
		lines = append(lines, Line{"noise text here", 0.5})
	}
	lines = append(lines, Line{"1234 BCD", 0.99})
	got := Candidates(lines)
	if len(got) == 0 || got[0].Plate != "1234 BCD" {
		t.Fatalf("got %+v", got)
	}
	if len(got) > maxOut {
		t.Errorf("too many candidates: %d", len(got))
	}
}

func TestCurrentNeverOutputsForbiddenLetters(t *testing.T) {
	inputs := []string{"1234 AEI", "0000 OOO", "1111 QQQ", "1234 ÑBC", "2468 UUU", "1357 B8O"}
	for _, in := range inputs {
		for _, c := range Candidates([]Line{{in, 0.9}}) {
			letters := strings.Fields(c.Plate)[1]
			if strings.ContainsAny(letters, "AEIOUQ") {
				t.Errorf("%q -> %q has a forbidden letter", in, c.Plate)
			}
		}
	}
}

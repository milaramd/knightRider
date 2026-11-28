package intake

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/marcel/rodi-vision/internal/schema"
)

// GroundTruth is the format of testdata/l5/<video>.gt.json, converted from
// RODI's .txt sheets with sides corrected from the .pdf reports (bea, sergi).
type GroundTruth struct {
	Video          string     `json:"video"`
	Plate          string     `json:"plate"`
	Vehicle        string     `json:"vehicle"`
	Color          string     `json:"color"`
	DurationS      float64    `json:"duration_s"`
	SideConvention string     `json:"side_convention"`
	SidesSource    string     `json:"sides_source"` // "txt" | "pdf"
	RouteTxt       string     `json:"route_txt"`
	RouteCorrected string     `json:"route_corrected"`
	Items          []GTItem   `json:"items"`
	NoDamagePDF    []string   `json:"no_damage_pdf"`
	Notes          []string   `json:"notes"`
	Mapping        *GTMapping `json:"mapping_notes,omitempty"`
}

type GTMapping struct {
	TxtToPDF map[string]*int `json:"txt_to_pdf"`
	Comment  string          `json:"comment"`
}

type GTItem struct {
	NTxt          int          `json:"n_txt"`
	NPDF          *int         `json:"n_pdf"`
	ZoneTxt       string       `json:"zone_txt"`
	ZoneCorrected string       `json:"zone_corrected"`
	Part          string       `json:"part"`
	AltParts      []string     `json:"alt_parts"`
	Side          schema.Side  `json:"side"`
	SideCorrected bool         `json:"side_corrected"`
	Position      *string      `json:"position"`
	Type          string       `json:"type"`
	DescriptionES string       `json:"description_es"`
	Seguridad     string       `json:"seguridad"`     // annotator certainty, NOT severity
	GTConfidence  float64      `json:"gt_confidence"` // Baja .2 … Alta 1.0
	PDFStatus     *string      `json:"pdf_status"`    // CONFIRMED | PENDING | null (not in PDF)
	TRanges       [][2]float64 `json:"t_ranges_s"`
	GroupID       *string      `json:"group_id"`
}

func LoadGT(path string) (*GroundTruth, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var gt GroundTruth
	if err := json.Unmarshal(b, &gt); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &gt, nil
}

// Validate checks parts/sides against the zone catalogue.
func (g *GroundTruth) Validate() error {
	z, err := schema.Zones()
	if err != nil {
		return err
	}
	if g.SideConvention != schema.SideConvention {
		return fmt.Errorf("%s: side_convention %q", g.Video, g.SideConvention)
	}
	for _, it := range g.Items {
		if _, ok := z.Part(it.Part); !ok {
			return fmt.Errorf("%s #%d: unknown part %q", g.Video, it.NTxt, it.Part)
		}
		for _, a := range it.AltParts {
			if _, ok := z.Part(a); !ok {
				return fmt.Errorf("%s #%d: unknown alt part %q", g.Video, it.NTxt, a)
			}
		}
		switch it.Side {
		case schema.Left, schema.Right, schema.Center, schema.Both:
		default:
			return fmt.Errorf("%s #%d: bad side %q", g.Video, it.NTxt, it.Side)
		}
		if _, ok := z.DamageTypes[it.Type]; !ok {
			return fmt.Errorf("%s #%d: bad type %q", g.Video, it.NTxt, it.Type)
		}
		if len(it.TRanges) == 0 {
			return fmt.Errorf("%s #%d: no time range", g.Video, it.NTxt)
		}
	}
	return nil
}

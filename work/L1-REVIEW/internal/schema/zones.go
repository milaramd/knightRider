package schema

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/marcel/rodi-vision/schemas"
)

// PartInfo is one entry of schemas/zones.json (shared with the TS frontend).
type PartInfo struct {
	Part    string                `json:"part"`
	LabelES string                `json:"label_es"`
	Sided   bool                  `json:"sided"`
	Anchors map[string][2]float64 `json:"anchors"`
}

type ZoneCatalog struct {
	Version        int               `json:"version"`
	SideConvention string            `json:"side_convention"`
	DamageTypes    map[string]string `json:"damage_types"`
	Parts          []PartInfo        `json:"parts"`
	byPart         map[string]PartInfo
}

var (
	zonesOnce sync.Once
	zones     *ZoneCatalog
	zonesErr  error
)

// Zones loads the embedded zone catalogue once.
func Zones() (*ZoneCatalog, error) {
	zonesOnce.Do(func() {
		b, err := schemas.FS.ReadFile("zones.json")
		if err != nil {
			zonesErr = err
			return
		}
		var c ZoneCatalog
		if err := json.Unmarshal(b, &c); err != nil {
			zonesErr = err
			return
		}
		c.byPart = make(map[string]PartInfo, len(c.Parts))
		for _, p := range c.Parts {
			c.byPart[p.Part] = p
		}
		zones = &c
	})
	return zones, zonesErr
}

func (c *ZoneCatalog) Part(name string) (PartInfo, bool) {
	p, ok := c.byPart[name]
	return p, ok
}

// Label builds the Spanish zone label used in RODI's sheets, e.g.
// "Paragolpes delantero, esquina izquierda" when position is "esquina".
func (c *ZoneCatalog) Label(part string, side Side, position string) (string, error) {
	p, ok := c.byPart[part]
	if !ok {
		return "", fmt.Errorf("unknown part %q", part)
	}
	label := p.LabelES
	sideES := map[Side]string{Left: "izquierda", Right: "derecha", Both: "ambos lados"}[side]
	// Gender agreement is good enough for the demo; humans edit the text.
	switch {
	case position != "" && sideES != "":
		label += ", " + position + " " + sideES
	case position != "":
		label += ", " + position
	case sideES != "":
		label += " " + sideES
	}
	return label, nil
}

// Anchor returns the top-view diagram point for a part/side, falling back to
// any anchor of the part.
func (c *ZoneCatalog) Anchor(part string, side Side) (DiagramPoint, bool) {
	p, ok := c.byPart[part]
	if !ok {
		return DiagramPoint{}, false
	}
	for _, s := range []string{string(side), string(Center), string(Both), string(Left)} {
		if a, ok := p.Anchors[s]; ok {
			return DiagramPoint{X: a[0], Y: a[1]}, true
		}
	}
	return DiagramPoint{}, false
}

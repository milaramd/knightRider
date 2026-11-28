package report

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Stored is what the DB aggregate holds per wheel: the full level results as
// JSON plus the row-level source column.
type Stored struct {
	Tyres       map[schema.WheelPos]json.RawMessage
	Tread       map[schema.WheelPos]json.RawMessage
	TyreSource  map[schema.WheelPos]string
	TreadSource map[schema.WheelPos]string
}

// InputFromStored turns DB rows into an engine Input. A wheel without rows is
// simply absent (the engine reports it as MISSING / UNKNOWN).
func InputFromStored(element string, v schema.Vehicle, st Stored, ref time.Time) (Input, error) {
	in := Input{Element: element, Vehicle: v, RefDate: ref, Lang: "es", Wheels: map[schema.WheelPos]WheelInput{}}
	for _, pos := range schema.WheelPositions {
		var wi WheelInput
		if b, ok := st.Tread[pos]; ok && len(b) > 0 {
			var t schema.TreadResult
			if err := json.Unmarshal(b, &t); err != nil {
				return in, fmt.Errorf("tread %s: %w", pos, err)
			}
			wi.Tread, wi.TreadSource = &t, st.TreadSource[pos]
		}
		if b, ok := st.Tyres[pos]; ok && len(b) > 0 {
			var t schema.TyreResult
			if err := json.Unmarshal(b, &t); err != nil {
				return in, fmt.Errorf("tyre %s: %w", pos, err)
			}
			wi.Tyre, wi.TyreSource = &t, st.TyreSource[pos]
		}
		if wi.Tread != nil || wi.Tyre != nil {
			in.Wheels[pos] = wi
		}
	}
	return in, nil
}

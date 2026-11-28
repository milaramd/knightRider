package tread

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// DefaultCalibPath is where the Saturday bench fit is written (ARCHITECTURE §7).
const DefaultCalibPath = "calib/l3.json"

// LoadCalibration reads []Calibration from path. A missing file is not an
// error (identity calibration, every method uncorrected).
func LoadCalibration(path string) ([]Calibration, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cal []Calibration
	if err := json.Unmarshal(b, &cal); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cal, nil
}

func calibIndex(cal []Calibration) map[string]Calibration {
	m := make(map[string]Calibration, len(cal))
	for _, c := range cal {
		m[c.Method] = c
	}
	return m
}

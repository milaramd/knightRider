package intake

import (
	"strings"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Part-model class handling (Carparts-seg, collapsed to side-agnostic types by
// worker/train/prepare_carparts.py). Raw 23-class names are accepted too:
// their left/right qualifier is DROPPED on purpose (ARCHITECTURE §3).

// partClassType strips Carparts-seg left/right qualifiers.
func partClassType(cls string) string {
	c := strings.ToLower(strings.TrimSpace(cls))
	c = strings.ReplaceAll(c, "-", "_")
	c = strings.ReplaceAll(c, " ", "_")
	switch c {
	case "left_mirror", "right_mirror":
		return "mirror"
	case "trunk":
		return "tailgate"
	}
	c = strings.Replace(c, "_left_", "_", 1)
	c = strings.Replace(c, "_right_", "_", 1)
	return c
}

// longitudinal position along the car, 0 = front face, 1 = rear face.
// Wheels are absent on purpose: a wheel alone cannot tell front from rear.
var partU = map[string]float64{
	"front_bumper": 0.0, "front_light": 0.03, "hood": 0.15, "front_glass": 0.30,
	"mirror": 0.38, "front_door": 0.45, "back_door": 0.62,
	"back_glass": 0.85, "back_light": 0.95, "tailgate": 0.97, "back_bumper": 1.0,
}

// Parts that belong to a face (seen head-on from FRONT/REAR) vs. a flank.
var faceClass = map[string]int{ // -1 front face, +1 rear face
	"front_bumper": -1, "front_light": -1, "hood": -1, "front_glass": -1,
	"back_bumper": +1, "back_light": +1, "tailgate": +1, "back_glass": +1,
}

var sideClass = map[string]bool{"front_door": true, "back_door": true, "mirror": true, "wheel": true}

// zonePartFor maps a model class to a zones.json part. Wheels are resolved
// later (front/rear) from frame geometry.
var zonePartFor = map[string]string{
	"front_bumper": "BUMPER_FRONT", "front_light": "HEADLIGHT", "hood": "BONNET",
	"front_glass": "WINDSHIELD", "mirror": "MIRROR", "front_door": "DOOR_FRONT",
	"back_door": "DOOR_REAR", "back_glass": "REAR_WINDOW", "back_light": "TAILLIGHT",
	"tailgate": "TAILGATE", "back_bumper": "BUMPER_REAR",
}

// damageTypeFor maps a damage-model class (CarDD names, see
// worker/train/prepare_cardd.py) to schema damage types.
func damageTypeFor(cls string) schema.DamageType {
	switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(cls)), " ", "_") {
	case "dent":
		return schema.Dent
	case "scratch":
		return schema.Scratch
	case "crack", "glass_shatter", "lamp_broken":
		return schema.Crack
	case "tire_flat":
		return schema.Other
	case "scuff":
		return schema.Scuff
	case "chip":
		return schema.Chip
	}
	return schema.Other
}

var descES = map[string]string{
	"dent": "Posible abolladura / golpe", "scratch": "Posible rayada", "crack": "Posible grieta o rotura",
	"glass_shatter": "Posible luna rota", "lamp_broken": "Posible óptica rota", "tire_flat": "Posible neumático desinflado",
}

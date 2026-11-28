// Package schemas embeds the JSON Schemas (grading contract) and the zone
// catalogue so Go code can validate and serve them without touching disk.
package schemas

import "embed"

//go:embed *.json
var FS embed.FS

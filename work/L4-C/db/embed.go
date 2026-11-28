// Package db embeds the SQL migrations so rodi-api can apply them at start-up.
package db

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS

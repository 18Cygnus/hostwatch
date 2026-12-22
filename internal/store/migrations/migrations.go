package migrations

import "embed"

//go:embed hostwatch/*.sql metrics/*.sql
var FS embed.FS

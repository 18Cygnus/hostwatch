//go:build dev

package web

import "embed"

//go:embed dev/*.js
var devScripts embed.FS

package web

import (
	"embed"
	"io/fs"
	"slices"
	"sync"
)

//go:embed all:static
var static embed.FS

var FS, _ = fs.Sub(static, "static")

var AppJS = sync.OnceValue(func() []byte {
	names, _ := fs.Glob(FS, "js/api/*.js")
	sections, _ := fs.Glob(FS, "js/[0-9][0-9]-*.js")
	names = append(names, sections...)
	parts := make([][]byte, len(names))
	for i, name := range names {
		parts[i], _ = fs.ReadFile(FS, name)
	}
	return slices.Concat(parts...)
})

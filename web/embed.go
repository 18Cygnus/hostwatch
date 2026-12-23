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
	return slices.Concat(join(FS, "js/api/*.js"), join(FS, "js/[0-9][0-9]-*.js"), join(devScripts, "dev/*.js"), join(FS, "js/boot.js"))
})

func join(fsys fs.FS, pattern string) []byte {
	names, _ := fs.Glob(fsys, pattern)
	parts := make([][]byte, len(names))
	for i, name := range names {
		parts[i], _ = fs.ReadFile(fsys, name)
	}
	return slices.Concat(parts...)
}

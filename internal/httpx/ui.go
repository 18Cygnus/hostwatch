package httpx

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

type asset struct {
	data []byte
	etag string
}

func UI(fsys fs.FS, appJS func() []byte) http.Handler {
	assets := map[string]asset{}
	add := func(name string, data []byte) {
		sum := sha256.Sum256(data)
		assets[name] = asset{data, fmt.Sprintf(`"%x"`, sum[:16])}
	}
	if fsys != nil {
		if err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := fs.ReadFile(fsys, name)
			add(name, data)
			return err
		}); err != nil {
			panic("httpx: reading the UI assets: " + err.Error())
		}
		add("js/app.js", appJS())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			WriteProblem(w, r, Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed"})
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		file, found := assets[name]
		if !found && path.Ext(name) == "" {
			name = "index.html"
			file, found = assets[name]
		}
		if !found {
			WriteProblem(w, r, Problem{Status: http.StatusNotFound, Code: "not_found"})
			return
		}
		cache := "no-cache"
		if path.Ext(name) == ".woff2" {
			cache = "public, max-age=31536000, immutable"
		}
		w.Header().Set("ETag", file.etag)
		w.Header().Set("Cache-Control", cache)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(file.data))
	})
}

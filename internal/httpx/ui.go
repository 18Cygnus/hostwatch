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

func UI(fsys fs.FS, appJS func() []byte) http.Handler {
	read := func(name string) ([]byte, error) {
		switch {
		case fsys == nil:
			return nil, fs.ErrNotExist
		case name == "js/app.js":
			return appJS(), nil
		}
		return fs.ReadFile(fsys, name)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			WriteProblem(w, r, Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed"})
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		data, err := read(name)
		if err != nil && path.Ext(name) == "" {
			name = "index.html"
			data, err = read(name)
		}
		if err != nil {
			WriteProblem(w, r, Problem{Status: http.StatusNotFound, Code: "not_found"})
			return
		}
		sum := sha256.Sum256(data)
		cache := "no-cache"
		if path.Ext(name) == ".woff2" {
			cache = "public, max-age=31536000, immutable"
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sum[:16]))
		w.Header().Set("Cache-Control", cache)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}

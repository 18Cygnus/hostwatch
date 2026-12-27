package archtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFR_UI_01_ARY106_ReleaseBinaryHoldsNoPlayground(t *testing.T) {
	const embedded = `{{$dir := .Dir}}{{range .EmbedFiles}}{{$dir}}/{{.}}{{"\n"}}{{end}}`
	files := strings.Fields(atRoot(t, "go", "list", "-deps", "-f", embedded, "./cmd/hw"))
	index := false
	for _, file := range files {
		index = index || strings.HasSuffix(file, filepath.FromSlash("web/static/index.html"))
		if strings.Contains(filepath.ToSlash(file), "/web/tools/") {
			t.Errorf("the release binary embeds %s", file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, mark := range []string{"hw-play", "play-mark", "fakeHub", "Playground"} {
			if strings.Contains(string(data), mark) {
				t.Errorf("%s holds %q of the playground", file, mark)
			}
		}
	}
	if !index {
		t.Fatalf("the list of embedded files lacks the UI: %q", files)
	}
}

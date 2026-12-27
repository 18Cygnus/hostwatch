package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func openedPorts(t *testing.T, root string) (found []string) {
	t.Helper()
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if entry.IsDir() {
			if entry.Name() == "node_modules" || within(rel, "internal/hub", "internal/devtools", "internal/testkit", "third_party") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		imports := map[string]string{}
		for _, spec := range file.Imports {
			imported, _ := strconv.Unquote(spec.Path.Value)
			name := filepath.Base(imported)
			if spec.Name != nil {
				name = spec.Name.Name
			}
			imports[name] = imported
		}
		ast.Inspect(file, func(n ast.Node) bool {
			called := false
			if call, ok := n.(*ast.CallExpr); ok {
				n, called = call.Fun, true
			}
			selector, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			receiver, _ := selector.X.(*ast.Ident)
			pkg := ""
			if receiver != nil {
				pkg = imports[receiver.Name]
			}
			standard := slices.Contains([]string{"net", "net/http", "crypto/tls"}, pkg) && slices.Contains(listeners, selector.Sel.Name)
			method := called && pkg == "" && slices.Contains([]string{"Listen", "ListenAndServe", "ListenAndServeTLS"}, selector.Sel.Name)
			if standard || method {
				at := rel + ":" + strconv.Itoa(fset.Position(selector.Pos()).Line)
				if !slices.Contains(found, at) {
					found = append(found, at)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestFR_USER_05_AC_SEC_21_OnlyTheHubOpensAPort(t *testing.T) {
	if found := openedPorts(t, filepath.Join("..", "..")); len(found) > 0 {
		t.Fatalf("a port is opened outside internal/hub: %q", found)
	}
}

func TestFR_USER_05_AC_SEC_21_EveryWayToOpenAPortIsSeen(t *testing.T) {
	for name, body := range map[string]string{
		"net.Listen":            "import \"net\"\n\nfunc F() { net.Listen(\"tcp\", \":0\") }\n",
		"aliased":               "import n \"net\"\n\nvar F = n.ListenTCP\n",
		"a unix socket":         "import \"net\"\n\nfunc F() { net.ListenUnix(\"unix\", nil) }\n",
		"http.ListenAndServe":   "import \"net/http\"\n\nfunc F() { http.ListenAndServe(\":0\", nil) }\n",
		"Server.ListenAndServe": "import \"net/http\"\n\nfunc F(s *http.Server) { s.ListenAndServe() }\n",
		"ListenConfig":          "import \"net\"\n\nfunc F(c net.ListenConfig) { c.Listen(nil, \"tcp\", \":0\") }\n",
		"tls.Listen":            "import \"crypto/tls\"\n\nvar F = tls.Listen\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for path, source := range map[string]string{"internal/cli/x.go": "package cli\n\n" + body, "internal/hub/x.go": "package hub\n\n" + body} {
				if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(path)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, path), []byte(source), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if found := openedPorts(t, dir); len(found) != 1 || !strings.HasPrefix(found[0], "internal/cli/x.go:") {
				t.Fatalf("found %q", found)
			}
		})
	}
}

func TestFR_USER_05_AC_SEC_21_ASettingNamedListenIsNotAPort(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\n\nfunc F(c struct{ Listen string }) string { return c.Listen }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if found := openedPorts(t, dir); len(found) != 0 {
		t.Fatalf("found %q", found)
	}
}

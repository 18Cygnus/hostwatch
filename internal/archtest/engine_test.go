package archtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	agentSide = 6
	testSide  = 7
)

var layers = map[string]int{
	"version": 0, "clock": 0, "ids": 0, "proto": 0, "netguard": 0, "deploy": 0, "web": 0, "store/migrations": 0,
	"config": 1, "secrets": 1, "store/sqlitex": 1,
	"store/config": 2, "store/metrics": 2, "store/readmodel": 2, "audit": 2,
	"auth": 3, "ingest": 3, "check": 3, "alert": 3, "notify": 3, "backup": 3, "heartbeat": 3, "uplink": 3,
	"httpx": 4, "api": 4, "agentapi": 4,
	"hub": 5, "cli": 5, "devtools": 5,
	"cmd":     5,
	"agent":   agentSide,
	"testkit": testSide, "archtest": testSide, "scripts": testSide,
}

var sideways = map[string]string{"backup": "backup/s3", "api": "httpx", "agentapi": "httpx"}

var agentMayImport = []string{"proto", "version", "clock"}

var thirdParty = map[string][]string{
	"github.com/oklog/ulid/v2":        {"ids"},
	"github.com/pelletier/go-toml/v2": {"config"},
	"golang.org/x/net/icmp":           {"check"},
	"golang.org/x/net/ipv4":           {"check"},
	"golang.org/x/net/ipv6":           {"check"},
	"golang.org/x/crypto":             {"secrets"},
	"golang.org/x/crypto/argon2":      {"auth"},
	"golang.org/x/mod/semver":         {"version"},
	"golang.org/x/sys/unix":           {"agent"},
	"modernc.org/sqlite":              {"store/sqlitex"},
}

var testOnlyModules = []string{"github.com/getkin/kin-openapi", "github.com/stretchr/testify"}

var dialers = map[string][]string{
	"net/http":          {"DefaultClient", "DefaultTransport", "Get", "Post", "Head", "PostForm"},
	"net":               {"Dial", "DialTimeout", "DialTCP", "DialUDP", "DialIP", "DialUnix", "ListenPacket", "ListenUDP", "ListenMulticastUDP", "ListenIP", "ListenConfig"},
	"crypto/tls":        {"Dial", "DialWithDialer"},
	"net/http/httputil": {"ReverseProxy", "NewSingleHostReverseProxy"},
	"net/smtp":          {"Dial", "SendMail"},
	"net/rpc":           {"Dial", "DialHTTP", "DialHTTPPath"},
}

var outbound = map[string][]string{
	"net/http":              {"Client", "Transport", "NewRequest", "NewRequestWithContext"},
	"net":                   {"Dialer"},
	"crypto/tls":            {"Dialer"},
	"golang.org/x/net/icmp": {"ListenPacket"},
}

var clients = map[string][]string{
	"net/http":   {"Client", "Transport"},
	"net":        {"Dialer"},
	"crypto/tls": {"Dialer"},
}

var sqlHandles = []string{"DB", "Conn", "Open", "OpenDB"}

var listeners = []string{"Listen", "ListenTCP", "ListenUDP", "ListenUnix", "ListenPacket", "ListenAndServe", "ListenAndServeTLS", "ListenIP", "ListenMulticastUDP", "ListenUnixgram"}

var wallClock = []string{"Now", "Since", "Until", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker"}

var outboundBlock = regexp.MustCompile("(?s)```outbound\n(.*?)```")

type listed struct {
	ImportPath     string
	Dir            string
	Standard       bool
	GoFiles        []string
	IgnoredGoFiles []string
	Imports        []string
	Deps           []string
}

func goCmd(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "CGO_ENABLED=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}

func layerOf(rel string) int {
	for p := rel; p != "." && p != "/"; p = filepath.Dir(p) {
		if l, ok := layers[p]; ok {
			return l
		}
	}
	return -1
}

func within(rel string, roots ...string) bool {
	return slices.ContainsFunc(roots, func(r string) bool { return rel == r || strings.HasPrefix(rel, r+"/") })
}

func importAllowed(from, to string) bool {
	f, t := layerOf(from), layerOf(to)
	switch {
	case within(from, "cmd"):
		return to == "cli"
	case t == testSide:
		return f == testSide
	case f == testSide, f == 5:
		return true
	case f == agentSide:
		return t == agentSide || slices.Contains(agentMayImport, to)
	case t == agentSide:
		return false
	case f == 0:
		return to == "version"
	case sideways[from] == to:
		return true
	}
	return t < f
}

func run(dir string, update bool) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	modOut, err := goCmd(dir, "list", "-m")
	if err != nil {
		return nil, err
	}
	mod := strings.TrimSpace(string(modOut))
	listOut, err := goCmd(dir, "list", "-tags", "dev", "-deps", "-json", "./...")
	if err != nil {
		return nil, err
	}
	binaryDeps, err := goCmd(dir, "list", "-deps", "./cmd/hw")
	if err != nil {
		return nil, err
	}
	var pkgs []listed
	standard := map[string]bool{}
	for dec := json.NewDecoder(bytes.NewReader(listOut)); dec.More(); {
		var p listed
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
		standard[p.ImportPath] = p.Standard
	}

	var out []string
	add := func(rule int, format string, args ...any) {
		out = append(out, fmt.Sprintf("rule %d: %s", rule, fmt.Sprintf(format, args...)))
	}
	local := func(path string) (string, bool) {
		if path != mod && !strings.HasPrefix(path, mod+"/") {
			return "", false
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(path, mod), "/")
		if inner, ok := strings.CutPrefix(rel, "internal/"); ok {
			return inner, true
		}
		if within(rel, "cmd", "web", "deploy", "scripts") {
			return rel, true
		}
		return "?/" + rel, true
	}
	var outboundPkgs []string

	for _, p := range pkgs {
		rel, ok := local(p.ImportPath)
		if !ok {
			continue
		}
		if layerOf(rel) < 0 {
			add(1, "%s is outside the package layout", rel)
		}
		for _, imp := range p.Imports {
			if toRel, isLocal := local(imp); isLocal {
				if !importAllowed(rel, toRel) {
					add(1, "%s must not import %s", rel, toRel)
				}
			} else if !standard[imp] && !thirdPartyAllowed(rel, imp) {
				add(1, "%s must not import %s", rel, imp)
			}
		}
		if within(rel, "agent") && slices.Contains(p.Deps, "os/exec") {
			add(4, "%s depends on os/exec", rel)
		}
		if scanned := scanFiles(dir, p, rel, add); scanned {
			outboundPkgs = append(outboundPkgs, strings.TrimPrefix(p.ImportPath, mod+"/"))
		}
	}
	for _, d := range strings.Fields(string(binaryDeps)) {
		if slices.ContainsFunc(testOnlyModules, func(m string) bool { return strings.HasPrefix(d, m) }) {
			add(9, "the hw binary depends on test-only %s", d)
		}
		if d == mod+"/internal/devtools" {
			add(10, "the hw binary without tag dev includes devtools")
		}
	}
	slices.Sort(outboundPkgs)
	return append(out, checkPrivacy(dir, outboundPkgs, update)...), nil
}

func thirdPartyAllowed(rel, imp string) bool {
	if layerOf(rel) == testSide {
		return true
	}
	for prefix, users := range thirdParty {
		if (imp == prefix || strings.HasPrefix(imp, prefix+"/")) && within(rel, users...) {
			return true
		}
	}
	return false
}

func checkPrivacy(dir string, pkgs []string, update bool) []string {
	path := filepath.Join(dir, "docs", "privacy.md")
	data, err := os.ReadFile(path)
	m := outboundBlock.FindSubmatchIndex(data)
	if err != nil || m == nil {
		return []string{"rule 11: docs/privacy.md needs a ```outbound block"}
	}
	want := strings.Join(pkgs, "\n") + "\n"
	if len(pkgs) == 0 {
		want = ""
	}
	if got := string(data[m[2]:m[3]]); got != want {
		if update {
			data = append(data[:m[2]:m[2]], append([]byte(want), data[m[3]:]...)...)
			if err := os.WriteFile(path, data, 0o644); err != nil {
				return []string{err.Error()}
			}
			return nil
		}
		return []string{fmt.Sprintf("rule 11: docs/privacy.md lists outbound packages %q, code has %q (go test ./internal/archtest -update)", strings.Fields(got), pkgs)}
	}
	return nil
}

func scanFiles(dir string, p listed, rel string, add func(int, string, ...any)) (hasOutbound bool) {
	fset := token.NewFileSet()
	for _, name := range append(slices.Clone(p.GoFiles), p.IgnoredGoFiles...) {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(p.Dir, name)
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			add(1, "%v", err)
			continue
		}
		short, _ := filepath.Rel(dir, path)
		at := func(n ast.Node) string { return fmt.Sprintf("%s:%d", short, fset.Position(n.Pos()).Line) }
		imports := map[string]string{}
		for _, spec := range file.Imports {
			ipath, _ := strconv.Unquote(spec.Path.Value)
			if !within(rel, "store") && (strings.HasPrefix(ipath, "database/sql") || strings.HasPrefix(ipath, "modernc.org/sqlite")) {
				add(2, "%s imports %s outside store", at(spec), ipath)
			}
			if ipath == "os/exec" && !within(rel, "devtools") {
				add(4, "%s imports os/exec", at(spec))
			}
			name := filepath.Base(ipath)
			if spec.Name != nil {
				name = spec.Name.Name
			}
			imports[name] = ipath
			if name == "." && rel != "netguard" && rel != "agent/client" && (dialers[ipath] != nil || outbound[ipath] != nil) {
				add(7, "%s dot-imports %s", at(spec), ipath)
			}
		}
		allowedLines := map[int]bool{}
		for _, group := range file.Comments {
			for _, c := range group.List {
				if reason, ok := strings.CutPrefix(c.Text, "//hw:allow-time-now "); ok && strings.TrimSpace(reason) != "" {
					allowedLines[fset.Position(c.Pos()).Line] = true
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if n.Kind == token.STRING && rel != "secrets" && (strings.Contains(n.Value, "master.key") || strings.Contains(n.Value, "HOSTWATCH_MASTER_KEY")) {
					add(8, "%s mentions the master key outside secrets", at(n))
				}
			case *ast.SelectorExpr:
				id, _ := n.X.(*ast.Ident)
				pkgPath := ""
				if id != nil {
					pkgPath = imports[id.Name]
				}
				used := func(set map[string][]string) bool { return slices.Contains(set[pkgPath], n.Sel.Name) }
				line := fset.Position(n.Pos()).Line
				switch {
				case pkgPath == "time" && slices.Contains(wallClock, n.Sel.Name) && rel != "clock" && !within(rel, "cmd") && !allowedLines[line] && !allowedLines[line-1]:
					add(6, "%s calls time.%s outside clock", at(n), n.Sel.Name)
				case pkgPath == "database/sql" && (n.Sel.Name == "Open" || n.Sel.Name == "OpenDB") && rel != "store/sqlitex":
					add(3, "%s opens a database handle outside store/sqlitex", at(n))
				case within(rel, "agent") && slices.Contains(listeners, n.Sel.Name):
					add(5, "%s listens for connections in the agent", at(n))
				}
				if used(dialers) && rel != "netguard" && rel != "agent/client" {
					add(7, "%s uses %s.%s outside netguard and agent/client", at(n), id.Name, n.Sel.Name)
				}
				healthcheck := short == "internal/cli/healthcheck.go" && pkgPath == "net/http" && n.Sel.Name == "Client"
				if used(clients) && !healthcheck && !within(rel, "netguard", "agent/client", "devtools") {
					add(7, "%s builds its own client with %s.%s", at(n), id.Name, n.Sel.Name)
				}
				if strings.HasSuffix(pkgPath, "/internal/netguard") && (n.Sel.Name == "PermitLoopback" || n.Sel.Name == "Simulated") && rel != "testkit" {
					add(7, "%s loosens netguard outside testkit", at(n))
				}
				if used(dialers) || used(outbound) {
					hasOutbound = true
				}
			}
			return true
		})
		if rel == "store/sqlitex" {
			for _, pos := range exposedSQLHandles(file, imports) {
				add(3, "%s exports a *sql.DB or *sql.Conn", at(pos))
			}
		}
	}
	return hasOutbound
}

func exposedSQLHandles(file *ast.File, imports map[string]string) (found []ast.Node) {
	mentions := func(n ast.Node) bool {
		hit := false
		ast.Inspect(n, func(x ast.Node) bool {
			if sel, ok := x.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && imports[id.Name] == "database/sql" && slices.Contains(sqlHandles, sel.Sel.Name) {
					hit = true
				}
			}
			return !hit
		})
		return hit
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() && mentions(d.Type) {
				found = append(found, d)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if st, ok := s.Type.(*ast.StructType); ok {
						for _, f := range st.Fields.List {
							if (len(f.Names) == 0 || slices.ContainsFunc(f.Names, (*ast.Ident).IsExported)) && mentions(f.Type) {
								found = append(found, f)
							}
						}
					} else if s.Name.IsExported() && mentions(s.Type) {
						found = append(found, s)
					}
				case *ast.ValueSpec:
					exprs := slices.Clone(s.Values)
					if s.Type != nil {
						exprs = append(exprs, s.Type)
					}
					if slices.ContainsFunc(s.Names, (*ast.Ident).IsExported) && slices.ContainsFunc(exprs, func(e ast.Expr) bool { return mentions(e) }) {
						found = append(found, s)
					}
				}
			}
		}
	}
	return found
}

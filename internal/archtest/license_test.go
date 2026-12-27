package archtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	licenceName = regexp.MustCompile(`(?i)^(licen[cs]e|copying)(\.(txt|md))?$`)
	permissive  = regexp.MustCompile(`(?i)permission is hereby granted, free of charge|redistribution and use in source and binary forms|apache license version 2\.0|permission to use, copy, modify, and(/or)? distribute|sil open font license`)
	refused     = regexp.MustCompile(`(?i)gnu (affero |lesser |library )?general public|mozilla public license|eclipse public license|common development and distribution|server side public license|business source license|commons clause|creative commons|elastic license`)
)

func licenceProblem(path string) string {
	text, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	words := strings.ReplaceAll(strings.Join(strings.Fields(string(text)), " "), "License, Version", "License Version")
	if found := refused.FindString(words); found != "" {
		return path + " names " + found
	}
	if !permissive.MatchString(words) {
		return path + " is not a licence this test knows as permissive"
	}
	return ""
}

func unlicensed(t *testing.T, dir, command string) (problems []string) {
	t.Helper()
	for _, arch := range []string{"amd64", "arm64"} {
		list := exec.Command("go", "list", "-deps", "-f", "{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}\t{{.Module.Dir}}\t{{.Dir}}{{end}}{{end}}", command)
		list.Dir = dir
		list.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch, "GOFLAGS=", "GOWORK=off")
		out, err := list.Output()
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(out)) {
			parts := strings.Split(strings.TrimSpace(line), "\t")
			if len(parts) != 3 {
				continue
			}
			module, root, at := parts[0], parts[1], parts[2]
			licensed := false
			for ; strings.HasPrefix(at, root); at = filepath.Dir(at) {
				entries, err := os.ReadDir(at)
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range entries {
					if !entry.IsDir() && licenceName.MatchString(entry.Name()) {
						licensed = licensed || at == root
						if problem := licenceProblem(filepath.Join(at, entry.Name())); problem != "" {
							problems = append(problems, module+": "+problem)
						}
					}
				}
			}
			if !licensed {
				problems = append(problems, module+" has no licence file")
			}
		}
	}
	slices.Sort(problems)
	return slices.Compact(problems)
}

func TestNFR_20_EveryModuleInTheBinaryHasAPermissiveLicence(t *testing.T) {
	if problems := unlicensed(t, filepath.Join("..", ".."), "./cmd/hw"); len(problems) > 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
}

func TestNFR_20_EveryFontAndIconSetInTheBinaryHasAPermissiveLicence(t *testing.T) {
	static := filepath.Join("..", "..", "web", "static")
	fonts, err := filepath.Glob(filepath.Join(static, "fonts", "*.woff2"))
	if err != nil || len(fonts) == 0 {
		t.Fatal(fonts, err)
	}
	licences := []string{filepath.Join(static, "Lucide-LICENSE.txt")}
	for _, font := range fonts {
		licences = append(licences, strings.TrimSuffix(font, ".woff2")+"-OFL.txt")
	}
	for _, licence := range licences {
		if problem := licenceProblem(licence); problem != "" {
			t.Error(problem)
		}
	}
}

func TestNFR_20_ALicenceThatIsNotPermissiveIsRefused(t *testing.T) {
	const mit = "Permission is hereby granted, free of charge, to any person\n"
	for name, c := range map[string]struct {
		files   map[string]string
		refused bool
	}{
		"MIT":                   {map[string]string{"dep/LICENSE": mit}, false},
		"BSD":                   {map[string]string{"dep/LICENSE": "Redistribution and use in source and binary\nforms, with or without modification\n"}, false},
		"Apache":                {map[string]string{"dep/LICENSE.txt": "   Apache License\n   Version 2.0, January 2004\n"}, false},
		"ISC":                   {map[string]string{"dep/COPYING": "Permission to use, copy, modify, and/or distribute this software\n"}, false},
		"GPL":                   {map[string]string{"dep/LICENSE": "GNU GENERAL PUBLIC LICENSE\nVersion 3\n"}, true},
		"AGPL":                  {map[string]string{"dep/LICENSE": "GNU AFFERO GENERAL PUBLIC LICENSE\n"}, true},
		"MPL":                   {map[string]string{"dep/LICENSE": "Mozilla Public License Version 2.0\n"}, true},
		"MIT with a clause":     {map[string]string{"dep/LICENSE": mit + "Commons Clause License Condition\n"}, true},
		"words of its own":      {map[string]string{"dep/LICENSE": "All rights reserved.\n"}, true},
		"no licence":            {map[string]string{"dep/README": mit}, true},
		"a part of another":     {map[string]string{"dep/LICENSE": mit, "dep/inner/LICENSE": "GNU LESSER GENERAL PUBLIC LICENSE\n"}, true},
		"a part that is unused": {map[string]string{"dep/LICENSE": mit, "dep/other/LICENSE": "GNU GENERAL PUBLIC LICENSE\n"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				"go.mod":           "module example.test/app\n\ngo 1.27\n\nrequire example.test/dep v0.0.0\n\nreplace example.test/dep => ./dep\n",
				"main.go":          "package main\n\nimport \"example.test/dep/inner\"\n\nfunc main() { inner.F() }\n",
				"dep/go.mod":       "module example.test/dep\n\ngo 1.27\n",
				"dep/inner/dep.go": "package inner\n\nfunc F() {}\n",
			}
			for path, body := range c.files {
				files[path] = body
			}
			for path, body := range files {
				path = filepath.Join(dir, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if problems := unlicensed(t, dir, "."); len(problems) > 0 != c.refused {
				t.Fatalf("refused %v, found %q", c.refused, problems)
			}
		})
	}
}

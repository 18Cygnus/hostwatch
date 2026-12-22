package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

const committed = "../../internal/api/routes_gen.go"

func spec(exts ...string) []byte {
	return []byte("openapi: 3.1.0\ninfo: {title: t, version: \"1\"}\npaths:\n  /b:\n    get:\n      operationId: getB\n      responses: {\"200\": {description: ok}}\n      " +
		strings.Join(exts, "\n      ") + "\n")
}

var allExts = []string{"x-hw-min-role: viewer", "x-hw-session-only: false", "x-hw-token-scope: read", "x-hw-rate-limit: default"}

func TestFR_AUTH_08_H1_10_GeneratedRoutesAreCurrentAndDeterministic(t *testing.T) {
	data, err := os.ReadFile("../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(committed)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		got, err := generate(data)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatal("internal/api/routes_gen.go is stale; run go generate ./internal/api")
		}
	}
}

func TestFR_AUTH_08_H1_10_OperationWithoutAnExtensionFails(t *testing.T) {
	out, err := generate(spec(allExts...))
	if err != nil || !bytes.Contains(out, []byte(`{"GET", "/b", "getB", "viewer", false, "read", "default"},`)) {
		t.Fatalf("complete operation: %v\n%s", err, out)
	}
	for i, ext := range allExts {
		name, _, _ := strings.Cut(ext, ":")
		t.Run(name, func(t *testing.T) {
			rest := append(append([]string{}, allExts[:i]...), allExts[i+1:]...)
			for _, exts := range [][]string{rest, append(rest, name+": [1]")} {
				if _, err := generate(spec(exts...)); err == nil || !strings.Contains(err.Error(), name) {
					t.Fatalf("error %v, want it to name %s", err, name)
				}
			}
		})
	}
}

func TestFR_AUTH_07_2_TokenScopeOutsideTheContractListFails(t *testing.T) {
	for scope, ok := range map[string]bool{"none": true, "read": true, "write": true, "Write": false, "admin": false, `""`: false} {
		_, err := generate(spec("x-hw-min-role: viewer", "x-hw-session-only: false", "x-hw-token-scope: "+scope, "x-hw-rate-limit: default"))
		if ok != (err == nil) || !ok && !strings.Contains(err.Error(), "x-hw-token-scope") {
			t.Errorf("scope %s: %v", scope, err)
		}
	}
}

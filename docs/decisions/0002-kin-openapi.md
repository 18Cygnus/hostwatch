# 0002 kin-openapi for contract tests

Status: accepted.

## Context

`internal/proto` holds hand-written wire types for `agentEnroll` and `agentPush`. A test has to fail when a field name, type, required flag or nullability differs from `spec/openapi.yaml`, so it needs an OpenAPI 3.1 loader. The standard library has no YAML parser. `kin-openapi` is the default for contract tests in build plan section 3.4.

## Decision

| Dependency | Used by | Version | License | Symbols in the binary |
|---|---|---|---|---|
| `github.com/getkin/kin-openapi` | `_test.go` files only | v0.154.0 | MIT | none |

It brings `go-openapi/jsonpointer`, `go-openapi/swag/jsonname`, `santhosh-tekuri/jsonschema` and `go.yaml.in/yaml/v4` (Apache-2.0) and `golang.org/x/text` (BSD-3-Clause), also test-only.

## Consequences

- Archtest rule 9 fails the build if `cmd/hostwatch` ever depends on it, and rule 1 keeps the production side of `proto` on the standard library and `version`.
- `proto` encodes and decodes with `encoding/json/v2`, which rejects duplicate keys, invalid UTF-8 and trailing data and matches names case-sensitively. Agent code must marshal wire types with the same package, so that a nil `samples` slice (a pure heartbeat) is sent as `[]`.

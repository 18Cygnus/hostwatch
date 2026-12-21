# 0001 F1 dependencies

Status: accepted.

## Context

F1 adds the first packages that need third-party code: `ids` (prefixed ULIDs), `config` (`hub.toml`) and the lint step of `make check`. The defaults come from build plan section 3.4. NFR-02 caps the hub binary at 40 MiB, so every dependency records its size.

## Decision

| Dependency | Used by | Version | License | Binary size (linux/amd64, `-s -w`, CGO off) |
|---|---|---|---|---|
| `github.com/oklog/ulid/v2` | `internal/ids` only | v2.1.2 | Apache-2.0 | +240 KiB over the 1.45 MiB baseline |
| `github.com/pelletier/go-toml/v2` | `internal/config` only | v2.4.3 | MIT | +290 KiB |
| `honnef.co/go/tools/cmd/staticcheck` | `make staticcheck`, run with `go run`, not in `go.mod` | v0.8.2 (2026.2.2) | MIT | none, never linked |

The two runtime dependencies together add about 700 KiB. The archtest rules enforce which packages may import them, and refuse any other third-party import until an ADR adds it to the list in `internal/archtest`.

## Consequences

- Other defaults from section 3.4 (`modernc.org/sqlite`, `x/crypto`, `x/net`, `x/sys`) are not added yet. The package that first imports one writes its ADR with the measured size and updates the archtest allow-list.
- `kin-openapi` and `testify` stay out of the binary (archtest rule 9). `testkit` is on the test side and may import any third party, because no production package may import it; the ADR of the package that adds the dependency still records its license and size.
- Dependabot keeps `go.mod` current. The staticcheck pin in the Makefile is bumped by hand.

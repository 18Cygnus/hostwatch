# AGENTS.md

Rules for any coding agent working in this repository.

## Design spec

The design spec (PRD, data model, API, agent protocol, threat model, deployment, build plan) is not in this repository. Agents on the owner's machine read it at `~/Study/prototypes/vps-dashboard/spec/`. Every reference below to `spec/10-build-plan.md` means `~/Study/prototypes/vps-dashboard/spec/10-build-plan.md`. If this file and the spec disagree, the spec wins and this file gets fixed.

The in-repo `spec/` holds only the machine contracts the code reads: `openapi.yaml`, `schema-hostwatch.sql` and `schema-metrics.sql`.

The local spec is the source of the three contracts: `make spec-sync` copies them from `SPEC_DIR` (default `~/Study/prototypes/vps-dashboard/spec`) into `spec/`, and `make spec-check`, part of `make check`, fails when they differ and is skipped when `SPEC_DIR` does not exist.

## Source of truth

- The design spec is the contract. Read the FR and AC entries for your task before writing code.
- Code packages never edit the in-repo `spec/`, and never edit `spec/openapi.yaml`. The one exception is the schema: until the first tagged release, `spec/schema-hostwatch.sql` or `spec/schema-metrics.sql` change in the same PR as the matching `0001_init.sql` edit, with lead approval (build plan 2.4). Any other spec change is reviewed by the owner.
- If a requirement contradicts another or cannot be tested, stop on that part and ask the coordinator, naming the requirement ID. Do not pick an answer silently.
- Do not cut features on your own. If you run out of time, report it.

## Before every commit

- `make check` must pass. Do not commit on red.
- `make check` runs gofmt, `go mod tidy -diff`, vet, staticcheck, `govulncheck` (needs network, so it runs outside the offline namespace and fails on reachable vulnerabilities), `go test -race` without network (`unshare -rn`, override with `OFFLINE=` where it is unavailable), the timing and kill tests again without `-race` (names matching `_Timing_` or `_H3_02_`; the writer timing test keeps its databases in `/dev/shm`, `HW_TIMING_DIR` moves them to a real disk), the architecture tests in `internal/archtest`, `scripts/ui-diff`, `spec-check` and the linux amd64 and arm64 builds. A test in `scripts/gen-routes` fails when `internal/api/routes_gen.go` is stale; `go generate ./internal/api` rewrites it. `scripts/ui-lint`, another build plan 2.8 gate, joins it with the first UI package. `scripts/fr-coverage` reads the local spec and is not part of `make check`.
- A performance claim (faster, fewer allocations) comes with `benchstat` output: save two `go test -bench` runs to files and compare them with `make benchcmp OLD=old.txt NEW=new.txt`.
- Before opening or updating a PR, run the pstack `no-comments` skill (Comment Sicko) on the diff and fix what it accepts.
- Pull requests stay small. The soft limit is about 800 lines of production code. Split anything larger.
- The PR description lists the FR IDs covered, the tests that prove them, the `make check` output, and every deviation from the spec.

## Code style

- No comments in code. No line comments, no block comments, no doc comments on packages or identifiers. Names, types and tests carry the meaning. Allowed only where tooling needs them: `//go:build`, `//go:embed`, `//go:generate` and other directives, and the `// Code generated ... DO NOT EDIT.` header of generated files. The same applies to the Makefile, CI yaml and other config: no explanatory comments.
- Follow the pstack principles: the laziness protocol (least code and complexity for the result, prefer deletion, flat call hierarchy), subtract before you add, minimize reader load, type system discipline (make illegal states unrepresentable), fix root causes.
- When two solutions meet the same tests, the one with fewer lines wins. No speculative abstractions, layers, options or helpers used once.

## Work method

- One work package, one agent, one branch. Each package owns its directory. Shared files follow build plan section 2, item 7.
- Tests first. Read the "Test" block of the FR, write a failing test, then the code. Test names carry the requirement ID, for example `TestFR_ALERT_04_PendingToFiring` or `TestAC_SEC_07_ConcurrentBootstrap`.

## Module and layout

- Single Go module `github.com/18cygnus/hostwatch` (lowercase owner on purpose), `go 1.27`. No nested modules.
- The directory layout is build plan section 3.1: `cmd/hw/`, `internal/<package>/`, `web/`, `deploy/`, `spec/`, `scripts/`, `docs/`. Do not create packages outside that tree without an ADR.
- Import layers (L0 to L5, plus the separate agent side) follow section 3.2. Imports only go down. Domain packages do not import each other.
- `cmd/hw/main.go` stays thin and calls into `internal/`.
- `web/app.html` is the final prototype and `web/static` was generated from it by `scripts/ui-import`. UI changes are made in `web/static` and recorded in `web/CHANGES.md`, and `scripts/ui-diff` fails otherwise. `ui-import` overwrites `web/static/js`, so do not run it over later changes. Playwright tests live in `web/tools/e2e` (`make ui-e2e`).
- Migrations live only in `internal/store/migrations/`, never in a root `migrations/` folder.

## Dependencies

- Default choices are in build plan section 3.4. Stdlib first: `net/http`, `log/slog`. SQLite is `modernc.org/sqlite` with no CGO.
- A new dependency, or a change from a default, needs an ADR in `docs/decisions/NNNN-<name>.md` with the reason, the binary size impact and the license. The license must be permissive.
- Releases build with `CGO_ENABLED=0` for linux/amd64 and linux/arm64. The binary must stay under 40 MiB (NFR-02).

## Privacy and secrets

- No telemetry, no analytics, no phone-home. Every outbound call the hub makes goes through `netguard` and is documented in `docs/privacy.md`.
- No tokens, keys or credentials in the repo, logs or fixtures. Fixtures use obviously fake values such as `hwe_TESTTESTTEST...`.

## Tooling

- Go dev tools (`staticcheck`, `govulncheck`, `benchstat`) are `tool` directives in `go.mod` and run as `go tool <name>`. Do not `go install` them, and they never enter the binary.
- Use headless browsers only when a task needs one, one at a time, and close them as soon as you are done. One headless Chrome uses about 1 GB of RAM.
- Delete temp folders with `find <dir> -delete`, never `rm -r` or `rm -rf`.

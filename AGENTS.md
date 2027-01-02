# AGENTS.md

Rules for any coding agent working in this repository.

## Design spec

The design spec (PRD, data model, API, agent protocol, threat model, deployment, build plan) is not in this repository. Agents on the owner's machine read it at `~/Study/prototypes/vps-dashboard/spec/`. Every reference below to `spec/10-build-plan.md` means `~/Study/prototypes/vps-dashboard/spec/10-build-plan.md`. If this file and the spec disagree, the spec wins and this file gets fixed.

The in-repo `spec/` holds only the machine contracts the code reads: `openapi.yaml`, `schema-hostwatch.sql` and `schema-metrics.sql`.

The local spec is the source of the three contracts: `make spec-sync` copies them from `SPEC_DIR` (default `~/Study/prototypes/vps-dashboard/spec`) into `spec/`, and `make spec-check`, part of `make check`, fails when they differ and is skipped when `SPEC_DIR` does not exist.

## Source of truth

- The design spec is the contract. Read the FR and AC entries for your task before writing code.
- Code packages never edit the in-repo `spec/`, and never edit `spec/openapi.yaml`. The one exception is the schema, with lead approval (build plan 2.4). Since `v0.1.0-alpha.1` both `0001_init.sql` are frozen and a test compares their hashes: a schema change is a new migration, in the same PR as the matching change of `spec/schema-hostwatch.sql` or `spec/schema-metrics.sql`. A `hostwatch.db` migration also needs the backup before upgrade, or a set-up hub refuses to start; `scripts/db-fixture` made the `alpha.1` database that the test opens. Any other spec change is reviewed by the owner.
- If a requirement contradicts another or cannot be tested, stop on that part and ask the coordinator, naming the requirement ID. Do not pick an answer silently.
- Do not cut features on your own. If you run out of time, report it.

## Before every commit

- `make check` must pass. Do not commit on red.
- `make check` runs gofmt, `go mod tidy -diff`, vet, staticcheck, `govulncheck` (needs network, so it runs outside the offline namespace and fails on reachable vulnerabilities), `go test -race` without network (`unshare -rn`, override with `OFFLINE=` where it is unavailable), the whole of `internal/alert` again without `-race` (its tests that use one goroutine are skipped under `-race`, so a new one calls `oneGoroutine`), the timing and kill tests of the other packages again without `-race` (names matching `_Timing_`, `_H3_02_` or `_L2_02_`; the writer timing test keeps its databases in `/dev/shm`, `HW_TIMING_DIR` moves them to a real disk), the architecture tests in `internal/archtest`, `scripts/ui-diff`, `spec-check` and the linux amd64 and arm64 builds. `make test-homes`, also part of it, plays outages of the hub's internet, and outside addresses that die one by one, in random homes whose truth is known (`ARY110` in `internal/hub`) without `-race`; `fuzz.yml` plays 5000 more of each every week, and a failure prints the seed for `WORLD_SEED=<n> WORLD_RUNS=1`. It needs no Node. A test in `scripts/gen-routes` fails when `internal/api/routes_gen.go` is stale; `go generate ./internal/api` rewrites it. The race detector leaves the packages in `C_AS_GO` (SQLite and its C library, translated to Go) uninstrumented, which halves the time of the database tests. Leaving out every `modernc.org` package made the detector report races inside `encoding/json`, because the linker may keep the uninstrumented copy of a generic function (`modernc.org/sqlite` uses `sync.Map`). A package joins that list only if the whole suite stays free of such reports. `scripts/fr-coverage` reads the local spec and is not part of `make check`.
- `make sec` runs `scripts/sec-matrix`: every test with `AC_SEC_nn` in its name, in Go and in `web/tools/test`, and one row for each of AC-SEC-01 to 22. It fails when a row has no passing test, when such a test fails, or when the tests that passed are not the ones in `scripts/sec-matrix.txt`, so a skipped, removed or renamed one is seen; `scripts/sec-matrix --update` rewrites that list. A test that guards one of them carries the number in its name. It needs Node, and CI runs it as the job `sec`.
- `make ui-check` must also pass before a commit that changes `web/`, `scripts/ui-*`, `scripts/gen-api-types` or `spec/openapi.yaml`. It runs `scripts/ui-lint`, the types of `web/static/js/api` (`scripts/gen-api-types` and `tsc`), `scripts/ui-names` (no release script may use a name only a dev build has) and the node tests in `web/tools/test`. It needs Node 24 and runs `npm ci` in `web/tools`. CI runs both targets on every PR.
- `codeql.yml` runs CodeQL (`security-extended`) over Go and JavaScript on every PR, every push to `main` and once a week, beside CI and outside `check`; like Go tests, `web/tools/test` and `web/tools/e2e` are not scanned.
- CI splits the two targets into the jobs `lint`, `test` (one per `SHARD_*` in the Makefile), `test-extra`, `test-homes`, `build`, `ui` and `sec`, gated by `check`; a new package lands in shard `rest`. The job `changes` (`scripts/hub-changed`) skips them all when a pull request into `main` or a push to it touches only `client/` and no Go file, and `check`, which the rules of `main` require, still answers. A tag always runs them. Only pushes to `main` save the Go caches.
- Long or heavy tests: `gh workflow run heavy.yml -f ref=<branch or full sha> -f command='<bash>' [-f minutes=30]`, then `gh run watch <id> --exit-status` and `gh run download <id> -n out`. The command runs as an unprivileged user; `out/` and the log are public.
- A tag `vX.Y.Z`, `vX.Y.Z-alpha.N` or `vX.Y.Z-rc.N` on `main` releases through `.github/workflows/release.yml`; only the owner or lead pushes tags. The version needs a `## X.Y.Z` heading in `CHANGELOG.md` and the same number in `README.md` and `deploy/docker/compose.hub.yaml`.
- `hw dev` (`make build-dev`) exists only under the `dev` build tag. `make check` tests the whole module without the tag, as it is released, and `DEV_PACKAGES` once more with it.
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
- `web/` is the source of the UI. `web/app.html` is the final prototype, kept for `scripts/ui-diff`: a style change in `web/static/css/app.css` is recorded in `web/CHANGES.md`. Markup is built only with the `html` tag (`scripts/ui-lint`). Demo data lives in `web/dev`, which only a `-tags dev` build embeds. A page whose backend has not merged is listed in `PENDING` (`web/static/js/04-state-routing.js`), and the package that brings the backend removes its line. Playwright tests live in `web/tools/e2e` (`make ui-e2e`), with Chromium screenshots of the dev build in `web/tools/e2e/baseline`, made in the CI image.
- Migrations live only in `internal/store/migrations/`, never in a root `migrations/` folder.

## Desktop client

- `client/` is a Cargo workspace for the desktop app, apart from the Go module. `make -C client check` runs formatting, the borders below, `cargo deny`, clippy, the tests and the build; `client.yml` runs the same on Linux when `client/`, `spec/openapi.yaml` or the workflow changes. It is not a required check, so read it before a merge.
- `hw-state` holds data types and rules. It is `no_std` and is built for a target without an operating system, so neither it nor its dependencies can open a socket or a file or read a clock: time comes in as an argument. `RULES.md` in it lists every rule with the web line it came from, and a changed rule changes that list. `tests/worlds` plays 10,000 random worlds, and a failure prints the seed for `WORLD_SEED=<n>`. `make -C client states rows` compares its rows with those of the web for every playground state.
- The network, the session and the threads belong in `hw-core`, which does not know Rune. It sends what the web sends: the cookie, `X-CSRF-Token` and `Origin`. An answer that is not from a hub is never believed, a redirect is never followed, and a write is never sent twice. `unsafe` is forbidden in the whole workspace.
- A password or a session is a `Secret`, which is wiped and cannot be printed. `tests/net/password.rs` searches the memory of a running app for the password, on Linux. `tests/net/fake.rs` is a hub over real sockets with the faults of a bad network, and `hw-lab/tests/app.rs` runs the app against released hubs.
- `desktop` is the only crate that knows Rune: one module per screen in `screens`, and the parts they share in `kit`.
- `desktop/src/device` owns what lives as long as the app: tray, notifications, wallet, settings and the one way out. Quit goes through `request_quit`, never `quit`. A debug build reads tray state and notices from the named pipe in `HW_DEVICE_FEED`.
- `client/compare/` says whether a screen of the app equals the web version (`FORMAT.md`). `inventory.yml` fails when the web gains a page, action, shortcut, state, dialog, banner, operation or file that `map.mjs` gives no package; only the lead changes `limits.toml`.
- `hw-lab` is never released. `cargo run -p hw-lab -- hub [VERSION | latest | main | PATH]` starts a hub with sample data on Linux and prints its address and a token. The tests start 0.1.1 and the latest release, never only `main`.
- Rune is pinned to one commit in `client/Cargo.toml`, and `rust-toolchain.toml` follows the version that commit asks for.

## Playground

- `make play` serves the UI of this checkout over a fake hub at http://127.0.0.1:5173/app.html. None of it is in a release.
- A new screen, or a new way a screen can look, is one entry in `web/tools/play/states.mjs`: `label`, `shows`, `hash`, `apply`, `then`.
- `apply` changes the data of the fake hub, `then` clicks and types to get to the view, `shows` is the text that proves it is there.
- The fake hub (`web/tools/test/fakehub.mjs`) is the one the tests use, and every answer the playground gets follows `spec/openapi.yaml`.
- `web/tools/test/play.test.mjs` fails when a screen has no state of its own, a state does not show its text, or an answer leaves the contract.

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

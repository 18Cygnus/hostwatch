# 0002 SQLite driver

Status: accepted.

## Context

F2 adds `internal/store/sqlitex`, the storage layer of the hub. The default from build plan section 3.4 is `modernc.org/sqlite` without CGO, pinned at v1.64.0 (SQLite 3.54.1) by spike SP2. NFR-02 caps the hub binary at 40 MiB.

## Decision

Use `modernc.org/sqlite` v1.64.0, imported only by `internal/store/sqlitex`. No other direct dependency. `modernc.org/libc` must stay at the exact version that `modernc.org/sqlite` lists in its `go.mod`, so the two are only upgraded together.

| Module | Version | License |
|---|---|---|
| `modernc.org/sqlite` | v1.64.0 | BSD-3-Clause, SQLite itself is public domain |
| `modernc.org/libc` | v1.80.1 | BSD-3-Clause |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause |
| `github.com/dustin/go-humanize` | v1.1.0 | MIT |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause |
| `github.com/mattn/go-isatty` | v0.0.24 | MIT |
| `github.com/ncruces/go-strftime` | v1.1.0 | MIT |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |

## Size

Method: build `make build-all` with a throwaway file in `internal/cli` that calls `sqlitex.Open`, `Reader.Do`, `Reader.VacuumInto` and `Writer.Do`, then compare with the build without it. Go 1.27.5.

| Binary (CGO off, stripped) | Without | With | Growth |
|---|---|---|---|
| linux/amd64 | 1,519,776 B | 7,721,120 B | 6,201,344 B (5.9 MiB) |
| linux/arm64 | 1,573,024 B | 7,471,264 B | 5,898,240 B (5.6 MiB) |

The growth includes the standard library code the driver and `sqlitex` pull in, such as `database/sql`.

## Consequences

- The binary stays pure Go and cross-compiles to both release architectures.

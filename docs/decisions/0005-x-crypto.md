# 0005 golang.org/x/crypto for secret encryption

Status: accepted.

## Context

F3 encrypts the stored secrets with XChaCha20-Poly1305 (NFR-14, data model section 2). The standard library has no XChaCha20-Poly1305, and hostwatch does not write its own cryptography. `golang.org/x/crypto` is the default in build plan section 3.4.

## Decision

| Dependency | Used by | Version | License | Symbols in the binary (linux/amd64, CGO off) |
|---|---|---|---|---|
| `golang.org/x/crypto/chacha20poly1305` | `internal/secrets` only | v0.62.0 | BSD-3-Clause | about 36 KiB |

Method: build `cmd/hostwatch` unstripped with a throwaway file in `internal/cli` that calls `secrets.Create`, `Key.Seal` and `Key.Open` with `secrets.S3Secret()`, then sum `go tool nm -size` for the `golang.org/x/crypto` symbols.

The stripped binary (`-trimpath -ldflags '-s -w'`) of this package is 2,740,384 B on amd64 and 2,621,600 B on arm64, up from 1,519,776 B and 1,573,024 B. Most of that is `master-key show` pulling in `internal/config` and the standard library behind it, which the hub needs anyway. With `Seal` and `Open` linked as well it is 2,822,304 B on amd64.

## Consequences

- Nonces and keys come from `crypto/rand`.
- The published XChaCha20-Poly1305 test vector runs through `secrets.Key.Open`.
- `govulncheck` covers the module in `make check`.

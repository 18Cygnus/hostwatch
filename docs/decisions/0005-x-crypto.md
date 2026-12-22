# 0005 golang.org/x/crypto for secret encryption and password hashing

Status: accepted.

## Context

F3 encrypts the stored secrets with XChaCha20-Poly1305 (NFR-14, data model section 2). The standard library has no XChaCha20-Poly1305, and hostwatch does not write its own cryptography. `golang.org/x/crypto` is the default in build plan section 3.4.

## Decision

| Dependency | Used by | Version | License | Symbols in the binary (linux/amd64, CGO off) |
|---|---|---|---|---|
| `golang.org/x/crypto/chacha20poly1305` | `internal/secrets` only | v0.62.0 | BSD-3-Clause | about 36 KiB |
| `golang.org/x/crypto/argon2` (with `blake2b`) | `internal/auth` only | v0.62.0 | BSD-3-Clause | about 45 KiB |

Method: build `cmd/hw` unstripped with a throwaway file in `internal/cli` that calls `secrets.Create`, `Key.Seal` and `Key.Open` with `secrets.S3Secret()`, sum `go tool nm -size` for the `golang.org/x/crypto` symbols, and subtract the same sum for a build without this package (the standard library vendors part of `x/crypto`).

The stripped binary (`-trimpath -ldflags '-s -w'`) is 11,964,576 B on amd64 and 11,272,352 B on arm64, up from 11,915,424 B and 11,206,816 B without this package. With `Seal` and `Open` linked as well it is 12,009,632 B on amd64.

S1 adds `argon2` for argon2id password hashes (FR-AUTH-05, build plan 3.4): the standard library has none, and bcrypt truncates at 72 bytes and is not memory hard. With the S1 routes linked in, on main with the A2 agent and the U1 UI, the stripped binary is 13,729,952 B on amd64 and 12,910,752 B on arm64, up from 13,410,464 B and 12,648,608 B without S1.

## Consequences

- Nonces and keys come from `crypto/rand`.
- The published XChaCha20-Poly1305 test vector runs through `secrets.Key.Open`.
- `govulncheck` covers the module in `make check`.

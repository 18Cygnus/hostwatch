# 0008 golang.org/x/net/icmp for ping checks

Status: accepted.

## Context

A ping check sends an ICMP echo request from an unprivileged ping socket, or from a raw socket with `CAP_NET_RAW` (FR-CHECK-05). The standard library has no way to build or read ICMP messages and cannot open a ping socket through `net`. `golang.org/x/net/icmp` is the default in build plan section 3.4.

## Decision

| Dependency | Used by | Version | License |
|---|---|---|---|
| `golang.org/x/net/icmp` (with `ipv4`, `ipv6`) | `internal/check` only | v0.65.0 | BSD-3-Clause |

The `golang.org/x/net` symbols add about 31 KiB to `cmd/hw` (linux/amd64, CGO off).

Nothing calls `internal/check` yet, so the released binary does not change. With a throwaway call to `Probe` in `internal/hub`, the stripped binary goes from 14,946,464 B to 15,138,976 B on amd64 (+188 KiB) and from 13,959,328 B to 14,155,936 B on arm64 (+192 KiB). That figure also holds `internal/check`, `internal/netguard` and the parts of the standard HTTP client that nothing else linked yet.

## Consequences

- The architecture test lets `internal/check` alone import `golang.org/x/net/icmp`.
- A ping check needs `net.ipv4.ping_group_range` to include the group of the hub, or `CAP_NET_RAW`.
- `govulncheck` covers the module in `make check`.

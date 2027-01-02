# 0013 The desktop client: Rust and Rune in client/

Status: accepted.

## Context

The owner wants a desktop app with a tray icon and notifications, for Linux first. It lives in this repository, outside the tree of the Go module.

## Decision

`client/` is a Cargo workspace of four crates. The direct dependencies:

| Package | Version | License | Used for |
|---|---|---|---|
| `rune`, `rune-notify`, `rune-dbus` | git, commit `4f880ae1` | MIT, the bundled Inter font OFL-1.1 | the window, tray, notifications and asking the wallet whether it is locked, in `desktop` only |
| `reqwest` with `rustls` | 0.13 | MIT or Apache-2.0 | HTTPS to the hub, with the certificates of the system |
| `tokio` | 1 | MIT | the runtime under `reqwest` |
| `rustls` | 0.23 | MIT, Apache-2.0 or ISC | already under `reqwest`, named to tell which certificate fault stopped a connection |
| `bytes`, `zeroize` | 1 | MIT or Apache-2.0 | already under `reqwest`, named so that the password is wiped once it was sent |
| `rustix` | 1 | MIT or Apache-2.0 | no core dumps, without `unsafe` of our own |
| `signal-hook` | 0.4 | MIT or Apache-2.0 | leaving in order when the session ends, in `desktop` only |
| `serde`, `serde_json` | 1 | MIT or Apache-2.0 | reading answers |
| `jiff` with its copy of the time zone database | 1 | MIT or Unlicense | times in the zone of the hub. It works without an operating system, which `hw-state` requires |
| `anyhow`, `tempfile`, `png`, `rcgen`, `tokio-rustls` | | MIT or Apache-2.0 | the lab and the tests, never released |

Rune has no releases to depend on, so it is pinned to a commit, the one the trials of 2 January 2027 ran on.

`cargo deny` refuses a license that is not on the permissive list in `client/deny.toml`, a known vulnerability, and a source other than crates.io and the Rune repository.

Binary size: 0 bytes for the hub and the agent. Nothing under `client/` enters their build, their archives or their images.

## Consequences

- A pull request that touches only `client/` does not run the tests of the hub, and one that does not touch it does not build Rust.
- Before the first release of the app, its package must carry the texts of these licenses, as `scripts/release-notices` does for the hub.

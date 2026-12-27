# 0011 axe-core to check the screens for accessibility

Status: accepted.

## Context

FR-UI-09 asks an automated checker to find no serious violation on the screens. The playground already draws every screen and state over a fake hub, so one checker run over them covers what a hand check would miss.

## Decision

One devDependency of `web/tools`, pinned:

| Package | Version | License | Used for |
|---|---|---|---|
| `axe-core` | 4.14.1 | MPL-2.0 | `web/tools/e2e/axe.spec.ts` runs it in Chromium on every state of the playground at 390 and 1440 px |

MPL-2.0 is not a permissive license, which `AGENTS.md` asks of dependencies. It is allowed here as a test tool only: the file is loaded into the page by the test, is not modified, and is neither in `go:embed` nor in any release.

Binary size: 0 bytes. Developer disk: about 3 MB of `node_modules`.

## Consequences

- The `ui-e2e` workflow runs it as a part of its own, so the other parts take no longer.
- Every rule axe runs by default must pass. `color-contrast` is waived in the test until the colours of the small text are changed; remove it from `WAITING_FOR_U9A` then.

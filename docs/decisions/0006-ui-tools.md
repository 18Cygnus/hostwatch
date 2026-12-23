# 0006 TypeScript, openapi-typescript and jsdom for the UI

Status: accepted.

## Context

U2 adds a data layer in plain JavaScript (`web/static/js/api`) that reads the API of `spec/openapi.yaml`. The UI ships without a framework and without a build step, but the layer has to be checked against the contract, and its behaviour and the escaping of every screen have to be tested in `make check` without a browser.

## Decision

Pinned in `web/tools/package.json`, installed with `npm ci`, outside `go:embed`:

| Package | Version | License | Used for |
|---|---|---|---|
| `typescript` | 5.9.3 | Apache-2.0 | `tsc --checkJs` over `js/api` (types come from JSDoc) and the parser of `scripts/ui-lint` |
| `openapi-typescript` | 7.13.0 | MIT | `scripts/gen-api-types` writes `web/tools/api.d.ts`, which is not stored in git |
| `jsdom` | 31.3.0 | MIT | the node tests in `web/tools/test` run the joined script against a fake hub |

TypeScript stays on 5.x: 7 no longer ships the parser API `ui-lint` uses, and `openapi-typescript` asks for 5.

Binary size: 0 bytes. Developer disk: about 100 MB of `node_modules`.

## Consequences

- `make check` needs Node 24 (jsdom 31 asks for 22.22 or newer) and network for `npm ci`. It still needs no browser.
- This replaces two lines of 0004: the Playwright tests no longer compare with `web/app.html` (screenshots of the dev build are kept in git), and `make check` is no longer free of Node.

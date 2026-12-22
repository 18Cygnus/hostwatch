# 0004 Playwright Test for the UI

Status: accepted.

## Context

U1 has to prove that the split UI in `web/static` looks, moves and behaves like the frozen prototype. `scripts/ui-diff` shows that the CSS and the script are unchanged, but it cannot see what `fonts.css`, the CSP or the joined script do in a browser.

## Decision

`@playwright/test` 1.66.1, pinned in `web/tools/package.json` with a lockfile and installed with `npm ci`. It lives under `web/tools`, outside `web/static`, so `go:embed` never sees it.

| Package | Version | License |
|---|---|---|
| `@playwright/test` | 1.66.1 | Apache-2.0 |
| `playwright` | 1.66.1 | Apache-2.0 |
| `playwright-core` | 1.66.1 | Apache-2.0 |

Binary size: 0 bytes, nothing is added to `go.mod`. Developer disk: about 20 MB of `node_modules` and 0.9 GB of browsers for the three engines.

The tests run against `hw hub` itself (`go run ./cmd/hw hub`), so they get the real asset handler, CSP and cache headers, and compare against `web/app.html` in the same browser session with `threshold: 0` and `maxDiffPixels: 0`. No PNG is stored in git. CI runs Chromium only in the `ui-e2e` workflow, inside `mcr.microsoft.com/playwright:v1.66.1-noble`. Firefox and WebKit run on a developer machine:

```sh
make ui-e2e PLAYWRIGHT_ARGS=--project=firefox
make ui-e2e PLAYWRIGHT_ARGS=--project=webkit
```

## WebKit on a machine without root

On Ubuntu 26.04 Playwright's WebKit needs `libmanette-0.2.so.0`, which is not installed by default. `sudo npx playwright install-deps webkit` installs it. Without root, unpack the two packages into the Playwright browser cache. Nothing is installed on the system, and the step is repeated after a Playwright upgrade:

```sh
cd "$(mktemp -d)"
apt-get download libmanette-0.2-0 libhidapi-hidraw0
for deb in *.deb; do dpkg -x "$deb" root; done
cp -a root/usr/lib/x86_64-linux-gnu/*.so* ~/.cache/ms-playwright/webkit-2413/minibrowser-wpe/sys/lib/
```

## Consequences

- `make check` stays free of Node and browsers. It runs `scripts/ui-diff`.
- Playwright's WebKit is its own WPE build, not the WebKitGTK that a desktop shell would use.
- A Playwright upgrade changes the browser builds, so the version and the image tag move together.

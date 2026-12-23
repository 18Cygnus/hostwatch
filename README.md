# hostwatch

hostwatch is self-hosted monitoring for individuals and homelabs, from a few hosts to a few dozen. It has one hub (a single Go binary that stores the data, evaluates alerts and serves the UI), push-only agents on each monitored host, and a UI client. Agents only send data out to the hub. They never listen on a port and never run commands.

## Status

Pre-alpha. Nothing usable yet. `hw hub` starts, answers `/healthz`, and serves the UI from `web/`. Pages whose backend is not built yet are hidden. `go run -tags dev ./cmd/hw hub` shows the whole UI with demo data. The repository also holds the machine contracts the code reads (`spec/openapi.yaml`, `spec/schema-hostwatch.sql`, `spec/schema-metrics.sql`).

## Documentation

The design documents (requirements, data model, API, agent protocol, threat model, deployment, build plan) are kept outside the repository for now.

## How this is built

The code is written by AI agents under the owner's review. Every change goes through a pull request and CI before it lands on main. The agent rules are in [AGENTS.md](AGENTS.md).

## Development

You need Go 1.27 or newer.

```sh
make check      # gofmt, tidy, vet, staticcheck, govulncheck, offline race tests, arch tests, ui-diff, spec check, both builds
make ui-check   # UI lint, types and node tests (needs Node 24)
make ui-e2e     # Playwright tests of web/ (needs Node 22 and `npx playwright install` in web/tools)
make benchcmp OLD=old.txt NEW=new.txt  # benchstat comparison of two go test -bench outputs
make spec-sync  # copy the three contracts from the local spec into spec/
make build      # bin/hw, CGO disabled
make build-all  # linux/amd64 and linux/arm64 into dist/
```

## Security

See [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE).

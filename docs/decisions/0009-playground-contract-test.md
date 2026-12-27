# 0009 Checking the fake hub of the playground against the contract

Status: accepted.

## Context

`make play` runs the real UI over a fake hub, the same one the node tests use. A fake that drifts from `spec/openapi.yaml` shows screens the hub never produces, so the tests validate its answers and events against the contract. Node has no validator for JSON Schema 2020-12 or a YAML parser of its own.

## Decision

Two devDependencies of `web/tools`, both already installed there as dependencies of `openapi-typescript`, at the versions of the lock file:

| Package | Version | License | Used for |
|---|---|---|---|
| `@redocly/ajv` | 8.11.2 | MIT | validating each answer of the fake hub in `web/tools/test` |
| `js-yaml` | 4.3.3 | MIT | reading `spec/openapi.yaml` |

Binary size: 0 bytes. Developer disk: 0 bytes, no package is added to the tree.

## Consequences

- An upgrade of `openapi-typescript` may move either package; the pinned versions stay until they are changed on purpose.
- Ids are checked for their prefix only: the fake hub uses readable ids such as `hst_web-1` where the hub uses ULIDs.

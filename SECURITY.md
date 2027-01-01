# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately, with [this form on GitHub](https://github.com/18Cygnus/hostwatch/security/advisories/new). It is the "Report a vulnerability" button under the repository's Security tab, and needs a GitHub account. Do not open a public issue or pull request for a security problem.

Include what you found, how to reproduce it, and the version or commit you tested. You will get an answer in the advisory thread.

## Supported versions

Only the newest release gets security fixes. There is no long-term support line.

## Keeping your own hub safe

- [Give the hub a name of its own](docs/deploy/hub.md#give-the-hub-a-name-of-its-own) and serve it over HTTPS.
- List only your proxy in `trusted_proxies`, see [Settings](docs/deploy/hub.md#settings).
- Keep the recovery key in a password manager, and your backups private: they are [not encrypted](docs/deploy/s3.md#what-the-copy-holds).
- Something leaked? [If a secret leaked](docs/deploy/hub.md#if-a-secret-leaked).

Releases are signed from 0.1.1 on. You can [check who built one](docs/deploy/agent.md#check-who-built-a-release); 0.1.0 and older are not signed. The install script checks only the checksum, see [what the download check protects](docs/deploy/agent.md#what-the-download-check-protects).

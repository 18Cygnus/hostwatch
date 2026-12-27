# Privacy

hostwatch has no telemetry, no analytics and no phone-home. The hub contacts only the destinations an admin configures: uptime check targets, notification channels, the optional heartbeat URL and the optional S3 backup endpoint. All of those calls go through `netguard`; for a ping check `netguard` picks the address and `check` sends the echo request. The names of those destinations are looked up with the DNS server of the machine.

The web UI loads its code and fonts from your hub and nothing from other sites. The hub never looks for updates. Your data stays in its two folders, and leaves them only the ways this page lists.

A notification carries host names, rule titles, measured values, runbook text and links to the hub, and the request names the hub's version. The hub sends it only to the channels an admin added, when a rule fires or an admin presses Send test. The operator of that service can read it: for an ntfy channel without its own server that is `ntfy.sh`.

The heartbeat, from 0.1.0-alpha.3 on, is a `GET` of the URL an admin saved, once a minute. It names the hub's version and carries nothing else.

The S3 target, from 0.1.0-alpha.3 on, receives the backup archives an admin switched on: a copy of the configuration database, not encrypted, with email addresses, names, password and token hashes, host names, IP addresses and the audit log, see [what the copy holds](deploy/s3.md#what-the-copy-holds). The hub also lists and removes its own copies there, and Test target writes and removes a small probe. `hw restore --from s3://` downloads one archive from the address the admin typed, which may be a private one.

Outside hostwatch: the systemd steps download the release from GitHub, Docker pulls the images from `ghcr.io` and `docker.io`, and Caddy asks Let's Encrypt or another authority for your certificate.

`install.sh`, run by an admin on a monitored host, downloads the agent release and its checksums over HTTPS from the project's release page, or from `HW_DOWNLOAD_BASE`.

The agent contacts only the hub URL it was enrolled with. It sends the host name, operating system, architecture, core count, memory and disk size, boot time, IP addresses and the metric samples. It never follows a redirect.

While it enrolls, the agent reads `etc/machine-id` under the same root it reads the disks from (`/etc/machine-id`, or the host's file in a container), so that a copy of a machine does not reuse an unfinished enrollment. The value is kept in a `0600` file next to the credentials and is never sent or logged.

`hw healthcheck` requests `/healthz` of the hub on the same machine, or of the address given with `--url`. It follows no redirect, and it is the one request of `hw` that does not go through `netguard` although it is not the agent's: its target is this machine or what an admin typed. The container images run it, or `hw agent status`, which reads local files only, as their health check.

`hw dev` exists only in binaries built with `-tags dev`. It contacts only the hub given with `--hub`.

The packages that make outbound connections are listed below. `go test ./internal/archtest` fails when code makes an outbound call from a package that is not listed, and `go test ./internal/archtest -update` rewrites the list.

```outbound
internal/agent/client
internal/backup/s3
internal/check
internal/cli
internal/devtools
internal/heartbeat
internal/netguard
internal/notify
```

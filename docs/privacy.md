# Privacy

hostwatch has no telemetry, no analytics and no phone-home. The hub contacts only the destinations an admin configures: uptime check targets, notification channels, the optional heartbeat URL and the optional S3 backup endpoint. One exception: a website you check can redirect, and the check follows up to 5 redirects unless you set **Redirects to follow** lower. The names of all these destinations are looked up with the DNS server of the machine.

The web UI loads its code and fonts from your hub and nothing from other sites. The hub never looks for updates.

A notification carries host names, alert titles, measured values, what a failing check watches, runbook text and links to the hub, and the request names the hub's version. The hub sends it only to the channels an admin added: when an alert starts, repeats or ends, or when an admin presses Send test. The operator of that service can read it: for an ntfy channel without its own server that is `ntfy.sh`.

The heartbeat, from 0.1.0-alpha.3 on, is a `GET` of the URL an admin saved, once a minute. It names the hub's version and carries nothing else.

From 0.1.0 on, when something outside looks down, the hub first checks its own internet: it opens a TCP connection, at most 8 in any 10 seconds, to addresses an admin already saved (the heartbeat URL, channels, check targets) that have answered before and are public, sends nothing and closes it. It does so only while something looks wrong: every 10 seconds while its internet is out, and twice a minute to a heartbeat or channel that does not answer. To know which of those addresses are public it looks up their names once an hour, and while it cannot look up names it tries again with 4 of them every 10 seconds, to see when that works again. No address of a third party is added.

The S3 target, from 0.1.0-alpha.3 on, receives the backup archives an admin switched on: a copy of the configuration database, not encrypted, with email addresses, names, password and token hashes, host names, IP addresses and the audit log, see [what the copy holds](deploy/s3.md#what-the-copy-holds). The hub also lists and removes its own copies there, and Test target writes and removes a small probe. `hw restore --from s3://` downloads one archive from the address the admin typed, which may be a private one.

Outside hostwatch: the systemd steps download the release from GitHub, Docker pulls the images from `ghcr.io` and `docker.io`, and Caddy asks Let's Encrypt or another authority for your certificate.

`install.sh`, run by an admin on a monitored host, downloads the agent release and its checksums over HTTPS from the project's release page, or from `HW_DOWNLOAD_BASE`.

The agent contacts only the hub URL it was enrolled with. It sends its version, the host name, operating system, architecture, core count, memory and disk size, boot time, IP addresses and the readings: CPU, load, memory, swap, network traffic, uptime, and the size and use of each disk with the folder it is mounted at. When it enrolls it also sends the group, provider and region if you gave them. It never follows a redirect.

While it enrolls, the agent reads `etc/machine-id` under the same root it reads the disks from (`/etc/machine-id`, or the host's file in a container), so that a copy of a machine does not reuse an unfinished enrollment. The value is kept in a file next to the credentials that only the agent's user can read, and is never sent or logged.

`hw healthcheck` requests `/healthz` of the hub on the same machine, or of the address given with `--url`. It follows no redirect. The container images run it, or `hw agent status`, which reads local files only, as their health check.

`hw dev` exists only in binaries built with `-tags dev`. It contacts only the hub given with `--hub`.

For developers: the hub's calls go through `internal/netguard`, which refuses loopback, link-local and cloud metadata addresses. For a ping check it picks the address and `internal/check` sends the echo request. `hw healthcheck` does not use it. The packages that make outbound connections are listed below. `go test ./internal/archtest` fails when code makes an outbound call from a package that is not listed, and `go test ./internal/archtest -update` rewrites the list.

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

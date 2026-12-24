# Privacy

hostwatch has no telemetry, no analytics and no phone-home. The hub contacts only the destinations an admin configures: uptime check targets, notification channels, the optional heartbeat URL and the optional S3 backup endpoint. All of those calls go through `netguard`; for a ping check `netguard` picks the address and `check` sends the echo request.

`install.sh`, run by an admin on a monitored host, downloads the agent release and its checksums over HTTPS from the project's release page, or from `HW_DOWNLOAD_BASE`.

The agent contacts only the hub URL it was enrolled with. It sends the host name, operating system, architecture, core count, memory and disk size, boot time, IP addresses and the metric samples. It never follows a redirect.

While it enrolls, the agent reads `etc/machine-id` under the same root it reads the disks from (`/etc/machine-id`, or the host's file in a container), so that a copy of a machine does not reuse an unfinished enrollment. The value is kept in a `0600` file next to the credentials and is never sent or logged.

`hw dev` exists only in binaries built with `-tags dev`. It contacts only the hub given with `--hub`.

The packages that make outbound connections are listed below. `go test ./internal/archtest` fails when code makes an outbound call from a package that is not listed, and `go test ./internal/archtest -update` rewrites the list.

```outbound
internal/agent/client
internal/check
internal/devtools
internal/netguard
```

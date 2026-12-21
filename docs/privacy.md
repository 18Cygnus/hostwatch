# Privacy

hostwatch has no telemetry, no analytics and no phone-home. The hub contacts only the destinations an admin configures: uptime check targets, notification channels, the optional heartbeat URL and the optional S3 backup endpoint. All of those calls go through `netguard`.

The packages that make outbound connections are listed below. `go test ./internal/archtest` fails when code makes an outbound call from a package that is not listed, and `go test ./internal/archtest -update` rewrites the list.

```outbound
```

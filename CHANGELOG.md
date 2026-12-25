# Changelog

## Unreleased

- **Disk will fill** now works: the hub forecasts each mount every minute, alerts when a disk that keeps growing will be full within hours or has almost no space left, and the Disk card says when.
- Uptime checks: the hub asks a website (HTTP and HTTPS), a TCP port or a server (ping) on a schedule, and the Uptime checks page shows uptime over 24 hours, 7 and 90 days, response times, certificate expiry and a Run now button.
- **Add host** can ping the new host from the hub.
- Ping needs the permission to open ping sockets. **Updating a hub with systemd:** run once on the hub's machine. The hub needs no restart.

  ```sh
  echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/60-hostwatch-ping.conf
  sudo sysctl --system
  ```

  **With Docker Compose** the `compose.yaml` of 0.1.0-alpha.1 already has it under `sysctls`. A file you wrote yourself needs `net.ipv4.ping_group_range: "0 2147483647"` there.

## 0.1.0-alpha.1

The first release you can install. It is an alpha: **there are no alerts, no notifications, no uptime checks and no backups yet**, and the next version may need a fresh install.

- Hub: one binary or one container image, with setup wizard, sign in, hosts, groups, tags, live Overview and host detail with 1 hour, 24 hour and 7 day charts.
- Agent: Linux amd64 and arm64, installed with the line from **Add host** (systemd) or with Docker Compose.
- Enrolling an agent is safe to repeat: when an attempt is cut off, running the same line again while the token is valid gives the same host, not a second one.
- `hw healthcheck` for container and monitoring health checks.

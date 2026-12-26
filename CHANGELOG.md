# Changelog

## Unreleased

- With the hub stopped, `hw user reset-password` sets a new password for an account, `hw user create-admin` makes an admin, and `hw public-url set` puts a mistyped public URL right. See “Lost the password” in `docs/deploy/hub.md`.
- The API can invite people as admin or viewer, list and change accounts, and switch one off (`/api/v1/invites`, `/api/v1/users`, `/api/v1/admin/api-tokens`). Switching someone off ends their sessions and API tokens. An admin who is switched off or made a viewer also loses the invites and enrollment tokens they made.
- An invite link opens a page where the invited person chooses a name and a password and is signed in.
- Uptime checks: the hub asks a website (HTTP and HTTPS), a TCP port or a server (ping) on a schedule, and the Uptime checks page shows uptime over 24 hours, 7 and 90 days, response times, certificate expiry and a Run now button.
- **Add host** can ping the new host from the hub.
- Reminders: a rule that wakes you now repeats every 30 minutes until you acknowledge the alert, a "today" rule every 4 hours. The rule editor has **Remind again**: every 15 minutes, 30 minutes, 1, 4, 12 or 24 hours, or not at all. When you change the level of a rule, an interval that was still the default of the old level becomes the default of the new one, and one you chose stays. **A hub that is already set up keeps the interval of its rules** (4 hours). To change one, open **Alerts**, select the rule, press **Edit**, choose under **Remind again** and press **Save rule**. A new interval counts for the next reminder of an open incident.
- When a reminder is due, the same message also names the other open, unacknowledged alerts of that server at the same level, and their intervals start again from then, so one server rings once and not once per alert. Uptime checks that belong to no server are grouped the same way. An alert that sends to a channel the message does not reach keeps its own time.
- Heartbeat: the hub calls a URL of your choice every 60 seconds while it can still raise and send alerts, so a service outside tells you when it stops. There is no screen for it yet; see [Heartbeat](docs/deploy/hub.md#heartbeat).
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

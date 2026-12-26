# Changelog

## Unreleased

- Backups: once set up, the hub copies its configuration database every night at 03:00 (in the hub's time zone) into `backups/` in the data folder and keeps the newest 14 nightly ones, and 14 of the others apart from them. It also makes one before an upgrade that changes the database, and does not upgrade when that backup fails. The master key is not in a backup.
- Restore: `hw restore --from <backup file>` puts a backup back into a stopped hub. It keeps the database that was there, revokes sessions, enrollment tokens, invites and API tokens, and holds offline alerts for ten minutes. See [The hub is gone. Now what?](docs/deploy/restore.md). Restoring straight from S3 is not possible yet.
- Backups through the API: list them, back up now, check an archive, download it (signed-in admin only) and change the settings. The Backups page is not in this version yet, and neither is copying to S3.
- With the hub stopped, `hw user reset-password` sets a new password for an account, `hw user create-admin` makes an admin, and `hw public-url set` puts a mistyped public URL right. See “Lost the password” in `docs/deploy/hub.md`.
- The API can invite people as admin or viewer, list and change accounts, and switch one off (`/api/v1/invites`, `/api/v1/users`, `/api/v1/admin/api-tokens`). Switching someone off ends their sessions and API tokens. An admin who is switched off or made a viewer also loses the invites and enrollment tokens they made.
- An invite link opens a page where the invited person chooses a name and a password and is signed in.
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

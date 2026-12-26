# Changelog

## Unreleased

- Backups: once set up, the hub copies its configuration database every night at 03:00 (in the hub's time zone) into `backups/` in the data folder and keeps the newest 14 nightly ones, and 14 of the others apart from them. It also makes one before an upgrade that changes either of its databases. When that backup fails, the hub does not upgrade if the configuration database would change; if only the metrics database changes, it writes a warning in its log and upgrades. The "Backup stale" alert says why the last backup failed. The master key is not in a backup.
- Backups through the API: list them, back up now, check an archive, download it (signed-in admin only) and change the settings. Admins have a **Backups** page for the same, which says when the last backup finished and where new ones go. With S3 on, it also says whether the last copy arrived and, if not, why and what to do.
- Backups to S3: each backup is also copied to S3-compatible storage you choose, such as Garage or MinIO on another machine, with the same number kept. The copies are not encrypted, so the bucket must be private. The "Backup stale" alert also opens when S3 has fallen behind the backups on the hub for too long. See [Backups on another machine, over S3](docs/deploy/s3.md).
- Restore: `hw restore --from <backup file>` puts a backup back into a stopped hub. It keeps the database that was there, revokes sessions, enrollment tokens, invites and API tokens, and for ten minutes reports no server offline and repeats no earlier alert. `--from s3://bucket/key` fetches the backup itself. A backup folder outside the data folder and the S3 bucket are left alone unless you give `--keep-backup-targets`. See [The hub is gone. Now what?](docs/deploy/restore.md).
- Heartbeat: the hub calls a URL of your choice every 60 seconds while it can still raise and send alerts, so a service outside tells you when it stops. Save and test it under Alert rules, Channels; see [Heartbeat](docs/deploy/hub.md#heartbeat).
- **Disk will fill** now works: the hub forecasts each mount every minute, alerts when a disk that keeps growing will be full within hours or has almost no space left, and the Disk card says when.
- Every disk of a server is judged on its own, by **Disk will fill** and by **Disk almost full**. Each disk has its own alert and its title names the disk, such as `web disk /data at 92%`. **Mark resolved** quiets that disk only, and disks that fill at the same time arrive as one message. A disk alert that is open when you update stays one alert, for the disk it names.
- **Disk use is now shown as `df` shows it**: used of the space that can still be written, not of the size of the disk. On a normal `ext4` disk, where 5 % is kept for root, a full disk now shows 100 % instead of 95 %, so **disk alerts can come about 4.5 points earlier** than before: the 90 % of **Disk almost full** is what used to show as about 85.5 %. Where the screen shows it without a decimal it is rounded up, as `df` does. Readings stored before the update are not recalculated, so a graph can step up where you updated. An alert about a disk that was open before the update can show a higher figure now than when it opened, without anything on the disk having changed.
- An alert whose disk is no longer reported says so, and says to press **Mark resolved** if you removed it on purpose. After 24 hours without the disk, while the server keeps reporting, the alert closes with one message that says so; if the disk comes back full, you get a new one.
- Under 2 hours, the time until a disk is full is given in minutes.
- When a disk stops filling up, the message no longer says `Recovered`: it says the disk is no longer filling up, how full it is, and whether **Disk almost full** is still open for it.
- Update the agents too if a server has more than 16 mounts: they now keep reporting a disk for half an hour after it was among the fullest, so a disk you have just cleaned can recover.
- **Mute** a rule, a host or one incident for 1 hour, 4 hours, until 08:00 tomorrow from the incident, the rule or the server page, or for a time of your choice through the API. The screen says until when, and Overview, Incidents and Alert rules show what is muted. Nothing is sent about a muted alert. When the last mute ends you get one message if the problem is still there, and one recovery if you had heard of the problem and it ended meanwhile.
- **Planned maintenance**, once or every week on the days and hours you pick in the hub's time zone, for everything or for chosen rules, servers and groups. No alerts are sent inside it, checks do not lose uptime, and what is still wrong when it ends is said once. Under Alert rules, Maintenance.
- **Quiet hours** (off until you turn them on, in the line at the top of Alert rules): what is for today waits and arrives as one message in the morning, also what has ended by then, marked as recovered. What wakes you still does.
- Messages say what is still wrong. The morning message of the quiet hours lists what still needs attention first, then what recovered, each with its time, and its title counts them. The message at the end of a mute or a maintenance window says the alert is still firing and which of the two ended. Reminders show the CPU, disk or memory value of now, or none. A silent server or a failing check is timed from when the trouble started, and other recoveries say how long the alert was open.
- A certificate alert is titled with the date, such as `shop certificate expires 5 Jan`, and the title follows a renewed or replaced certificate while the alert is open. Alerts that were already open keep their old title, and one that opens before the first check of the new version says `expires soon`.
- A message that could not be sent is explained in words, in the incident timeline, on the Channels page and in the heartbeat warning, instead of a code such as `http_4xx (404)`. The API keeps the codes.
- Going back to 0.1.0-alpha.2 after this version needs `hw hub --reset-metrics` once. That starts the graphs, the history of the uptime checks, the event list and the queue of messages again, so a recovery of the last 24 hours can reach you a second time. The older hub also closes open disk alerts and opens them again. Before this update the hub backs up its configuration database, but 0.1.0-alpha.2 cannot restore that file: copy the data folder first.
- An open incident says what is read now: the value now and when it opened, where it clears, or since when nothing has arrived. Its chart reaches the present and draws both the alert level and the level it clears at, the timeline tells what happened in the past tense, and the inbox and the server page show the value now beside the title. Messages are unchanged.
- The event list says why a check fails in words, such as `Billing API is failing: unexpected status 503`, and a server that goes silent or comes back is one line there instead of two. Lines written before the update stay as they are.

## 0.1.0-alpha.2

hostwatch now tells your phone or your chat when a server goes silent, a disk is nearly full or a website stops answering; it still has **no automatic backups or restore, no mute and no full Settings screen**.

[Install](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.2/README.md#install-the-hub) · [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.2/README.md#update) · [Get your first alert on your phone](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.2/README.md#get-your-first-alert-on-your-phone)

### Updating from 0.1.0-alpha.1

- You keep your hosts, history and account. No fresh install is needed. Update the hub first. Agents of 0.1.0-alpha.1 keep reporting, and you can update them afterwards.
- Copy the hub's folders first. Going back to the older version needs that copy.
- **Hub with systemd:** ping checks need one permission. Run once on the hub's machine:

  ```sh
  echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/60-hostwatch-ping.conf
  sudo sysctl --system
  ```

  The `compose.yaml` of 0.1.0-alpha.1 already has it. A Compose file you wrote yourself needs `net.ipv4.ping_group_range: "0 2147483647"` under `sysctls`.
- **Nothing is sent until you add a channel.** The alert rules start working as soon as the new hub runs, so a server that is already down or a disk that is already full turns up under **Incidents** at once. Adding your first channel connects it to those rules. An incident that was already open then is not announced as new: you hear of it at its next reminder, which can be 4 hours later. Look at **Incidents** after you add the channel.
- **Your hub keeps a 4 hour reminder** on the rules that wake you. A new install reminds every 30 minutes. To change it, open **Alert rules**, select the rule, press **Edit**, choose under **Remind again** and press **Save rule**. Do this for each rule you want.

### Alerts and incidents

- Ready-made rules are switched on: **Host offline** (no data for 3 minutes), **Uptime check failing** (2 failures in a row), **Disk almost full** (above 90 %), **TLS certificate expiring** (under 14 days), **CPU busy** and **Host rebooted**. The last two only write to the timeline. **RAM running out** is offered switched off.
- Each rule has a level: **Wake me up**, **Tell me today** or **Just log it**. On **Alert rules** you can change thresholds, the wait, the level, the channels and a runbook, add your own rules, and see what would fire right now.
- **Incidents** shows what is wrong, since when, with a chart, the runbook as a checklist and a timeline. **Acknowledge** stops the reminders. You can also resolve and reopen.
- While a server is silent, its other alerts are held back, so one dead server is one message.

### Notifications

- Channels: **ntfy** (an app for your phone), **Telegram**, **Discord**, **Slack** and a **JSON webhook** ([format](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.2/docs/webhook.md)). Each has a **Send test** button.
- Alerts of one server are collected into one message. A failed delivery is tried again for about 40 minutes. You get a message when the problem is over.
- Reminders: until you acknowledge it, a "Wake me up" alert repeats every 30 minutes and a "Tell me today" alert every 4 hours. **Remind again** on a rule offers 15 minutes to 24 hours, or no reminders. A reminder also names the other open alerts of that server at the same level.
- A message holds host names, measured values, your runbook text and links to your hub. With ntfy.sh, Telegram, Discord or Slack it passes through their servers. An ntfy topic works like a password: whoever knows it can read your alerts.

### Uptime checks

- The hub asks a website (HTTP and HTTPS), a TCP port or a server (ping) on a schedule. **Uptime checks** shows uptime over 24 hours, 7 and 90 days, response times, when the certificate expires, and has **Run now** and **Pause**.
- **Add host** can ping the new server from the hub.
- Addresses on your own network are refused until you allow them, see [Checks on your own network](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.2/docs/deploy/hub.md#checks-on-your-own-network).

### Accounts and command line

- You can invite people as admin or viewer. An invite link opens a page where they choose a password. Invites and account changes are made through the API; there is no screen for them yet.
- With the hub stopped, `hw user reset-password` sets a new password, `hw user create-admin` makes an admin and `hw public-url set` corrects a mistyped public address. See [Lost the password](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.2/docs/deploy/hub.md#lost-the-password).

### Also

- Many repairs to small-screen layout and forms.

### Not there yet

- No automatic backups and no restore button. [Copy the two folders yourself](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.2/docs/deploy/hub.md#backing-up-by-hand).
- No mute, no maintenance windows and no quiet hours. To stop messages for a rule, switch it off.
- **Nothing tells you when the hub itself stops.** Watch `https://your-hub/healthz` from somewhere else.
- No **Disk will fill** forecast. The rule is listed and shows **No data**; **Disk almost full** works.
- Settings only holds preferences of your browser. No screen for accounts or hub settings.
- No logs.
- Releases are not signed. It is still an alpha: a later version may need a fresh install, and this file will say so.

## 0.1.0-alpha.1

The first release you can install. It is an alpha: **there are no alerts, no notifications, no uptime checks and no backups yet**, and the next version may need a fresh install.

- Hub: one binary or one container image, with setup wizard, sign in, hosts, groups, tags, live Overview and host detail with 1 hour, 24 hour and 7 day charts.
- Agent: Linux amd64 and arm64, installed with the line from **Add host** (systemd) or with Docker Compose.
- Enrolling an agent is safe to repeat: when an attempt is cut off, running the same line again while the token is valid gives the same host, not a second one.
- `hw healthcheck` for container and monitoring health checks.

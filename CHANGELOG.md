# Changelog

## Unreleased

- **The sidebar folds in one piece.** All its words leave and return together, the icons stay where they are, the filled row keeps its round corners, and a second click halfway carries on from where it is.
- **Setup reads as sentences again.** On steps 1 and 2 a command sits in its sentence, as in a runbook: press it to copy it. A long command wraps with the text, here and in a runbook.
- hostwatch has its own icon on the Home Screen of a phone and is named **hostwatch** there, not after the page you added it from. A Home Screen icon you added before keeps its old picture: remove it and add it again, then sign in.
- When hostwatch is opened from the Home Screen of an iPhone or iPad, **Download** of a backup opens the Share sheet, where **Save to Files** is. A plain download could cover the app there with no way back. The recovery key can be copied there, not downloaded; Safari still offers the file.
- **Commands are easier to read and to copy.** A command to run stands on its own line, and every box with a value to copy, such as the recovery key, a token or an install command, has its own copy button.
- **The timezone is picked from a list you can search** by typing, on the first setup and in Settings, Hub.
- **A hidden First steps list can be shown again** from an icon next to the clock, or from **More** on a phone, until every step is done.
- **A card or dialog that gets taller or shorter after a click moves there instead of jumping**, for example when you pick another Service in Add channel. With the keyboard and with Reduce motion it changes at once.
- **Tabs slide every time.** New data no longer cuts the move short, on Incidents, Uptime checks, Alert rules and Settings. The Quiet hours switch plays to its end too.
- **A press with a mouse or trackpad changes the colour of a button instead of shrinking it.** Touch screens work as before.
- **Pressing a button with the space bar always works**, also when new data arrives while the key is down.
- Buttons and tabs have the same edge on all four sides. In the dark theme the edge of a selected tab seemed to fade away.
- Checkboxes look the same everywhere, scrollbars are thin, and the arrow of a part that folds out matches the one of the dropdowns.
- The **Fleet health** bar has the same space at both ends, and one server that is down among hundreds is visible on it.
- On a tablet and a phone the buttons of a server stay on one row, and the open tab of Settings is never cut off.
- Uptime checks and Alert rules start at one left edge, percentages are written **92%** everywhere, and labels no longer collide or break in two on a tablet.
- The close button of a dialog keeps its size next to a long title.
- A pressed **HTTP**, **TCP** or **Ping** pill in Uptime checks shows an X, the numbers on the tabs count that type, and a list the filters leave empty names them and offers **Show all checks**.

## 0.1.0-rc.1

The candidate for 0.1.0: hostwatch is now set up on screen instead of with `curl`, shows every disk of a server, and notices when its own internet is cut.

[Install](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-rc.1/README.md#install-the-hub) · [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-rc.1/README.md#update) · [Set up your backup](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-rc.1/README.md#set-up-your-backup)

### New

**Settings on screen**

- **Account** (password, sessions, API tokens), **Users** (invite, roles, disable), **Hosts** (groups, tags, **Add host** commands) and **Hub** (public URL, time zone and the rest).
- S3 is set on the **Backups** page, with **Test target**.

**Alerts**

- A Telegram channel can send to one topic of a group. If the topic is deleted, the alert goes to the group and says so.
- A pending rule says which server is over the line and when it alerts. **No data** shows only when a rule has none at all.

**Disks**

- A server with more than one disk shows all of them in one row under the cards; press one to see it, with its history, in the **Disk** card. The card shows `/` until you pick another.

**The hub's own internet**

- When something outside stops answering, the hub asks addresses you already saved whether it still has internet. If none answers, it shows a banner, raises no alert about what is outside your network and sends one message when the internet is back. See [When the hub loses its internet](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-rc.1/docs/deploy/hub.md#when-the-hub-loses-its-internet).

**Phone and keyboard**

- The command palette finds settings, dialogs and lists work from the keyboard, and on a phone a runbook command no longer covers **Acknowledge** and **Mute**.

**Security**

- Limits on connections and on sign-in requests; API answers are not stored by the browser.
- S3 and channel secrets are no longer password fields. If your browser saved one as your password for the hub, delete that entry.

**Fixed:** backups with a relative `--data-dir`, an alert reopened under a mute that stayed silent, high CPU with hundreds of rules, pages that could show an older list for a moment, and "Too many requests" with five open tabs.

### What changes on a hub you already have

- You keep your hosts, history, account, rules and channels. [Copy the hub's folders](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-rc.1/docs/deploy/hub.md#backing-up-by-hand), update the hub, then the agents. Agents of 0.1.0-alpha.3 keep reporting.
- **Disks opened from the file manager**, at `/media/<user>/<name>` or `/run/media/<user>/<name>`, no longer open disk alerts and are never the fullest disk. A share you mounted at such a path counts too. Their open alerts close after the update, with no message. [How to get alerts for one](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-rc.1/docs/deploy/hub.md#disks-opened-from-the-file-manager).
- **Colors:** grey, teal and, in light mode, orange text are darker.
- **When messages are sent:** a pending rule alerts at the time it names, up to 15 seconds sooner than before. While the hub's internet is out, alerts about things outside your network wait. 64 checks run at once instead of 16, unless you set `check_concurrency` yourself.
- **A server's checks move with it** to its new group. Before, they stayed in the old one.
- **Connection limits:** 256 at once from one address. Behind a proxy, list it in `trusted_proxies`, or everyone behind it shares that limit.
- Alert titles no longer write the root disk as `/`.
- **Going back to 0.1.0-alpha.3** loses the metric history unless you copied the folders: put your copy back. Without it, restore the backup the hub made before the update and run `hw hub --reset-metrics` once: graphs, check history and the event list start again.

### Not there yet

- No logs and no process list. No email alerts and no two-factor sign-in.
- Muting for a time of your own choice is only in the API.
- Known limits: about ten pages open and visible at once under one account, with 50 busy servers, update late; and on a disk slower than about 1,000 writes a second, saving can wait up to 4 seconds every few minutes. Use an SSD.
- Releases are not signed, and this is a release candidate: see [where it has been tried](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-rc.1/README.md#where-it-has-been-tried).

## 0.1.0-alpha.3

hostwatch now backs itself up and can be restored, tells a service outside when it stops, and lets you mute, plan maintenance and sleep through what can wait; it still has **no full Settings screen, no screen for accounts and no S3 settings on screen**.

[Install](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.3/README.md#install-the-hub) · [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.3/README.md#update) · [Set up your backup](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.3/README.md#set-up-your-backup)

### New

- **Backups and restore.** The hub copies its configuration every night at 03:00 and keeps 14 nightly copies. A **Backups** page shows them and has **Back up now**, **Verify** and **Download**, and `hw restore` puts one back. The master key is not in a backup: keep your recovery key. See [The hub is gone. Now what?](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.3/docs/deploy/restore.md)
- **Backups to S3** storage you choose, such as Garage or MinIO on another machine. The copies are not encrypted, so keep the bucket private. See [Backups over S3](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.3/docs/deploy/s3.md).
- **Heartbeat.** The hub calls a URL of your choice every minute, so a service outside tells you when it stops. Set it under **Alert rules**, **Channels**, see [Heartbeat](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.3/docs/deploy/hub.md#heartbeat).
- **Mute** a rule, a host or one incident for 1 hour, 4 hours or until 08:00 tomorrow.
- **Planned maintenance**, once or every week, for everything or for chosen rules, servers and groups. No alerts are sent inside it and checks do not lose uptime.
- **Quiet hours**, off until you turn them on: what is for today waits for one message in the morning. What wakes you still does.
- **Disk will fill** now works: it alerts hours before a growing disk is full, and the Disk card says when.
- **Incidents** say what is read now, where the alert clears, and draw the chart up to the present.

### What changes on a hub you already have

- You keep your hosts, history and account. Update the hub first, then the agents. Agents of 0.1.0-alpha.2 keep reporting. Coming from 0.1.0-alpha.1, read the [notes of 0.1.0-alpha.2](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0-alpha.2) too.
- **Disk use is now shown as `df` shows it**, of the space that can still be written. On a normal `ext4` disk a figure is about 4.5 points higher near full, so **disk alerts can come earlier**: the 90 % of **Disk almost full** used to show as about 85.5 %. Old readings are not recalculated, so a graph can step up.
- The **Disk will fill** rule was listed with **No data**. It is on and wakes you, so expect its first messages. It also wakes you a few minutes after the update for a disk with no space left (`df` at 100 %), even one that is not growing or whose **Disk almost full** alert you acknowledged. A job that writes a lot for an hour or more, such as a nightly backup, can set it off, see [A large nightly job](https://github.com/18Cygnus/hostwatch/blob/v0.1.0-alpha.3/docs/deploy/hub.md#a-large-nightly-job-can-set-it-off).
- Every disk of a server is judged on its own and has its own alert. A disk alert that is open when you update stays one alert. An alert about a disk you removed says so and closes after 24 hours.
- The hub now backs itself up every night, and once right before this update. **Set up your backup** afterwards.
- Messages are clearer: they say what is still wrong, a failed delivery is explained in words, and a certificate alert names the expiry date.
- A server with more than 16 mounts needs the new agent too.
- **Going back to 0.1.0-alpha.2:** copy the hub's folders before you update, because 0.1.0-alpha.2 cannot restore the backup this update makes. Install the older version and put your copy back. To keep what was added since, run `hw hub --reset-metrics` once instead: graphs, check history and event list start again, an open disk alert is sent once more and is no longer acknowledged, and a recovery of the last day can reach you a second time.

### Not there yet

- No Settings screen for the hub, no screen for accounts (invite people through the API), and S3 is set up with `curl`.
- Muting for a time of your own choice is only in the API.
- No logs.
- Releases are not signed. It is still an alpha: a later version may need a fresh install, and this file will say so.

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

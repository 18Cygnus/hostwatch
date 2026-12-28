# Changelog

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

**Fixed:** backups with a relative `--data-dir`, an alert reopened under a mute that stayed silent, high CPU with hundreds of rules, and "Too many requests" with five open tabs.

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
- **Every disk of a server can be seen.** A server with more than one disk has a row of boxes under its four cards, one per disk and as wide as the disk is large, and one press on a box shows that disk in the **Disk** card, with its own history. Other disks from 85 % on are named on the card. A server with one disk looks as before, but its card always shows `/`, also when `/boot` is fuller.
- **No alerts for disks opened from the file manager.** A disk at `/run/media/<user>/<name>` or `/media/<user>/<name>` no longer opens **Disk almost full** or **Disk will fill** and is never the fullest disk of its server. The path alone decides, so a share you mounted at `/media/nas/photos` is one too. Alerts open for such a disk close after the update, with no message. [How to get alerts for one](docs/deploy/hub.md#disks-opened-from-the-file-manager).
- **A cut internet line no longer looks like everything outside is down.** When an outside check or server stops answering, the hub first asks the addresses you already saved whether it still has internet. If none answers, it judges nothing outside your network, shows a banner, and sends one message once the internet is back. See [When the hub loses its internet](docs/deploy/hub.md#when-the-hub-loses-its-internet). Going back to an older version after this update needs `hw hub --reset-metrics` once, as this one adds to `metrics.db`: the graphs, check history and event list are then lost.
- The sentence that the hub's own connection may be down now counts only checks of outside addresses, so a check of your NAS that passes no longer hides it.
- **The timeline of a muted alert says it once.** Acknowledging a muted alert, or its recovery, no longer adds a second **Notifications muted**, and an acknowledged alert no longer gets **Mute ended** when nothing was sent.
- **An alert reopened while it is muted is still sent when the mute ends.** If you unmuted it, or the mute ran out, within 15 seconds after **Reopen**, no **Still firing** message was sent.
- **Many alert rules cost much less CPU.** With 200 rules on 30 servers the hub judged every report by walking all rules and all servers again for each rule; it now does that once, keeps the rules until something in its database changes, and finds open alerts by key. Which alerts fire and what they say did not change.
- **64 uptime checks run at once** instead of 16, so dead targets delay the other checks only from about 128 dead ones with the default settings. A `check_concurrency` you set yourself stays.
- **Logs says that it comes later.** **Logs** is in the sidebar, the **More** sheet and the command palette again, marked **Soon**, and its page says that logs come in a later version. The same mark is on **Top processes** of a server.
- **The command palette finds settings and tabs.** Words such as `account`, `sign out`, `users`, `invite`, `token`, `groups`, `hub`, `s3`, `channels` or `maintenance` lead to their page, for what your role may open.
- **Keyboard and screen readers.** Tab no longer gets caught at a link in a dialog, Enter saves in every dialog, the incident list and the alert rules are one Tab stop each with arrows, Home and End inside, and a page opened from the keyboard keeps the focus. The detail of a rule or a check that covers the list takes the focus. A rule is opened with its name, so its switch is announced too. The values of a server chart can be read with a tap or the arrow keys, and are summed up in a sentence. Marks, loading pages and navigation have spoken names.
- **The clock drift of a server follows the server.** A page left open reads it again once a minute while the clock is off, instead of showing the first figure until a reload.
- **An empty list says what happens next**, and no longer asks a new hub to pick another tab. A name that is cut short shows in full when you point at it.
- **An Add host command that stops working while the window is open** moves you to **Done** and offers a new one. The command that removes an agent quotes its address and names Docker Compose. While the hub has not answered yet, the page says `Waiting for the hub…` instead of saying it cannot be reached.
- **Text is easier to read** in the Hostwatch colors. Grey and teal text is darker, and in light mode so are the orange text and the red count on a phone or a narrow sidebar. The large red and orange figures look as before.
- **A runbook command no longer covers Acknowledge and Mute.** On a phone held sideways, a tap on those buttons could copy a command of the incident instead.
- **API answers are not stored by the browser.** Every answer of the API, errors included, says `Cache-Control: no-store`, and the page asks for the server list with its `ETag` itself, so an unchanged list is still answered with `304`. Answers also carry `Referrer-Policy` and `Cross-Origin-Resource-Policy`, and with an `https` public URL `Cross-Origin-Opener-Policy`, each `same-origin`.
- **A limit on connections per address.** One address, or one IPv6 `/64`, can have 256 connections to the hub at once; a proxy listed in `trusted_proxies` has no limit of its own. All connections together stay below the open file limit of the hub, at most 1024. A connection over a limit is closed, and the log says so at most once a minute. An idle connection is closed after 75 seconds instead of 120.
- **Sign-in, setup and invitation requests take at most 16 KiB.** A larger one is answered with `413`. Signed-in requests take up to 256 KiB as before.
- **Several tabs.** On a quick connection a page no longer reads everything twice when it opens. The list of checks reads all its 90-day bars at once, and an account may now read 200 times in one go (still 10 a second after that), so five open tabs no longer run into "Too many requests".
- **The detail of a check or a rule slides on a phone** also when new data arrives at that moment. It used to jump.
- **Small fixes on checks.** The median of the last 24 hours is the same number on the strip and above the chart of a check, the time a check was paused no longer counts in how long it has been down, and a check added elsewhere shows on the page of its server without a wait.
- **The guides describe the screens.** The README says what hostwatch does and does not do, where it has been tried and what size of machine it needs. The guides say how to replace the master key and the secret of an agent, why the hub needs a name of its own, and no longer send you to `curl` for things the web UI does. The image build pins its base image.
- **Only a download counts toward the 5 backup downloads an hour.** A request that finds no archive to send no longer uses one up.
- **Losing access is said in words.** A save refused because your session ended says so instead of `Unauthorized`, and an admin made a viewer while on **Hub** or **Users** is told why the page changed.
- **A deleted Telegram topic no longer loses the alert.** The message is sent once more to the group without a topic, says that the topic is gone, and the channel stays marked until you fix **Topic ID**. A slow answer from Telegram does not repeat the message, and the banner that wake alerts cannot be delivered stays away while they still arrive. A closed topic, a restricted chat, a chat that takes no text and a banned bot are said in words. A pasted link that names no topic no longer empties **Topic ID**, and says so. **Send test** to such a topic gives each of its two messages its own 10 seconds, so a slow Telegram no longer makes a test fail that reached the group.
- **A pending rule says who and when**, as in `web-1 is over the line. Alerts at 20:41 if it stays there.` With more servers, the one that alerts first is named and the rest are counted. The alert opens at that time; before, it could open up to 15 seconds later. That also holds for a second server that is due while the first is being judged.
- **A rule says “No data” only when it has none.** One silent server used to mark the whole rule, and hid that the others were quiet, over the line or firing. The rule now keeps its state and names who sends nothing, and says when that server already has its own offline alert.
- **Accounts have a screen.** Under **Settings**, **Account** changes your name and password, lists where you are signed in and makes API tokens. Admins also get **Users**: invite people, make somebody admin or viewer, disable and enable accounts, sign them out, and revoke invites and tokens. What takes access away is said before you press the button.
- **S3 is set on the Backups page** instead of with `curl`: on or off, address, region, bucket, folder, address style and keys, with **Test target**, which says why it failed. The keys are never shown again. A new address or bucket needs the secret key again. **First steps** on Overview asks for the copy off the machine again.
- **Groups, tags and Add host commands** are under **Settings**, **Hosts**: make, rename and delete groups, make and delete tags, move a server to another group, and revoke a command that still works. Deleting a group says first which rules, maintenance windows, mutes and commands use it.
- **A server's checks move with it** to its new group. Before, they stayed in the old one, so rules and maintenance windows for the group missed them. When you pick another group, the server's form says first which rules stop watching it and which open alerts close, with no recovery message, and the incident says why it closed.
- **The S3 secret and channel secrets are not password fields any more**, so a browser no longer offers to save them as your sign-in for the hub. They are still shown as dots. If your browser saved an S3 key or a token as the password of the hub, delete that entry in its password manager.
- **Saving a server or a maintenance window no longer drops what the form did not list**, such as tags past the first 200.
- **A Telegram channel can send to one topic** of a group with topics. **Topic ID** is optional, and pasting the link of a message into **Chat ID** fills in both. A topic that does not exist, a bot that is not in the group and a bot that may not send there are said in words. Channels without a topic send as before.
- **Backups work with a relative `--data-dir`.** Every backup of a hub started with a data folder such as `--data-dir data` failed. `--data-dir` and `--config-dir` are now read from the folder the command starts in and kept as full paths.
- **No "Mute ended" on an incident that already recovered.** An incident that recovered in the same second a mute was applied to it could be marked muted after the fact.
- **A downloaded backup keeps its name**, `backup-<date>T<time>Z-<8 characters>.tar.gz`, as [the restore guide](docs/deploy/restore.md) writes it. Backups downloaded before as `hostwatch-backup-….tar.gz` restore as they are.
- **A check that fails or recovers is one line in the event list**, the one that says why, instead of two. Lines written before the update stay as they are.
- **Hub settings.** **Hub** changes the public URL, the time zone, how often agents report and whether addresses on your own network are allowed; how long data is kept and the other settings of the hub, which needed `curl` before, are under **Advanced**. A change that can lock you out, stop a check or delete data is explained before it is saved, and what you typed but did not save is kept while you look elsewhere, on **Backups** too. The waits between alert messages are set beside quiet hours under **Alert rules**.
- **Incidents read cleaner.** In the list, what holds now follows the title after a comma, as in `edge-sg-02 stopped reporting, silent for 5 min`, and goes to the next line in one piece. A check that is still failing says so once, in its title. A long server name wraps on its own page too. Right after an alert opens, its chart shows one number instead of the same number twice.
- **The root disk is no longer written as `/`** in alert titles, messages and the names on **Alert rules**: `db-primary disk at 91%`, and `The disk on db-primary is above 90% used.` Other disks keep their mount. Stored titles of alerts opened before the update stay as they are.
- **Small screen fixes.** A heartbeat in trouble stays in sight on a phone and in a narrow window, a long disk name no longer hides the state in the history of a rule, a stale backup whose last run failed is one banner, maintenance windows and mutes are counted apart, forms list servers by name, and a one-off maintenance window says its dates in words.
- The event list says why a check fails in words, such as `Billing API is failing: unexpected status 503`, and a server that goes silent or comes back is one line there instead of two. Lines written before the update stay as they are.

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

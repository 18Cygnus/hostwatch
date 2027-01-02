# Changelog

## 0.1.3

**Update your hub if you keep many of its tabs open:** with 0.1.2 an 11th page is refused, six tabs opened within a minute over plain HTTP can stop updating, and a page can say "Live" while nothing answers it. Otherwise nothing here is urgent.

[Install](https://github.com/18Cygnus/hostwatch/blob/v0.1.3/README.md#install-the-hub) · [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.3/README.md#update) · [Set up your backup](https://github.com/18Cygnus/hostwatch/blob/v0.1.3/README.md#set-up-your-backup)

**The database does not change.** Going back to 0.1.2 needs nothing but installing it the way you update: no restore, and what you changed since stays.

### New

- **Many tabs of one browser work, also over plain HTTP.** They share one connection to the hub.
- **Time wheels at every other time:** **Starts at** of a weekly window, the quiet hours with their summary, and the nightly backup. Press the time and turn it, or type it as before. A weekly window now says when it ends, and the quiet hours how long they last.
- **A guide for [a hub on Tailscale](https://github.com/18Cygnus/hostwatch/blob/v0.1.3/docs/deploy/tailscale.md):** access rules that keep a broken-into hub from opening SSH on your other servers, Tailscale Serve, and the key that expires after 180 days.

### Behaves differently

- A signed-in account or an API token may read 50 times a second instead of 10. Changes stay at 10.
- A page that gets no answer for 10 seconds says its data is stale instead of "Live".
- A browser without shared workers, or whose worker stops answering, keeps a connection per tab and lets it go 5 seconds after the tab is hidden, not 60.
- A DNS that comes and goes keeps one line in the event list, such as "The hub could not look up names 12 times, 4m in all".
- The disk card says "No data before 03:15", and the setup page "Time zone".

### Fixes

- Within one tab, a change seen on one screen, such as a paused check or a renamed group, is on the other screens at once.
- A DNS loss whose start could not be saved is no longer counted as thousands of hours long.
- Unplugging the last other disk no longer drops the keyboard focus that was on it.

### Coming from 0.1.2

Update the hub; the agents can follow later, only their version number changed. An open tab loads the new page by itself. With more than six tabs over plain HTTP, one can stay on the old page: close it and open it again. Coming from 0.1.1 or older, the database does change: read the notes of [0.1.2](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.2) first.

### Known limits

- A page whose shared connection has died can take about 25 seconds to notice.
- When only some of a page's reads get no answer, it still says "Live".
- While a repeated DNS loss goes on, its line counts it but does not say yet how long.
- The shared connection and the new wheels were not tried on a real iPhone, and the Tailscale guide not on a real tailnet.
- The limit of 0.1.0 about ten open pages updating late is gone. The other limits of [0.1.2](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.2) and [0.1.0](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0) still apply.

## 0.1.2

**Update your hub:** with 0.1.1 and older you may not hear that a server is down.

- **When the DNS of the hub fails,** it can take that for a cut internet line and hold back alerts about everything outside your network. Now servers and checks of IP addresses alert as always, and messages wait for their channel's name instead of running out of retries.
- **A hub that keeps freezing or restarting** never finishes the wait of an alert, and still looks healthy to your heartbeat service. Now it stops calling that service.

[Install](https://github.com/18Cygnus/hostwatch/blob/v0.1.2/README.md#install-the-hub) · [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.2/README.md#update) · [Set up your backup](https://github.com/18Cygnus/hostwatch/blob/v0.1.2/README.md#set-up-your-backup)

### The database changes: how to go back

0.1.1 and older do not start on the new database, and cannot restore a backup made after the update. Right before the update the hub makes a backup itself, unless you switched that off: then [copy the folders](https://github.com/18Cygnus/hostwatch/blob/v0.1.2/docs/deploy/hub.md#backing-up-by-hand) first. To go back, install the old version and restore that backup: [Going back](https://github.com/18Cygnus/hostwatch/blob/v0.1.2/docs/deploy/hub.md#going-back-to-an-older-version). The graphs stay, but you lose what you changed since the update. Reload open pages and sign in again, and make new API tokens. For the first 10 minutes no server is reported offline.

### New

- **A bell on the Disk card** turns off the alerts of one disk, such as one that is full on purpose. Its open alerts close at once, with no recovery message.
- **A calendar and time wheels** for a one-off maintenance window.

### Behaves differently

- **Acknowledge before the first message, and it is not sent** to any channel, unless it is already on its way. The summary after quiet hours marks acknowledged alerts, and is skipped when there is nothing else to say. A JSON webhook has `acknowledged`.
- **From the third stall or restart in a row,** the hub holds the heartbeat until it has run 5 to 7 minutes without another, and shows a banner. One update holds nothing back.
- **While names cannot be looked up,** checks of names wait, and so do messages to a channel whose name fails, without using up a retry. The hub says that the DNS is out, not the internet, and asks it far less.

### Also

- A cut line is recognised when all your names are under one domain, and better when you have one server outside.
- The "Wake alerts cannot be delivered" banner goes away once the failed message is no longer wanted.
- A rule switched off no longer shows up in the quiet hours summary.
- Settings fits on a phone, and an open page uses less processor.

### Coming from 0.1.1

Update the hub; the agents can follow later, only their version number changed. Coming from older than 0.1.1, read the notes of [0.1.1](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.1) and [0.1.0](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0) too.

### Known limits

- A hub that stalls or restarts every 7 to 10 minutes or so can keep calling the heartbeat service and still miss an alert that needs longer than 7 minutes. Give that service a grace time of 10 minutes.
- When every name the hub knows is under one domain and only the DNS fails, it still reports your sites.
- With one server outside, if it dies while only the DNS is out, its alert comes after the DNS is back.
- The other [limits of 0.1.0](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0) still apply.

## 0.1.1

hostwatch is self-hosted monitoring for a few servers. This version brings fixes for phones and tablets, from using 0.1.0 on an iPhone, and signed releases. **Update if you open hostwatch on a phone or a tablet.** Otherwise there is little new for you. The databases do not change, and the agent is the same but for its version number.

[Install](https://github.com/18Cygnus/hostwatch/blob/v0.1.1/README.md#install-the-hub) · [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.1/README.md#update) · [Set up your backup](https://github.com/18Cygnus/hostwatch/blob/v0.1.1/README.md#set-up-your-backup)

### On a phone or tablet

- **Charts work with a finger** on a server, an incident and a check: hold and drag to read a point, pinch to zoom in time, drag sideways to move along, tap twice for the whole range. Swiping up or down still scrolls the page.
- **Incidents on a phone are cards** you can see you can press, and none looks chosen. Going back, the list is where you left it. **Uptime checks** and **Alert rules** no longer show the first row as chosen.
- **Dialogs** keep the title and the buttons in place while the rest scrolls, and the buttons stay above the keyboard.
- The **Disk** and **Network** cards of a server with several disks are no longer taller than the others on a phone.

### On every screen

- A resolved incident says when it opened too: "Resolved · 2 d ago, opened 3 d ago". The list is sorted by opening time.
- The arrow keys now move along the charts of an incident and a check too.

### Signed releases

From 0.1.1 on you can check that an archive, `checksums.txt` or a Docker image was built by the release workflow of this project: [Check who built a release](https://github.com/18Cygnus/hostwatch/blob/v0.1.1/docs/deploy/agent.md#check-who-built-a-release). You may skip it, and `install.sh` does not do it.

### Coming from 0.1.0

- [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.1/README.md#update) the hub, then the agents. The agents can follow later: a 0.1.0 agent reports to a 0.1.1 hub as before.
- An open page reloads by itself. If the Home Screen app still looks old, close it and open it again.
- To go back, install 0.1.0 the same way. There is no backup to restore, and nothing is lost.

Coming from older than 0.1.0, read the notes of [0.1.0](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0) too.

### Known limits

What is not there yet and the known limits are the same as in the [notes of 0.1.0](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0).

## 0.1.0

hostwatch is self-hosted monitoring for individuals and homelabs, from a few hosts to a few dozen. One **hub** stores the data and serves the web UI, and a small **agent** on each server sends its numbers to it; agents only send data out and never run commands. You see CPU, memory, disk, network and load with their history, check websites, TCP ports and pings, and get alerts in ntfy, Telegram, Discord, Slack or your own webhook, with mute, planned maintenance and quiet hours.

The hub backs up its setup every night, to S3 storage too if you want, and other people can have an account as admin or viewer.

[Install](https://github.com/18Cygnus/hostwatch/blob/v0.1.0/README.md#install-the-hub) · [Update](https://github.com/18Cygnus/hostwatch/blob/v0.1.0/README.md#update) · [Set up your backup](https://github.com/18Cygnus/hostwatch/blob/v0.1.0/README.md#set-up-your-backup)

### Coming from 0.1.0-rc.1

- Update the hub, then the agents. The databases do not change, so to go back you install 0.1.0-rc.1 the same way, with nothing lost.
- **Commands are easier to copy:** on the setup page and in a runbook (the steps shown with an alert) you press a command to copy it, and every box with a value to copy, such as the recovery key or an install command, has its own copy button.
- **The timezone is picked from a list you can search**, on the first setup and in **Settings**, **Hub**.
- **A hidden First steps list comes back** from an icon next to the clock, or from **More** on a phone, until every step is done.
- **Uptime checks:** a pressed **HTTP**, **TCP** or **Ping** pill shows an X, the numbers on the tabs count that type, and a list the filters leave empty offers **Show all checks**.
- **Calmer screens:** the sidebar, tabs and dialogs move to their new shape instead of jumping, and a click changes the colour of a button instead of shrinking it.
- **On a phone or tablet** hostwatch has its own Home Screen icon (remove one you added before, add it again and sign in), and the buttons of a server stay on one row.
- In the Home Screen app of an iPhone or iPad, **Download** of a backup opens the Share sheet and the recovery key is copied, because a plain download could cover the app with no way back.
- A button pressed with the space bar while new data arrived did nothing; it works now.

### Coming from 0.1.0-alpha.3

Since then: settings, accounts and S3 on screen, every disk of a server, Telegram topics, and a hub that notices when its own internet is cut. **Before you update, read what changes in the [notes of 0.1.0-rc.1](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0-rc.1).** Above all:

- [Copy the hub's folders](https://github.com/18Cygnus/hostwatch/blob/v0.1.0/docs/deploy/hub.md#backing-up-by-hand) first. Going back without that copy loses the graphs, check history and event list.
- Disks opened from the file manager no longer open alerts, and their open alerts close with no message.
- Behind a proxy, list it in `trusted_proxies`, or everyone behind it shares one limit of 256 connections.

Coming from an older alpha, read the notes of [0.1.0-alpha.3](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0-alpha.3) and [0.1.0-alpha.2](https://github.com/18Cygnus/hostwatch/releases/tag/v0.1.0-alpha.2) too.

### Not there yet

- No logs and no process list. No email alerts and no two-factor sign-in.
- Muting for a time of your own choice is only in the API.
- Releases are not signed. It is a first version: see [where it has been tried](https://github.com/18Cygnus/hostwatch/blob/v0.1.0/README.md#where-it-has-been-tried).

### Known limits

- If your heartbeat and every public channel stop answering at once, and nothing else outside does either, the hub takes it for a cut internet line. Alerts about things outside your network then wait, also to a channel at home.
- If everything the hub knows outside your network has a name under one domain, and one of those sites is already down, the hub can believe too early that a cut line is back. An alert about something at home that dies meanwhile may then never reach your phone. A [heartbeat service](https://github.com/18Cygnus/hostwatch/blob/v0.1.0/docs/deploy/hub.md#heartbeat) on another domain avoids this. A later version fixes it.
- About ten pages open and visible at once under one account, with 50 busy servers, update late.
- On a disk slower than about 1,000 writes a second, saving can wait up to 4 seconds every few minutes. Use an SSD.
- If the machine of the hub stalls for more than about 30 seconds, for example when it runs out of memory, waiting alerts start counting again. A server that is down can then be reported about 5 minutes late, or 8 if an agent reports every 60 seconds. If the hub keeps stalling every few minutes, alerts may not come at all. After repeated stalls the hub also stops calling the heartbeat service for 5 minutes. Give that service a grace time of 10 minutes.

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

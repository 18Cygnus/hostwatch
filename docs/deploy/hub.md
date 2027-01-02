# Hub

The install steps are in the [README](../../README.md). This page holds what comes after them.

## On screen

From 0.1.0 on, what you change while the hub runs is in the web UI. **Settings** is in the sidebar, and under **More** on a phone. A phone does not redraw a Home Screen icon that was added before the hub had one of its own: remove that icon, add hostwatch again and sign in. On an iPhone with iOS 26 or later the icon opens hostwatch without the Safari bars; switch **Open as Web App** off while adding it to open it in Safari instead.

| Where | What |
|---|---|
| **Settings**, **Account** | your name and password, where you are signed in, your API tokens |
| **Settings**, **Users** (admin) | invite people, make them admin or viewer, disable accounts, sign them out, revoke invites and tokens |
| **Settings**, **Hosts** (admin) | groups, tags and the **Add host** commands that still work. A server itself is changed with **Edit** on its own page |
| **Settings**, **Hub** (admin) | public URL, time zone, how often agents report, your own network; under **Advanced**, how long data is kept |
| **Settings**, **Backups** (admin) | when and where backups are made, and the copy to S3 |
| **Alert rules** | rules, channels, the heartbeat, quiet hours and maintenance |

## Settings

The settings below are read when the hub starts.

Every setting has a flag, an environment variable and, except the config folder, a key in `<config_dir>/hub.toml`. A flag wins over the environment, the environment over the file. `hw hub --help` lists the settings and their defaults.

| Setting | Default | Meaning |
|---|---|---|
| `listen` | `127.0.0.1:8080` | where the hub serves plain HTTP. The Compose file sets `0.0.0.0:8080`, and publishes no port of the hub |
| `config_dir` | `/etc/hostwatch` | holds `hub.toml` and `master.key` |
| `data_dir` | `/var/lib/hostwatch` | holds the databases |
| `public_url` | empty | only pre-fills the setup wizard |
| `check_concurrency` | `64` | how many uptime checks run at once. See [Many dead targets](#many-dead-targets) |
| `trusted_proxies` | empty | addresses of the proxy, as CIDR. Only these may say which client and which scheme a request has |
| `log_level`, `log_format` | `info`, `text` | `debug`, `info`, `warn`, `error`; `text` or `json` |

`trusted_proxies` matters. Without it the hub believes it is reached over plain HTTP: it does not show the recovery key in the browser, and all agents count as one address for the rate limits and for the limit of 256 connections at once. IPv6 is counted per `/64`, so a whole LAN reached over IPv6 is one address too. Keep the list as narrow as the proxy: `127.0.0.1/32` for a proxy on the same machine, `172.30.0.0/24` in the Compose file.

```toml
trusted_proxies = ["127.0.0.1/32"]
log_level = "info"
```

## Size and disk

Use an SSD. The hub stores each report of an agent in its own transaction, so what reaches the disk is about 140 times the data it keeps. On an SD card or eMMC, as in a Raspberry Pi, a hub with 30 servers writes about 7 to 9 GB a day, some 3 TB a year. On a disk that manages fewer than 1,000 writes a second, reports also wait up to a few seconds every two to three minutes.

Measured with the alert rules as installed and full history, on a virtual machine held to one x86 or ARM core. Caddy is not in these numbers.

| Hub | 30 servers, 60 checks | 50 servers, 100 checks |
|---|---|---|
| RAM | about 80 MB, 120 MB during a backup | about 80 MB, 120 MB during a backup |
| CPU, share of one core | under 2 % | not measured |
| Data with full history | 270 MB | 450 MB |
| Written to disk per day | 7 to 9 GB | 16 to 19 GB |

## Files and keys

| Path | Mode | Content |
|---|---|---|
| `/etc/hostwatch/master.key` | `0600` | the key that encrypts secrets in the database. Created at the first start |
| `/var/lib/hostwatch/hostwatch.db` | `0600` | accounts, hosts, settings |
| `/var/lib/hostwatch/metrics.db` | `0600` | samples and charts. May be lost without losing the setup |

With Docker these are the volumes `hostwatch_hostwatch-config` and `hostwatch_hostwatch-data`, owned by UID 65532. The data folder has to be on a local disk, not on NFS or SMB.

Both folders belong to the hub's user and are closed to everyone else (mode `0700`). The systemd steps and the images make them that way. If you make a folder yourself, for `--data-dir` for example, give it to the hub's user and `chmod 700` it.

The key and the data are in two folders on purpose, so a copy of the data does not carry the key. Keep the recovery key in a password manager. To print it again with systemd:

```sh
sudo -u hostwatch hw master-key show
```

With Docker:

```sh
docker compose exec hub /hw master-key show
```

### The key as a Docker secret

This is optional. By default the key is a file in the volume `hostwatch_hostwatch-config`. To keep it in a file of your own instead, run this in the folder that holds `compose.yaml`:

```sh
(umask 077; docker compose exec -T hub /hw master-key show > master.key)
sudo chown 65532:65532 master.key
sudo chmod 400 master.key
cat > compose.override.yaml <<'EOF'
services:
  hub:
    environment:
      HOSTWATCH_MASTER_KEY_FILE: /run/secrets/master_key
    secrets:
      - master_key
secrets:
  master_key:
    file: ./master.key
EOF
docker compose up -d --wait && docker run --rm -v hostwatch_hostwatch-config:/c busybox rm /c/master.key
```

The hub now reads the key from that file, and does not start when the file is missing. The `master.key` here is the only copy on this machine: keep the recovery key in your password manager. Do not put the key into `HOSTWATCH_MASTER_KEY` instead, because `docker inspect` shows it.

## Backups

From 0.1.0-alpha.3 on the hub backs up the configuration database by itself, every night and before an upgrade that changes it or the metrics database (the charts), into `backups/` in the data folder. It keeps the last 14 nightly backups, and as many made by hand or before an upgrade; **Backups to keep** on the Backups page changes that. If the backup before an upgrade fails and only the metrics database would change, the hub writes a warning in its log and upgrades anyway. To bring a hub back from one of those files, see [The hub is gone. Now what?](restore.md).

Those copies leave out the master key and the charts. A backup on the same disk as the hub is lost with that disk: see [Backups on another machine, over S3](s3.md) or [Backups on another disk](#backups-on-another-disk), or copy the files to another machine regularly, for example with `rsync` as root. Keep the recovery key in your password manager: it is not in a backup. The files hold emails, password hashes, host names and addresses, so keep them private. With Docker, `docker compose cp hub:/var/lib/hostwatch/backups ./backups` gets them out of the volume.

## Backing up by hand

This is how to copy a whole hub, charts included, and the only way with 0.1.0-alpha.2 and older. Stop the hub, so the databases are complete, copy both folders, and move the copies to another machine. Treat them like a password: the config copy holds the master key.

With systemd:

```sh
sudo systemctl stop hostwatch-hub
sudo sh -c 'umask 077 && tar -czf hostwatch-data.tar.gz -C / var/lib/hostwatch && tar -czf hostwatch-config.tar.gz -C / etc/hostwatch'
sudo systemctl start hostwatch-hub
```

The two files belong to root and only root can read them.

With Docker, in the folder that holds `compose.yaml`. Move an older copy away first, or the new one lands inside it:

```sh
docker compose stop hub
docker compose cp hub:/var/lib/hostwatch ./hostwatch-data
docker compose cp hub:/etc/hostwatch ./hostwatch-config
docker compose start hub
```

## Backups on another disk

From 0.1.0-alpha.3 on.

The hub writes its nightly backups to `backups/` in the data folder, on the same disk as the databases, so a disk that dies takes both. To keep them on a second disk or a network share, give the hub a folder there and make it the backup folder.

With systemd, the service may only write to its own folders. Make the folder, then allow it:

```sh
sudo install -d -o hostwatch -g hostwatch -m 700 /mnt/usb/hostwatch
sudo systemctl edit hostwatch-hub
```

For a second disk or a USB disk, enter:

```ini
[Service]
ReadWritePaths=-/mnt/usb/hostwatch
```

Keep the `-`. Without it the hub does not start at all (`226/NAMESPACE`) while the folder is missing.

For a network share such as NFS, do not use `ReadWritePaths`: while the server is off, systemd itself hangs before it starts the hub, and nothing watches your servers until the share is back. Enter this instead, which lets the service write wherever its user may, except in `/usr`, `/boot` and `/etc`:

```ini
[Service]
ProtectSystem=full
```

The share has to let the user `hostwatch` write to the folder. Then, in both cases:

```sh
sudo systemctl restart hostwatch-hub
```

With Docker, make the folder on the host for the hub's user:

```sh
sudo install -d -o 65532 -g 65532 -m 700 /mnt/usb/hostwatch
```

Add it to the `volumes` of `hub` in `compose.yaml`, and run `docker compose up -d`:

```yaml
      - /mnt/usb/hostwatch:/backups
```

Then tell the hub. As an admin, open **Backups** (on a phone it is under **More**). Under **Folder**, enter `/mnt/usb/hostwatch` with systemd or `/backups` with Docker, press **Save**, and then **Back up now**. The page says when the last backup finished and in which folder it is. Do it once more after the next restart of the hub, to see that it still works.

Connect the disk before you save the folder. The hub then puts an empty file in it, `.hostwatch-` and 8 characters that name this hub. With the disk unplugged the file is not there, and the backup fails with `folder_missing` instead of filling the system disk. Leave the file where it is.

Stop the hub before you unplug or unmount the disk, with `sudo systemctl stop hostwatch-hub` or `docker compose stop hub`: a running hub can keep the disk in use even after `umount` says it worked. When the disk is back, restart the hub, with `sudo systemctl restart hostwatch-hub` or `docker compose restart hub`.

## Restoring a copy

This is for the two copies of [Backing up by hand](#backing-up-by-hand). For a `backup-....tar.gz` file, see [The hub is gone. Now what?](restore.md) instead.

**This deletes what the hub holds now.** Hosts added after the copy was made have to be added again.

With systemd, in the folder that holds the two files. On a new machine, install the hub first, and point the same name at it: sign-in and agents only work at the public URL saved in the copy.

```sh
sudo systemctl stop hostwatch-hub
sudo rm -rf /var/lib/hostwatch /etc/hostwatch
sudo tar -xzf hostwatch-data.tar.gz -C /
sudo tar -xzf hostwatch-config.tar.gz -C /
sudo systemctl start hostwatch-hub
```

With Docker, in the folder that holds `compose.yaml` and the two copies. Use exactly these commands: files copied into an existing volume can end up owned by another user, and the hub then does not start.

```sh
docker compose down
docker volume rm hostwatch_hostwatch-data hostwatch_hostwatch-config
docker compose create hub
docker compose cp -a ./hostwatch-data/. hub:/var/lib/hostwatch
docker compose cp -a ./hostwatch-config/. hub:/etc/hostwatch
docker compose up -d
```

## Going back to an older version

A newer version may change the database so that the older one refuses to start. To go back, install the older version the way you [update](../../README.md#update), with the older version number, and then restore the backup made before the update, see [The same machine](restore.md#the-same-machine). Coming from 0.1.0-alpha.2 or older, restore the copy you made by hand.

0.1.2 changes `hostwatch.db`. 0.1.1 and older say `database was written by a newer hostwatch` and do not start, and they cannot restore a backup made after the update. Going back needs a backup from before the update, and what you changed since then is lost.

0.1.3 changes neither database: to go back from 0.1.3 to 0.1.2, install 0.1.2 and restore nothing.

## What removing leaves behind

The commands in the README remove the hub and its data. These stay until you delete them yourself:

- the downloaded archive, `hw`, `checksums.txt` and the other files of the release;
- the copies you made by hand, **with the master key in them**, and backups on another disk or in S3;
- your check at the heartbeat service, which reports the hub as down until you delete it;
- with systemd: the folder `/etc/systemd/system/hostwatch-hub.service.d` if you ran `systemctl edit`, and Caddy, still serving on ports 80 and 443, with its `Caddyfile` and certificates. Remove the hub's block from the `Caddyfile`, or `sudo apt-get remove --purge caddy` if it served nothing else;
- with Docker: the images and the `hostwatch` folder with `compose.yaml`, the `Caddyfile` and, if you made [the Docker secret](#the-key-as-a-docker-secret), `master.key`.

## Health

`GET /healthz` answers `200 {"status":"ok"}` when the hub can write its databases, and `503` when it cannot. It needs no sign-in.

`hw healthcheck` asks that address and exits 0 or 1. It takes the port from `listen`; `--url` names another address. The container image runs it as its health check. On a systemd machine run it as the hub user, which can read `hub.toml`: `sudo -u hostwatch hw healthcheck`.

## Heartbeat

From 0.1.0-alpha.3 on.

A hub that is down, or cut off from the internet, cannot tell you so. Someone outside has to notice. Give the hub the address of a heartbeat service and it calls that address every 60 seconds. When the calls stop, the service tells you. Pick one that runs outside your hub's provider and home, and reaches your phone without the hub.

The hub calls only while it can still do its job: in the last 2 minutes the alert engine, the check scheduler, the alert dispatcher and the notification sender did their work, and right now both databases and the data folder can be written. Otherwise it stays quiet, even when the page and `/healthz` still answer, logs `heartbeat not sent, the hub is not healthy` with the reason, and shows admins a banner that says why. One notification channel that fails does not stop the calls. They stop when every channel that is turned on needs its settings entered again.

One more kind of trouble keeps it quiet for a while. Each time the hub starts, its machine stalls for more than 30 seconds or its clock jumps, waiting alerts have to wait from the start again. After the third time in a row, in any mix, the hub stops calling until it has run without another one for as long as its slowest alert needs, from 5 up to 7 minutes. Alerts of `log` urgency do not count. Such a run also ends the row, so an update, or a single stall, holds nothing back. The hub shows a banner about this, also without a heartbeat address.

The 7 minutes do not cover every alert. A hub that stalls or restarts every 7 to 10 minutes or so can keep calling the service and still miss an alert that needs longer: the default "Uptime check failing" rule on a check that runs every 5 minutes needs up to 10 minutes 15 seconds, a "Host offline" rule of 4 minutes with an agent that reports every 60 seconds needs 8 minutes, and a rule set to 10 minutes needs more than that.

With [healthchecks.io](https://healthchecks.io), which has a free plan: add a check with a period of 1 minute and a grace time of 10 minutes (longer than the 5 to 7 minutes a hub waits after repeated starts or stalls), set how it reaches you, and copy its ping URL. A Push monitor of [Uptime Kuma](https://github.com/louislam/uptime-kuma) on a machine somewhere else works too.

With that grace time, heavy trouble on the machine of the hub can still leave a gap of up to about 11 minutes between two calls, for example a stall of more than two minutes a few minutes after two earlier ones. The service then reports a hub that is still running.

The URL is a secret: whoever has it can keep the check green while your hub is down. The hub encrypts it and never shows it again. To save it, open **Alert rules**, then **Channels**, press **Add URL** under Heartbeat and paste it. **Send test** calls it once and shows the outcome. **Change URL** replaces or removes it. Then stop the hub for fifteen minutes and check that the message reaches your phone.

A receiver on a private or Tailscale address needs [private addresses](#checks-on-your-own-network) to be allowed.

What you see on the service:

| What happened | On the heartbeat service | On the hub |
|---|---|---|
| The hub or its machine is off | Down after the grace time | Nothing |
| The internet of the hub is cut, for example a home router that is up while the line is down | Down after the grace time, and up again when the line returns | A banner says the hub has no internet, see [When the hub loses its internet](#when-the-hub-loses-its-internet). Messages about alerts raised meanwhile wait and go out when it is back |
| The hub cannot look up names: its DNS fails while the line is there | Down after the grace time | A banner says so, see [When the hub cannot look up names](#when-the-hub-cannot-look-up-names) |
| The hub runs but cannot do its job: full disk, read-only folder, a stuck part, a hub that keeps stalling or restarting | Down after the grace time | A banner and the log say why. The page may still load |
| The service or the URL is at fault | No calls arrive, or it rejects them | A banner says the heartbeat URL is not answering |

While the line is down nothing can reach you from the hub. The heartbeat is the signal you have then, and it is meant to stop.

## When the hub loses its internet

From 0.1.0 on.

A home router that stays up while the line is down would make every website and server outside your home look dead. So before the hub reports one, it asks whether it still has internet: it opens a connection to addresses you already gave it, of your heartbeat, your notification channels and your check targets, and starts with the one that answered last. It sends nothing over them. One answer is enough, and the alert goes out as always. A check that passes, a heartbeat, a message or the report of a server counts as an answer too.

The hub has no internet when **two machines outside that answered until now fall silent together**, and nothing else outside answers. The DNS of the hub counts as one of the two: when no name can be looked up and the only machine outside is silent, the line is cut. One silent machine alone is a dead machine, also when many sites are on it. An address that stopped answering while the internet was there is dead, and its silence says nothing later. It asks the addresses that your names had before, so a DNS that fails says nothing about the line, see [When the hub cannot look up names](#when-the-hub-cannot-look-up-names).

Until something outside answers:

- checks of outside addresses are not judged: no result is stored, their state and uptime stay, and no alert is opened. They run again 20 seconds after the internet is back;
- servers that report from a public or Tailscale address are not reported as offline. Their silence counts only the time the hub had internet since their last report, and when the line dropped in that time they get 2 minutes on top of the rule, so that a healthy agent has a few chances to connect again;
- checks and servers on your home network are judged as always, and reach you through a channel on that network;
- the host list shows such a server as not judged since that time, and not as down, unless it already has an alert;
- the page shows a banner that says so, with the time of the last answer, and the event list gets one line when it starts and one when it ends.

Once the internet has stayed for 2 minutes, an outage of 3 minutes or more gets one message with its start, end and length, counted from the last answer the hub had from outside, for today: it does not ring at night and joins the morning digest in quiet hours. Drops are added up, and there is at most one such message in half an hour. What really died during the outage gets its own alert afterwards. A server that died then is told about 5 minutes after the internet returns, because a healthy agent gets the 3 minutes of the rule and 2 more to connect again. Messages to a channel outside wait for the internet without using up a retry, and go out within about a minute after the service answers again. A channel that never took a message or a **Send test**, and one with a Tailscale address, is tried as always instead: the hub does not know whether it is out of reach.

The hub only guesses when it has a witness to ask: a heartbeat URL or a notification channel with a public address that has answered before. Without one it judges as before, also a Tailscale server when the hub has no network route. A channel on your own network does not count.

Its limits:

- A login or billing page of the provider that answers every connection looks like internet.
- IPv4 down with IPv6 up, or the reverse, looks like internet.
- Behind a proxy that does not pass the address of the agent on, the hub cannot tell which servers are outside, see [Behind a proxy you already run](#behind-a-proxy-you-already-run).
- A server that reports over a VPN with a private address counts as local, except over Tailscale.
- A service at home with a public name, reached through the router (hairpin NAT), can answer while the line is down, and looks like internet.
- A device on your home network that reports from a public IPv6 address counts as outside, so it is not judged while the internet is out.
- With one machine outside and nothing else to ask, a cut line looks like a dead machine, and you get its alert, unless your names are in two domains or more: then the DNS that fails with it tells the hub. The price is that when this one machine dies while only the DNS is out, its alert comes after the DNS is back. A **Host offline** rule of about a minute is too short for this and can still alert when the line is cut. A heartbeat service outside your servers avoids all of this.
- Two machines outside that die within a few minutes of each other can look like a short cut first, until another one answers. Their alerts then come up to about 2 minutes later.
- When everything the hub knows outside dies within a few minutes, that looks like a cut line. The banner shows and says so, and until one of them answers no alert about them is opened or sent, not even to a channel at home. This has no time limit. A channel outside that has worked before is one of the addresses the hub asks, so while it answers the alerts do go out. Alerts of your home network are not affected. The more independent addresses the hub knows, the less likely this is. A heartbeat helps most, because the hub calls it every minute; that a channel died shows only at the next message or question. An answered ping or the report of a Tailscale server is no proof by itself, because both can work without the internet. But the hub calls itself offline only while two machines outside are silent, so when they answer and at most one other is still silent, that one is dead and the outage is over. If two public machines die during one outage and only Tailscale servers are left, the hub keeps saying it has no internet until one of the two answers, and opens no alert about servers and sites outside: a Tailscale server at home would look the same while the line is still out. When a ping is all that is left, the hub sees the return at the next run of that check.
- A server that is its own only witness over the other address family, such as ntfy with an IPv4 address only while the agent reports over IPv6, can hide its own death. A heartbeat service avoids this too.
- A cut shorter than about 40 seconds can pass unnoticed. It is not in the event list then. It raises no alert by itself: a check that fails in it is tried once more, unless there is only one machine outside. Only a check that alerts on its first failure can still do so, when cuts in quick succession hit all its tries.

## When the hub cannot look up names

From 0.1.2 on.

The line can be there while the DNS of the hub is not, for example when the resolver in your network stops. The hub notices when no name outside your network that worked until now can be looked up within 10 seconds, in two domains or more. A DNS that is only slow is not out. Until one of them can be looked up again:

- checks of a name outside your network are not judged: no result is stored, their state and uptime stay, and no alert is opened. They run again within about half a minute after the DNS is back. A site that died meanwhile gets its alert then;
- servers that report to the hub and checks of an IP address do not need names. They are judged as always, unless they are on the only machine outside that still answered: the alert about that one comes after the DNS is back, see the [limits above](#when-the-hub-loses-its-internet);
- checks on your home network are judged as always too. When the resolver that fails also knows the names of your home network, a check such as `http://nas.lan/` cannot find its target and alerts. A check of the IP address does not;
- a message to a channel with a name waits without using up a retry while that name cannot be looked up, and goes out within about a minute after it can. The timeline of the incident says so once for each channel, such as "Alert to phone waits for the DNS of ntfy.sh". That is so for ntfy.sh or Telegram, for a channel at home whose name has gone as well, and when only the DNS of that channel fails. A channel whose name can be looked up, or that you gave as an IP address, gets its message at once;
- your heartbeat service gets no call either, and reports the hub as down after its grace time;
- the page shows a banner that says so, and the event list gets one line when it starts and one when it ends. A DNS that comes and goes does not fill the list: from the second time on, one line is kept up to date and counts them, such as "The hub could not look up names 12 times, 4m in all". From 3 minutes on you get one message about it afterwards, under the same rules as after an outage of the internet.

What the hub asks stays small, also with many checks, so that a resolver with a limit does not shut the hub out. Pi-hole takes 1,000 questions a minute from one device by default:

- a check whose name cannot be looked up while the hub knows that its DNS or its line is out is not tried a second time, and runs again after 5 to 10 minutes, or about 20 seconds after that ends;
- to see whether the DNS is back, the hub looks up 4 names every 10 seconds. It looks up at most 16 names at once, also when it renews the addresses of your names once an hour;
- the name of a channel or of the heartbeat that fails is asked for every 30 seconds. The name of a site is asked for by its own check only;
- to see whether the line is there, the hub opens at most 8 connections in 10 seconds, and none while all is well.

With 200 checks of names every minute that is about 400 questions a minute while all is well, and about 300 while the DNS is out. Only the first two minutes of an outage have more, because each check then still makes all its tries. A search domain in `/etc/resolv.conf` doubles the questions for a name that fails. With more than one name server there, each of them gets these questions.

Its limits:

- A check on your home network that redirects to a name outside is judged by its own name, so it fails and alerts while the DNS is out.
- When only the DNS of one domain fails, the checks of its names fail and alert as usual. When every name the hub knows is under one domain, it cannot tell its own DNS from the DNS of that domain, and does the same. A name under another domain, such as a heartbeat service, avoids this.
- When the DNS of two domains fails at the same time, for example because they share one provider, and the hub knows no other, it looks like the DNS of the hub, and those sites raise no alert until one of the two is back. That is so too when the first one failed long before.
- A name that is still answered from a cache or from `/etc/hosts` counts as a DNS that works. Until the cache forgets it, a site whose name is already forgotten can be reported.
- A message to a channel whose domain never comes back waits until you change or turn off the channel. Its last error is on the page of the channel.

## Disks of a server

A server with more than one disk has one row of boxes on its page, under the four cards: a box per disk, as wide as the disk is large, the largest first, filled as far as it is used. The order is made when you open the page and then stays; a new disk comes last. What does not fit is folded into **+N**, the smallest first, but never `/`, the disk you picked or a disk from 85 % on. Press a box and the **Disk** card shows that disk, with its size. The browser keeps that choice for the server; at first the card shows `/`. `/boot` and `/boot/efi` count as another disk only from 85 % on. The line in the card goes back as far as the hub keeps the history of one disk, 3 days unless you changed it.

### Alerts of one disk

Some disks are full on purpose. The bell on the **Disk** card lists the disks of the server, each with a switch. A disk that is off is watched by no disk rule, neither **Disk almost full**, **Disk will fill** nor a disk rule you made. Its box and the card show a crossed bell, it is not the fullest disk of the server, and its numbers and history are kept. It stays off when you unplug it and mount it at the same folder again.

Switching a disk off closes its open alerts at once, with no recovery message, and their timeline says who did it. **Undo**, or the switch, turns the alerts on again: the disk is judged from the start, and a new alert opens if it is still full. The page of a disk rule names what is not watched. Only an admin can change this.

### Disks opened from the file manager

hostwatch does not alert about a disk that the file manager of a desktop opened, at `/run/media/<user>/<name>` or `/media/<user>/<name>`: it comes and goes with whoever is signed in. Such a disk says **no alerts** in the **Disk** card, neither **Disk almost full** nor **Disk will fill** watches it, and it is never the fullest disk of the server. An alert that was open for one closes by itself after the update, with no message.

Most desktops open such a disk for the signed-in user only. The agent that the install command or Docker runs has a user of its own and cannot look inside, so the disk is then not in the list at all, and the log of the agent says `permission denied` for it. An agent you run as yourself sees it.

The path alone decides. A disk or network share that you mounted there yourself, such as `/media/nas/photos`, gets no alerts either, and neither does a disk that a tool such as `devmon` opened at `/media/devmon/<name>`.

To get alerts for any of these, mount the disk at a folder of its own, such as `/mnt/backup`, from `/etc/fstab`:

1. Find its `UUID` and type with `lsblk -f`.
2. Unmount it in the file manager, then make the folder: `sudo mkdir -p /mnt/backup`.
3. Add one line to `/etc/fstab`, with your `UUID` and type: `UUID=1234-ABCD /mnt/backup exfat defaults,nofail 0 2`. With `nofail` the server still starts when the disk is not there. On an exFAT, FAT or NTFS disk add `,uid=1000,gid=1000` to the options, with your own numbers from `id`; without it only root can write to the disk.
4. Mount it with `sudo mount -a`.

A disk at `/media/<name>`, one level only, under `/mnt`, under `/srv` or anywhere else is watched.

## Disk will fill

The **Disk will fill** rule wakes you in two cases:

- a mount keeps growing, is more than 70 % used and will be full within 4 hours;
- a mount has almost no space left: 1 % or less, and at most 1 GiB.

A mount is one disk or volume of a server, named by the folder it appears at, such as `/` or `/data`.

Every mount is judged on its own, by this rule and by **Disk almost full**. Each gets its own alert, which names the mount unless it is `/`, and **Mark resolved** quiets that mount only. Disks of one server that become a problem at the same time arrive as one message.

The used percent is the one `df` shows: the share of the space that can still be written. Linux keeps some space of an `ext4` disk for root, so such a disk shows 100 % while about 5 % is still set aside.

The forecast is a straight line through the last 6 hours and needs an hour of readings. A full disk is reported without waiting for them.

The alert ends when the disk stops filling up, which does not mean it has room again. The message then says `web disk /data is no longer filling up` and how full the disk is, and names **Disk almost full** when that is still open for the disk.

### A disk that is no longer reported

When the disk of an open alert has not been in the reports for 10 minutes, because it was removed, unmounted or hangs, the alert says so. It stays open until the disk is reported again or you press **Mark resolved**.

After 24 hours without that disk, while the server keeps reporting, the alert closes by itself. You get one message that says so, unless recovery messages are off for the rule or you were never told of the alert. It is not a recovery: a disk that hangs for more than a day is closed too. If the disk comes back full, you get a new alert. **Mark resolved** on such a disk is forgotten after the same 24 hours. Time in which the server is silent or the hub is off does not count.

A server with more than 16 mounts reports `/` and the 15 that were fullest in the last 30 minutes, so a disk you have just cleaned is still seen to recover. An agent of an older version drops it at once. When more than 15 other mounts are fuller, a disk with an open alert can drop out and be called no longer reported.

### A large nightly job can set it off

A backup or another job that takes more than about a quarter of the disk and runs for an hour or longer looks like a disk that is filling up, so it can wake you every night. Open **Alert rules** (on a phone it is under **More**), choose **Disk will fill** and either:

- raise the number in **only once it is above**, to more than the disk reaches during the job; or
- choose **Tell me today** or **Just log it** instead of **Wake me up**.

Both change the rule for every server it watches.

### Other limits

- A disk that was quiet and starts to grow is reported later than 4 hours ahead: about 2 hours at 10 % an hour, minutes at 40 % an hour or more. **Disk almost full** (90 %) stays on for this.
- After a large clean-up there can be no forecast for up to 6 hours.
- On a server added a short while ago, a cycle longer than the readings (a log rotated every few hours) looks like growth.
- A disk that grows in steps, for example once an hour, may never alert if the rule waits longer than 20 minutes.
- A disk that is often unreadable, such as a network disk that stalls, may never open an alert.

## Ping checks

Ping checks need permission to send ICMP echo requests. The Compose file already gives it. With systemd, run once:

```sh
echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/60-hostwatch-ping.conf
sudo sysctl --system
```

This lets every group on the machine open ping sockets. Without it a ping check reports that ping is not permitted on this machine, not that the target is down. Delete the file when you remove the hub.

A DNS server that does not answer the question for the IPv6 address (AAAA) of a name makes every check of that name fail. Give a ping or TCP check the IP address instead. An HTTPS check of the address fails with a TLS error, because the certificate is for the name, so there the DNS server has to answer.

## Checks on your own network

The hub does not connect to private addresses, such as `192.168.1.10` or a Tailscale address, until an admin allows it. Loopback, link-local and cloud metadata addresses are always refused.

To allow it, add the check as usual under **Uptime checks**. The form says that the address was refused and offers **Allow private addresses**. From then on, uptime checks and notification channels may reach machines on your own network.

To switch it on or off later, open **Settings**, then **Hub**, **Allow addresses on your own network**. Before it is switched off the page lists the checks, channels and S3 storage with a private address, which stop working, and those that use a name, which stop too if the name points into your network.

## Time zone

The setup page asks for the time zone. A hub whose first admin was made with `hw user create-admin` skipped that page and is on UTC. Change it under **Settings**, **Hub**, **Time zone**. Nightly backups, quiet hours and weekly maintenance windows keep their clock time and are read in the new zone.

## Many dead targets

A check holds one of the `check_concurrency` slots while it waits for an answer. A dead target is waited for until the timeout, once and then again for each extra try. With the defaults (every 60 seconds, 10 seconds, 2 extra tries) that is 30 seconds of every minute, so about 128 dead checks fill all 64 slots. Other checks then start late, and the hub logs `checks start late`. Pause checks whose target is gone, or lower their timeout or their extra tries. `check_concurrency` can be raised, but above 64 pings sent through `CAP_NET_RAW` start to lose replies.

## Logs

The hub writes one line for every request, so a flood of requests can grow the log quickly. The Compose file caps it. With systemd, cap journald, for example in `/etc/systemd/journald.conf.d/hostwatch.conf`, and run `sudo systemctl restart systemd-journald`:

```ini
[Journal]
SystemMaxUse=500M
RateLimitIntervalSec=30s
RateLimitBurst=1000
```

`SystemMaxUse` applies to the whole journal of the machine.

## Firewall

With the proxy on the hub machine, open ports 22, 80 and 443 only. Port 8080 stays closed: the hub listens on loopback.

## Give the hub a name of its own

Use a name that no other web app shares, such as `hub.example.net` for the hub alone. Without HTTPS, the same goes for its IP address. Browsers do not keep the ports of one name apart, so another app under the same name or address could get hold of your sign-in. If you cannot separate them, run only apps there that you trust as much as the hub.

## Other ways to get HTTPS

Agents verify the certificate against the system's certificate store and have no switch to turn that off, so a self-signed certificate does not work. Whatever sits in front of the hub has to:

- use a certificate from a public CA, under a name that does not change (agents remember the address they were given);
- pass request bodies of 256 KiB, and the `Authorization` and `Origin` headers;
- send `text/event-stream` responses on at once, without buffering, and allow idle connections for more than 45 seconds;
- set `X-Forwarded-For` and `X-Forwarded-Proto`, from an address listed in `trusted_proxies`;
- not put its own login in front of `/agent/` or `/install.sh`.

Options that can meet this, not tested by this project:

- **Caddy with a free dynamic DNS name**, when you have a public address and no domain.
- **Tailscale Serve** (`tailscale serve --bg 8080`) keeps the hub inside your tailnet; every server you watch has to join it. [A hub on Tailscale](tailscale.md) has the steps, the access rules that keep the hub from reaching your servers, and key expiry. **Tailscale Funnel** (`tailscale funnel --bg 8080`) makes it public without a domain.
- **Cloudflare Tunnel** with a domain at Cloudflare. TLS ends at Cloudflare, so Cloudflare can read the traffic, agent secrets included. Quick tunnels change their address and do not fit.

### A private network without HTTPS

On a network that only you use, such as your LAN at home, the hub can do without HTTPS and without Caddy. Give the hub a name or address of its own there too, and do not share that address with an app you do not trust, see [why](#give-the-hub-a-name-of-its-own). Anyone on that network can read the traffic, passwords included.

- **With systemd:** put `listen = "0.0.0.0:8080"` in `/etc/hostwatch/hub.toml` in place of the `trusted_proxies` line, then `sudo systemctl restart hostwatch-hub`. If `ufw` is on, run `sudo ufw allow 8080/tcp`.
- **With Docker Compose:** in `compose.yaml`, delete the `caddy` service and the `HOSTWATCH_TRUSTED_PROXIES` line, and add `ports: ["8080:8080"]` to `hub`. Then run `docker compose up -d --remove-orphans`.

Open `http://192.168.1.5:8080`, with the address of your hub machine, and give that as the public address on the setup page. A hub that already has another public address has to be given this one first, see [A mistyped public URL](#a-mistyped-public-url). The setup page does not show the recovery key over `http`, it says how to print it. **Add host** adds `--allow-insecure-http` to the command by itself.

## Behind a proxy you already run

A machine that already serves websites keeps its web server. Skip the Caddy step and add the hub to that server.

With Caddy, add this block to your own `Caddyfile` and run `sudo systemctl reload caddy`:

```caddyfile
hub.example.net {
    reverse_proxy 127.0.0.1:8080 {
        flush_interval -1
    }
}
```

With nginx, add a site with your certificate for the name, then `sudo nginx -t && sudo systemctl reload nginx`:

```nginx
server {
    listen 443 ssl;
    server_name hub.example.net;
    ssl_certificate /etc/letsencrypt/live/hub.example.net/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/hub.example.net/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_read_timeout 3600s;
        client_max_body_size 512k;
    }
}
```

Keep `$http_host`: `$host` drops the port, and a hub at `https://name:8443` then refuses sign-in. Do not add basic auth to the proxy; it blocks the agents and the API.

With Docker Compose, delete the whole `caddy` service from `compose.yaml`, and point the proxy at `http://172.30.0.10:8080` instead of `127.0.0.1:8080`. Delete the service, do not only leave it stopped, or the next `docker compose up -d` starts it again. Then run `docker compose up -d --remove-orphans`, which also removes a Caddy that is already running and holds ports 80 and 443.

## Problems

| What you see | What to do |
|---|---|
| The page does not open | Check that the name points to this machine, then `sudo ufw allow 80,443/tcp` if `ufw` is on. Read `sudo journalctl -u caddy --no-pager` or `docker compose logs caddy` |
| `address already in use` on port 80 or 443 | Another web server has the port: see [Behind a proxy you already run](#behind-a-proxy-you-already-run) |
| `address already in use` on port 8080 | Set `listen` in `hub.toml` to a free port and use that port in the proxy |
| `Pool overlaps` from Docker | Another network uses `172.30.0.0/24`: change the subnet, `ipv4_address` and `HOSTWATCH_TRUSTED_PROXIES` in `compose.yaml` together |
| You changed the `Caddyfile` of a running Compose setup | `docker compose restart caddy` |
| The hub is behind a home router | Forward ports 80 and 443 to it, or use Tailscale or Cloudflare Tunnel. The hub server itself often cannot reach its own public name: point the name at its local address in `/etc/hosts` |

## If a secret leaked

| What leaked | What to do |
|---|---|
| Your password | **Settings**, **Account**: change it, which signs you out everywhere else. API tokens keep working, so revoke the ones you do not recognise |
| An API token | **Revoke** it under **Settings**, **Account**, or for somebody else under **Settings**, **Users** |
| An **Add host** command | **Revoke** it under **Settings**, **Hosts**. Delete hosts you did not add |
| An invite link | **Revoke** it under **Settings**, **Users** |
| The secret of an agent (`credentials.json`) | [Replace the agent's secret](agent.md#replace-the-secret-of-an-agent) |
| The heartbeat URL | Make a new check at the service, then **Change URL** under **Alert rules**, **Channels** |
| An ntfy topic, a bot token or a webhook address | Make a new one at the service, then **Edit** the channel. For ntfy, type a new topic and subscribe to it on your phone |
| An S3 key | Make a new key at the storage, [send it to the hub](s3.md#switch-s3-on-again-or-send-a-new-key), then delete the old one |
| The master key or the recovery key | [Replace the master key](#replace-the-master-key) |

Screens for accounts and hosts are in hubs from 0.1.0 on.

### Replace the master key

There is no command for this. You take the old key away, the hub makes a new one, and you type the secrets in again. Hosts, history, accounts and rules stay.

With systemd:

```sh
sudo systemctl stop hostwatch-hub
sudo mv /etc/hostwatch/master.key /etc/hostwatch/master.key.old
sudo systemctl start hostwatch-hub
curl -fs --retry 10 --retry-delay 1 --retry-connrefused http://127.0.0.1:8080/healthz
sudo -u hostwatch hw master-key show
```

With Docker, in the folder that holds `compose.yaml`:

```sh
docker compose stop hub
docker run --rm -v hostwatch_hostwatch-config:/c busybox mv /c/master.key /c/master.key.old
docker compose up -d --wait hub
docker compose exec hub /hw master-key show
```

If you keep the key [as a Docker secret](#the-key-as-a-docker-secret) or in `HOSTWATCH_MASTER_KEY`, remove that setting instead of moving a file, run `docker compose up -d --wait hub`, and print the new key with `docker compose exec hub /hw master-key show`.

Then:

1. Save the new recovery key, which the last command printed, in your password manager.
2. A banner lists the saved secrets the hub can no longer read. Type them in again: notification channels and the heartbeat URL under **Alert rules**, **Channels**, and the S3 secret under **Backups**. **A channel sends nothing until you do**, and while every channel waits, your heartbeat service reports the hub as down.
3. Do not type the old values. Whoever has the old key and an old copy of the database can read them, so make new bot tokens, topics, webhook addresses, S3 keys and heartbeat URLs at those services, and switch the old ones off.
4. Under **Backups**, press **Back up now**. Delete the backups made before, on the hub and wherever you copied them, and then the old key: `sudo rm /etc/hostwatch/master.key.old` with systemd, `docker run --rm -v hostwatch_hostwatch-config:/c busybox rm /c/master.key.old` with Docker, or the old `master.key` next to `compose.yaml` if it was a Docker secret. A backup made before the change needs the old recovery key to read the secrets in it.

## Lost the password

On the hub machine, stop the hub, set a new password, and start it again. The command asks for the password twice and signs the account out everywhere. It does not end the account’s API tokens and does not switch a switched-off account on.

With systemd:

```sh
sudo systemctl stop hostwatch-hub
sudo -u hostwatch hw user reset-password --email you@example.net
sudo systemctl start hostwatch-hub
```

With Docker, in the folder that holds `compose.yaml`:

```sh
docker compose stop hub
docker compose run --rm --no-deps hub user reset-password --email you@example.net
docker compose start hub
```

If no admin can sign in at all, make a new one with `user create-admin --email you@example.net --name "Your name"` in the same way.

From a script, give the password as one line on standard input, from a file only you can read: `hw user reset-password --email you@example.net < password-file`. With Docker add `-T` after `run`. There is no flag for the password, so it cannot end up in your shell history or in the process list.

Both commands refuse to run while the hub runs; with Docker, `Address already in use` from `docker compose run` means the hub was not stopped. After an update, start the new version once before using them. If they say `metrics.db` cannot be opened, start `hw hub --reset-metrics` once, which throws the charts away.

## A mistyped public URL

The public URL is changed under **Settings**, **Hub**. The hub accepts sign-in and changes only from it, so a typo there locks you out of the address you meant. Set it right with the hub stopped, using the address you meant:

```sh
sudo systemctl stop hostwatch-hub
sudo -u hostwatch hw public-url set https://hub.example.net
sudo systemctl start hostwatch-hub
```

With Docker:

```sh
docker compose stop hub
docker compose run --rm --no-deps hub public-url set https://hub.example.net
docker compose start hub
```

Changing between `http` and `https` signs everyone out. A browser that opened the hub over `https` keeps using `https` for that name for a year, so give an `http` hub another name or an IP address. Agents that are already enrolled keep the address they were given.

To change it without stopping the hub, use `curl`. `WRONG` is the address that was saved, `RIGHT` the one you meant. `HUB` is where `curl` reaches the hub: `http://127.0.0.1:8080` on the hub machine with systemd. The Compose file publishes no port of the hub, so with Docker use `http://172.30.0.10:8080` on the Docker host, or the address Caddy serves.

```sh
WRONG=https://hub.exmaple.net
RIGHT=https://hub.example.net
HUB=http://127.0.0.1:8080
EMAIL=you@example.net
{
read -r -s -p 'Password: ' PASSWORD; echo
printf '{"email":"%s","password":"%s"}' "$EMAIL" "$PASSWORD" |
  curl -sS -D headers -o login -H "Origin: $WRONG" -H 'Content-Type: application/json' -d @- "$HUB/api/v1/auth/login"
curl -sS -X PATCH -H "Origin: $WRONG" -H 'Content-Type: application/json' \
  -H "Cookie: $(sed -n 's/^set-cookie: \([^;]*\).*/\1/Ip' headers)" \
  -H "X-CSRF-Token: $(sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p' login)" \
  -d "{\"public_url\":\"$RIGHT\"}" "$HUB/api/v1/hub/settings"
rm headers login
}
```

The last command prints the new settings. A `"` or `\` in the password needs a backslash in front of it.

To only get in, with systemd, run `ssh -L 8080:127.0.0.1:8080 user@server` on your own computer and open `http://localhost:8080`. This works only while the hub does not trust loopback as a proxy: first remove `trusted_proxies` from `/etc/hostwatch/hub.toml` (or `HOSTWATCH_TRUSTED_PROXIES`), restart the hub, and put it back afterwards. If the wrong address starts with `https`, use Chrome or Firefox, not Safari. The tunnel does not work with Docker.

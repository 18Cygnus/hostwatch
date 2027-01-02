# hostwatch

hostwatch is self-hosted monitoring for individuals and homelabs, from a few hosts to a few dozen. One **hub** stores the data and serves the web UI. A small **agent** on each server you watch sends its numbers to the hub. Agents only send data out: they never listen on a port and never run commands.

## What it does

The current version is `0.1.2`. hostwatch is young, so expect to find faults. This page follows the main branch, so it can name screens that the download does not have yet: [CHANGELOG.md](CHANGELOG.md) lists them under **Unreleased**.

- CPU, memory, disk, network and load of your servers, with history.
- Uptime checks of websites (with certificate expiry), TCP ports and pings.
- Alerts in ntfy, Telegram, Discord, Slack or your own webhook, with mute, planned maintenance and quiet hours.
- Nightly backups of the setup, with copies to S3 storage if you want.
- Accounts for other people, as admin or viewer.

**What it does not do:**

- No logs and no process list. Both come in a later version.
- No email alerts and no two-factor sign-in.
- No remote control: agents never run commands.
- No command to change the master key or the secret of an agent. [Both can be replaced by hand](docs/deploy/hub.md#if-a-secret-leaked); an agent then starts without its history.

**Known limits:**

- If the heartbeat and every public channel stop answering at once, and nothing else outside does either, the hub takes it for a cut internet line, and alerts about things outside your network wait.
- About ten pages open and visible at once under one account, with 50 busy servers, update late.
- On a disk slower than about 1,000 writes a second, saving can wait a few seconds.

The first is explained under [When the hub loses its internet](docs/deploy/hub.md#when-the-hub-loses-its-internet).

Releases are signed from 0.1.1 on, and you can [check who built one](docs/deploy/agent.md#check-who-built-a-release); 0.1.0 and older are not. A later version may need a fresh install; [CHANGELOG.md](CHANGELOG.md) says so when it does.

A desktop app is being built in [client/](client); it cannot be used yet.

The code and these pages are written by AI agents under the owner's review, see [How this is built](#how-this-is-built).

## Where it has been tried

- **Tried:** the hub and the agent with systemd on Ubuntu 24.04 and Debian 12, and with Docker Compose on Ubuntu 24.04, on amd64 and arm64. Every ARM test ran in a virtual machine or a container. The agent also ran on Debian 13 and Rocky Linux 8 and 9, before the first release. The browser was Chrome; the screens were also run in the Firefox and WebKit builds of the test tool. One hub has run behind Tailscale for some days, with alerts reaching a phone through ntfy. The screens of 0.1.0 were used on one iPhone; the phone changes of 0.1.1 come from that and were tested in Chromium and WebKit with touch. Updating from 0.1.0 and from 0.1.1, and going back with the backup made before the update, were tried with systemd and with Docker Compose on amd64 and arm64.
- **Not tried yet:** a server on a public address with a certificate from Let's Encrypt (the tests made their own certificate), a Raspberry Pi or other real ARM board, an Android phone, Safari and Firefox on a computer, more than a test message through the real Telegram, the real Discord and Slack services, Cloudflare Tunnel in front of the hub, a real cut of the hub's internet line, and a hub that runs for weeks.

32-bit systems are not supported.

## What you need

- **For the hub:** a Linux server (amd64 or arm64) with a public IP address, ports 80 and 443 open, and a DNS name that points to it. The examples use `hub.example.net`; put your own name in its place.
- **Size:** 1 CPU core, 512 MB of RAM and 2 GB of free disk are enough. With 30 servers, 60 uptime checks and full history, the hub used about 100 MB of RAM and less than 5 % of one x86 core, its data was about 270 MB and one backup under 10 MB. Caddy is not in these numbers. Use an SSD: see [size and disk](docs/deploy/hub.md#size-and-disk).
- **A name of its own:** do not run another web app under the same name or IP address as the hub, not even on another port, see [why](docs/deploy/hub.md#give-the-hub-a-name-of-its-own).
- **For each server you watch:** Linux with systemd, or Docker, outgoing HTTPS to the hub, and to github.com to download the agent (ghcr.io with Docker). The agent uses about 20 MB of RAM.

Agents need HTTPS with a certificate their system trusts, so the hub sits behind a proxy. The examples use [Caddy](https://caddyserver.com/), which gets the certificate by itself. No public address or no domain? See [other ways to get HTTPS](docs/deploy/hub.md#other-ways-to-get-https), or run the hub [on a private network without HTTPS](docs/deploy/hub.md#a-private-network-without-https).

## Install the hub

Choose one of the two ways.

### With systemd

On Debian 12, Ubuntu 24.04 or newer. On an older version, install Caddy from [its own packages](https://caddyserver.com/docs/install). Download the release, check it and unpack it. The `ARCH` line picks `amd64` or `arm64` by itself.

```sh
VERSION=0.1.2
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
curl -fsSLO https://github.com/18Cygnus/hostwatch/releases/download/v$VERSION/hostwatch_${VERSION}_linux_$ARCH.tar.gz
curl -fsSLO https://github.com/18Cygnus/hostwatch/releases/download/v$VERSION/checksums.txt
sha256sum -c --ignore-missing checksums.txt && tar -xzf hostwatch_${VERSION}_linux_$ARCH.tar.gz
```

You may skip this. From 0.1.1 on, you can also check that the archive was built by the release workflow of this project. It needs the [GitHub CLI](https://github.com/cli/cli#installation) 2.56 or newer, and no GitHub account:

```sh
curl -fsSLO https://github.com/18Cygnus/hostwatch/releases/download/v$VERSION/hostwatch_$VERSION.sigstore.json
gh attestation verify hostwatch_${VERSION}_linux_$ARCH.tar.gz --bundle hostwatch_$VERSION.sigstore.json --repo 18Cygnus/hostwatch \
  --cert-identity https://github.com/18Cygnus/hostwatch/.github/workflows/release.yml@refs/tags/v$VERSION
```

Exit status 0 means the file is good. In a terminal it also prints `✓ Verification succeeded!`; when the output goes anywhere else, as in a script or a pipe, a good file prints nothing. If the exit status is not 0, do not install the file. [What this does and does not show](docs/deploy/agent.md#check-who-built-a-release).

Then install the hub as its own user and start it. The `ping_group_range` lines let the hub send pings for [ping checks](docs/deploy/hub.md#ping-checks); the Compose file does this by itself.

```sh
sudo useradd --system --home-dir /var/lib/hostwatch --shell /usr/sbin/nologin hostwatch
sudo install -d -o hostwatch -g hostwatch -m 0700 /etc/hostwatch /var/lib/hostwatch
printf 'trusted_proxies = ["127.0.0.1/32"]\n' | sudo -u hostwatch tee /etc/hostwatch/hub.toml >/dev/null
sudo chmod 0600 /etc/hostwatch/hub.toml
sudo install -m 0755 hw /usr/local/bin/hw
sudo install -m 0644 hostwatch-hub.service /etc/systemd/system/
echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/60-hostwatch-ping.conf
sudo sysctl --system
sudo systemctl daemon-reload
sudo systemctl enable --now hostwatch-hub
curl -fs --retry 10 --retry-delay 1 --retry-connrefused http://127.0.0.1:8080/healthz
```

The last line prints `{"status":"ok"}`. If it prints nothing, look at `sudo journalctl -u hostwatch-hub --no-pager`. Then put Caddy in front, with your name in the first line. **This replaces `/etc/caddy/Caddyfile`.** If Caddy already serves something on this machine, add only the `hub.example.net { ... }` block to your own file and run `sudo systemctl reload caddy`. If nginx or another program already uses ports 80 and 443, do not install Caddy: see [Behind a proxy you already run](docs/deploy/hub.md#behind-a-proxy-you-already-run).

```sh
sudo apt-get update && sudo apt-get install -y caddy
sudo tee /etc/caddy/Caddyfile >/dev/null <<'EOF'
hub.example.net {
	reverse_proxy 127.0.0.1:8080 {
		flush_interval -1
	}
}
EOF
sudo systemctl restart caddy
```

The hub starts again by itself after a reboot.

### With Docker Compose

You need Docker with the Compose plugin. If your user may not run `docker`, put `sudo` in front of the `docker` commands.

```sh
mkdir hostwatch && cd hostwatch
BASE=https://raw.githubusercontent.com/18Cygnus/hostwatch/v0.1.2/deploy/docker
curl -fsSL -o compose.yaml $BASE/compose.hub.yaml
curl -fsSL -o Caddyfile $BASE/Caddyfile
```

Open `Caddyfile` and replace `hub.example.net` with your name. Then:

```sh
docker compose up -d
```

The data is in the Docker volumes `hostwatch_hostwatch-data` and `hostwatch_hostwatch-config`. It stays when you run `docker compose down`. The containers start again after a reboot.

### Check it

From another computer:

```sh
curl https://hub.example.net/healthz
```

It prints `{"status":"ok"}`. If it does not, see [Problems](docs/deploy/hub.md#problems).

## Create the admin account

1. Read the setup code from the hub log, on the line with `setup_code=`. It is valid for 60 minutes; a restart prints a new one.
   - systemd: `sudo journalctl -u hostwatch-hub --no-pager`
   - Docker: `docker compose logs hub`
2. Open `https://hub.example.net` and enter the code.
3. Save the recovery key in your password manager. It is the key that encrypts the secrets in the database.
4. Enter your email, name, a password of at least 12 characters, the public address of the hub and your time zone.

## Add a server

In the hub, choose **Add host**, pick a group, choose **Create command** and copy the line. Run it on the server you want to watch:

```sh
curl -fsSL https://hub.example.net/install.sh | sudo sh -s -- --token hwe_...
```

The host turns up in Overview within seconds. The token is valid for one hour and can add more than one server until then.

For a server with Docker and without systemd, use the **Docker Compose** tab of the same window.

You can watch the hub server too: run the same line there.

More options, exit codes and Docker details are in [docs/deploy/agent.md](docs/deploy/agent.md).

## Get your first alert on your phone

This uses [ntfy](https://ntfy.sh), a free app for push messages.

1. Install the **ntfy** app on your phone, from Google Play, F-Droid or the App Store.
2. In the hub, open **Alert rules**. The ready-made rules are already on: among them, a server that stops reporting and an uptime check that fails wake you, a full disk and an expiring certificate tell you the same day.
3. Open the **Channels** tab and choose **Add channel**. Keep **Service** on **ntfy**, give it a name, and leave **Server** and **Topic** as they are. Your first channel is ticked for **Wake me up** and **Tell me today**, which connects it to those rules. Choose **Add channel**.
4. The hub shows the topic, only this once. In the ntfy app, tap **+** and subscribe to it, exactly as written.
5. Choose **Send test**. The message arrives on your phone.

To see a real alert, stop the agent on a server you can spare: `sudo systemctl stop hostwatch-agent` (with Docker, `docker compose stop` in the agent's folder). The message comes after about four minutes. Start the agent again and you are told that it recovered.

With the server left at `https://ntfy.sh`, every message passes through somebody else's server, with your host names and runbook text in it. **The topic works like a password:** whoever knows it can read your alerts and send you false ones. Do not post it anywhere. You can put your own ntfy server in **Server**.

Telegram, Discord, Slack and a JSON webhook are added the same way.

## Know when the hub itself stops

A hub that is down cannot send you anything. Let a service outside watch it, such as [healthchecks.io](https://healthchecks.io), which has a free plan:

1. Add a check there with a **period of 1 minute** and a **grace time of 10 minutes**. A shorter grace time raises a false alarm after the hub was restarted several times in a row.
2. Choose how it reaches you, and copy its ping URL.
3. In the hub, open **Alert rules**, then **Channels**. Under **Heartbeat**, choose **Add URL**, paste it and save. Then choose **Send test**.

[Heartbeat](docs/deploy/hub.md#heartbeat) says what the hub does and does not notice.

## Set up your backup

The hub copies its configuration (hosts, rules, channels, accounts and incidents, not the graphs) every night at 03:00 in the hub's time zone, and keeps the last 14 copies. Do these four things once.

1. **Look at it.** In the hub, open **Backups** (on a phone it is under **More**) and choose **Back up now**. The page says when the last backup finished and in which folder it is.
2. **Keep the recovery key.** It is not in a backup, and without it a restored hub cannot send messages until you enter the channels again. The setup page asked you to save it. If you did not keep it, print it on the hub machine and put it in your password manager:
   - systemd: `sudo -u hostwatch hw master-key show`
   - Docker: `docker compose exec hub /hw master-key show`
3. **Move the backups off this disk.** Until you do, they are lost together with the machine. Use [another disk or a network share](docs/deploy/hub.md#backups-on-another-disk) or [S3 storage on another machine](docs/deploy/s3.md), or choose **Download** on the Backups page now and then. A backup holds email addresses and password hashes, so keep it private.
4. **Practise a restore** before you need it: [Try it before you need it](docs/deploy/restore.md#try-it-before-you-need-it) starts a copy of your hub beside the real one and removes it again. When the day comes, read [The hub is gone. Now what?](docs/deploy/restore.md)

## Let other people in

In the hub, open **Settings**, then **Users**, and choose **Invite someone**. Pick **viewer** to let somebody look, or **admin** to let them change everything. Nothing is mailed: you send the link yourself. Your own name, password and API tokens are under **Settings**, **Account**.

## Update

Read [CHANGELOG.md](CHANGELOG.md), then update the hub first and the agents after it. [Copy the hub's folders](docs/deploy/hub.md#backing-up-by-hand) before you update the hub. That copy holds the graphs too: [going back](docs/deploy/hub.md#going-back-to-an-older-version) without it can lose them. The hub also makes a backup of its own, without the graphs, before an update that changes a database.

- **Hub with systemd:** coming from the first alpha, run the two `ping_group_range` lines from [With systemd](#with-systemd) once. Run the download commands, the first block of [With systemd](#with-systemd), again with the new `VERSION`, then:

  ```sh
  sudo install -m 0755 hw /usr/local/bin/hw
  sudo install -m 0644 hostwatch-hub.service /etc/systemd/system/
  sudo systemctl daemon-reload
  sudo systemctl restart hostwatch-hub
  curl -fs --retry 10 --retry-delay 1 --retry-connrefused http://127.0.0.1:8080/healthz
  ```

  It prints `{"status":"ok"}`. If it prints nothing, look at `sudo journalctl -u hostwatch-hub --no-pager`.

- **Hub with Docker:** change the version in the `image:` line of `compose.yaml`, then `docker compose pull && docker compose up -d --wait`, which returns once the hub is ready. [Check it](#check-it) afterwards.
- **Agents with systemd:** `curl -fsSL https://hub.example.net/install.sh | sudo sh` on each server. It keeps the identity of the host.
- **Agents with Docker:** change the version in the `image:` line, then `docker compose pull && docker compose up -d`.

## Remove

Remove every agent first, while the hub still runs, the one on the hub server too: the removal script comes from the hub.

A server you watch: run this on it, then delete the host in the hub: open the server, **Edit**, **Delete host**. With a Docker agent, run `docker compose down -v` in the folder of its `compose.yaml` instead.

```sh
curl -fsSL https://hub.example.net/install.sh | sudo sh -s -- --uninstall --purge
```

The hub with systemd. **The last two lines delete all data.**

```sh
sudo systemctl disable --now hostwatch-hub
sudo rm /etc/systemd/system/hostwatch-hub.service /usr/local/bin/hw /etc/sysctl.d/60-hostwatch-ping.conf
sudo systemctl daemon-reload
sudo rm -rf /etc/hostwatch /var/lib/hostwatch
sudo userdel hostwatch
```

The hub with Docker. `-v` deletes all data.

```sh
docker compose down -v
```

A few things stay on the machine, among them your copies of the master key: see [What removing leaves behind](docs/deploy/hub.md#what-removing-leaves-behind).

## Documentation

- [docs/deploy/hub.md](docs/deploy/hub.md): settings, files, other ways to get HTTPS, problems.
- [docs/deploy/agent.md](docs/deploy/agent.md): the agent.
- [docs/deploy/restore.md](docs/deploy/restore.md): the hub is gone, now what.
- [docs/privacy.md](docs/privacy.md): every connection hostwatch makes. There is no telemetry.

The design documents (requirements, data model, API, agent protocol, threat model, build plan) are kept outside the repository for now. The machine contracts the code reads are in `spec/`.

## How this is built

The code is written by AI agents under the owner's review. Every change goes through a pull request and CI before it lands on main. The agent rules are in [AGENTS.md](AGENTS.md).

## Development

You need Go 1.27 or newer, a C compiler for `go test -race`, and network access for the modules.

```sh
make check      # gofmt, tidy, vet, staticcheck, govulncheck, offline race tests, arch tests, ui-diff, spec check, both builds
make ui-check   # UI lint, types and node tests (needs Node 24)
make ui-e2e     # Playwright tests of web/ (needs Node 22 and `npx playwright install` in web/tools)
make benchcmp OLD=old.txt NEW=new.txt  # benchstat comparison of two go test -bench outputs
make spec-sync  # copy the three contracts from the local spec into spec/
make build      # bin/hw, CGO disabled
make build-all  # linux/amd64 and linux/arm64 into dist/
```

`make check` runs the tests without network through `unshare -rn`. Stock Ubuntu blocks that: run `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0` (until the next reboot), or `make check OFFLINE=` to run them with network. The tests that need such a namespace are then skipped, and the output counts them.

`go run -tags dev ./cmd/hw hub --data-dir /tmp/hw --config-dir /tmp/hw-config` starts a hub that shows the whole UI with demo data.

## Security

See [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE).

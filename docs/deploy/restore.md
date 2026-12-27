# The hub is gone. Now what?

Your servers are fine. The agents only send numbers to the hub; while it is away they keep trying, and they come back by themselves. You do not have to touch them.

This page is for hubs of 0.1.0-alpha.3 and newer, which make their own backups and have `hw restore`.

## Find three things first

1. **A backup:** a file named `backup-<date>T<time>Z-<8 characters>.tar.gz`. The time in the name is UTC, and a download keeps the name (hostwatch 0.1.0-alpha.3 named a download `hostwatch-backup-<date>T<time>Z.tar.gz`; it restores the same way). The hub keeps them in `backups/` in its data folder, unless you chose another folder. If that machine is gone, use the copy you [kept elsewhere](hub.md#backups), or [the one in your S3 bucket](#from-s3).
2. **The recovery key:** 52 characters in groups of four, from your password manager.
3. **The address of the old hub**, for example `hub.example.net`. Agents and sign-in only work at that address.

No backup file? Then go to [There is no backup](#there-is-no-backup). No recovery key? Carry on, and read [The recovery key is lost](#the-recovery-key-is-lost).

Did the old hub keep its backups outside its data folder, on another disk or a network share, or copy them to S3? Then `hw restore` leaves that folder and that bucket alone: new backups go to `backups/`, and copying to S3 is switched off. That is right for a test, and for any hub while the old one may still be running: **two hubs in one place delete each other's backups**. Only when the old hub is gone for good, or is this one, connect the folder [as before](hub.md#backups-on-another-disk) and add `--keep-backup-targets` to the `hw restore` command below.

Now pick one:

- The machine is gone, or you are moving: [A new machine](#a-new-machine).
- The machine is fine, the database is damaged or an update went wrong: [The same machine](#the-same-machine).

## A new machine

### With systemd

1. Point the DNS name at the new machine.
2. Install the hub with the commands of [With systemd](../../README.md#with-systemd), Caddy included. It starts empty. **Do not create an account in it.** Stop it:

   ```sh
   sudo systemctl stop hostwatch-hub
   ```

3. Put the recovery key in place. Run this, paste the key, press Enter:

   ```sh
   read -r -p 'Recovery key: ' KEY
   printf '%s\n' "$KEY" | sudo -u hostwatch sh -c 'umask 077; cat > /etc/hostwatch/master.key'
   unset KEY
   ```

4. Copy the backup file to the machine. From the computer that holds it: `scp backup-FILE.tar.gz you@new-machine:`. Then, on the machine, restore it. Put its name in place of `backup-FILE.tar.gz`:

   ```sh
   sudo install -o hostwatch -g hostwatch -m 0600 backup-FILE.tar.gz /var/lib/hostwatch/restore-me.tar.gz
   sudo -u hostwatch hw restore --from /var/lib/hostwatch/restore-me.tar.gz
   ```

5. It prints when the backup was made, who can sign in and what was revoked. Start the hub within ten minutes. If something keeps you longer, run the restore again first, or your phone may ring for alerts that were over long ago:

   ```sh
   sudo systemctl start hostwatch-hub
   sudo rm /var/lib/hostwatch/restore-me.tar.gz
   ```

Now go to [Check it](#check-it).

### With Docker Compose

1. Point the DNS name at the new machine.
2. Set up the folder with `compose.yaml` and `Caddyfile` as in [With Docker Compose](../../README.md#with-docker-compose), with your name in the `Caddyfile`. **Do not run `docker compose up` yet.**
3. In that folder, put the recovery key in place. Run this, paste the key, press Enter:

   ```sh
   docker compose create hub
   read -r -p 'Recovery key: ' KEY
   (umask 077; printf '%s\n' "$KEY" > master.key)
   unset KEY
   sudo chown 65532:65532 master.key
   sudo docker compose cp -a master.key hub:/etc/hostwatch/master.key
   sudo rm master.key
   ```

4. Copy the backup file into the same folder and restore it. Put its name in place of `backup-FILE.tar.gz`:

   ```sh
   mkdir -m 700 restore
   cp backup-FILE.tar.gz restore/backup.tar.gz
   chmod 644 restore/backup.tar.gz
   docker compose run --rm --no-deps -v "$PWD/restore/backup.tar.gz:/tmp/backup.tar.gz:ro" hub restore --from /tmp/backup.tar.gz
   ```

   The folder `restore` keeps others on the machine away from the copy.

5. It prints when the backup was made, who can sign in and what was revoked. Start the hub within ten minutes. If something keeps you longer, run the restore again first, or your phone may ring for alerts that were over long ago:

   ```sh
   docker compose up -d
   rm restore/backup.tar.gz && rmdir restore
   ```

Now go to [Check it](#check-it).

## The same machine

You do not have to move or delete the database. `hw restore` keeps it as `hostwatch.db.before-restore-<time>` next to the new one.

If this hub keeps its backups on another disk or share, take the file from that folder. If it does, or copies them to S3, add `--keep-backup-targets`.

Backups made after the one you restore stay in `backups/`, but the restored hub does not list them and never removes them. Delete them yourself once you are sure.

After an update that went wrong, pick the newest backup made before the update. The hub makes one right before an update that changes one of its databases, and names it in its log. Look before you change versions:

- systemd: `sudo journalctl -u hostwatch-hub --no-pager | grep trigger=pre_upgrade`
- Docker: `docker compose logs hub | grep trigger=pre_upgrade`

A `backup made` line has a path that ends with the name of the file. Without such a line, the update changed no database or the backup failed: take the newest file made before the update. The time in a name is UTC.

Then install the version you had before: the way you [update](../../README.md#update), with the older version number. That hub does not start yet, and that is fine.

### With systemd

```sh
sudo systemctl stop hostwatch-hub
sudo sh -c 'ls -lt /var/lib/hostwatch/backups/'
```

Pick a file from the list and put its name in place of `backup-FILE.tar.gz`:

```sh
sudo -u hostwatch hw restore --from /var/lib/hostwatch/backups/backup-FILE.tar.gz
sudo systemctl start hostwatch-hub
```

### With Docker Compose

In the folder that holds `compose.yaml`:

```sh
docker compose stop hub
sudo rm -rf backups-copy
docker compose cp hub:/var/lib/hostwatch/backups ./backups-copy
sudo ls -lt backups-copy
```

Pick a file from the list and put its name in place of `backup-FILE.tar.gz`:

```sh
docker compose run --rm --no-deps hub restore --from /var/lib/hostwatch/backups/backup-FILE.tar.gz
docker compose up -d
sudo rm -rf backups-copy
```

If the hub then logs `metrics.db: database was written by a newer hostwatch`, run it once with `--reset-metrics`. The charts start again; nothing else is lost.

- systemd: `sudo -u hostwatch hw hub --reset-metrics`, wait for `msg=ready`, press Ctrl-C, then `sudo systemctl start hostwatch-hub`.
- Docker: `docker compose run --rm --no-deps hub hub --reset-metrics`, wait for `msg=ready`, press Ctrl-C, then `docker compose up -d`.

If it refuses because `metrics.db.old` is left from an earlier time, delete that first: `sudo rm /var/lib/hostwatch/metrics.db.old*` with systemd, `docker run --rm -v hostwatch_hostwatch-data:/d busybox sh -c 'rm /d/metrics.db.old*'` with Docker.

## From S3

`hw restore` can fetch the backup from your bucket itself. Do the steps of [A new machine](#a-new-machine) or [The same machine](#the-same-machine), and use these commands where they restore the file. Nothing needs to be copied first.

The restored hub has copying to S3 switched off. If the old hub is gone for good, add `--keep-backup-targets` to the restore command and it goes on copying, or [switch S3 on again](s3.md#switch-s3-on-again-or-send-a-new-key) later.

You need the key ID, the secret key, the address, the bucket, the folder and the region from your password manager, and the name of the file. List the names with any S3 tool, on any machine that reaches the storage, for example the AWS command line tool with Docker:

```sh
read -r -p 'Key ID: ' HOSTWATCH_S3_ACCESS_KEY
read -r -s -p 'Secret key: ' HOSTWATCH_S3_SECRET_KEY; echo
export HOSTWATCH_S3_ACCESS_KEY HOSTWATCH_S3_SECRET_KEY
docker run --rm -e AWS_ACCESS_KEY_ID="$HOSTWATCH_S3_ACCESS_KEY" -e AWS_SECRET_ACCESS_KEY="$HOSTWATCH_S3_SECRET_KEY" \
  amazon/aws-cli --endpoint-url http://192.168.1.20:3900 --region garage s3 ls s3://hostwatch-backups/hub/
```

No copy is put on the machine this way, so leave out the line of step 5 that removes it: `sudo rm /var/lib/hostwatch/restore-me.tar.gz` with systemd, `rm restore/backup.tar.gz && rmdir restore` with Docker Compose. The archive you restore from stays in the bucket for good: the restored hub did not record it and never removes it, so delete it yourself once you are sure.

Put the newest name in place of `backup-FILE.tar.gz`, and your own address, region, bucket and folder. With systemd:

```sh
sudo --preserve-env=HOSTWATCH_S3_ACCESS_KEY,HOSTWATCH_S3_SECRET_KEY -u hostwatch hw restore \
  --from s3://hostwatch-backups/hub/backup-FILE.tar.gz --s3-endpoint http://192.168.1.20:3900 --s3-region garage
```

With Docker Compose, in the folder that holds `compose.yaml`:

```sh
docker compose run --rm --no-deps -e HOSTWATCH_S3_ACCESS_KEY -e HOSTWATCH_S3_SECRET_KEY hub restore \
  --from s3://hostwatch-backups/hub/backup-FILE.tar.gz --s3-endpoint http://192.168.1.20:3900 --s3-region garage
```

Then `unset HOSTWATCH_S3_ACCESS_KEY HOSTWATCH_S3_SECRET_KEY`. A storage service that wants the bucket in the host name also needs `--s3-virtual-host`.

## Check it

1. Open `https://hub.example.net` and sign in with your old password. Everyone has to sign in again. Forgot it? See [Lost the password](hub.md#lost-the-password).
2. For ten minutes no server is reported offline and no reminder is sent. The ones that really are down are reported about 14 minutes after the restore. A server that was already down when the backup was made is only repeated by a reminder, so not at all if its alert was acknowledged or its rule sends no reminders: look through **Incidents**.
3. The banner says when the backup was made. **Everything revoked after that time works again**, so look through:
   - **Users:** `hw restore` printed them. If somebody is there who should not be, [switch the account off](#switch-an-account-off).
   - **Hosts:** delete the ones you had removed. Until you do, their agents can send again, and after the ten minutes they are reported offline.
4. Make new API tokens, enrollment tokens and invites if you need them. The old ones are revoked.
5. A server added after the backup is not there, and its agent is refused. [Register it again](#register-a-server-again).
6. Send a test message from each channel.
7. New backups go to `backups/` in the data folder. If you gave `--keep-backup-targets`, they go to the folder and the bucket the old hub used.

The charts of the lost machine do not come back: they are not in a backup.

## Switch an account off

There is no screen for accounts yet. On the hub machine, with your address, your email and theirs, in small letters. With Docker, `HUB` is `http://172.30.0.10:8080`.

```sh
ADDRESS=https://hub.example.net
HUB=http://127.0.0.1:8080
EMAIL=you@example.net
THEIRS=them@example.net
read -r -s -p 'Password: ' PASSWORD; echo
PASSWORD=$(printf '%s' "$PASSWORD" | sed 's/[\\"]/\\&/g')
printf '{"email":"%s","password":"%s"}' "$EMAIL" "$PASSWORD" |
  curl -sS -D headers -o login -H "Origin: $ADDRESS" -H 'Content-Type: application/json' -d @- "$HUB/api/v1/auth/login"
COOKIE="Cookie: $(sed -n 's/^set-cookie: \([^;]*\).*/\1/Ip' headers)"
CSRF="X-CSRF-Token: $(sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p' login)"
ID=$(curl -sS -G -H "$COOKIE" --data-urlencode "q=$THEIRS" "$HUB/api/v1/users" | tr '{' '\n' | grep -F "\"email\":\"$THEIRS\"" | grep -o 'usr_[0-9A-Z]*' | head -n1)
curl -sS -X PATCH -H "Origin: $ADDRESS" -H 'Content-Type: application/json' -H "$COOKIE" -H "$CSRF" \
  -d '{"disabled":true}' "$HUB/api/v1/users/$ID"; echo
rm headers login; unset PASSWORD
```

It worked when the answer shows their email and a time after `"disabled_at"`.

## Register a server again

For a server whose agent the hub refuses. In the hub, choose **Add host** and copy the token, which starts with `hwe_`. On that server, with your address and token:

```sh
sudo runuser -u hostwatch-agent -- /usr/local/bin/hw agent enroll --hub https://hub.example.net --token hwe_... --force
sudo systemctl restart hostwatch-agent
```

With a Docker agent, in the folder of its `compose.yaml`: put the new token in the `HW_TOKEN` line, then `docker compose down -v && docker compose up -d`.

## The recovery key is lost

Restore the same way and skip the key. Hosts, rules, incidents and users come back. The hub cannot read the tokens and addresses it had stored: the notification channels and the heartbeat URL ask to be entered again, and **send nothing until you do**. The banner lists them.

If you find the key later, put it in place as above and restart the hub.

## There is no backup

Install a new hub, make the account, set up channels and rules again, and [register each server again](#register-a-server-again). Then set up [copies of your backups](hub.md#backups), so this is the last time.

## Try it before you need it

This restores the newest backup into a temporary folder next to the running hub, starts it for 15 seconds on another port and removes it. The real hub is not touched. Without the recovery key the test hub cannot send messages or call your heartbeat URL; do not copy `master.key` into it, although `hw restore` mentions the recovery key, and never give it `--keep-backup-targets`. It does run your uptime checks.

With systemd. If your backups go to another folder, put that folder in the `ARC` line:

```sh
T=$(sudo -u hostwatch mktemp -d)
sudo -u hostwatch mkdir "$T/etc" "$T/data"
ARC=$(sudo sh -c 'ls -1t /var/lib/hostwatch/backups/backup-*.tar.gz | head -n1')
sudo -u hostwatch hw restore --from "$ARC" --config-dir "$T/etc" --data-dir "$T/data"
sudo -u hostwatch timeout 15 hw hub --config-dir "$T/etc" --data-dir "$T/data" --listen 127.0.0.1:18080 &
sleep 5
curl -s http://127.0.0.1:18080/healthz; echo
wait
sudo find "$T" -delete
```

With Docker Compose, in the folder that holds `compose.yaml`. It uses two volumes and a container of its own, named `hw-drill`:

```sh
sudo rm -rf drill && mkdir -m 700 drill
docker compose cp hub:/var/lib/hostwatch/backups drill/
sudo sh -c 'cp "$(ls -1t drill/backups/backup-*.tar.gz | head -n1)" drill/backup.tar.gz && chmod 644 drill/backup.tar.gz'
IMAGE=$(docker compose config --images hub)
docker run --rm -v "$PWD/drill/backup.tar.gz:/tmp/backup.tar.gz:ro" -v hw-drill-config:/etc/hostwatch -v hw-drill-data:/var/lib/hostwatch "$IMAGE" restore --from /tmp/backup.tar.gz
docker run -d --name hw-drill -p 127.0.0.1:18080:8080 -e HOSTWATCH_LISTEN=0.0.0.0:8080 -v hw-drill-config:/etc/hostwatch -v hw-drill-data:/var/lib/hostwatch "$IMAGE" hub
sleep 5
curl -s http://127.0.0.1:18080/healthz; echo
docker rm -f hw-drill
docker volume rm hw-drill-config hw-drill-data
sudo rm -rf drill
```

It worked when `restore` shows your users and the number of hosts, and `curl` prints `{"status":"ok"}`.

## When `hw restore` says no

It changes nothing when it refuses or fails.

| It says | Do this |
|---|---|
| `stop the hub first` | Stop the hub, then run it again |
| `run the command as that user` | Put the `sudo -u` it names in front |
| `permission denied` for `hub.toml` or the config folder | Put `sudo -u hostwatch` in front |
| `the config folder ... does not exist` | Check `--config-dir` |
| `Address already in use`, with Docker | The hub is still running: `docker compose stop hub`, then run it again |
| `s3: access_denied`, `s3: bucket_not_found`, `connect_failed` | Check the keys, the bucket and the address, see [When a copy fails](s3.md#when-a-copy-fails) |
| `blocked_target` | `127.0.0.1` and `localhost` are always refused. Use the address the storage has on your network |
| `permission denied` for the backup file | Copy the file where the hub's user can read it, as in [A new machine](#a-new-machine) |
| `the data folder ... does not exist` | Check `--data-dir`. Nothing is created for a mistyped folder |
| `written by a newer hostwatch` | Install the newest version of hostwatch and run it again |
| `not a hostwatch archive`, `is damaged`, `unexpected EOF`, `gzip: invalid header` | The file is broken or not a backup. Take another one |
| `a recovery key is 52 characters` | The key was not pasted whole. Put it in place again, or delete `master.key` and read [The recovery key is lost](#the-recovery-key-is-lost) |
| `another program has the database open` | Close it, for example an open `sqlite3`, and run it again |
| `input/output error`, `disk I/O error` | The disk is failing. Copy the backup off it and go to [A new machine](#a-new-machine) |
| `no space left on device`, `database or disk is full` | Free space on the disk of the data folder |

`hw restore --help` lists the options: `--keep-api-tokens` leaves API tokens working, `--keep-backup-targets` uses a backup folder outside the data folder and the S3 bucket again, `--grace 1h` waits longer before servers are reported offline.

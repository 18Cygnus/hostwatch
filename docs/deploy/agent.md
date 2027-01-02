# Agent installation

## Linux with systemd

Create a token in **Add host** and run the line it shows:

```sh
curl -fsSL https://hub.example.net/install.sh | sudo sh -s -- --token hwe_...
```

On a hub served over plain `http://`, the script itself arrives unencrypted and then runs as root: anyone on the network path can replace it and take over the machine. `--allow-insecure-http` does not protect against that. Use `http://` only on a network you trust.

The script downloads the agent release that matches the hub (for example `v0.1.2` from the project's releases), checks its SHA-256 sum, installs `/usr/local/bin/hw` (it refuses to overwrite another program with that name), creates the user `hostwatch-agent`, enrolls the host, starts `hostwatch-agent.service` and waits for the first accepted push. It needs `curl`, x86_64 or aarch64, and systemd.

To update, run the same script again without `--token`. The host keeps its identity, and only one run works at a time. If a new version does not work, run the script with `--version` and the previous one, for example `--version 0.1.0`. `sh -s -- --help` lists all options.

The host downloads the release from `github.com`. To use a mirror, pass the address on the `sudo` line, because `sudo` drops variables exported before it: `curl -fsSL https://hub.example.net/install.sh | sudo HW_DOWNLOAD_BASE=https://mirror.example.net/hw sh -s --`.

| Exit code | Meaning |
|---|---|
| 0 | the host is reporting |
| 1 | other error, the message above it names the cause |
| 2 | bad arguments |
| 3 | unsupported system or architecture, use Docker |
| 4 | download or checksum failed, or the new binary does not run here; the installed agent is unchanged |
| 5 | enrollment failed |
| 6 | the service did not start, see `journalctl -u hostwatch-agent --no-pager` |
| 7 | no push acknowledged within 60 seconds: the message says whether the hub refuses the credentials, otherwise check hub URL, port, architecture or clock |

`--interval` and `--allow-insecure-http` are kept in `/etc/systemd/system/hostwatch-agent.service.d/`, in `interval.conf` and `insecure-http.conf`, and survive updates. To go back to the default, delete the file and run `sudo systemctl daemon-reload && sudo systemctl restart hostwatch-agent`.

`sudo` records its command line in the system log, so the token from the one-liner ends up there. A token can only create hosts and expires; revoke it in the hub if the log is shared. To keep it out of the log, open a root shell first (`sudo -i`), then run these two lines there. The `export` line stays in the history of the root shell. `sudo HW_TOKEN=... sh` is logged as well.

```sh
export HW_TOKEN=hwe_...
curl -fsSL https://hub.example.net/install.sh | sh
```

The agent connects to the hub directly and ignores `HTTPS_PROXY`. On a host that reaches the internet only through a proxy, the download can work while the agent cannot enroll or report.

## On the machine that runs the hub

The hub and the agent are the same program, `/usr/local/bin/hw`. Where `hostwatch-hub.service` exists, the script downloads nothing and leaves that file alone: the agent runs the hub's version, and the script says which one. `--version` with any other version is refused with exit code 2. Update the hub the way you installed it, then run the script again to restart the agent on the new version. If `hw` is missing or does not run there, repair the hub first.

## What the download check protects

| Situation | Protected |
|---|---|
| Damaged or truncated download, or a login page served with status 200 | yes, by the checksum |
| Someone on the network without a certificate this host trusts | yes, by TLS |
| The release files are replaced | **no**, unless you [check the signature](#check-who-built-a-release) yourself |
| The GitHub account of the project is taken over | **no** |
| A malicious server in `HW_DOWNLOAD_BASE` | **no** |
| A malicious hub, or an `http://` hub with someone on the path | **no**, the script itself can be replaced |

`checksums.txt` comes from the same place as the archive, so it shows that the download is complete, not who published it. The install script does not check signatures.

## Check who built a release

You may skip this: nothing here depends on it. Releases are signed from 0.1.1 on, 0.1.0 and older are not. The check needs the [GitHub CLI](https://github.com/cli/cli#installation) 2.56 or newer (an older one rejects good files too) and no GitHub account.

Set `VERSION` to the release, and `FILE` to the archive you downloaded or to `checksums.txt`:

```sh
VERSION=X.Y.Z
FILE=hostwatch_${VERSION}_linux_amd64.tar.gz
curl -fsSLO https://github.com/18Cygnus/hostwatch/releases/download/v$VERSION/hostwatch_$VERSION.sigstore.json
gh attestation verify $FILE --bundle hostwatch_$VERSION.sigstore.json --repo 18Cygnus/hostwatch \
  --cert-identity https://github.com/18Cygnus/hostwatch/.github/workflows/release.yml@refs/tags/v$VERSION
```

For a Docker image you have pulled, use this instead of `$FILE`, with `hostwatch` or `hostwatch-agent`. It checks the image that is on this machine, not whatever the tag points to now:

```sh
gh attestation verify "oci://$(docker image inspect -f '{{index .RepoDigests 0}}' ghcr.io/18cygnus/hostwatch-agent:$VERSION)" \
  --bundle hostwatch_$VERSION.sigstore.json --repo 18Cygnus/hostwatch \
  --cert-identity https://github.com/18Cygnus/hostwatch/.github/workflows/release.yml@refs/tags/v$VERSION
```

A good file ends with exit status 0. In a terminal it also prints `✓ Verification succeeded!`; when the output goes anywhere else, as in a script or a pipe, a good file prints nothing. A changed file, another image or a file from another release ends with another exit status and says why: `✗ Sigstore verification failed` in a terminal, a line that starts with `Error:` otherwise. Do not use it then.

Success means the release workflow of this project built these bytes from the tag `v$VERSION`. It does not mean the code is free of faults, and it does not help if someone has taken over the GitHub account: they can publish a new version with a valid signature.

## Removing

```sh
curl -fsSL https://hub.example.net/install.sh | sudo sh -s -- --uninstall
```

This keeps `/var/lib/hostwatch-agent`, so a later install reports as the same host. Keep the host in the hub if you may install again.

To remove the host for good, add `--purge`, which also deletes that folder and the user, and delete the host in the hub.

`--uninstall` also removes `interval.conf` and `insecure-http.conf`, so pass `--interval` and `--allow-insecure-http` again when you reinstall. A host of an `http://` hub is refused without the second one. Your own drop-ins, such as `override.conf` from `systemctl edit`, stay and apply again after a reinstall; delete the folder if you do not want that.

`/usr/local/bin/hw` is left in place when the hub runs on the same machine.

## The hub refuses the credentials

After the host was deleted in the hub, or the hub was restored from an older backup, the script exits 7 and says so. A new token passed to the script is not used while credentials exist. Register the host again with a new token:

```sh
sudo runuser -u hostwatch-agent -- /usr/local/bin/hw agent enroll --hub https://hub.example.net --token hwe_... --force
```

The running agent picks up the new credentials within 5 minutes. `sudo systemctl restart hostwatch-agent` does it at once.

## Replace the secret of an agent

The hub cannot give a server a new secret and keep its history. Delete the host and add it again:

1. In the hub, open the server, choose **Edit**, then **Delete host**. Its charts and events are removed for good, and the old secret is refused from then on.
2. Choose **Add host** and copy the token, which starts with `hwe_`.
3. On the server, with your address and token:

   ```sh
   sudo runuser -u hostwatch-agent -- /usr/local/bin/hw agent enroll --hub https://hub.example.net --token hwe_... --force
   sudo systemctl restart hostwatch-agent
   ```

   With a Docker agent, run `docker compose down -v` in the folder of its `compose.yaml`, then use the new snippet from **Add host**.

## Stopping when a FUSE mount hangs

The agent asks every disk for its size. When a FUSE block mount (`fuseblk`, for example NTFS through ntfs-3g) stops answering, the thread that asked cannot be killed until the mount answers or is aborted. The rest of the agent keeps working, but `systemctl stop`, a restart, an update or a shutdown takes about 40 seconds (four times `TimeoutStopSec=10`) and systemd reports the unit as failed. Abort the mount with `sudo umount -f <mount>`.

## Docker Compose

Use the snippet from **Add host**. It names the image `ghcr.io/18cygnus/hostwatch-agent` with the version of the hub. `docker compose ps` shows the container as healthy while the hub accepts its reports, and unhealthy after about three minutes without one. The container needs `/proc` and `/` of the host mounted read only; `/` lets the agent see every mount. To narrow that, mount only what you want to watch, for example `/mnt/data:/host/root/mnt/data:ro`. Other disks are then not reported. Without any `/host/root` mount the agent reports the container's `/etc/hosts` as a disk.

Remove the `HW_TOKEN` line after the first start. The token is ignored once the host is enrolled. To update, change the image tag and run `docker compose up -d`. To remove the agent and its credentials, run `docker compose down -v` and delete the host in the hub.

Do not run the container as root (`user: "0"`). The volume belongs to UID 65532, so the agent exits with code 78. If you also remove the `cap_drop` line of the snippet, the agent enrolls before it exits, and the hub keeps a host that never reports.

## Network interfaces

The agent counts physical interfaces. Set `HW_NET_IFACES` (names separated by commas or spaces) in a container that only has `wg0` or `tun0`, or network rates stay empty, and in a guest without a physical NIC that uses a bond, bridge or VLAN. With systemd:

```sh
sudo systemctl edit hostwatch-agent
```

```ini
[Service]
Environment=HW_NET_IFACES=wg0
```

With Compose, add `HW_NET_IFACES: wg0` under `environment`.

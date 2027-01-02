# A hub on Tailscale

The hub stays inside your tailnet, with HTTPS, without a domain or an open port. Do the four parts in this order: [the access rules](#stop-the-hub-from-reaching-your-servers), [Tailscale Serve](#serve-the-hub-over-https), [the tests](#keep-it-that-way), then [key expiry](#key-expiry).

The text follows the Tailscale documentation as of January 2027. The rules and the tests were tried on Headscale 0.29.9, not on a Tailscale tailnet, and neither were Serve and its certificates.

## Stop the hub from reaching your servers

A new tailnet lets every device reach every other one. Someone who breaks into the hub machine can then try SSH on all your servers over Tailscale. **A tag alone changes nothing:** the rule that allows everything still matches a tagged hub, and no second rule can take access away. That rule has to be replaced.

Give the tag to a machine that only runs the hub, such as a small VM. A tagged machine is no longer yours in Tailscale, so do not tag a computer you work on.

Open [Access controls](https://console.tailscale.com/admin/acls/file) in the admin console and keep a copy of the policy file. The rules to have are these:

```jsonc
{
  "tagOwners": {
    "tag:hostwatch": ["autogroup:admin"],
    "tag:server": ["autogroup:admin"],
  },
  "grants": [
    {"src": ["autogroup:member"], "dst": ["*"], "ip": ["*"]},
    {"src": ["tag:server"], "dst": ["tag:hostwatch"], "ip": ["tcp:443"]},
  ],
}
```

- The first grant replaces "everything to everything". It covers the devices that you and other members of the tailnet signed in to, and no tagged device.
- The second one is for servers you tag `tag:server`: they reach the hub on port 443 and nothing else. A server without a tag counts as your own device and still reaches everything.

**If you never changed the policy,** delete its one rule with `"src": ["*"]` in `grants` or `acls`, and add the two parts above. Leave the rest of the file.

**If you did change it, do not paste this over it:**

- Add the lines inside the `tagOwners` and `grants` you have. A section can be in the file only once.
- Do not touch `groups`, `hosts`, `ipsets`, `postures`, `nodeAttrs`, `autoApprovers` and your own `tests`. Other rules need them.
- In every rule of `grants` and `acls` with `*` or `autogroup:tagged` as `src`, put who needs it instead: `autogroup:member` for the devices of people, a tag for a tagged device. Do the same for a rule that names the address of the hub machine or a network it is in, such as `100.64.0.0/10`. The tests below do not find those.
- No rule in `ssh` may name `tag:hostwatch` or `autogroup:tagged` as `src`. Leave the others.

**Saving takes effect at once.** Whoever had access only through `*` loses it: other tagged devices, people you share a device with, networks behind a subnet router, and tagged servers that talk to each other, such as a web server and its database. Give each of those a grant of its own first.

The hub now opens no connection to any device of the tailnet. It needs none for the servers you watch, because their agents call the hub. It does for an uptime check, a notification channel or a backup storage with a Tailscale address: add a grant from `tag:hostwatch` to that device and that port only.

These rules cover traffic over Tailscale only. Whether the hub machine reaches a server over its public address or your local network is up to the firewall of that server.

## Serve the hub over HTTPS

1. [Install Tailscale](https://tailscale.com/download) on the hub machine.
2. On the [DNS page](https://console.tailscale.com/admin/dns) of the admin console, choose **Enable HTTPS** under **HTTPS Certificates**. The certificate puts the name of the machine and of your tailnet in a public log, see [the note from Tailscale](https://tailscale.com/docs/how-to/set-up-https-certificates).
3. Sign the hub machine in with its tag. On a machine that is already signed in, the same command signs it in again, so do not run it over a Tailscale connection.

   ```sh
   sudo tailscale up --advertise-tags=tag:hostwatch --force-reauth
   ```

   `tailscale up` wants every option the machine already uses. If it says that some are missing, add the ones it lists.

4. [Install the hub](../../README.md#install-the-hub) and leave Caddy out.
   - systemd: the install steps already listen on `127.0.0.1:8080` and trust that address as a proxy.
   - Docker Compose: in `compose.yaml`, delete the whole `caddy` service, add `ports: ["127.0.0.1:8080:8080"]` to `hub`, then run `docker compose up -d --remove-orphans`.
5. Serve it. The command prints the address, such as `https://hub.tail1234.ts.net`, and keeps serving after a restart.

   ```sh
   sudo tailscale serve --bg 8080
   ```

6. Give that address as the public address on the setup page. A hub that already has another one has to be told, see [A mistyped public URL](hub.md#a-mistyped-public-url).

Do not use `tailscale funnel`: it makes the hub public.

Every server you watch has to join the tailnet before you run the command from **Add host** on it. To tag it, sign it in with `sudo tailscale up --advertise-tags=tag:server`. Your phone and your computer need Tailscale to open the hub. Messages and the heartbeat leave over the normal internet.

## Keep it that way

When the hub and at least one server have their tags, add this to the policy file, inside `tests` if you have that section:

```jsonc
  "tests": [
    {"src": "tag:hostwatch", "deny": ["tag:server:22"]},
    {"src": "tag:server", "accept": ["tag:hostwatch:443"], "deny": ["tag:hostwatch:22"]},
  ],
```

Tailscale then refuses to save a change that lets the hub open port 22 of a tagged server. Do not add them earlier: Headscale refuses a test of a tag that no device has, and the Tailscale documentation does not say what Tailscale does. For servers without a tag, leave out the second test and write your account in the first, such as `"deny": ["you@example.com:22"]`.

## Key expiry

Tailscale signs a device out after 180 days, or the time your tailnet has set, unless its key expiry is off. When that happens to the hub machine, nobody can open the hub and no server can report to it, while the hub itself still answers `ok` on its own `/healthz`. It gives no warning before. A heartbeat does not notice either, because it leaves over the normal internet.

A device that signed in with a tag has key expiry off already. A tag added in the admin console does not change it. Check the hub machine and every server you watch on the [Machines page](https://console.tailscale.com/admin/machines): where a date is due, open the menu of the device and choose **Disable key expiry**.

For a device that has expired, run `sudo tailscale up --force-reauth` on it. If you can reach it only over Tailscale, first choose **Temporarily extend key** in the same menu, which gives you 30 minutes. See [key expiry](https://tailscale.com/docs/features/access-control/key-expiry).

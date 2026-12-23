# Hub

## A mistyped public URL

The hub accepts sign-in and changes only from its public URL, so a typo there locks you out of the address you meant. Change it with `curl` on the hub machine, or on the Docker host with the published port. `WRONG` is the address that was saved, `RIGHT` the one you meant:

```sh
WRONG=https://hub.exmaple.net
RIGHT=https://hub.example.net
HUB=http://127.0.0.1:8080
EMAIL=you@example.net
read -r -s -p 'Password: ' PASSWORD; echo
printf '{"email":"%s","password":"%s"}' "$EMAIL" "$PASSWORD" |
  curl -sS -D headers -o login -H "Origin: $WRONG" -H 'Content-Type: application/json' -d @- "$HUB/api/v1/auth/login"
curl -sS -X PATCH -H "Origin: $WRONG" -H 'Content-Type: application/json' \
  -H "Cookie: $(sed -n 's/^set-cookie: \([^;]*\).*/\1/Ip' headers)" \
  -H "X-CSRF-Token: $(sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p' login)" \
  -d "{\"public_url\":\"$RIGHT\"}" "$HUB/api/v1/hub/settings"
rm headers login
```

The last command prints the new settings. A `"` or `\` in the password needs a backslash in front of it.

To only get in, run `ssh -L 8080:127.0.0.1:8080 user@server` on your own computer and open `http://localhost:8080` in Chrome or Firefox. If a proxy runs on the hub machine, first remove `trusted_proxies` from `/etc/hostwatch/hub.toml` (or `HOSTWATCH_TRUSTED_PROXIES`) and restart the hub. The tunnel does not work with Docker.

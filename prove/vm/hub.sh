#!/usr/bin/env bash
set -euo pipefail

usage() {
	echo "usage: hub.sh start <folder repo|biner hw> [flag hw hub...] | hub.sh stop <dir>" >&2
	exit 2
}

stop() {
	local dir=$1 pid
	pid=$(cat "$dir/pid" 2>/dev/null || true)
	ours() { [ -n "$pid" ] && grep -qaF -- "$dir/data" "/proc/$pid/cmdline" 2>/dev/null; }
	if ours; then
		kill -TERM "$pid"
		for _ in $(seq 100); do
			ours || break
			sleep 0.1
		done
		if ours; then
			echo "hub.sh: hub tidak berhenti dalam 10 s, kill -9" >&2
			kill -KILL "$pid"
		fi
	fi
	find "$dir" -delete
}

[ $# -ge 2 ] || usage
if [ "$1" = stop ]; then
	[ -f "$2/pid" ] || { echo "hub.sh: $2 bukan folder hub" >&2; exit 2; }
	stop "$2"
	exit
fi
[ "$1" = start ] || usage
src=$(realpath "$2")
shift 2

base=$HOME/.cache/hostwatch-app/tmp
mkdir -p "$base"
dir=$(mktemp -d "$base/hub.XXXXXX")
trap 'tail -20 "$dir/log" >&2 2>/dev/null; stop "$dir"' EXIT
mkdir -m 700 "$dir/data" "$dir/config"
if [ -d "$src" ]; then
	(cd "$src" && CGO_ENABLED=0 go build -o "$dir/hw" ./cmd/hw)
else
	cp "$src" "$dir/hw"
fi
port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
url=http://127.0.0.1:$port
setsid "$dir/hw" hub --listen "127.0.0.1:$port" --data-dir "$dir/data" --config-dir "$dir/config" "$@" >"$dir/log" 2>&1 </dev/null &
echo $! >"$dir/pid"
for _ in $(seq 200); do
	grep -q 'msg=ready\|"msg":"ready"' "$dir/log" && break
	kill -0 "$(cat "$dir/pid")" 2>/dev/null || break
	sleep 0.05
done
code=$(grep -o 'setup_code"*[=:]"*[0-9A-Z-]*' "$dir/log" | tail -1 | grep -o '[0-9A-Z-]*$')

email=admin@example.test
password='correct horse battery staple'
post() {
	curl -sS --fail-with-body -X POST "$url/api/v1$1" -H "Origin: $url" -H 'Content-Type: application/json' "${@:3}" -d "$2"
}
boot=$(post /setup/bootstrap "$(jq -n --arg c "$code" --arg e "$email" --arg p "$password" --arg u "$url" \
	'{setup_code: $c, recovery_key_saved: true, email: $e, display_name: "Admin", password: $p, public_url: $u, timezone: "Asia/Jakarta"}')" -c "$dir/jar")
csrf=$(jq -r .csrf_token <<<"$boot")
cookie=$(awk '$6 ~ /hw_session/ {print $6 "=" $7}' "$dir/jar")
auth=(-H "Cookie: $cookie" -H "X-CSRF-Token: $csrf")
token=$(post /me/tokens '{"name": "kit", "scope": "write"}' "${auth[@]}" | jq -r .secret)
enroll=$(post /enrollment-tokens '{"label": "kit", "ttl_seconds": 86400}' "${auth[@]}" | jq -r 'first(.. | strings | select(startswith("hwe_") and length > 20))')

trap - EXIT
jq -n --arg url "$url" --arg dir "$dir" --argjson pid "$(cat "$dir/pid")" --arg cookie "$cookie" --arg csrf "$csrf" \
	--arg token "$token" --arg enroll_token "$enroll" --arg email "$email" --arg password "$password" \
	'{url: $url, dir: $dir, pid: $pid, cookie: $cookie, csrf: $csrf, token: $token, enroll_token: $enroll_token, email: $email, password: $password}'

#!/bin/sh
{
set -eu
LC_ALL=C
PATH=$PATH:/usr/sbin:/sbin
export LC_ALL PATH

HUB_URL='__HOSTWATCH_HUB_URL__'
VERSION='__HOSTWATCH_VERSION__'
case $HUB_URL in __HOSTWATCH_*) HUB_URL= ;; esac
case $VERSION in __HOSTWATCH_*) VERSION= ;; esac

SERVICE=hostwatch-agent
BIN=/usr/local/bin/hw
BIN_NEW=/usr/local/bin/.hostwatch-agent.new
UNIT=/etc/systemd/system/$SERVICE.service
HUB_UNIT=/etc/systemd/system/hostwatch-hub.service
STATE=/var/lib/$SERVICE
CREDS=$STATE/credentials.json

note() { printf 'hostwatch: %s\n' "$*"; }

die() {
	died=$1
	shift
	printf 'hostwatch: %s\n' "$*" >&2
	exit "$died"
}

is_hw() {
	found=$(runuser -u nobody -- "$1" agent version </dev/null) || :
	case $found in "hw agent "*) found=${found#hw agent } && found=${found%% *} ;; *) return 1 ;; esac
}

usage() {
	cat <<'EOF'
Install, update or remove the hostwatch agent. Run as root.

  --token T              enrollment token from Add host, needed on the first install (HW_TOKEN)
  --group G              group, default: from the token (HW_GROUP)
  --name N               host name in the hub, default: hostname (HW_NAME)
  --provider P           provider label (HW_PROVIDER)
  --region R             region label (HW_REGION)
  --interval S           seconds between samples, 10 to 60
  --hub URL              hub URL, default: the hub that served this script
  --version V            agent version, default: the version of that hub
  --allow-insecure-http  accept an http:// hub URL on a private LAN
  --uninstall            stop and remove the agent, keep its credentials
  --purge                with --uninstall: also remove the credentials and the user
  --help                 show this help

HW_DOWNLOAD_BASE replaces the release download address (https only).
Exit codes: 0 ok, 1 error, 2 bad arguments, 3 unsupported system, 4 download,
checksum or new binary failed, 5 enrollment failed, 6 service did not start,
7 no push acknowledged within 60 seconds.
EOF
}

unset token group name provider region hub version interval insecure uninstall purge
token=${HW_TOKEN-}
group=${HW_GROUP-}
name=${HW_NAME-}
provider=${HW_PROVIDER-}
region=${HW_REGION-}
hub=$HUB_URL
version=$VERSION
interval=
insecure=
uninstall=
purge=
died=
pinned=
unset HW_TOKEN HW_GROUP HW_NAME HW_PROVIDER HW_REGION HW_HUB_URL HW_INTERVAL HW_ALLOW_INSECURE_HTTP HW_CREDS_FILE

while [ $# -gt 0 ]; do
	case $1 in
	--token | --group | --name | --provider | --region | --interval | --hub | --version)
		[ $# -ge 2 ] || die 2 "$1 needs a value"
		case $1 in
		--token) token=$2 ;;
		--group) group=$2 ;;
		--name) name=$2 ;;
		--provider) provider=$2 ;;
		--region) region=$2 ;;
		--interval) interval=$2 ;;
		--hub) hub=$2 ;;
		--version) version=${2#v} pinned=1 ;;
		esac
		shift 2
		;;
	--allow-insecure-http) insecure=1 && shift ;;
	--uninstall) uninstall=1 && shift ;;
	--purge) purge=1 && shift ;;
	--help | -h) usage && exit 0 ;;
	-*) die 2 "unknown option ${1%%=*}, run with --help" ;;
	*) die 2 "unexpected argument, run with --help" ;;
	esac
done
case $interval in '' | [1-5][0-9] | 60) ;; *) die 2 "--interval must be 10 to 60 seconds" ;; esac
[ -z "$purge" ] || [ -n "$uninstall" ] || die 2 "--purge only works together with --uninstall"

[ "$(id -u)" -eq 0 ] || die 1 "run this as root: pipe the script to 'sudo sh -s -- ...'"
docker="run the agent with Docker instead (Docker Compose tab in Add host)"
{ [ "$(uname -s)" = Linux ] && [ -d /run/systemd/system ] && command -v systemctl >/dev/null; } ||
	die 3 "this installer needs Linux with systemd, $docker"

umask 077
exec 9>/run/hostwatch-agent.lock
umask 022
flock -n 9 || die 1 "another run of this script is still working on this host"
tmp=
code=0
trap 'code=$?
rm -f "$BIN_NEW" "$UNIT.new"
[ -z "$tmp" ] || { rm -f "$tmp/$archive" "$tmp/checksums.txt" "$tmp/hw" && rmdir "$tmp"; }
if [ "$code" -ne 0 ] && [ -z "$died" ]; then
	printf "hostwatch: stopped by the error above, fix it and run again\n" >&2
	code=1
fi
exit "$code"' EXIT
trap 'exit 1' HUP INT TERM

if [ -n "$uninstall" ]; then
	installed=
	if [ -f "$UNIT" ] || id "$SERVICE" >/dev/null 2>&1; then installed=1; fi
	[ ! -f "$UNIT" ] || systemctl disable --now "$SERVICE"
	if [ -n "$installed" ]; then
		if [ -f "$HUB_UNIT" ]; then
			note "$BIN is kept because the hub on this machine uses it"
		elif [ ! -e "$BIN" ] || is_hw "$BIN"; then
			rm -f "$BIN"
		else
			note "$BIN is not hostwatch's hw, it is left in place"
		fi
	fi
	rm -f "$UNIT" "$UNIT.d/interval.conf" "$UNIT.d/interval.conf.new" \
		"$UNIT.d/insecure-http.conf" "$UNIT.d/insecure-http.conf.new"
	[ ! -d "$UNIT.d" ] || rmdir "$UNIT.d" 2>/dev/null || :
	systemctl daemon-reload
	if [ -n "$purge" ]; then
		rm -rf "$STATE"
		if id "$SERVICE" >/dev/null 2>&1; then userdel "$SERVICE"; fi
		if getent group "$SERVICE" >/dev/null; then groupdel "$SERVICE"; fi
	fi
	if [ -z "$installed" ]; then
		note "the agent was not installed"
	elif [ -n "$purge" ]; then
		note "agent and credentials removed. Delete this host in the hub."
	else
		note "agent removed. $STATE keeps the credentials, so a later install reports as the same host. Delete the host in the hub only when you also remove them with --uninstall --purge."
	fi
	exit 0
fi

case $(uname -m) in
x86_64) arch=amd64 ;;
aarch64) arch=arm64 ;;
*) die 3 "unsupported architecture $(uname -m), only x86_64 and aarch64, $docker" ;;
esac
for tool in curl tar sha256sum mktemp getent useradd runuser flock; do
	command -v "$tool" >/dev/null || die 1 "$tool is missing, install it and run again"
done
getent passwd nobody >/dev/null || die 1 "this host has no user nobody, which tries out the binary. Create it and run again"
again="register it again with 'sudo runuser -u $SERVICE -- $BIN agent enroll --hub URL --token TOKEN --force'"
archive=hostwatch_${version}_linux_$arch.tar.gz
shared=
if [ -f "$HUB_UNIT" ]; then
	shared=1
	is_hw "$BIN" ||
		die 1 "this machine runs the hostwatch hub, but $BIN is missing or does not run. Repair the hub first, then run this again. Nothing was changed."
	[ -z "$pinned" ] || [ "$version" = "$found" ] ||
		die 2 "the hub on this machine uses $BIN, version $found, so --version $version cannot be installed. Update the hub first, or run without --version. Nothing was changed."
	note "this machine runs the hostwatch hub, the agent uses its $BIN, version $found"
else
	case $version in '' | [!0-9A-Za-z]* | *[!0-9A-Za-z.+_-]*) die 2 "no usable version, pass --version X.Y.Z" ;; esac
	if [ -e "$BIN" ] || [ -L "$BIN" ]; then
		is_hw "$BIN" || die 1 "$BIN is another program, not hostwatch's hw. Move it away and run again. Nothing was changed."
	fi
fi
if [ -f "$CREDS" ]; then
	enrolled=1
	[ -z "$group$name$provider$region" ] ||
		note "--group, --name, --provider and --region only apply when a host enrolls, change them in the hub"
	if [ -n "$token" ]; then
		! systemctl is-active --quiet "$SERVICE" ||
			die 2 "this host is already enrolled: run without --token to update, or $again"
		note "an earlier run already enrolled this host, the token is not used. To replace that registration, $again"
	fi
	if [ -z "$insecure" ] && grep -q '"hub_url": *"http://' "$CREDS" && ! grep -qs HW_ALLOW_INSECURE_HTTP "$UNIT.d"/*.conf; then
		die 2 "this host reports to an http:// hub, run again with --allow-insecure-http. Nothing was changed."
	fi
else
	enrolled=
	[ -n "$token" ] || die 2 "--token is required, create one in Add host"
	[ -n "$hub" ] || die 2 "--hub is required"
fi

if [ -z "$shared" ]; then
	tmp=$(mktemp -d)
	base=${HW_DOWNLOAD_BASE:-https://github.com/18Cygnus/hostwatch/releases/download/v$version}
	base=${base%/}
	for file in "$archive" checksums.txt; do
		curl --proto '=https' --tlsv1.2 -fsSL --connect-timeout 30 --max-time 600 \
			-o "$tmp/$file" "$base/$file" ||
			die 4 "cannot download version $version from $base/$file (https only). Check that this release exists and that this host can reach it. Nothing was changed."
	done
	(cd "$tmp" && grep " [ *]$archive\$" checksums.txt | sha256sum -c) >/dev/null 2>&1 ||
		die 4 "checksum of $archive from $base does not match checksums.txt (version $version). Nothing was changed."
	{ tar -xzOf "$tmp/$archive" hw >"$tmp/hw" && [ -s "$tmp/hw" ]; } ||
		die 4 "$archive from $base has no usable hw binary. Nothing was changed."
fi

if ! id "$SERVICE" >/dev/null 2>&1; then
	if getent group "$SERVICE" >/dev/null; then set -- --gid "$SERVICE"; else set -- --user-group; fi
	useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "$@" "$SERVICE"
fi
getent group "$SERVICE" >/dev/null ||
	die 1 "the user $SERVICE exists without its group, run 'groupadd --system $SERVICE' and run this again"
mkdir -p "$STATE" "${BIN%/*}"
chown "$SERVICE:$SERVICE" "$STATE"
chmod 0700 "$STATE"
if [ -z "$shared" ]; then
	cp "$tmp/hw" "$BIN_NEW"
	chmod 0755 "$BIN_NEW"
	is_hw "$BIN_NEW" || die 4 "the hw binary of version $version does not run on this host, $BIN was not changed"
	sync "$BIN_NEW"
	mv -f "$BIN_NEW" "$BIN"
fi

if [ -z "$enrolled" ]; then
	HW_TOKEN=$token HW_HUB_URL=$hub HW_GROUP=$group HW_NAME=$name HW_PROVIDER=$provider \
		HW_REGION=$region HW_ALLOW_INSECURE_HTTP=$insecure \
		runuser -u "$SERVICE" -- "$BIN" agent enroll --creds-file "$CREDS" ||
		die 5 "enrollment failed, see the message above, fix it and run again"
fi

put() {
	cat >"$1.new"
	sync "$1.new"
	mv -f "$1.new" "$1"
}
put "$UNIT" <<'EOF'
[Unit]
Description=hostwatch agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=hostwatch-agent
Group=hostwatch-agent
ExecStart=/usr/local/bin/hw agent run
Restart=always
RestartSec=5
TimeoutStopSec=10
StateDirectory=hostwatch-agent
StateDirectoryMode=0700
UMask=0077
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=true
PrivateDevices=true
ProtectControlGroups=true
CapabilityBoundingSet=
AmbientCapabilities=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
SystemCallFilter=@system-service
MemoryMax=128M

[Install]
WantedBy=multi-user.target
EOF
if [ -n "$interval" ]; then
	mkdir -p "$UNIT.d"
	printf '[Service]\nEnvironment=HW_INTERVAL=%s\n' "$interval" | put "$UNIT.d/interval.conf"
fi
if [ -n "$insecure" ]; then
	mkdir -p "$UNIT.d"
	printf '[Service]\nEnvironment=HW_ALLOW_INSECURE_HTTP=1\n' | put "$UNIT.d/insecure-http.conf"
fi

logs="see 'journalctl -u $SERVICE'"
[ -n "$shared" ] || logs="$logs. If the new version is at fault, run this again with --version and the previous one"
{ systemctl daemon-reload && systemctl enable --quiet "$SERVICE"; } || die 6 "cannot enable $SERVICE, $logs"
systemctl stop "$SERVICE" || :
rm -f "$STATE/state.json"
systemctl restart "$SERVICE" || die 6 "$SERVICE did not start, $logs"
sleep 2
systemctl is-active --quiet "$SERVICE" || die 6 "$SERVICE did not stay up, $logs"

rc=0
status=$(runuser -u "$SERVICE" -- "$BIN" agent status --wait 60 --creds-file "$CREDS") || rc=$?
used=$(printf '%s\n' "$status" | sed -n 's/^hub: //p')
[ -z "$hub" ] || [ -z "$used" ] || [ "${used%/}" = "${hub%/}" ] ||
	note "this host reports to $used, not $hub. To move it, edit hub_url in $CREDS and run 'sudo systemctl restart $SERVICE', or $again"
if [ "$rc" -ne 0 ]; then
	printf '%s\n' "$status" >&2
	systemctl is-active --quiet "$SERVICE" || die 6 "$SERVICE stopped, $logs"
	[ "$rc" -ne 2 ] ||
		die 7 "the hub refuses the credentials in $CREDS: the host was deleted, or the hub was restored. With a new token, $again"
	die 7 "the hub acknowledged no push within 60 seconds. Check the hub URL, that its port is reachable from this host, that this host has the right architecture and clock, then $logs. The agent stays installed and keeps trying."
fi
printf 'Host %s is reporting. Open the hub to see it.\n' "$(printf '%s\n' "$status" | sed -n 's/^name: "\(.*\)"$/\1/p')"
exit 0
}

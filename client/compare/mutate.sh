#!/usr/bin/env bash
here=$(cd "$(dirname "$0")" && pwd); repo=$(cd "$here/../.." && pwd); missed=0
collected=$repo/client/target/collected.json; work=$(mktemp -d); trap 'find "$work" -delete' EXIT
try() {
  find "$work" -mindepth 1 -delete; (cd "$repo" && tar -c --exclude=node_modules web spec) | tar -x -C "$work"; ln -s "$repo/web/tools/node_modules" "$work/web/tools/node_modules"
  sed -i "$3" "$work/$2"
  if cmp -s "$work/$2" "$repo/$2"; then echo "NOT APPLIED  $1"; missed=1; return; fi
  if said=$(node "$here/inventory.mjs" "$work" "$collected" "$work/inventory.md" 2>&1); then echo "MISSED  $1"; missed=1; else echo "caught  $1: $(tail -1 <<<"$said" | cut -c1-110)"; fi
}
J=web/static/js
try 'a new act' $J/36-settings.js 's/^  setpage: /  brandnew: () => {},\n  setpage: /'
try 'a button with a name nobody handles' $J/08-overview.js 's/data-act="resort"/data-act="resortt"/'
try 'a new route' $J/04-state-routing.js "s/\['overview','incidents','logs'/['overview','reports','incidents','logs'/"
try 'a new playground state' web/tools/play/states.mjs "s/^    healthy: { label: 'Healthy', hash/    brandnew: { label: 'X', shows: \/x\/ },\n    healthy: { label: 'Healthy', hash/"
try 'a new screen in the playground' web/tools/play/states.mjs "s/^  logs: {/  reports: { a: { label: 'A', shows: \/x\/ } },\n  logs: {/"
try 'a new dialog' $J/37-people.js "s/sheet('Invite someone'/sheet('Invite a team'/"
try 'a new popover' $J/41-disk-alerts.js 's/^function openDiskPop()/function openOther(){}\nfunction openDiskPop()/'
try 'a new toast' $J/38-s3.js "0,/toast(/s//toast('x'); toast(/"
try 'a new operation' spec/openapi.yaml '0,/      operationId: getHealth/s//      operationId: getHealthier/'
try 'a new shortcut' $J/17-events.js "s/e.key === '\['/e.key === ']' || e.key === '['/"
try 'a removed act' $J/38-s3.js 's/^  s3test: testS3,//'
exit $missed

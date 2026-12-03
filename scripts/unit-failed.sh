#!/usr/bin/env bash
# unit-failed.sh is what ahto-failed@.service runs when a demo timer's service fails
# (OnFailure=ahto-failed@%n.service, atlas/studies/0007-demo-server.md, #550). It says so at
# priority crit in the journal (`journalctl -p crit -t ahto-alert` finds it) with the unit's
# last lines, and, when /etc/ahto/alert.env sets AHTO_ALERT_WEBHOOK, posts the same text there
# as {"text": "..."}. The webhook URL is the owner's; no value is in this repository.
#   unit-failed.sh <unit name>
set -uo pipefail

unit=${1:?usage: unit-failed.sh <unit>}
host=$(hostname -s)
tail=$(journalctl -u "$unit" -n 15 --no-pager -o cat 2>/dev/null | tail -c 1500)
msg="ahto: $unit failed on $host"
printf '%s\n%s\n' "$msg" "$tail" | systemd-cat -t ahto-alert -p crit
hook=${AHTO_ALERT_WEBHOOK:-}
[[ -z $hook ]] && exit 0
if command -v jq >/dev/null 2>&1; then
	body=$(jq -n --arg t "$msg"$'\n'"$tail" '{text:$t}')
else
	# No jq: send the first line only, stripped of anything that needs JSON escaping.
	body=$(printf '{"text":"%s"}' "${msg//[^A-Za-z0-9 :._@-]/}")
fi
curl -fsS --max-time 20 -H 'Content-Type: application/json' -d "$body" "$hook" >/dev/null \
	|| echo "webhook post failed" | systemd-cat -t ahto-alert -p err
exit 0

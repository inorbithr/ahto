#!/usr/bin/env bash
# speed-mac-install.sh installs the Mac's nightly speed pass as a launchd job (atlas/rfc/0010):
# at 03:00 local time it waits up to 150 minutes for the Mac to be idle (1-minute load at most
# MAXLOAD), runs scripts/speed-publish.sh with this checkout's dist/ahto, and copies mac.json
# to the demo server. The host is an argument and lands only in the job's plist, which is in
# ~/Library/LaunchAgents, never in the repository.
#
#   scripts/speed-mac-install.sh root@<host>         install or update, and load
#   scripts/speed-mac-install.sh --remove            unload and delete
#
# The crawl reads a local bare mirror of golang/go in the cache folder, so the nightly run
# does not download the repository; it is cloned once here when missing.
set -euo pipefail

label=dev.ahto.speed
plist=$HOME/Library/LaunchAgents/$label.plist
if [[ ${1:-} == --remove ]]; then
	launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
	rm -f "$plist"; echo "removed $label"; exit 0
fi
host=${1:?usage: scripts/speed-mac-install.sh <user@host> | --remove}
root="$(cd "$(dirname "$0")/.." && pwd)"
cache=${XDG_CACHE_HOME:-$HOME/.cache}/ahto-speed
mkdir -p "$cache" "$HOME/Library/Logs"
# A partial clone (--filter) cannot serve every object, so the crawl's fetch from it fails:
# set it aside and seed a full mirror.
if [[ -d $cache/go.git ]] && git -C "$cache/go.git" config --get remote.origin.promisor >/dev/null; then
	echo "note: $cache/go.git is a partial clone; setting it aside" >&2
	mv "$cache/go.git" "$cache/go.git.partial.$$"
fi
[[ -d $cache/go.git ]] || git clone --quiet --mirror https://github.com/golang/go "$cache/go.git"
[[ -x $root/dist/ahto ]] || echo "note: no dist/ahto yet; mise run build before the first run" >&2

cat >"$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>$label</string>
	<key>ProgramArguments</key>
	<array><string>/bin/bash</string><string>$root/scripts/speed-publish.sh</string></array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
		<key>HOME_DIR</key><string>$cache</string>
		<key>SOURCE</key><string>$cache/go.git</string>
		<key>DEST</key><string>$host:/srv/ahto-site/speed/mac.json</string>
		<key>MAXLOAD</key><string>${MAXLOAD:-4}</string>
		<key>WAIT</key><string>150</string>
	</dict>
	<key>StartCalendarInterval</key>
	<dict><key>Hour</key><integer>3</integer><key>Minute</key><integer>0</integer></dict>
	<key>LowPriorityIO</key><false/>
	<key>StandardOutPath</key><string>$HOME/Library/Logs/ahto-speed.log</string>
	<key>StandardErrorPath</key><string>$HOME/Library/Logs/ahto-speed.log</string>
</dict>
</plist>
EOF
plutil -lint -s "$plist"
launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
launchctl bootstrap "gui/$(id -u)" "$plist"
echo "installed $label: nightly at 03:00, log in ~/Library/Logs/ahto-speed.log"

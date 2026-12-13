#!/usr/bin/env bash
# probe-lib.sh: the host handling scripts/apt-probe.sh and scripts/public-safety.sh share.
# Source it; it defines functions only and runs nothing.
#   probe_url <name-or-url> [bare-path]   a bare host name ("lake.example") becomes
#       https://lake.example plus [bare-path] ("/apt"); a URL is kept as given. No trailing slash.
# RFC 0055: the probes take the host to check, so one probe runs against the old and the new name.
probe_url() {
	local u=$1
	[[ $u == *://* ]] || u=https://$u${2:-}
	printf '%s\n' "${u%/}"
}

#!/usr/bin/env bash
# probe-lib.sh: the host handling scripts/apt-probe.sh and scripts/public-safety.sh share.
# Source it; it defines functions only and runs nothing.
#   probe_url <name-or-url> [default-path]   one checked URL, no trailing slash. A bare host name
#       ("lake.example", "lake.example:8443", a bare IPv6 address) becomes https://HOST; a URL with no path
#       gets [default-path] ("/apt") too, so "ahto.sh" and "https://ahto.sh" are the same place. Refused
#       (message on stderr that never repeats the value, exit 1): empty, a leading "-", white space or a
#       control character, userinfo ("@"), a scheme other than https, and http for any host but
#       127.0.0.1, localhost and [::1] (the tests serve on loopback; a key compared over http proves nothing).
#   probe_curl <url> <curl options...>   curl on a probe_url result with --proto pinned to its scheme
#       and "--" before the URL, so a value can never be read as an option or switch to file:// or ftp://.
# RFC 0055: the probes take the host to check, so one probe runs against the old and the new name.
probe_url() {
	local u=$1 p=${2:-} scheme host rest
	if [[ -z $u || $u == -* || $u == *[[:space:][:cntrl:]]* || $u == *@* ]]; then
		echo "probe: refused a host or URL (empty, leading '-', white space, control character or userinfo)" >&2
		return 1
	fi
	if [[ $u != *://* ]]; then
		# a bare IPv6 address (two or more colons, hex only) needs its brackets
		[[ $u =~ ^[0-9A-Fa-f]*:[0-9A-Fa-f:]*:[0-9A-Fa-f:]*$ ]] && u="[$u]"
		u=https://$u
	fi
	scheme=${u%%://*}
	rest=${u#*://}
	rest=${rest%/}
	host=${rest%%/*}
	[[ $rest == */* ]] || rest=$rest$p
	if [[ $rest == *..* || ! $rest =~ ^(\[[0-9A-Fa-f:]+\]|[A-Za-z0-9.-]+)(:[0-9]+)?(/[^?#]*)?$ ]]; then
		echo "probe: refused a host or URL (not a plain host name with an optional port and path)" >&2
		return 1
	fi
	host=${host%:[0-9]*}
	case $scheme in
	https) ;;
	http) case $host in 127.0.0.1 | localhost | "[::1]") ;; *) echo "probe: refused a plain http URL: only https, or http on loopback" >&2; return 1 ;; esac ;;
	*) echo "probe: refused a URL scheme other than https" >&2; return 1 ;;
	esac
	printf '%s://%s\n' "$scheme" "$rest"
}

probe_curl() {
	local u=$1 proto=https
	shift
	[[ $u == http://* ]] && proto=http
	curl --proto "=$proto" "$@" -- "$u"
}

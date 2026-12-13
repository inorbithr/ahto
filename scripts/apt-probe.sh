#!/usr/bin/env bash
# apt-probe.sh checks the published APT repository (atlas/adr/0008, #602): it fetches
# dists/stable/InRelease, verifies the signature with gpgv against a pinned public key, and
# checks the Release dates. A skipped or failed apt job leaves the release run green, so
# this is what notices a stale or broken repository. ahto-apt-probe.timer runs it and
# ahto-failed@ (scripts/unit-failed.sh) alerts when it exits non-zero.
#   apt-probe.sh [--base URL|HOST] [--compare URL|HOST] [--key FILE] [--max-age-days N]
# Defaults: base https://lake.ahto.dev/apt (AHTO_APT_URL; a bare host name means https://HOST/apt), key /etc/ahto/apt/ahto.gpg
# (AHTO_APT_KEY_FILE, the public key pinned by the owner, never fetched from the repository
# it checks), 35 days (AHTO_APT_MAX_AGE_DAYS). Healthy: exit 0 and one "ok" line. Any failure:
# exit 1 and one line "apt-probe: <reason>" on stderr. gpgv is needed (apt installs it); an
# armored key also needs gpg (to dearmor it), a binary key does not. A Date more than 1 day
# in the future fails too (a wrong clock or a forged Date). The date parsing is GNU date;
# the BSD `date -j` fallback is best-effort.
# The lake is served for good under every name and never redirected (RFC 0055): a redirect on an
# apt path is a bug and fails with a message that says so; the probe follows none.
# --compare (AHTO_APT_COMPARE) names a second base. Then, as well as the checks above on --base, the
# probe fetches dists/stable/InRelease, dists/stable/Release and ahto.gpg from both names and fails
# unless each file is the same bytes from both (RFC 0055 step (b): one bucket behind two names). A
# file the first name lacks (Release is optional) must be missing from the second too.
# The key must be a PUBLIC key, mode 0644, in directories every user can traverse
# (/etc/ahto and /etc/ahto/apt mode 0755), because ahto-apt-probe.service runs as a
# DynamicUser with no group of its own.
set -uo pipefail
# shellcheck source=scripts/probe-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/probe-lib.sh"

base=${AHTO_APT_URL:-https://lake.ahto.dev/apt}
compare=${AHTO_APT_COMPARE:-}
key=${AHTO_APT_KEY_FILE:-/etc/ahto/apt/ahto.gpg}
max_days=${AHTO_APT_MAX_AGE_DAYS:-35}
while (($#)); do
	case $1 in
	--base) base=${2:?--base needs a URL}; shift 2 ;;
	--compare) compare=${2:?--compare needs a URL or host name}; shift 2 ;;
	--key) key=${2:?--key needs a file}; shift 2 ;;
	--max-age-days) max_days=${2:?--max-age-days needs a number}; shift 2 ;;
	*) echo "usage: apt-probe.sh [--base URL|HOST] [--compare URL|HOST] [--key FILE] [--max-age-days N]" >&2; exit 2 ;;
	esac
done
fail() { echo "apt-probe: $*" >&2; exit 1; }
base=$(probe_url "$base" /apt) || exit 1
[[ $max_days =~ ^[0-9]+$ ]] || fail "--max-age-days must be a whole number, got '$max_days'"
command -v gpgv >/dev/null 2>&1 || fail "gpgv is not installed"
[[ -s $key ]] || fail "pinned key $key is missing or empty"

tmp=$(mktemp -d) || fail "no temp dir"
trap 'rm -rf "$tmp"' EXIT
chmod 700 "$tmp"
# fetch <url> <file>: GET without following a redirect. A 3xx fails with the reason, because the
# lake is served for good under every name (RFC 0055); curl -f alone passes a 3xx.
fetch() {
	local code
	code=$(curl -sS --max-time 30 --retry 2 -o "$2" -w '%{http_code}' "$1" 2>"$tmp/err") \
		|| fail "fetch of $1 failed: $(tr '\n' ' ' <"$tmp/err")"
	case $code in
	2??) ;;
	3??) fail "fetch of $1 got a redirect (HTTP $code): the apt paths are served for good under every name, never redirected, so this is a bug in the host config" ;;
	*) fail "fetch of $1 failed: HTTP $code" ;;
	esac
}
url="${base%/}/dists/stable/InRelease"
fetch "$url" "$tmp/InRelease"
[[ -s $tmp/InRelease ]] || fail "$url is empty"

# gpgv wants a binary keyring; the pinned file may be armored.
if head -c 40 "$key" | grep -q 'BEGIN PGP'; then
	command -v gpg >/dev/null 2>&1 || fail "pinned key is armored and gpg is not installed to dearmor it"
	gpg --homedir "$tmp" --batch --dearmor <"$key" >"$tmp/key.gpg" 2>/dev/null || fail "pinned key is not readable"
else
	cp "$key" "$tmp/key.gpg"
fi
GNUPGHOME=$tmp gpgv --keyring "$tmp/key.gpg" --output "$tmp/Release" "$tmp/InRelease" 2>"$tmp/err" \
	|| fail "bad signature on $url: $(grep -iE 'BAD|no public key|can.t check|no valid|error' "$tmp/err" | head -1)"

# epoch turns an RFC 5322 date ("Thu, 03 Dec 2026 10:00:00 UTC") into seconds, on GNU or BSD date.
epoch() {
	date -u -d "$1" +%s 2>/dev/null && return
	date -u -j -f '%a, %d %b %Y %H:%M:%S %Z' "$1" +%s 2>/dev/null
}
field() { sed -n "s/^$1: *//p" "$tmp/Release" | head -1 | tr -d '\r'; }
now=$(date -u +%s)

d=$(field Date)
[[ -n $d ]] || fail "Release has no Date field"
de=$(epoch "$d") || fail "Release Date '$d' is not a date"
if v=$(field Valid-Until) && [[ -n $v ]]; then
	ve=$(epoch "$v") || fail "Release Valid-Until '$v' is not a date"
	((ve > now)) || fail "Release expired: Valid-Until $v is in the past"
fi
((de - now <= 86400)) || fail "Release Date $d is more than 1 day in the future"
age=$(((now - de) / 86400))
((age <= max_days)) || fail "Release is $age days old (Date $d), limit is $max_days"

if [[ -n $compare ]]; then
	cbase=$(probe_url "$compare" /apt)
	mkdir "$tmp/a" "$tmp/b"
	for f in dists/stable/InRelease dists/stable/Release ahto.gpg; do
		n=$(basename "$f")
		# Release is optional: a 404 on both names is the same answer; a file on one name only differs.
		ra=$(curl -sS --max-time 30 --retry 2 -o "$tmp/a/$n" -w '%{http_code}' "${base%/}/$f" 2>"$tmp/err") || fail "fetch of ${base%/}/$f failed: $(tr '\n' ' ' <"$tmp/err")"
		rb=$(curl -sS --max-time 30 --retry 2 -o "$tmp/b/$n" -w '%{http_code}' "${cbase%/}/$f" 2>"$tmp/err") || fail "fetch of ${cbase%/}/$f failed: $(tr '\n' ' ' <"$tmp/err")"
		for r in "$ra:${base%/}/$f" "$rb:${cbase%/}/$f"; do
			[[ ${r%%:*} == 3?? ]] && fail "fetch of ${r#*:} got a redirect (HTTP ${r%%:*}): the apt paths are served for good under every name, never redirected, so this is a bug in the host config"
		done
		[[ $ra == "$rb" ]] || fail "$f differs: HTTP $ra from ${base%/}, HTTP $rb from ${cbase%/}"
		[[ $ra == 2?? ]] || { [[ $n == Release && $ra == 404 ]] && continue; fail "fetch of ${base%/}/$f failed: HTTP $ra"; }
		cmp -s "$tmp/a/$n" "$tmp/b/$n" || fail "$f differs between ${base%/} and ${cbase%/} (not the same bytes)"
	done
	echo "apt-probe: same bytes from ${base%/} and ${cbase%/} (InRelease, Release, ahto.gpg)"
fi
echo "apt-probe: ok, signed, Date $d ($age days old)"

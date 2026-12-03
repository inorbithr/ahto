#!/usr/bin/env bash
# apt-probe-test.sh proves scripts/apt-probe.sh (#602) with a throwaway key: it signs small
# InRelease files, serves them on a free loopback port and checks the healthy case and each
# failure. Needs gpg, gpgv, python3 and curl. Where it runs: the `apt:probe:test` check in
# ci/checks.json (run by .cache/bin/ahto-check in the CI image, which installs them, see
# ci/Dockerfile) and `mise run apt:probe:test` by hand. With CI set and no gpg it fails; on a
# dev machine with no gpg it says so and exits 0. The key, the server and the temp dir are gone when it ends.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
command -v gpg >/dev/null && command -v gpgv >/dev/null || {
	[[ -n ${CI:-} ]] && { echo "apt-probe-test: FAIL: no gpg or gpgv in CI" >&2; exit 1; }
	echo "apt-probe-test: no gpg, skipped"; exit 0
}
w=$(mktemp -d); chmod 700 "$w"
srv=
cleanup() { [[ -n $srv ]] && { kill "$srv" 2>/dev/null; wait "$srv" 2>/dev/null; }; gpgconf --homedir "$w/gh" --kill all 2>/dev/null; rm -rf "$w"; }
trap cleanup EXIT
export GNUPGHOME=$w/gh; mkdir -m 700 "$GNUPGHOME"
gpg --batch --quiet --passphrase '' --quick-generate-key 'ahto probe test <test@invalid>' ed25519 sign 1d 2>/dev/null
gpg --batch --export >"$w/ahto.gpg"
gpg --batch --armor --export >"$w/ahto.asc"
gpg --batch --quiet --passphrase '' --quick-generate-key 'other <o@invalid>' ed25519 sign 1d 2>/dev/null
other=$(gpg --batch --list-keys --with-colons other | awk -F: '/^fpr/{print $10; exit}')
good=$(gpg --batch --list-keys --with-colons 'ahto probe test' | awk -F: '/^fpr/{print $10; exit}')

fmt() { date -u -d "$1" '+%a, %d %b %Y %H:%M:%S UTC'; }
# mk <dir> <signer> <Date line value or ""> <Valid-Until or "">
mk() {
	mkdir -p "$w/$1/dists/stable"
	{ echo "Origin: ahto"; echo "Suite: stable"; [[ -n $3 ]] && echo "Date: $3"; [[ -n $4 ]] && echo "Valid-Until: $4"; echo "Codename: stable"; } >"$w/rel"
	gpg --batch --yes --local-user "$2" --clearsign --output "$w/$1/dists/stable/InRelease" "$w/rel" 2>/dev/null
}
mk ok "$good" "$(fmt 'now')" "$(fmt '+10 days')"
mk nodate "$good" "" ""
mk expired "$good" "$(fmt 'now')" "$(fmt '-1 hour')"
mk old "$good" "$(fmt '-40 days')" ""
mk future "$good" "$(fmt '+3 days')" ""
mk badsig "$other" "$(fmt 'now')" ""
mk tampered "$good" "$(fmt 'now')" ""
f=$w/tampered/dists/stable/InRelease
sed 's/Origin: ahto/Origin: evil/' "$f" >"$w/tampered.tmp" && mv "$w/tampered.tmp" "$f"

port=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
python3 -m http.server "$port" --bind 127.0.0.1 --directory "$w" >/dev/null 2>&1 & srv=$!
for _ in $(seq 50); do curl -fsS -o /dev/null "http://127.0.0.1:$port/ok/dists/stable/InRelease" 2>/dev/null && break; sleep 0.1; done

bad=0
# check <name> <want exit> <stderr pattern> <probe args...>
check() {
	local name=$1 want=$2 pat=$3; shift 3
	out=$("$PWD/scripts/apt-probe.sh" "$@" 2>&1); rc=$?
	if [[ $rc -eq $want ]] && grep -qE "$pat" <<<"$out" && [[ $(wc -l <<<"$out") -eq 1 ]]; then echo "ok   $name: $out"
	else echo "FAIL $name: rc=$rc want=$want out=$out"; bad=1; fi
}
u=http://127.0.0.1:$port
check healthy 0 'ok, signed' --base "$u/ok" --key "$w/ahto.gpg"
check healthy-armored-key 0 'ok, signed' --base "$u/ok" --key "$w/ahto.asc"
check fetch-error 1 'fetch of .* failed' --base "$u/missing" --key "$w/ahto.gpg"
check connect-error 1 'fetch of .* failed' --base "http://127.0.0.1:1" --key "$w/ahto.gpg"
check bad-signature 1 'bad signature' --base "$u/badsig" --key "$w/ahto.gpg"
check tampered 1 'bad signature' --base "$u/tampered" --key "$w/ahto.gpg"
check missing-date 1 'no Date field' --base "$u/nodate" --key "$w/ahto.gpg"
check expired 1 'expired: Valid-Until' --base "$u/expired" --key "$w/ahto.gpg"
check too-old 1 '40 days old.*limit is 35' --base "$u/old" --key "$w/ahto.gpg"
check old-with-flag 0 'ok, signed' --base "$u/old" --key "$w/ahto.gpg" --max-age-days 60
check future-date 1 'more than 1 day in the future' --base "$u/future" --key "$w/ahto.gpg"
check missing-key 1 'pinned key .* missing' --base "$u/ok" --key "$w/none.gpg"
exit $bad

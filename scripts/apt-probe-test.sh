#!/usr/bin/env bash
# apt-probe-test.sh proves scripts/apt-probe.sh (#602) with a throwaway key: it signs small
# InRelease files, serves them on a free loopback port and checks the healthy case and each
# failure. Needs gpg, gpgv, python3 and curl. Where it runs: the `apt:probe:test` check in
# ci/checks.json (run by .cache/bin/ahto-check in the CI image, which installs them, see
# ci/Dockerfile) and `mise run apt:probe:test` by hand. With CI set and no gpg it fails; on a
# dev machine with no gpg it says so and exits 0. It also proves --compare (same bytes under two names
# passes, different bytes fail), a redirect on an apt path failing with its message, the shared host
# helper and the unchanged defaults (RFC 0055). Needs GNU date. The key, the server and the temp dir are gone when it ends.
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
# The server is http.server plus a /redir/ prefix that answers 301 to the same path without it.
cat >"$w/serve.py" <<'PY'
import http.server, sys
class H(http.server.SimpleHTTPRequestHandler):
    def do_GET(self):
        if self.path.startswith("/redir/"):
            self.send_response(301); self.send_header("Location", self.path[len("/redir"):]); self.end_headers(); return
        super().do_GET()
    def log_message(self, *a): pass
d = sys.argv[2]
http.server.test(HandlerClass=lambda *a, **k: H(*a, directory=d, **k), port=int(sys.argv[1]), bind="127.0.0.1")
PY
python3 "$w/serve.py" "$port" "$w" >/dev/null 2>&1 & srv=$!
for _ in $(seq 50); do curl -fsS -o /dev/null "http://127.0.0.1:$port/ok/dists/stable/InRelease" 2>/dev/null && break; sleep 0.1; done

bad=0
# check <name> <want exit> <stderr pattern> <probe args...>
check() {
	local name=$1 want=$2 pat=$3; shift 3
	out=$("$PWD/scripts/apt-probe.sh" "$@" 2>&1); rc=$?
	if [[ $rc -eq $want ]] && grep -qE "$pat" <<<"$out" && [[ $(wc -l <<<"$out") -eq ${LINES_WANT:-1} ]]; then echo "ok   $name: $out"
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

# --compare: one bucket behind two names serves the same bytes (RFC 0055 step (b)).
for t in twin diffrel diffgpg diffin nogpg; do
	mkdir -p "$w/$t/dists/stable"; cp "$w/ok/dists/stable/InRelease" "$w/$t/dists/stable/"
	echo release >"$w/$t/dists/stable/Release"; cp "$w/ahto.gpg" "$w/$t/ahto.gpg"
done
mkdir -p "$w/ok/dists/stable"; echo release >"$w/ok/dists/stable/Release"; cp "$w/ahto.gpg" "$w/ok/ahto.gpg"
rm "$w/nogpg/ahto.gpg"
echo other >"$w/diffrel/dists/stable/Release"
echo other >"$w/diffgpg/ahto.gpg"
cp "$w/old/dists/stable/InRelease" "$w/diffin/dists/stable/InRelease"
k=(--key "$w/ahto.gpg")
LINES_WANT=2 check compare-same-bytes 0 'same bytes from .*/ok and .*/twin' --base "$u/ok" --compare "$u/twin" "${k[@]}"
check compare-differing-release 1 'Release differs between' --base "$u/ok" --compare "$u/diffrel" "${k[@]}"
check compare-differing-key 1 'ahto.gpg differs between' --base "$u/ok" --compare "$u/diffgpg" "${k[@]}"
check compare-differing-inrelease 1 'InRelease differs between' --base "$u/ok" --compare "$u/diffin" "${k[@]}"
check compare-missing-on-one-name 1 'ahto.gpg differs: HTTP 200 from .*HTTP 404' --base "$u/ok" --compare "$u/nogpg" "${k[@]}"
AHTO_APT_COMPARE="$u/twin" LINES_WANT=2 check compare-by-env 0 'same bytes' --base "$u/ok" "${k[@]}"
# A redirect on an apt path is a bug, and the message says so.
check redirect-base 1 'redirect \(HTTP 301\).*never redirected' --base "$u/redir/ok" "${k[@]}"
check redirect-compare 1 'redirect \(HTTP 301\).*never redirected' --base "$u/ok" --compare "$u/redir/twin" "${k[@]}"
# The host helper and the defaults.
chk() { if [[ $2 == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$2' want '$3'"; bad=1; fi; }
( . scripts/probe-lib.sh
  chk bare-host "$(probe_url lake.example /apt)" https://lake.example/apt
  chk bare-host-no-path "$(probe_url ahto.sh)" https://ahto.sh
  chk url-kept "$(probe_url http://127.0.0.1:9/x/ /apt)" http://127.0.0.1:9/x ) || bad=1
# public-safety.sh takes its sites from arguments or AHTO_PUBLIC_SAFETY_SITES (a stub ahto, no network).
mkdir -p "$w/site"; echo '<html>hi</html>' >"$w/site/index.html"
printf '#!/bin/sh\nexit 0\n' >"$w/ahto"; chmod +x "$w/ahto"; printf 'x\tnever-matches-anything\n' >"$w/patterns"
ps() { AHTO="$w/ahto" AHTO_PUBLIC_SAFETY_PATTERNS="$w/patterns" scripts/public-safety.sh "$@" 2>&1; }
chk public-safety-arg "$(ps "$u/site" | head -1 | sed 's/: [0-9]* files.*//')" "== $u/site"
chk public-safety-env "$(AHTO_PUBLIC_SAFETY_SITES="$u/site" ps | head -1 | sed 's/: [0-9]* files.*//')" "== $u/site"
chk public-safety-no-page "$(ps "$u/missing" | head -1)" "public-safety: $u/missing: no page"
grep -q 'AHTO_APT_URL:-https://lake.ahto.dev/apt}' scripts/apt-probe.sh && echo "ok   apt default base unchanged" || { echo "FAIL apt default base changed"; bad=1; }
grep -q 'https://demo.ahto.dev https://ahto.dev}' scripts/public-safety.sh && echo "ok   public-safety default sites unchanged" || { echo "FAIL public-safety defaults changed"; bad=1; }
exit $bad

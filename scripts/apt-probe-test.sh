#!/usr/bin/env bash
# apt-probe-test.sh proves scripts/apt-probe.sh (#602) with a throwaway key: it signs small
# InRelease files, serves them on a free loopback port and checks the healthy case and each
# failure. Needs gpg, gpgv, python3 and curl. Where it runs: the `apt:probe:test` check in
# ci/checks.json (run by .cache/bin/ahto-check in the CI image, which installs them, see
# ci/Dockerfile) and `mise run apt:probe:test` by hand. With CI set and no gpg it fails; on a
# dev machine with no gpg it says so and exits 0. It also proves --compare (same bytes under two names
# passes, different bytes fail; empty, HTML and wrong-shaped files fail even when both names agree),
# a redirect on an apt path failing with its message, the URL checks (https only, no option-shaped
# value, no file://, no userinfo), the shared host helper and the unchanged defaults, which a stub
# curl on PATH records (RFC 0055). Needs GNU date. The key, the server and the temp dir are gone when it ends.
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
	echo 'Origin: ahto' >"$w/$t/dists/stable/Release"; cp "$w/ahto.gpg" "$w/$t/ahto.gpg"
done
mkdir -p "$w/ok/dists/stable"; echo 'Origin: ahto' >"$w/ok/dists/stable/Release"; cp "$w/ahto.gpg" "$w/ok/ahto.gpg"
rm "$w/nogpg/ahto.gpg"
echo 'Origin: other' >"$w/diffrel/dists/stable/Release"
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
# Same bytes are not enough: shape checks. Release absent from both names is allowed; ahto.gpg absent is not.
for t in norel norel2 emptyrel htmlrel emptygpg htmlgpg nogpg2 nogpg3; do
	mkdir -p "$w/$t/dists/stable"; cp "$w/ok/dists/stable/InRelease" "$w/$t/dists/stable/"; cp "$w/ahto.gpg" "$w/$t/ahto.gpg"
	echo 'Origin: ahto' >"$w/$t/dists/stable/Release"
done
rm "$w/norel/dists/stable/Release" "$w/norel2/dists/stable/Release" "$w/nogpg2/ahto.gpg" "$w/nogpg3/ahto.gpg"
: >"$w/emptyrel/dists/stable/Release"; : >"$w/emptygpg/ahto.gpg"
echo '<html>Not found</html>' >"$w/htmlrel/dists/stable/Release"; echo '<html>Not found</html>' >"$w/htmlgpg/ahto.gpg"
LINES_WANT=2 check compare-release-absent-both 0 'same bytes' --base "$u/norel2" --compare "$u/norel" "${k[@]}"
check compare-key-absent-both 1 'fetch of .*ahto.gpg failed: HTTP 404' --base "$u/nogpg3" --compare "$u/nogpg2" "${k[@]}"
for t in emptyrel:Release htmlrel:Release emptygpg:ahto.gpg htmlgpg:ahto.gpg; do
	d=${t%%:*}; mkdir -p "$w/ok2-$d/dists/stable"; cp "$w/ok/dists/stable/InRelease" "$w/ok2-$d/dists/stable/"
	cp "$w/$d/dists/stable/Release" "$w/ok2-$d/dists/stable/Release"; cp "$w/$d/ahto.gpg" "$w/ok2-$d/ahto.gpg"
done
check compare-empty-release 1 'Release is empty on both' --base "$u/ok2-emptyrel" --compare "$u/emptyrel" "${k[@]}"
check compare-html-release 1 'not a Release file' --base "$u/ok2-htmlrel" --compare "$u/htmlrel" "${k[@]}"
check compare-empty-key 1 'ahto.gpg is empty on both' --base "$u/ok2-emptygpg" --compare "$u/emptygpg" "${k[@]}"
check compare-html-key 1 'ahto.gpg is not the pinned key' --base "$u/ok2-htmlgpg" --compare "$u/htmlgpg" "${k[@]}"
# the same key armored on one name only is not the same bytes
mkdir -p "$w/arm/dists/stable"; cp "$w/ok/dists/stable/InRelease" "$w/ok/dists/stable/Release" "$w/arm/dists/stable/"; cp "$w/ahto.asc" "$w/arm/ahto.gpg"
check compare-key-armored-on-one-name 1 'ahto.gpg differs between' --base "$u/ok" --compare "$u/arm" "${k[@]}"
# URL checks: nothing is fetched and the value is never echoed.
check url-dash 1 'refused a host or URL' --base '-oX://y' "${k[@]}"
check url-dash-compare 1 'refused a host or URL' --base "$u/ok" --compare '-x' "${k[@]}"
check url-file 1 'refused a host or URL' --base 'file:///etc/hostname' "${k[@]}"
check url-ftp 1 'refused a URL scheme' --base 'ftp://lake.example/apt' "${k[@]}"
check url-http-remote 1 'refused a plain http URL' --base 'http://lake.example/apt' "${k[@]}"
check url-userinfo 1 'refused a host or URL' --base 'https://user:hunter2@lake.example/apt' "${k[@]}"
out=$(scripts/apt-probe.sh --base 'https://user:hunter2@lake.example/apt' "${k[@]}" 2>&1); [[ $out != *hunter2* ]] && echo "ok   userinfo not echoed" || { echo "FAIL userinfo echoed: $out"; bad=1; }
# The host helper and the defaults.
chk() { if [[ $2 == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$2' want '$3'"; bad=1; fi; }
( . scripts/probe-lib.sh
  chk bare-host "$(probe_url lake.example /apt)" https://lake.example/apt
  chk bare-host-no-path "$(probe_url ahto.sh)" https://ahto.sh
  chk host-and-url-same-path "$(probe_url https://ahto.sh /apt)" "$(probe_url ahto.sh /apt)"
  chk url-slash-same-path "$(probe_url https://ahto.sh/ /apt)" https://ahto.sh/apt
  chk bare-ipv6-bracketed "$(probe_url ::1 /apt)" 'https://[::1]/apt'
  chk url-kept "$(probe_url http://127.0.0.1:9/x/ /apt)" http://127.0.0.1:9/x
  chk loopback-ipv6-http "$(probe_url 'http://[::1]:9' /apt)" 'http://[::1]:9/apt'
  chk dotdot-refused "$(probe_url 'https://h/a/../b' 2>&1)" 'probe: refused a host or URL (not a plain host name with an optional port and path)' ) || bad=1
# public-safety.sh takes its sites from arguments or AHTO_PUBLIC_SAFETY_SITES (a stub ahto, no network).
mkdir -p "$w/site"; echo '<html>hi</html>' >"$w/site/index.html"
printf '#!/bin/sh\nls -A >>"%s/scanned"\nexit 0\n' "$w" >"$w/ahto"; chmod +x "$w/ahto"; printf 'x\tnever-matches-anything\n' >"$w/patterns"
ps() { AHTO="$w/ahto" AHTO_PUBLIC_SAFETY_PATTERNS="$w/patterns" scripts/public-safety.sh "$@" 2>&1; }
chk public-safety-arg "$(ps "$u/site" | head -1 | sed 's/: [0-9]* files.*//')" "== $u/site"
chk public-safety-env "$(AHTO_PUBLIC_SAFETY_SITES="$u/site" ps | head -1 | sed 's/: [0-9]* files.*//')" "== $u/site"
chk public-safety-no-page "$(ps "$u/missing" | head -1)" "public-safety: $u/missing: no page"
out=$(AHTO_PUBLIC_SAFETY_SITES='  ' ps); rc=$?; chk public-safety-blank-sites "$rc:$out" '2:public-safety: no sites to check (AHTO_PUBLIC_SAFETY_SITES is blank and no site was given)'
out=$(ps 'file:///etc/hostname'); rc=$?; chk public-safety-file-site "$rc" 2
out=$(ps -- '-oX://y'); rc=$?; chk public-safety-dash-site "$rc" 2
# a sitemap's <loc> values are only fetched when they are plain https (or loopback http) URLs
mkdir -p "$w/map/p"; echo '<html>x</html>' >"$w/map/index.html"; echo '<html>page</html>' >"$w/map/p/index.html"
printf '<urlset><url><loc>file:///etc/hostname</loc></url><url><loc>-oX://y</loc></url><url><loc>http://lake.example/</loc></url><url><loc>%s/map/p/</loc></url></urlset>' "$u" >"$w/map/sitemap.xml"
: >"$w/scanned"; ps "$u/map" >"$w/map.out"
chk public-safety-sitemap-pages "$(grep -c "^page-" "$w/scanned"):$(grep -o '[0-9]* sitemap pages' "$w/map.out")" "1:1 sitemap pages"
# The defaults, with a curl stub that logs every call and answers 404: the exact URLs, each with --proto and --.
mkdir "$w/bin"
cat >"$w/bin/curl" <<'STUB'
#!/bin/sh
echo "$*" >>"$CURL_LOG"
for a; do [ "$a" = -w ] && w=1; [ "$a" = -fs ] && f=1; done
[ -n "$f" ] && exit 22
[ -n "$w" ] && printf 404
exit 0
STUB
chmod +x "$w/bin/curl"
: >"$w/curl.log"
(env -i PATH="$w/bin:$PATH" CURL_LOG="$w/curl.log" AHTO_APT_KEY_FILE="$w/ahto.gpg" scripts/apt-probe.sh >/dev/null 2>&1)
chk apt-default-urls "$(sed 's/.* -- //' "$w/curl.log" | tr '\n' ' ')" 'https://lake.ahto.dev/apt/dists/stable/InRelease '
chk apt-default-curl-flags "$(grep -vc -e '--proto =https ' -e ' -- https://' "$w/curl.log")" 0
: >"$w/curl.log"
(env -i PATH="$w/bin:$PATH" HOME="$w" CURL_LOG="$w/curl.log" AHTO="$w/ahto" AHTO_PUBLIC_SAFETY_PATTERNS="$w/patterns" scripts/public-safety.sh >/dev/null 2>&1)
want=$(for h in https://demo.ahto.dev https://ahto.dev; do for p in / /sitemap.xml /robots.txt /llms.txt /llms-full.txt /api/v1/source/repositories /api/v1/settings; do echo "$h$p"; done; done | sort | tr '\n' ' ')
chk public-safety-default-urls "$(sed 's/.* -- //' "$w/curl.log" | sort | tr '\n' ' ')" "$want"
chk public-safety-default-curl-flags "$(grep -vc -e '--proto =https ' -e ' -- https://' "$w/curl.log")" 0
# The ahto.sh names are opt-in (RFC 0055 step b): naming all four sites fetches the same paths from each.
: >"$w/curl.log"
four='https://demo.ahto.dev https://ahto.dev https://demo.ahto.sh https://ahto.sh'
(env -i PATH="$w/bin:$PATH" HOME="$w" CURL_LOG="$w/curl.log" AHTO="$w/ahto" AHTO_PUBLIC_SAFETY_PATTERNS="$w/patterns" AHTO_PUBLIC_SAFETY_SITES="$four" scripts/public-safety.sh >/dev/null 2>&1)
want=$(for h in $four; do for p in / /sitemap.xml /robots.txt /llms.txt /llms-full.txt /api/v1/source/repositories /api/v1/settings; do echo "$h$p"; done; done | sort | tr '\n' ' ')
chk public-safety-sh-opt-in-urls "$(sed 's/.* -- //' "$w/curl.log" | sort | tr '\n' ' ')" "$want"
exit $bad

#!/usr/bin/env bash
# speed-publish.sh runs scripts/speed.sh and puts its JSON where the site reads it, only after
# a clean run: the document is written to a temporary name, checked, then renamed over the
# old one, so the site never reads half a file or a failed run (atlas/rfc/0010).
#
#   OUT=/srv/ahto-site/speed/server.json scripts/speed-publish.sh       # on the demo server
#   DEST=root@<host>:/srv/ahto-site/speed/mac.json scripts/speed-publish.sh   # on the Mac
#   KIND=linux DEST=root@<host>:/srv/ahto-site/speed/linux.json scripts/speed-publish.sh   # on a Linux box
#
# Settings (environment), besides speed.sh's own (LAKE, AHTO, SOURCE, RUNS, CRAWL, ...):
#   HOME_DIR  where the scratch lake lives (default ${XDG_CACHE_HOME:-~/.cache}/ahto-speed);
#             LAKE defaults to <HOME_DIR>/lake
#   OUT       write the document here (local rename)
#   DEST      or copy it to <user@host>:<path> (scp to <path>.tmp, then mv on the host)
#   MAXLOAD   skip the run, keeping the last file, while the 1-minute load average is above it
#   WAIT      minutes to wait for the load to fall below MAXLOAD before skipping (default 0)
#
# The host is never written in the repository: DEST comes from the caller (the launchd job
# that scripts/speed-mac-install.sh writes outside the checkout).
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck source=lib/host.sh source-path=SCRIPTDIR
. "$root/scripts/lib/host.sh"
HOME_DIR=${HOME_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/ahto-speed}
export LAKE=${LAKE:-$HOME_DIR/lake}
export CRAWL=${CRAWL:-1}
[[ -n ${OUT:-} || -n ${DEST:-} ]] || { echo "set OUT or DEST" >&2; exit 2; }
mkdir -p "$HOME_DIR"

say() { printf 'speed-publish: %s\n' "$*" >&2; }

if [[ -n ${MAXLOAD:-} ]]; then
	deadline=$(( $(date +%s) + ${WAIT:-0} * 60 ))
	while awk -v l="$(loadavg)" -v m="$MAXLOAD" 'BEGIN { exit !(l > m) }'; do
		if (( $(date +%s) >= deadline )); then
			say "load $(loadavg) is above $MAXLOAD; skipped, the last file stays"; exit 0
		fi
		# A signal that stops only this sleep (exit 143 under set -e) must not end the job: the
		# next pass checks the load and the deadline again (atlas/rfc/0010, "Found (2026-12-03)").
		sleep 60 || true
	done
fi

tmp=$(mktemp "$HOME_DIR/speed.XXXXXX")
trap 'rm -f "$tmp"' EXIT
"$root/scripts/speed.sh" >"$tmp"

# A clean run: the schema, every row timed, and nothing that names a host, address or home.
python3 - "$tmp" <<'PY'
import json, re, sys
d = json.load(open(sys.argv[1]))
assert d["schema"] == "ahto.speed/v1", "schema"
assert d["machine"]["kind"] in ("mac", "server", "linux"), "machine.kind"
for k, r in d["rows"].items():
    if r is None:
        assert k == "crawl_first", f"row {k} is null"
        continue
    assert r["median_s"] is not None, f"row {k} has no time"
    if r.get("git"):
        assert r["git"]["median_s"] is not None, f"row {k} git has no time"
text = open(sys.argv[1]).read()
assert not re.search(r"\b\d{1,3}(\.\d{1,3}){3}\b", text), "an address"
assert not re.search(r"/(Users|home|root|private|var)/", text), "a path"
assert "@" not in text, "an email"
PY

if [[ -n ${OUT:-} ]]; then
	cp "$tmp" "$OUT.tmp"
	chmod 644 "$OUT.tmp"
	mv -f "$OUT.tmp" "$OUT"
	say "wrote $OUT"
fi
if [[ -n ${DEST:-} ]]; then
	host=${DEST%%:*} path=${DEST#*:}
	scp -q -o BatchMode=yes "$tmp" "$host:$path.tmp"
	ssh -o BatchMode=yes "$host" "chmod 644 '$path.tmp' && mv -f '$path.tmp' '$path'"
	say "copied to the site"
fi

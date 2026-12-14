#!/usr/bin/env bash
# public-safety.sh checks the live public demo and site (ahto.dev and ahto.sh) for what must never be public.
# It fetches each site's page, the scripts and styles it links, the sitemap's pages,
# robots.txt, the llms files and the demo's repositories and settings APIs, read-only, and runs
# `ahto security scan --public` over them: secscan's secret rules, home paths, IPv4
# addresses, email addresses and private markers, plus the private patterns below.
#
# Each finding is a line:
#   HIT <check>: <file>:<line> <masked excerpt>                        a problem; the run fails
#   ok? <check>: <file>:<line> <masked excerpt> (dismissed: <reason>)  a likely false positive
#
# The private patterns (the owner-name check, the private repositories, the demo server's
# address) are never in this repository. They are "label<TAB>regular expression" lines in
# $AHTO_PUBLIC_SAFETY_PATTERNS, or else ${XDG_CONFIG_HOME:-~/.config}/ahto/public-safety.patterns;
# a match prints its label only.
#
# Usage: scripts/public-safety.sh [site...]   (default: https://demo.ahto.dev https://ahto.dev)
# The ahto.sh names are opt-in until their DNS records and certificates exist (RFC 0055 step b):
# AHTO_PUBLIC_SAFETY_SITES='https://demo.ahto.dev https://ahto.dev https://demo.ahto.sh https://ahto.sh'.
# A site is a URL or a bare host name (https is assumed). Without arguments, $AHTO_PUBLIC_SAFETY_SITES
# (white space separated) names them (blank: exit 2, nothing checked), so the same check runs against the old and the new names (RFC 0055).
# AHTO names the ahto binary (default: ahto on PATH). Exit 0 clean, 1 on a HIT, 2 when it
# cannot check.
set -euo pipefail
# shellcheck source=scripts/probe-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/probe-lib.sh"

AHTO=${AHTO:-ahto}
PATTERNS=${AHTO_PUBLIC_SAFETY_PATTERNS:-${XDG_CONFIG_HOME:-$HOME/.config}/ahto/public-safety.patterns}
if [[ ! -r $PATTERNS ]]; then
	echo "public-safety: no private patterns at $PATTERNS; write label<TAB>regex lines there or set AHTO_PUBLIC_SAFETY_PATTERNS" >&2
	exit 2
fi
if ! "$AHTO" security scan --help >/dev/null 2>&1; then
	echo "public-safety: $AHTO has no 'security scan'; build a newer ahto or set AHTO" >&2
	exit 2
fi
if (($# == 0)); then
	# read -ra splits on white space without globbing against the current directory
	read -ra sites_in <<<"${AHTO_PUBLIC_SAFETY_SITES-https://demo.ahto.dev https://ahto.dev}"
	set -- ${sites_in[@]+"${sites_in[@]}"}
fi
if (($# == 0)); then
	echo "public-safety: no sites to check (AHTO_PUBLIC_SAFETY_SITES is blank and no site was given)" >&2
	exit 2
fi
sites=()
for s in "$@"; do sites+=("$(probe_url "$s")") || exit 2; done
set -- "${sites[@]}"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# fetch <site> <dir>: the files a visitor or a crawler reads.
fetch() {
	local site=$1 dir=$2 i=0 u a
	mkdir -p "$dir"
	get() { probe_curl "$site$1" -fs --max-time 20 -o "$dir/$2" || rm -f "$dir/$2"; } # a site may lack any but the page
	get / index.html
	get /sitemap.xml sitemap.xml
	get /robots.txt robots.txt
	get /llms.txt llms.txt
	get /llms-full.txt llms-full.txt
	get /api/v1/source/repositories repos.json
	get /api/v1/settings settings.json
	[[ -s $dir/index.html ]] || { echo "public-safety: $site: no page" >&2; return 1; }
	while read -r u; do
		# a sitemap is the site's own text: only a plain https URL (or loopback http) is fetched
		[[ $u == *://* ]] || continue
		u=$(probe_url "$u" 2>/dev/null) || continue
		i=$((i + 1))
		probe_curl "$u" -fsS --max-time 20 -o "$dir/page-$i.html" || rm -f "$dir/page-$i.html"
	done < <(grep -o '<loc>[^<]*</loc>' "$dir/sitemap.xml" 2>/dev/null | sed 's/<[^>]*>//g')
	while read -r a; do
		probe_curl "$site$a" -fsS --max-time 20 -o "$dir/$(basename "$a")" || true
	done < <(grep -oE '/assets/[^"]+\.(js|css)' "$dir/index.html" | sort -u)
	echo "== $site: $(find "$dir" -type f | wc -l | tr -d ' ') files ($i sitemap pages)"
}

# settings_check <file>: GET /api/v1/settings must show no absolute path and no listen
# address (issue 1292, ADR 0005). Prints a HIT per row; returns 1 on one.
settings_check() {
	[[ -s $1 ]] || return 0
	python3 -I - "$1" <<'PY'
import json, re, sys
hits = 0
for row in json.load(open(sys.argv[1])).get("settings", []):
    key = row.get("key", "")
    for f in ("value", "next_value", "default_value", "source_file"):
        v = row.get(f) or ""
        if re.search(r"(^|[\s\[,'\"])(/|~/|[A-Za-z]:[\\/])", v) or (key.endswith("listen") and v):
            print("HIT settings: %s %s is an absolute path or a listen address" % (key, f))
            hits += 1
sys.exit(1 if hits else 0)
PY
}

status=0
n=0
for site in "$@"; do
	n=$((n + 1))
	dir=$work/site-$n
	fetch "$site" "$dir" || { status=2; continue; }
	settings_check "$dir/settings.json" || { ((status == 2)) || status=1; }
	set +e
	(cd "$dir" && "$AHTO" --log-level error security scan --public --patterns "$PATTERNS" .)
	code=$?
	set -e
	case $code in
	0) ;;
	1) ((status == 2)) || status=1 ;;
	*) status=2 ;;
	esac
done
exit $status

#!/usr/bin/env bash
# bundle-publish.sh publishes the language lakes (go, rust, kernel) as signed crawl bundles
# when a tip moved and the minimum interval has passed (atlas/rfc/0044, chunk 6). The
# decision, the state file and the keep-last-N prune are `ahto bundle publish --state-file`;
# this only loops over the names. It runs as its own user from ahto-bundle.timer, never as
# the web process's user, and reads each lake read-only (no lock, no write).
#
# Settings come from the environment (the unit loads /etc/ahto/publish.env; the file is
# the owner's, no value is in this repository):
#   AHTO_PUBLISH_BUNDLES        "go=<lake dir> rust=<lake dir> kernel=<lake dir>", required
#   AHTO_PUBLISH_S3_ENDPOINT/_BUCKET, AHTO_PUBLISH_R2_*, AHTO_PUBLISH_KEY_FILE   as `ahto bundle publish --help` says
#   AHTO_PUBLISH_MIN_INTERVAL   least time between two bundles of a name (default 168h)
#   AHTO_PUBLISH_KEEP           bundles kept per name (default 3)
#   STATE_DIR                   where the state files live (default $STATE_DIRECTORY or
#                               /var/lib/ahto-publish)
# With no AHTO_PUBLISH_BUNDLES it prints that and exits 0: a server that has no bucket yet
# stays green.
set -euo pipefail

AHTO=${AHTO:-/usr/local/bin/ahto}
bundles=${AHTO_PUBLISH_BUNDLES:-}
if [[ -z $bundles ]]; then
	echo "AHTO_PUBLISH_BUNDLES is not set; nothing to publish"
	exit 0
fi
state=${STATE_DIR:-${STATE_DIRECTORY:-/var/lib/ahto-publish}}
mkdir -p "$state"

# One run at a time: a kernel bundle is hours of upload.
exec 9>"$state/.lock"
flock -n 9 || { echo "another publish is running"; exit 0; }

fail=0
for pair in $bundles; do
	name=${pair%%=*}
	dir=${pair#*=}
	if [[ ! $name =~ ^[a-z0-9][a-z0-9-]*$ || -z $dir || $dir == "$pair" ]]; then
		echo "bad AHTO_PUBLISH_BUNDLES entry (want name=<lake dir>)" >&2
		fail=1
		continue
	fi
	case $name in
	go) source=https://github.com/golang/go ;;
	rust) source=https://github.com/rust-lang/rust ;;
	kernel) source=https://github.com/torvalds/linux ;;
	*) source= ;;
	esac
	echo "== $name"
	if ! "$AHTO" --lake "$dir" --log-level error bundle publish \
		--name "$name" --prefix "languages/$name" ${source:+--source "$source"} \
		--state-file "$state/$name.json" \
		--min-interval "${AHTO_PUBLISH_MIN_INTERVAL:-168h}" --keep "${AHTO_PUBLISH_KEEP:-3}"; then
		echo "$name failed" >&2
		fail=1
	fi
done
exit "$fail"

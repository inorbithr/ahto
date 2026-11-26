#!/bin/sh
# Keeps a CI job's Go cache small: the CI image (ci/Dockerfile) holds the build and lint
# caches of the commit it was built from, and a run saves only the entries it used or
# made that the image lacks. actions/cache stores that delta in STAGE.
#
#   ci/cache-delta.sh restore STAGE TARGET       before the build: STAGE (restored by
#                                                actions/cache, may be empty) into TARGET
#   ci/cache-delta.sh save STAGE TARGET LIST     after the build: the files of TARGET used
#                                                or written since the restore, less the
#                                                image's own (LIST), into STAGE
#
# TARGET is a Go build cache (GOCACHE) or golangci-lint's (GOLANGCI_LINT_CACHE); LIST is
# the image's sorted file list of it (/opt/ci/gocache.list, /opt/ci/lintcache.list).
#
# How a used entry shows: Go refreshes an entry's mtime when it is used and the mtime is
# older than an hour. restore sets the files it copies to two hours ago and leaves the
# marker STAGE.start, a minute old; save keeps what is newer than the marker. An entry
# the delta carried but no run used is not saved again, so the delta does not grow.
# Go and golangci-lint trim entries older than five days once a day, as trim.txt says;
# restore writes the current time there, so the image's older entries stay for the job.
# Cache file names are hex, so the lists hold no spaces or newlines.
set -eu

usage() {
	echo "usage: $0 restore STAGE TARGET | save STAGE TARGET LIST" >&2
	exit 2
}

# stamp SECONDS_AGO: the time SECONDS_AGO before now, as touch -t takes it in UTC
stamp() {
	t=$(($(date +%s) - $1))
	date -u -d "@$t" +%Y%m%d%H%M.%S 2>/dev/null || date -u -r "$t" +%Y%m%d%H%M.%S
}

# files DIR: the relative paths of the files under DIR, sorted
files() {
	(cd "$1" && find . -type f | cut -c3- | LC_ALL=C sort)
}

restore() {
	stage=$1 target=$2
	mkdir -p "$target"
	if [ -d "$stage" ] && [ -n "$(ls -A "$stage")" ]; then
		cp -a "$stage/." "$target/"
		TZ=UTC0 touch -t "$(stamp 7200)" "$stage.ref"
		files "$stage" | (cd "$target" && xargs touch -c -r "$stage.ref")
		rm -f "$stage.ref"
		echo "restored $(files "$stage" | wc -l | tr -d ' ') files into $target"
	else
		echo "nothing to restore into $target"
	fi
	date +%s >"$target/trim.txt"
	mkdir -p "$(dirname "$stage")"
	TZ=UTC0 touch -t "$(stamp 60)" "$stage.start"
}

save() {
	stage=$1 target=$2 list=$3
	if [ ! -f "$stage.start" ]; then
		echo "$stage.start is missing: run restore before the build" >&2
		exit 1
	fi
	rm -rf "$stage"
	mkdir -p "$stage"
	delta="$stage.list"
	(cd "$target" && find . -type f -newer "$stage.start" | cut -c3- | LC_ALL=C sort) |
		grep -v -x -e trim.txt -e README -e testexpire.txt |
		LC_ALL=C comm -23 - "$list" >"$delta"
	if [ -s "$delta" ]; then
		(cd "$target" && tar -cf - -T "$delta") | tar -xf - -C "$stage"
	fi
	echo "saved $(wc -l <"$delta" | tr -d ' ') files, $(du -sh "$stage" | cut -f1 | tr -d ' ') into $stage"
	rm -f "$delta"
}

[ "$#" -ge 1 ] || usage
cmd=$1
shift
case "$cmd" in
restore) [ "$#" -eq 2 ] || usage; restore "$@" ;;
save) [ "$#" -eq 3 ] || usage; save "$@" ;;
*) usage ;;
esac

# shellcheck shell=sh
# sync_webui <built-app-dir> <embed-dir> : put the built web app into the directory
# src/webui embeds (scripts/build.sh, scripts/build-race-test.sh). With no built app (no
# index.html: none was built, or Vite is rebuilding and has emptied its output directory) it
# leaves the embed directory as it is: wiping it then would pull the files from under a running
# go vet. `mise run clean` empties it.
#
# Other tasks read the embed directory while this runs (go vet and go build embed it) and other
# copies of this function run in parallel (the build, build:race:test and gate probe checks), so
# the directory is never emptied and refilled. Each file is renamed into place from a staging
# directory beside it (a reader sees the old or the new file, never a gap or a half file), a
# file that already matches is left alone, and a file the new build no longer has goes last.
# Wiping and copying gave "open src/webui/dist/...: no such file or directory" in go vet and
# "cp: cannot create directory" between two builds (CI 2026-12-07, #1163).
sync_webui() {
	if [ ! -f "$1/index.html" ]; then
		return 0
	fi
	# the staging directory is a sibling of the embed directory: embed would pick it up inside
	sync_stage="$(mktemp -d "$(dirname "$2")/.webui-stage.XXXXXX")"
	cp -R "$1/." "$sync_stage/"
	(cd "$sync_stage" && find . -type f | sort) >"$sync_stage.new"
	(cd "$2" && find . -type f ! -name .keep | sort) >"$sync_stage.old"
	while IFS= read -r sync_f; do
		if ! cmp -s "$sync_stage/$sync_f" "$2/$sync_f" 2>/dev/null; then
			mkdir -p "$2/$(dirname "$sync_f")"
			mv -f "$sync_stage/$sync_f" "$2/$sync_f"
		fi
	done <"$sync_stage.new"
	comm -13 "$sync_stage.new" "$sync_stage.old" | while IFS= read -r sync_f; do rm -f "$2/$sync_f"; done
	rm -rf "$sync_stage" "$sync_stage.new" "$sync_stage.old"
}

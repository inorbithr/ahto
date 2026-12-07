# shellcheck shell=sh
# sync_webui <built-app-dir> <embed-dir> : put the built web app into the directory
# src/webui embeds (scripts/build.sh, scripts/build-race-test.sh). Only the placeholder
# (.keep) stays when there is no build.
sync_webui() {
	find "$2" -mindepth 1 -maxdepth 1 ! -name .keep -exec rm -rf {} +
	if [ -f "$1/index.html" ]; then
		cp -R "$1/." "$2/"
	fi
}

#!/usr/bin/env bash
# deploy.sh sends this checkout to a server set up by demo-server.sh, builds ahto there and
# restarts it (atlas/studies/0007-demo-server.md). The host is an argument, never written
# in the repository.
#
#   scripts/deploy.sh root@<host>         source, build, restart ahto
#   UI=1 scripts/deploy.sh root@<host>    the built UI in ui/app/dist too
#   UI=1 UI_DIST=<dir> scripts/deploy.sh root@<host>   a UI built elsewhere (for example from
#                                         a clean export of the pushed commit)
set -euo pipefail

host=${1:?usage: scripts/deploy.sh <user@host>}
cd "$(dirname "$0")/.."
version="$(scripts/version.sh)"

rsync -az --delete \
	--exclude .git --exclude /dist --exclude /ahto --exclude /ui --exclude node_modules \
	./ "$host:/opt/ahto/src/"

if [[ ${UI:-} == 1 ]]; then
	ui=${UI_DIST:-ui/app/dist}
	[[ -f $ui/index.html ]] || { echo "no $ui/index.html; build the UI first" >&2; exit 1; }
	# Hashed chunks first and without --delete, so a tab still running the last build can
	# load its lazy chunks; then index.html and the rest. Chunks no build has sent for 7 days
	# are pruned (rsync -a gives every sent file the build's time).
	rsync -az "$ui/assets/" "$host:/opt/ahto/ui/assets/"
	rsync -az --delete --exclude /assets "$ui/" "$host:/opt/ahto/ui/"
	ssh "$host" "find /opt/ahto/ui/assets -type f -mtime +7 -delete"
fi

ssh "$host" "set -e
cd /opt/ahto/src
CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath -buildvcs=false \
	-ldflags '-s -w -X main.version=$version' -o /usr/local/bin/ahto-engine.new ./entrypoint/engine
CGO_ENABLED=0 go build -trimpath -buildvcs=false \
	-ldflags '-s -w -X main.version=$version' -o /usr/local/bin/ahto.new ./entrypoint
mv /usr/local/bin/ahto-engine.new /usr/local/bin/ahto-engine
mv /usr/local/bin/ahto.new /usr/local/bin/ahto
systemctl restart ahto
sleep 1
systemctl is-active ahto
/usr/local/bin/ahto --version"

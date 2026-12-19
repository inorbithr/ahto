#!/usr/bin/env bash
# deploy.sh sends this checkout to a server set up by demo-server.sh, builds ahto there and
# restarts it, then waits up to 300 s (270 s for the repository heads to load, behind a port that
# is already open and answers /readyz 503 until they are in, plus a margin) for the gateway to
# answer /readyz (scripts/wait-ready.sh) and fails when it does not (atlas/studies/0007-demo-server.md). The host is an argument,
# never written in the repository. The wait and the version line run as the unit's own user
# (User= of ahto, root when empty): `ahto config` loads the settings, and a public node with
# sign-in on needs the CA key that lives in that user's data dir. The script text is passed to
# bash -c, so the user needs no read access to /opt/ahto/src.
# The unit's Environment is read by scripts/unit-env.sh into an array (no word splitting).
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
AHTO_VERSION=$version scripts/build.sh
install -m 0755 dist/ahto /usr/local/bin/ahto.new
mv /usr/local/bin/ahto.new /usr/local/bin/ahto
rm -f /usr/local/bin/ahto-engine
systemctl restart ahto
svc=\$(systemctl show -p User --value ahto)
svc=\${svc:-root}
# The unit's own environment (AHTO_ENV selects the settings overlay the service reads), read
# into an array so a value with a space or a * is not split or globbed (scripts/unit-env.sh).
. scripts/unit-env.sh
unit_env ahto
runuser -u \$svc -- env \"\${unitenv[@]}\" AHTO=/usr/local/bin/ahto bash -c \"\$(cat scripts/wait-ready.sh)\" wait-ready.sh /etc/ahto/ahto.yaml
runuser -u \$svc -- env \"\${unitenv[@]}\" /usr/local/bin/ahto --version"

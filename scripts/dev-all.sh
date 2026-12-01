#!/usr/bin/env bash
# Start the gateway, wait until it answers /healthz, then start the UI against the same address.
# Flags are passed to `serve`, e.g. scripts/dev-all.sh --listen 127.0.0.1:9090.
set -euo pipefail
cd "$(dirname "$0")/.."

listen=127.0.0.1:8080
prev=""
for a in "$@"; do
  case "$a" in
    --listen=*) listen="${a#--listen=}" ;;
    *) [ "$prev" = "--listen" ] && listen="$a" ;;
  esac
  prev="$a"
done

bin="${TMPDIR:-/tmp}/ahto-dev-gateway"
echo "[dev] building the gateway"
# No DWARF: the link takes half as long, as with go run (atlas/studies/0019, backlog 0009).
go build -ldflags=-w -o "$bin" ./entrypoint

# A loopback gateway with identity off requires a write token in the Ahto-Write header on
# every write (atlas/studies/0036). Pin one for this dev session so the gateway and the
# clients agree, and print it to export in your MCP client's shell (.mcp.json reads
# $AHTO_WRITE_TOKEN). The UI dev server inherits it from here.
if [ -z "${AHTO_WRITE_TOKEN:-}" ]; then
  AHTO_WRITE_TOKEN="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
fi
export AHTO_WRITE_TOKEN
echo "[dev] write token: export AHTO_WRITE_TOKEN=$AHTO_WRITE_TOKEN"

gw="" ui=""
stop() {
  trap - EXIT INT TERM
  [ -n "$ui" ] && kill "$ui" 2>/dev/null || true
  [ -n "$gw" ] && kill "$gw" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap stop EXIT INT TERM

"$bin" --env development --log-level debug serve "$@" &
gw=$!

echo "[dev] waiting for http://$listen/healthz"
until curl -fsS "http://$listen/healthz" >/dev/null 2>&1; do
  kill -0 "$gw" 2>/dev/null || { echo "[dev] the gateway exited"; exit 1; }
  perl -e 'select(undef, undef, undef, 0.1)'
done

# vite itself, not `pnpm dev`: pnpm reports the TERM that stop() sends as
# "ELIFECYCLE Command failed with signal SIGTERM".
(cd ui/app && AHTO_API="http://$listen" exec node_modules/.bin/vite) &
ui=$!

while kill -0 "$gw" 2>/dev/null && kill -0 "$ui" 2>/dev/null; do
  perl -e 'select(undef, undef, undef, 0.5)'
done

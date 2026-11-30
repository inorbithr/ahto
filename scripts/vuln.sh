#!/usr/bin/env bash
# vuln.sh runs govulncheck and fails on every finding except the ones an ADR accepts.
# govulncheck has no ignore flag, so the accepted IDs are listed here with their ADR.
set -uo pipefail

# GO-2024-3218 (ADR 0016): kad-dht has no fixed version; ahto's DHT is private and gated.
accepted="GO-2024-3218"

out=$(govulncheck ./... 2>&1)
status=$?
printf '%s\n' "$out"
case $status in
  0) exit 0 ;;
  3) ;;
  *) exit "$status" ;;
esac

found=$(printf '%s\n' "$out" | sed -n 's/^Vulnerability #[0-9]*: \(GO-[0-9]*-[0-9]*\).*/\1/p' | sort -u)
if [ -z "$found" ]; then
  echo "vuln: govulncheck exited 3 but no advisory ID was found in its output" >&2
  exit 3
fi
bad=$(printf '%s\n' "$found" | grep -vxF -e "$accepted" || true)
if [ -n "$bad" ]; then
  echo "vuln: findings no ADR accepts: $bad" >&2
  exit 3
fi
echo "vuln: only accepted findings: $(printf '%s ' $found)"

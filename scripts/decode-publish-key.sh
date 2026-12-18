#!/usr/bin/env bash
# Write the publisher signing key file from the AHTO_PUBLISH_KEY secret, which holds the file
# as one line of base64 (the file is binary, which a secret cannot hold). The one decoder for
# the jobs of release.yml that sign: `bundle` (crawl bundles) and `sign` (the release statement).
#   PUBLISH_KEY=<base64> scripts/decode-publish-key.sh <out file>
# The file is made with mode 0600. A decode failure names the secret and never its value.
set -euo pipefail
out="${1:?usage: PUBLISH_KEY=<base64> decode-publish-key.sh <out file>}"
( umask 077; printf '%s' "${PUBLISH_KEY:-}" | base64 -d >"$out" ) 2>/dev/null ||
  { echo "::error::secret AHTO_PUBLISH_KEY is not valid base64 of the publisher key file: use one line of base64, no CRLF or spaces (docs/development.md)"; exit 1; }
chmod 600 "$out"

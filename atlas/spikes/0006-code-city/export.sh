#!/bin/sh
# Export the head tree of the golang/go lake with size, lines, language, churn, last change.
set -e
C=$(cd "$(dirname "$0")" && pwd)
LAKE=${LAKE:?set LAKE to a lake with golang/go}
AHTO=${AHTO:-ahto}
SQL=$(tr '\n' ' ' < "$C/files.sql")
"$AHTO" --log-level warn --lake "$LAKE" query export --format parquet --compression zstd --out "$C/files.parquet" "$SQL"

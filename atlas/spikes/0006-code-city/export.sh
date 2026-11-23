#!/bin/sh
# Export one query of the golang/go lake to Parquet: `sh export.sh [files|history]` runs
# <name>.sql and writes <name>.parquet next to it (files: the head tree; history: every
# first-parent change since 2008, for the time-lapse city).
set -e
C=$(cd "$(dirname "$0")" && pwd)
NAME=${1:-files}
LAKE=${LAKE:?set LAKE to a lake with golang/go}
AHTO=${AHTO:-ahto}
SQL=$(grep -v '^--' "$C/$NAME.sql" | tr '\n' ' ')
"$AHTO" --log-level warn --lake "$LAKE" query export --format parquet --compression zstd --out "$C/$NAME.parquet" "$SQL"

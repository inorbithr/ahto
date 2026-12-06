#!/bin/sh
# Rerun the code city feasibility check end to end (throwaway): v1 (the head tree) and
# v2 (the time-lapse city2.html). Needs LAKE; outputs land here and are git-ignored.
set -e
C=$(cd "$(dirname "$0")" && pwd)
cd "$C"
PORT=${PORT:-8765}
sh export.sh                                             # lake -> files.parquet (about 16 s)
sh export.sh history                                     # lake -> history.parquet (under 1 s)
(cd layout && go build -o ../citylayout .)
./citylayout -in files.parquet -out city.arrow           # layout + Arrow IPC stream
./citylayout -in files.parquet -out city.parquet         # same data as Parquet, for size
./citylayout -in files.parquet -out city4.arrow -times 4
./citylayout -in files.parquet -out city16.arrow -times 16
./citylayout -history -in history.parquet -out city2.arrow -events city2-events.arrow -meta city2-meta.json
(cd web && test -d node_modules || npm ci)
python3 -m http.server "$PORT" --bind 127.0.0.1 >/dev/null 2>&1 &
SRV=$!
trap 'kill $SRV' EXIT
sleep 1
(cd web && SHOTS=.. node bench.mjs "http://127.0.0.1:$PORT/" 5 | tee ../bench.jsonl)
(cd web && FILES=city16.arrow SHOTS=.. node bench.mjs "http://127.0.0.1:$PORT/" 2)
# v2: load, orbit, pick, the whole history played at 60 fps, four screenshots and two clips
(cd web && PAGE=city2.html STEPS=orbit,picks,throughput,play,shots,record SHOTS=.. RECORD=1920x1080,1080x1920 \
  node bench.mjs "http://127.0.0.1:$PORT/" 1 | tee ../bench2.jsonl)

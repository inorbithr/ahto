#!/bin/sh
# Rerun the code city feasibility check end to end (throwaway).
set -e
C=$(cd "$(dirname "$0")" && pwd)
cd "$C"
sh export.sh                                             # lake -> files.parquet (about 16 s)
(cd layout && go build -o ../citylayout .)
./citylayout -in files.parquet -out city.arrow           # layout + Arrow IPC stream
./citylayout -in files.parquet -out city.parquet         # same data as Parquet, for size
./citylayout -in files.parquet -out city4.arrow -times 4
./citylayout -in files.parquet -out city16.arrow -times 16
(cd web && test -d node_modules || npm i)
python3 -m http.server 8765 --bind 127.0.0.1 >/dev/null 2>&1 &
SRV=$!
trap 'kill $SRV' EXIT
sleep 1
(cd web && SHOTS=.. node bench.mjs http://127.0.0.1:8765/ 5 | tee ../bench.jsonl)
(cd web && FILES=city16.arrow SHOTS=.. node bench.mjs http://127.0.0.1:8765/ 2)

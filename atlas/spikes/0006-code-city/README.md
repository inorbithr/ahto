# Code city spike (RFC 0006, 2026-11-23)

Throwaway feasibility code behind the "Feasibility check: a code city of golang/go" section
of [RFC 0006](../../rfc/0006-views-from-the-lake-3d-and-diagrams.md). Kept so G1 and the UI
page can start from it; not part of the build (`layout/` is its own Go module).

- `files.sql`, `export.sh`: the head tree with size, lines, language, churn and last change,
  exported from a lake to Parquet. Set `LAKE` (and `AHTO` if `ahto` is not on `PATH`); the
  snapshot id in `files.sql` is the one of the measured lake.
- `layout/`: squarified treemap (directories as plates, files as boxes) to one Arrow IPC stream.
- `index.html`: three 0.187.0 scene, one instanced mesh read with apache-arrow 21.2.0.
- `web/bench.mjs`: headless Chrome benchmark (first frame, frame time, pick).
- `run.sh`: all of it end to end.

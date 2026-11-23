# Code city spike (RFC 0006, 2026-11-23)

Throwaway feasibility code behind the "Feasibility check: a code city of golang/go" section
of [RFC 0006](../../rfc/0006-views-from-the-lake-3d-and-diagrams.md). Kept so G1 and the UI
page can start from it; not part of the build (`layout/` is its own Go module).

- `files.sql`, `history.sql`, `export.sh`: queries exported from a lake to Parquet with
  `sh export.sh [files|history]`. Set `LAKE` (and `AHTO` if `ahto` is not on `PATH`); the
  repo id and snapshot id in the SQL are the ones of the measured lake.
- `layout/`: squarified treemap (directories as plates, files as boxes) to Arrow IPC. Head
  mode by default; `-history` for the time-lapse.
- `index.html` (v1): the head tree, one instanced mesh, three 0.187.0 and apache-arrow 21.2.0.
- `city2.html` (v2): the time-lapse city.
- `web/bench.mjs`: headless Chrome benchmark of both pages (`PAGE=city2.html` for v2).
- `run.sh`: all of it end to end. Outputs land next to it and are git-ignored.

## v2: golang/go as a city growing week by week, 2008 to 2026

### What was asked

A time-lapse of golang/go as a realistic city: every file a building that rises, grows,
moves and is demolished as the history plays, at 60 fps with about 18k buildings, viewable
in a browser and exportable to video (1920x1080 and vertical 1080x1920). Ground, roads,
sidewalks, street lights; windows lit by recency; materials by age with language as a tint;
parks for tests, libraries for docs, an industrial zone for vendored, generated and testdata
code; cranes, demolition dust, smoke and fire; day and night, sky, fog, shadows, bloom and
SSAO. Controls: play, pause, scrubber with year marks, speed, orbit and fly, a HUD, and
"find your building" by author. Extend this spike, do not fork it.

### What was built

1. **History export** (`history.sql`, `sh export.sh history`). Walks the first-parent chain
   from the head of the newest crawl run and emits one row per changed path per commit:
   commit order, week, author, lines, a fix flag (`fix|fixes|fixed|bug|regression` in the
   message), vendored, generated, test and docs flags, and the `from_path` of an exact move
   (same blob and file name, added and deleted in the same commit). Submodules are skipped.
2. **Stable union layout** (`citylayout -history`). Follows moves, so a file keeps its
   building through renames (the 2014 `src/pkg` to `src` move moves nothing), and a path
   that comes back after a delete gets its old building back. Every path that ever existed is
   laid out once, weighted by the most lines it ever had (floor 40 lines), with roads between
   directory plates. The lots never move, so the city never reshuffles while it plays.
   Outputs:
   - `city2.arrow`: one row per box (plates and buildings), with path, language, category, most lines, born and gone weeks, and x, y, z, w, d.
   - `city2-events.arrow`: one row per change, with box, week, lines, author and flags.
   - `city2-meta.json`: authors and weekly commit counts. It holds author names, so it stays out of the repo.
3. **The page** (`city2.html`). One instanced mesh holds every building that ever exists.
   A building outside its life span collapses in the vertex shader, so playing only writes
   the changed instances' lines and last-change week. Scrubbing back rebuilds from week 0.
   - Facades: procedural windows per floor. The share of lit windows follows how recently the building changed (`recent`, 12 weeks by default).
   - Materials: glass when new, then concrete, then brick or old concrete; language tints them.
   - Districts: parks with trees for tests, low libraries for docs, and a low wide industrial look for vendored, generated and testdata code.
   - Activity: cranes on the buildings that changed most in the newest week, demolition dust, smoke and fire on fix hot spots.
   - Environment: a sky shader with sun, stars, fog, PCF shadows, GTAO ambient occlusion, bloom and street lights whose pools show at night.
   - HUD: date, commits, lines, buildings, most active author of the week, a tooltip on hover, and "find your building", which beams up the author's most changed file and reports their buildings.
   - Controls: Play and pause, a scrubber with year marks, speed, time of day, a day and night cycle, Orbit or Fly, and Record 16:9 or 9:16.
4. **Recording**. `city.record()` plays the whole history in 32 s while the camera flies and
   two days pass. The HUD is drawn into the frames, and MediaRecorder writes the result.
   The page prefers MP4 (H.264) when the browser offers it; the bench asks for WebM VP9.
5. **Bench** (`web/bench.mjs`, extended, not copied). `PAGE=city2.html` adds the steps
   `play`, `shots` and `record`, plus the hooks `city.set`, `city.play`, `city.closeUp`,
   `city.record` and `city.chunk`.

Query parameters for the page: `week`, `tod` (0 to 1, noon is 0.5), `recent`, `ao`, `bloom`,
`shadows`, `pr` (pixel ratio), `fly=1`, `play=1`.

### Numbers (Apple M4 Pro, headless Chrome with ANGLE Metal, 1280x800, 2026-11-23)

Data:

| Item | Value |
| --- | --- |
| Lake | 69,002 commits, 65,084 of them on the first-parent chain |
| Weeks | 986, starting on 2008-01-07 |
| Boxes | 27,329 in the union layout (plates and buildings); 16,518 buildings standing at head |
| History export | 0.65 s |
| Layout | 0.57 s |

Output sizes:

| File | Raw | Gzip |
| --- | --- | --- |
| `city2.arrow` | 2,274,112 B | 528,098 B |
| `city2-events.arrow` | 3.3 MB | 961,894 B |
| `city2-meta.json` | 52 kB | 25,411 B |

Load:

| Stage | Time |
| --- | --- |
| Fetch | 58 ms |
| Arrow decode | 7 ms |
| Buffers | 26 ms |
| Meshes | 31 ms |
| First render | 102 ms |
| First frame | 224 ms with a warm GPU shader cache; 2.2 s on the first ever launch |

Frame time (every frame draws all 27k instances, more than the 18k target):

| Measure | Result |
| --- | --- |
| Orbit | 60 fps; p50 16.7 ms, p95 16.8 ms |
| Unthrottled | 4.7 ms per frame |
| Pick | p50 1.4 ms |
| Playing the whole history in 18 s | 1,081 frames at 60 fps; p95 16.7 ms, worst 16.8 ms |

Video: the two 32 s VP9 clips are about 29 MB and 28 MB, recorded at 60 fps.

v1 still runs unchanged with `node bench.mjs http://127.0.0.1:8765/ 1`: 18,391 boxes at
60 fps, first frame 79 ms.

### Decisions and findings

- **Building count.** The real number is 27k buildings over the whole history and 16.5k at
  head, not the 18k assumed. One mesh sized for the union is simpler than adding and
  removing instances, and it still holds 60 fps with 3.5 ms to spare.
- **Bug: three r187 caches compiled programs by the text of `onBeforeCompile`.** Every
  material patched by the same helper therefore shared one program. Buildings rendered
  with the plates' shader (invisible except for their shadows), and "ghost slabs" appeared.
  The fix is a `customProgramCacheKey` per patched material; anyone reusing `patch()` in
  the UI needs it too.
- **three r187 API changes.** `PCFSoftShadowMap` is gone, so the page uses `PCFShadowMap`.
  `mergeGeometries` needs inputs that are all indexed or all non-indexed.
- **Height is `1.6 * lines^0.45`, with footprints capped.** The largest generated files
  become towers on a plaza instead of stadiums. Docs are capped at 30.
- **Fixed cameras stop the fly-around.** `city.set` with a camera switches to orbit mode,
  and the fly-around keeps the camera above the tallest standing tower. An earlier clip
  flew through towers.
- **Serving.** The page loads three and apache-arrow from `web/node_modules` with an import
  map, the same way v1 does, not from a CDN. Serve the spike folder, or a copy holding the
  page, the three data files and `web/node_modules`.
- **Duplicates folded.** The Parquet reading in `layout/main.go` is one `scan` helper used
  by both modes. The bench is one script for both pages. Both layout modes share one
  treemap, `place` and `save`, and differ only in a `style`.

### Rough edges

- The day palette is pale under the bright sky; night is the better look.
- The close-up picks the crane nearest the middle and frames it from above. It works, but a
  hand-picked street-level view would be better.
- Weeks with thousands of changes (the 2014 move, big vendoring updates) jump at once.
- Scrubbing backwards rebuilds from week 0. That takes milliseconds now, but it would grow
  for bigger repos.
- MediaRecorder WebM has no duration in its header, so some players show the length as
  unknown. Remux with ffmpeg if a player needs it.

### How to rerun

```sh
LAKE=<lake with golang/go> sh run.sh   # export, layout, v1 and v2 benches, shots, clips
# or only v2, with a server already on the spike folder:
sh export.sh history
(cd layout && go build -o ../citylayout .)
./citylayout -history -in history.parquet -out city2.arrow -events city2-events.arrow -meta city2-meta.json
(cd web && PAGE=city2.html STEPS=orbit,picks,throughput,play,shots,record SHOTS=.. \
  RECORD=1920x1080,1080x1920 node bench.mjs http://127.0.0.1:8765/ 1)
```

Then open `http://127.0.0.1:8765/city2.html`. `MIME=video/mp4` makes the bench record MP4.

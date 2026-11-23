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
   - Environment: the city is a floating island in space (see "World: an island in orbit" below), with fog, PCF shadows, GTAO ambient occlusion, bloom and street lights whose pools show at night.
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

### Later rounds: flicker, preloader, brand, HUD, opening (2026-11-23)

- **Flicker.** `city.flicker()` counts three-frame luma spikes (over 24 levels) on fixed
  views, and the bench reports it per view (`STEPS=...,flicker`). The fixes: window grids,
  curbs and noise fade to their mean once they are under a pixel (`band`, `detail`,
  `vnoise`, `on` in the shader helpers); lit windows and fix glow ease over a third of a
  second instead of switching week to week; the near plane follows the camera, since a fixed
  near of 0.5 made the 0.12 high plates z-fight beyond about 1000 units.
- **Preloader.** The data download starts at once, in parallel with the three.js modules.
  The step list, clock and bar show the real stages and counts (`boot.stage`, `boot.count`);
  long loops yield every 10 ms so it keeps moving; `compileAsync` links every program before
  the first frame. The Io character's gags follow elapsed time and never hold the city back.
  Load errors retry three times, then say what failed.
- **Brand.** InOrbit tokens and the iO mark; amber is the only accent (highlight, find beam,
  bar, cranes), the city itself is not orange.
- **HUD.** Every panel minimizes, `H` hides them all (cinema, also used while recording),
  they fade after 4 s without input, every control is reachable by Tab, `?` shows the keys
  and `/` jumps to find. What a viewer collapses is kept in `localStorage`, a convenience only.
- **Opening.** The page opens at week 0 and plays on its own after a short wait; any input
  cancels the autoplay, reduced motion opens paused with Play marked, and the end shows
  "replay from 2008".
- **Bug fixed: rewinding left buildings standing.** Going back only reset buildings with
  events in the replayed range, so a scrub to 2008 still showed the whole city. `apply` now
  takes down everything not standing yet (checked by rewinding to week 0).

### World: an island in orbit (2026-11-23)

What was asked (owner): the gray ground looked unfinished; make it a developed world with
trees, parks, street furniture and colour, and replace the backdrop with space: stars, a sun
with a corona, a moon, a planet, the city a floating island. All of it procedural, seeded,
instanced, cheap, and checked by day and night.

What was built, all in `city2.html`:

- **Space backdrop.** One dome shader draws the galaxy band, nebulae, a ringed gas giant,
  the moon, and the sun with its corona (bright enough for the bloom to pick up). The sun is
  the key light and moves with the time of day (`setTod`); by day the stars dim, at night
  they are full. Stars are seeded points all round the dome, from blue-white to pale gold,
  with a slow twinkle, hidden behind the moon and the planet. No amber in the backdrop. The
  dome sits on the far plane and draws after every opaque object, so only uncovered pixels pay
  for it; with `uEnv = 1` the same shader is the scene the environment map is baked from.
- **The island.** One seeded polar mesh replaces the ground plane: a meadow under the city,
  hills, a lake and a river around it, a rocky rim, cliffs and a tapered rocky underside. The
  orbit camera may now go low enough to see under it.
- **Trees.** One static, seeded, instanced system for parks (7,647), street trees (2,238),
  lots (15,741) and the island forest (12,000). Nothing is written per week: the life-span
  shader (`LIFE`, with `aLife` and a second span `aHole`) shows, hides and grows each tree,
  a sapling when planted and full size about 12 years on, so 2008 has young trees and 2026
  mature ones.
- **Plots.** A file's lot is a meadow with trees while its block stands and the file is not
  built yet; when the file is deleted the lot becomes overgrown (trees grow back) or a bare
  plaza, picked by a seed (a big lot is always overgrown). The tooltip says which: "Park, not
  built yet", "Overgrown lot" or "Cleared lot, now a plaza", with the path and the dates. The
  open ground of a block is a lawn, a car park or a plaza.
- **Streets.** The street-light walk also places a tree halfway between two lamps and
  sometimes a bench or a parked car (1,183 pieces, static and alive with their block, sharing
  the lamp material). Lamps glow at night. Sidewalks and plates are warm, asphalt is warm gray,
  windows warm at night.
- **Shadows.** A hidden building casts no shadow (one shared depth material, `depthLife`).
  Trees use their own depth material that casts only near the camera; far trees fade to a
  flat dark green with an upward normal and stop receiving shadow, because a crown a few
  pixels wide cannot be resolved by the shadow map and sparkled while the camera moved.

Numbers, same machine and views (`world` scratch script, unthrottled ms per frame):

| Measure | Before (Sky, gray ground) | After island, before trees | After |
| --- | --- | --- | --- |
| Draw calls, day | 52 | 53 | 60 to 61 |
| Draw calls, night | 65 | 66 | 73 to 74 |
| Triangles | 13.9M | 14.1M | 19.1M |
| Instanced meshes | 14 | 14 | 17 |
| Instances | 157,116 | 157,116 | 188,278 |
| ms per frame | 15.3 to 19.7 | 8.7 to 9.3 | 11.9 to 13.2 |

Removing the Sky addon (and the per-frame work around it) paid for the whole world. The
bench after the world pass: first frame 408 to 431 ms (330 to 403 before), orbit 60 fps (p50
and p95 16.7 ms), pick p50 1.4 ms, unthrottled 12.0 ms per frame, the whole history played in
18 s at 59.9 fps (p95 16.7 ms). Precompile covers every program (46), including both depth
materials; only three's output shader links late, as before.

Flicker (`STEPS=flicker`, mean and p95 spike pixels per frame): orbit by day 2,445/2,527 px,
5.6% of the area (2,978 px, 6.48% before the world pass), orbit by night 1,864/1,923 px,
playing 10/53, playing at night 14/76, playing close 61/301, the day cycle 258/1,150, the
street view 0/1.

Folded rather than added:
- One static tree system replaces the per-week tree writes of the test parks.
- Lots live in the buildings mesh (a building with no height is its lot), so lots need no
  mesh, no picking code and no tooltip path of their own.
- One life-span shader (`LIFE`) for buildings, trees and furniture, and one depth material
  for their shadows.
- Benches and cars come from the street-light walk and share the lamp material.
- One dome shader for the backdrop and the environment map; the Sky addon is gone.
- The island replaces the ground plane, and `ISLE.height` is the one surface the forest uses.
- One set of seeded helpers (`rng`, `hash2`, `vn`, `fbm`); the per-building seed is seeded
  too, replacing `Math.random`, so the same city comes back on every load.
- `plateOf` is shared by trees, lots and the tooltip.
- `patch()` gained a `normal` hook rather than a second patch helper.

Bug fixed on the way: the island's triangles were wound inside out, so from above the
inside of the rocky cone showed.

### Rough edges

- Fix hot spots glow orange on roofs at night; that is the existing fix glow, not the brand
  accent, but it is the only warm accent left in the city.
- The recorder's caption band uses fixed dark colours (card, text, muted), so a clip looks
  the same in either colour scheme; only the amber and the fonts come from the CSS tokens.
- The HUD panels use a backdrop blur, as the newer HUD brief asked; an older brief said no
  blur.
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

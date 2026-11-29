# Code city spike (RFC 0006, 2026-11-23)

Throwaway feasibility code behind the "Feasibility check: a code city of golang/go" section
of [RFC 0006](../../rfc/0006-views-from-the-lake-3d-and-diagrams.md). Kept so G1 and the UI
page can start from it; not part of the build (`layout/` is its own Go module).

- `files.sql`, `history.sql`, `export.sh`: queries exported from a lake to Parquet with
  `sh export.sh [files|history]`. Set `LAKE`, and `AHTO` if `ahto` is not on `PATH`
  (`mise install` puts it in `~/.local/bin`). The
  repo id in both SQL files is the one of the measured lake; `history.sql` looks up the
  latest snapshot of that repo.
- `layout/`: squarified treemap (directories as plates, files as boxes) to Arrow IPC. Head
  mode by default; `-history` for the time-lapse.
- `index.html` (v1): the head tree, one instanced mesh, three.js 0.187.0 and apache-arrow 21.2.0.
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
  with a slow twinkle, hidden behind the moon and the planet (the art pass below removed the
  planet and made the moon small). No amber in the backdrop. The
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

### Art pass (2026-11-24)

What was asked (brief, then the owner on the first draft): space behind the island
at every hour, with stars, the galaxy band and a nebula, and day and night changing only the
sun and the light; an island fitted to the city with the city framed in the middle; richer
land (grass, forests, paths, a lake, a river, a waterfall with mist); layered rock with debris
and crystals; lighter, varied buildings with a tint per district and varied roofs; a warm key,
cool fill and rim light with a light grade; a 3/4 beauty view on load; and the same 60 fps,
bench and flicker numbers. The owner then asked to remove the giant planet ("nothing big may
replace it"), and to fix three things in the draft: the island was a flat green disc with the
city crammed in a corner, the buildings were dark and noisy, and the city sat bottom-left in
the frame.

What was built, all in `city2.html`:

- **Backdrop.** The planet and its rings are gone; the moon is small (angular radius 0.014).
  Space is blue-violet black at every hour with a slow swell, teal, violet and rose nebulae
  and one large violet nebula behind the default view. There is no sky colour any more: the
  island has no air, so day and night move only the sun, its violet halo and the light. The
  fog is thin and blue-violet. No amber anywhere in the backdrop.
- **The island, refitted.** The rim now follows the union of the padded district plates (a
  signed distance per angle, 720 bins), with a lake lobe and a forest lobe on opposite sides,
  so the city sits in the middle of the island instead of in a corner. Relief rings in the
  margin give hills and a shore. Grass mixes sage and olive fields, dry patches, damp
  hollows and dry hilltops. Footpaths run from the city's edge to the lake shore, into the
  forest and out to the rim. A far forest is painted on the ground as a canopy of crowns, from
  the same cover value (`ISLE.forestK`) the trees grow from, so it reads as treetops from afar.
- **Water.** The lake (a ragged disc) and the river are one mesh with shallows, deep water
  and foam; the surface mirrors the baked space environment and the sun glints on the ripples.
  The river ends in a waterfall over the rim: a wide curved sheet, glassy at the lip, white
  water lower down, breaking into round falling clumps and fine spray.
- **Rock.** Below the rim the cliff is layered: five rock colours (sandstone, ochre, rust,
  pale limestone, dark shale) in sharp, filtered layers with thin seams, fine laminations and
  an undercut lip per layer. The island shades its own underside, which is faintly lit from
  below so it reads against space. Loose rocks float around the
  underside in the same material, with a few crystals growing out of them. A thin cool glow
  hugs the island's outline from afar (a copy of the island grown by 45 and drawn from the
  inside).
- **Buildings.** Facades are lighter and vary by era: glass when new, then light concrete,
  limestone, stucco and a little muted brick, with lobbies, cornices and crown bands. Roofs
  vary by seed: gravel, membrane, green roof, standing-seam metal in the district tint, or
  solar, with a parapet edge. Far facades average their windows and stay dimmer, which took the
  noise out of the wide view. The plates and paving are lighter.
- **Districts.** Every top-level folder is a district, and a folder holding over a third of
  the files splits into its children, so the big one reads as several. Each district gets a
  muted OKLCH tint (L 0.74, C 0.04 to 0.09) from a 12-hue palette with no orange-led hue, so
  amber stays the only highlight. Walls take a little of the tint and roofs most of it, so the
  districts read from the wide view. This replaces the old tint by language.
- **Light.** A warm sun as the key (4 by day), a cool hemisphere fill kept low (0.16 + 0.42 by
  day) with a warm-dark bounce from the land, and a cool rim light opposite the sun with no
  shadow. Neutral tone mapping replaced ACES, which grayed and darkened the mids. A grade before
  the tone map lifts shadows cool, warms highlights, adds a little colour and a soft vignette,
  and blurs above and below the middle of the frame as the camera moves away (a tilt shift),
  so the wide view reads as a miniature and the street stays sharp.
- **Default view.** The page loads on a 3/4 beauty shot, camera at (-375, 650, 1615) looking at
  (500, -30, 500), at time of day 0.34: a morning sun from the camera's left, so the facades it
  sees are lit. The first draft loaded at 0.62, which was backlit.

The rim light and the flicker test. With the rim at 0.15 + 0.75 by day, the street flicker
view (time of day 0.6) went from 0 to 2,996 spike pixels per frame, 11% of the area. Turning
off AO or shadows, or changing the shadow bias, did not help; hiding the rim light took it to
0. By intensity: 0.23, 0.3 and 0.35 gave 0, 0.45 gave 2,147, 0.9 gave 2,996. At time of day
0.34 it was 0 even at full rim. The rim now runs 0.1 + 0.25 by day (at most 0.35), and the
street view is back to 0/1.

Numbers. The machine was busy with other work (load 3.6 for the before run, 4.6 for the after
run), so the frame times are noisier than usual.

| Measure | Before (world pass) | After |
| --- | --- | --- |
| First frame | 440 ms | 518 ms |
| Buffers | 87 ms | 182 ms |
| Orbit | 60 fps | 60 fps (p50 and p95 16.7 ms) |
| Pick p50 | 1.5 ms | 1.4 ms (p95 1.8) |
| Unthrottled | 12.3 ms per frame | 12.9 ms per frame |
| Whole history played | 59.9 fps | 57 to 59.9 fps (57 at load 4.6) |
| Draw calls, day | 60 to 61 | 66 to 67 |
| Draw calls, night | 73 to 74 | 79 to 80 |
| Triangles | 19.1M | 19.2M |
| Precompiled programs | 46 | 50 |

Flicker (mean and p95 spike pixels per frame):

| View | Before | After |
| --- | --- | --- |
| Orbit, day | 2,434/2,523 (5.6%) | 3,031/3,129 (7.8%) |
| Orbit, night | 1,863/1,943 | 1,312/1,366 (4.2%) |
| Playing | 10/54 | 24/125 |
| Playing at night | 15/75 | 8/28 |
| Playing close | 60/300 | 61/458 |
| Day cycle | 262/1,168 | 421/1,407 |
| Street | 0/1 | 0/1 |
| Curb (scratch view) | 12/20 | 50/73 (0.17%) |

Why orbit by day rose: comparing the spike masks of the two pages, most of the new pixels are
stars. The sky is now dark at every hour, and a star one pixel wide that moves with the camera
counts as a spike, which is motion, not flicker. The rest is the forest hillside. The plates,
lots and the near-city hot spots are the same as before, and the night orbit improved. Only
three's output shader still links late.

Folded rather than added:
- The district tint replaces the language tint (one `aDist` attribute, one `uDist` palette).
- `ISLE.forestK` is the one tree cover, shared by the forest and the canopy painted on the
  ground.
- One bump helper (`GLSL_BUMP`, three's surface-gradient bump with a height from the shader)
  for the land, the rock and the water.
- The floating rocks use the land material; the mist is a fourth kind in the existing smoke
  particle pool; the island's glow and the rocks reuse the underside's shape function (`under()`).
- The island's footprint is one signed distance to the union of the district plates.
- The planet code is removed, not hidden.

Bug fixed on the way: the island fit read the districts at depth 0, which is the root and not
a plate, so it fell back to a disc; it now uses the shallowest depth that has plates.

Shots (scratch only, not committed): before and after by day, by night, wide, the island, the
curb, and the default load view.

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
- At night the towers glow warm from a distance; the lit windows add up.
- The bench's wide view (time of day 0.6) is backlit; the load view uses 0.34 for that reason.
- The bench's street camera sits inside a building; the scratch curb view is the useful close
  view.
- The orbit flicker metric counts stars moving across a dark sky; it needs a sky mask to
  measure only the city.
- The lot speckle (`step(0.72, vnoise)`) aliases at distance (it was there before the pass).
- In early weeks (2008) the island is mostly an empty plate, since it is fitted to the final
  city.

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

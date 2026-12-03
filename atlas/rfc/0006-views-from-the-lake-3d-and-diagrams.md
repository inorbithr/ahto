---
kind: rfc
number: 6
title: Views from the lake, 3D maps and engineering diagrams
status: draft
date: 2026-11-23
public: false
summary: "One graph contract built by SQL over the lake feeds both 3D maps and engineering diagrams. Layout of big scenes runs on the server and is cached by commit; the browser fills instanced meshes straight from Arrow columns. Diagrams use the iohr.canvas format the macOS app already reads, with refs to code."
---

# Views from the lake: 3D maps and engineering diagrams

## Asked (owner, 2026-11-23)

After RFC 0005 (the code browser API): "just want to make sure that you understand the full
scope of the picture please go to inorbit macos app ... and deeply understand the 3D stuff
the explore. I will need something like this in the future too to be able easily build from
the datasets in duckdb/parquet like we have now. As well while you are there, we are going to
build engineering diagrams so we need somehow to plan about this so look into canvas too in
macos app please".

So: study Explore (3D) and Canvas in the InOrbit macOS app, then plan how ahto builds 3D
views and engineering diagrams from its lake. A plan, no code.

## What exists in the macOS app (read 2026-11-23, the macOS app's source as of 2026-11-10)

### Explore (3D)

- A 3D map of an account's decisions (PRDs, RFCs, ADRs, studies): spaces are trunk and
  branches, documents are leaves on tiered rings, six kinds of typed link, delivery (PRs,
  deploys) on faint rings below. Focus flies the camera (800 ms arc, `flight.ts`), a
  suggester and arrow-key tours walk it, and a document zooms into code levels: unit, file,
  symbol, callers and callees (`code-levels.ts`). A PR "Explain" view shows the diff, blast
  radius and walk order.
- Stack: three 0.186.1, @react-three/fiber 9.8.1, drei 10.7.9. Frames render on demand.
  Documents are one `InstancedMesh` plus an instanced glow shader; links are bezier line
  segments, one set per kind; labels are drei `Html` (DOM), so only a few may show.
- Layout is deterministic and on the main thread: sectors per space sized by count, arcs per
  tier, barycentre ordering (`layout.ts`); a generic 2D layered layout (`layered.ts`); a ring
  and callers/callees layout for code. The only speed test is 400 documents in under 200 ms.
- Data: a local DuckDB copy (`dec_*` tables) queried in Rust, returned as one JSON scene
  through a Tauri command; a network fallback reads documents one by one; a plain browser
  tab gets samples. Code data comes only from Tauri commands over a local index.
- Reusable as is (pure TypeScript): `layered.ts`, `flight.ts`, `layout-tween.ts`,
  `staged.ts` (first paint, throttled redraws, a pool), the ring layout, suggest and tour,
  and the store pattern. The most generic piece is `PrdModel` plus `prd-scene`: the Planner
  builds a `PrdModel` from plans with no new 3D code.
- Limits: no Web Worker anywhere; layout, instance matrices and links are rebuilt on every
  focus change; caps of 5 to 48 items per level; no level of detail or clustering; JSON only,
  no Arrow; vocabulary (kinds, tiers, palette) compiled in; tied to Tauri commands.
- Duplicates in that app: three 3D scenes and three node/edge models (Graph, PrdModel,
  CodeLayout, plus Explain's), two barycentre implementations, two `turn()` helpers, text
  helpers in both TypeScript and Rust.

### Canvas (diagrams)

- A board is one JSON document, schema `iohr.canvas` version 3: items (document, diagram,
  note, frame, shape, image, ask, option, pr, decision), links and comment threads, ids with
  prefixes (`itm_`, `lnk_`, `thr_`, `cnv_`), migrations on read. (The sample board `atlas/canvas/start.canvas.json` was removed on 2026-12-03.)
- The diagram item is a `DiagramModel`: direction TB or LR, nodes (18 kinds, detail, group,
  x/y/pinned, w/h, `ref` to a Decisions document, status, zone, `opens` a child level,
  `live`), edges (7 styles: flow, call, data, fail, learn, event, lease; optional bends),
  groups, levels L1 to L5 like C4, and stored walk-throughs.
- Engine: Excalidraw 0.18.1 (MIT) on canvas 2D, wrapped so only `src/canvas/engine/` imports
  it; a two-line patch keeps fonts offline and drops a link badge. Live cards are DOM inside
  embeddables. Thumbnails are hand-written SVG.
- Layout: dagre 3.1.1, several node orders tried for fewest crossings, right-angle edge
  routing between layers, groups packed, dragged nodes `pinned` until "Lay out again", edge
  labels slid to a free spot. No ELK.
- Generated diagrams: from Decisions diagram JSON, from a plan and from an ask, each with a
  "follow the source, keep a person's edits" signature (`plan-canvas.ts`,
  `decisions-canvas.ts`); AI edits arrive as a JSON block of operations (`add_node`,
  `add_edge`, ...) in `edits.ts`.
- Saved whole in a local DuckDB table with revisions; optimistic revision check, replay of
  unsaved edits on conflict; localStorage outside Tauri. No real-time co-editing.
- Reusable in a browser: `schema.ts`, `layout.ts`, `scene.ts` (model to engine, lossless
  round trip tested), `edits.ts`, `reflow.ts`, `levels.ts`, `anchors.ts`, the engine wrapper.
- Gaps for engineering diagrams: no ports (edges attach to the whole node); `ref` points
  only at a Decisions document, never at a repository, file, symbol or commit; no import or
  export (no SVG, PNG, Mermaid, D2); caps of 300 nodes in conversion and about 25 boxes per
  rendered diagram; no sequence or data-flow types.
- Duplicates in that app: two diagram models (canvas `DiagramModel` and the Decisions C4
  `DModel`) with two node-kind sets, and four layout engines (dagre, `layered.ts`, the 3D
  tree, `math/tree-layout.ts`).

### What this means for ahto

Explore and Canvas each solve the same problem more than once: several graph models, several
layout engines, all fed JSON through process calls. ahto starts with one graph contract and one
document format, and takes the ideas that are proven (instancing, render on demand, camera
flights, tweens, staged load, pinned layout, follow-the-source edits, AI edit operations).

## Decided

### 1. One graph contract for every view

A view is two named queries over the lake, keyed by repository and commit:

- `nodes`: `id`, `parent`, `kind`, `label`, `weight`, `time`, plus any numeric or text
  columns the view adds (lines, commits, authors, language, age).
- `edges`: `src`, `dst`, `kind`, `weight`.

Views live as SQL files in `src/query/views/` next to the files and history SQL that RFC
0005 chunk 1 moves into `src/query`, so the CLI, the API, the 3D map and the diagram
generator share them. `ahto query view <name>` runs one from the shell. Columns are
documented like tables (`ahto query schema`). Adding a view is adding a SQL file and its
column roles, no Go and no TypeScript.

First views, all from tables that exist or are next:

| View | Nodes | Edges | Needs |
|---|---|---|---|
| `tree` | directories and files at a commit, weight = lines, with commits, authors, last change, language, flags | parent | `tree_files` (next) |
| `cochange` | files | files changed in the same commit, weight = count (26 ms for one file, RFC 0005) | `changes` |
| `ownership` | authors and directories | commits per author per directory | `changes`, `commits` |
| `timeline` | commits, time and first parent | parent | `commits`, `commit_parents` |
| `refs` | branches and tags | commit ancestry between ref tips | `refs`, `commit_parents` |
| `imports`, `calls` | packages, symbols | import and call edges | Phase 3 |

### 2. Wire: Arrow for graphs, cached by commit

`GET /arrow/v1/<repo>/view/<name>/<commit>` returns the nodes then the edges as Arrow IPC
streams (RFC 0005 decision 4, same surface), with the immutable cache headers of RFC 0005
decision 1. A `GetView` rpc returns the same for small graphs as JSON and as an MCP tool.
Nothing here is JSON per node or a call per document.

### 3. 3D: layout on the server for big scenes, instancing in the browser

- **Layout once, on the server.** For a given (view, commit, layout) the positions never
  change, so `serve` computes them in Go and returns `x`, `y`, `z` columns with the nodes,
  cached like any immutable answer. A treemap or city of `tree` at golang/go's head (about
  15,000 paths) is a single pass. The browser does no layout work for the first frame.
- **Interactive re-layout** (filter, expand, focus) runs in a Web Worker on the same
  columns. The macOS app has no worker; this is the main speed difference.
- **Rendering**: one `InstancedMesh` per node kind, its matrix and colour buffers filled
  straight from Arrow `Float32Array` columns, edges as one `LineSegments` buffer per edge
  kind, render on demand. Labels as instanced text for the top N by weight and the focused
  neighbourhood, never one DOM element per node.
- **Level of detail**: directories collapse to one box with summed weight below a screen
  size, and expand as the camera nears. The `tree` view's `parent` column is all this needs.
- **Motion and tours**: camera flights, layout tweens and staged first paint, as in Explore.
- Libraries: three and @react-three/fiber (same as the macOS app), apache-arrow JS. Latest
  versions are checked when chunk G1 starts.

### 4. Diagrams: the `iohr.canvas` format, generated from the lake, editable by a person

- **Format**: `iohr.canvas` version 3, the format the macOS app reads and ahto's `atlas/`
  already uses, so a diagram made in ahto opens in the app. The diagram item's
  `DiagramModel` (kinds, edge styles, groups, levels, pinned positions) carries what
  engineering diagrams need, with two additions proposed to the format's owners:
  - `ref` to code: repository, commit, path and later symbol, next to today's Decisions ref.
  - Ports on nodes, so an edge can attach to an import, an interface or a method.
- **Generated from views**: a diagram generator in Go reads a view (decision 1), clusters
  it to a readable size (top-level directories as groups, the heaviest edges kept, the rest
  summed), and writes a `DiagramModel`. First diagrams: architecture by directory with
  co-change edges, ownership, the history of refs; after Phase 3, package imports and call
  paths with ports.
- **Follow the source, keep a person's edits**: as `plan-canvas.ts` does, each generated node
  carries a signature; regenerating at a newer commit updates what the person did not
  touch, keeps pinned positions, and marks what disappeared.
- **Layout in the browser** with ELK (elkjs, in a worker): layered with ports, orthogonal
  routing, nested groups, and large graphs, which dagre lacks. Pinned positions are kept.
- **Rendering**: read-only SVG first (fast, exportable, works in any page and in docs), with
  export to SVG, PNG and Mermaid text. Editing comes second; the editor is chosen then (see
  open questions).
- **Saved** as `*.canvas.json` files with a revision check, by default under the lake's
  `diagrams/` directory, or written into a folder the user picks, so a
  diagram can be committed and reviewed like code.
- **AI**: an agent changes a diagram through the same operations as `edits.ts` (`add_node`,
  `add_edge`, ...) exposed as MCP tools by the gateway, never by rewriting the file.

### 5. What is computed at crawl time and what on first view (owner, 2026-11-23)

The owner asked whether the crawler should build the canvas and 3D models in parallel into
heavily compressed Parquet, for DuckDB to query fast. Decided:

- **Facts at crawl time, as derived Parquet tables (zstd), added incrementally like the base
  tables.** Expensive, reused by many views, and never changing for a given commit or tree:
  `tree_files` (every path of a tree, stored once per tree id), lines added and removed per
  change (`change_stats`, needed to walk every change visually), co-change pairs, and in
  Phase 3 symbols and imports. A derive stage runs these in parallel after the base tables.
- **Pictures on first view, cached forever.** A view's nodes, edges and positions for one
  commit are computed when first asked and written to a cache keyed by (view, commit, layout
  version) as Arrow files under the lake, so they survive restarts. Not all at crawl time:
  69,002 commits times several views is mostly never looked at, and every change to the look
  would need a re-crawl. Branch and tag heads are warmed right after a crawl.
- **One layout for the whole history.** For the time slider a file must not jump between
  commits, so 3D positions are computed once per repository over every path that ever
  existed and stored as a derived table keyed by path. Each commit's view reads positions
  from it. This one is a crawl-time precompute.
- **Parquet on disk, Arrow on the wire and in memory.** Both are columnar: Parquet is
  compressed for storage, Arrow is laid out for direct use. DuckDB reads Parquet and emits
  Arrow; the browser maps Arrow columns to typed arrays and GPU buffers without parsing.

### Not adopted

- **One scene per kind of data** (the macOS app has three): one renderer, configured by the
  view's column roles.
- **Layout in the main thread on every focus change**: positions come from the server or a
  worker.
- **A new diagram format**: `iohr.canvas` already exists, is versioned and is read by the
  app.
- **Drawing big graphs as diagrams**: a diagram stays readable (tens of boxes); thousands of
  nodes belong in the 3D or 2D map of the same view.

## Plan (after RFC 0005 chunks 1 and 2)

1. **G1, views and the first 3D map.** `src/query/views/` with `tree`, `cochange`,
   `timeline`; `ahto query view`; the `/arrow` view route and `GetView`; server layout for
   `tree` (treemap city); the scene in the UI (ahto-ui session). Benchmark B9 on golang/go:
   `tree` at head, view answered under 300 ms cold and 0 requests on repeat, first frame
   under 1 s, orbit at 60 frames per second on an Apple M4 Pro.
   - **Todo (owner, 2026-11-23): the code city in the local UI.** The owner saw the
     feasibility screenshot of golang/go and wants the same city as a page of the local UI
     (`ui/app`, the ahto-ui session's). Starting point: the throwaway spike in
     `atlas/spikes/0006-code-city/` (`index.html`: three 0.187.0, one instanced mesh read from
     Arrow; `layout/`: the Go treemap that moves into `src/query/views/` in this chunk). Colour by
     language, height by lines, click a box to open the file; later height or colour by churn
     and age once the per-path churn table exists (RFC 0005 chunk 2).
   - **City v2, a living city (owner, 2026-11-23: "lets do it show it to me what you had in
     mind").** Static code cities exist already (Git City, ViewGit, CodeCity, GoCity,
     RepoVerse, searched 2026-11-23); a city that grows over the full history and looks like
     a real place was not found. v2 of the spike: one stable layout over every path that ever
     existed, a weekly time-lapse of golang/go from 2008 to 2026 driven by `changes`, roads
     from the gaps between directories, lit windows for recent change, material by age, parks
     for tests, an industrial zone for vendored and generated code, cranes on changing files,
     smoke on fix hotspots, day and night, "find your building" by author, and video export.
     The local `ahto city <url>` command and a possible hosted gallery come after the
     owner has seen it.
2. **G2, more views and motion.** `ownership`, `refs`; worker re-layout; level of detail;
   flights and tours.
3. **D1, generated diagrams, read-only.** Generator for architecture, ownership and refs;
   `DiagramModel` with code refs; ELK layout; SVG render; export; saved as `.canvas.json`.
4. **D2, editing.** Editor, follow-source updates, AI edit operations as MCP tools.
5. **After Phase 3.** `imports` and `calls` views, diagrams with ports, symbols in the 3D map.

Tests per chunk, grouped: a view equals the same answer from `git` (as in Phase 2); the
Arrow and JSON answers hold the same rows; a generated diagram is stable for the same commit;
regenerating at a newer commit keeps a pinned node and a person's edit.

## Open questions and risks

- **Copying code from the macOS app.** That repository is private and ahto is public.
  Default: ahto reimplements the ideas listed here and copies no files, unless the owner says
  those modules may be published.
- **Changing `iohr.canvas`.** Code refs and ports are additions to a format the macOS app
  owns; they are proposed there, not changed from ahto. Until then ahto writes them as
  optional fields the app ignores, which its migrations must allow (not checked yet).
- **The editor for D2.** Excalidraw (what the macOS app uses, free drawing, no ports) or a
  node editor with ports such as React Flow. Decided at D2 with the D1 renderer in hand.
- **Server layout in Go** needs a treemap and a layered layout written in Go; the treemap is
  small, the layered one may stay client-side (ELK) if Go has no good library.
- Sizes are estimates until B9 runs: about 15,000 paths at golang/go's head and 69,002
  commits (RFC 0005).

## Feasibility check: a code city of golang/go (2026-11-23)

Question: can a browser draw a 3D code city of golang/go at its head from Arrow data fast
enough with one `InstancedMesh`, as decisions 2 and 3 assume? Answer: yes, with a wide
margin, at the head (18,391 boxes) and at 4 and 16 times that.

### What was built (throwaway, in a scratchpad outside the repository)

- **Data**: the golang/go lake of the benchmarks (69,002 commits). One `ahto query export
  --format parquet --compression zstd` over `head_files(repo)` joined to `blobs` (size,
  lines), `file_versions` (language) and `changes` joined to `commits` (churn = first-parent
  commits that changed the path, last change time). 16,518 files at head, about 16 s, almost
  all of it the recursive `files_at` walk.
- **Server-side layout**: a small Go program (arrow-go v18.9.0, Go 1.27.4) reads that Parquet
  with `pqarrow`, builds the directory tree, lays out a squarified treemap (Bruls, Huizing
  and van Wijk) with directories as thin plates stacked by depth and each file as a box
  whose footprint is its size in bytes and whose height is `1 + 6 log2(1 + lines)`, and
  writes one Arrow IPC stream: path, kind, depth, language (dictionary), size, lines, churn,
  last change, and `x`, `y`, `z`, `w`, `d`, `h` as float32. 18,391 rows: 16,518 files and
  1,873 directory plates. Copies of the tree side by side give 4x and 16x files.
- **Page**: one static HTML page, three 0.187.0 and apache-arrow 21.2.0 installed with npm
  at exact versions and served by `python3 -m http.server` (no compression). It fetches the
  stream, takes the float32 columns as typed arrays with no copy, fills one
  `InstancedMesh` (a unit box, Lambert material) matrix buffer and colour buffer (hashed hue
  per language, or churn on a log ramp), uses OrbitControls and renders on demand. Hover
  raycasts the mesh and shows the path, lines and commits of the box.
- **Measurement**: headless Google Chrome 156 driven by puppeteer-core 25.18.1, a fresh
  profile per run (cold HTTP and shader caches), viewport 1280x800 at device pixel ratio 1
  unless noted, WebGL through ANGLE on Metal (the renderer string reports the Apple M4 Pro,
  so the real GPU, not SwiftShader). Machine: Apple M4 Pro, 48 GB, macOS 27.0.1.

### Data sizes and layout time

| | head | 4x | 16x |
|---|---|---|---|
| files / boxes (with directory plates) | 16,518 / 18,391 | 66,072 / 73,568 | 264,288 / 294,272 |
| Arrow IPC stream, uncompressed | 1,814,568 B | 7,693,016 B | 30,875,440 B |
| same, gzip -9 | 446,426 B | 1,736,726 B | 6,865,818 B |
| same, zstd -19 | 411,169 B | not measured | not measured |
| same data as Parquet (zstd, arrow-go defaults) | 606,741 B | | |
| input Parquet from `ahto query export` (no layout columns) | 223,800 B | | |
| layout in Go (treemap only) | 5.5 ms | 27 ms | 107 ms |
| read Parquet / write Arrow IPC in Go | 4 ms / 2 ms | 4 ms / 9 ms | 4 ms / 34 ms |

### Timings in the browser

Medians of 5 fresh-browser runs (16x: 2 runs). All times from navigation start or per
step, in milliseconds.

| | 18,391 boxes | 73,568 boxes | 294,272 boxes |
|---|---|---|---|
| fetch done (HTML, three, Arrow JS and the stream from localhost) | 43.6 | 55.4 | 102 |
| Arrow decoded | 2.0 | 2.0 | 2.0 |
| instance matrix and colour buffers filled | 3.5 | 6.2 | 12.5 |
| `computeBoundingSphere` and `computeBoundingBox` | 6.1 | 13.7 | 41.5 |
| WebGL context, scene, controls | 10.3 | 10.4 | 10.6 |
| first render, with shader compile and `gl.finish` | 6.5 | 7.8 | 12.2 |
| **navigation start to first frame with all boxes** | **72** | **95** | **181** |
| orbiting 5 s: frame interval p50 / p95 | 16.7 / 16.7 | 16.7 / 16.7 | 16.7 / 16.8 |
| orbiting 5 s: frames per second | 60 | 60 | 60 |
| frame cost without vsync, 1280x800 (300 renders then a pixel read) | 0.43 | 0.92 | 2.59 |
| same at device pixel ratio 2 (2560x1600, one run) | 0.91 | 1.33 | 3.39 |
| pick (raycast of the `InstancedMesh`) p50 / p95, 200 random points | 1.1 / 1.4 | 3.7 / 4.0 | 14.6 / 15.2 |

The orbit numbers are capped by the 60 Hz vsync of headless Chrome; the frame cost without
vsync shows the headroom. Once, on the first Chrome launch after the files were built, the
first render took 123 ms and the first frame 208 ms (the system's Metal shader cache was
cold); every later fresh-profile run took 6 to 8 ms for the first render.

### What it means for G1 and G2

- **Server-side layout plus one `InstancedMesh` is enough** for the `tree` view at
  golang/go's head. B9's targets (first frame under 1 s, orbit at 60 frames per second on an
  Apple M4 Pro) are met by a factor of about 14 on the first frame, and a frame costs under
  0.5 ms of a 16.7 ms budget.
- **Layout is cheap**: 5.5 ms in Go for 16,518 files. Caching it by (view, commit, layout
  version) is for stable positions across commits (decision 5), not for speed. The cost of
  the view is the SQL: `files_at` takes about 16 s cold without `tree_files`, which G1
  needs from RFC 0005 to answer under 300 ms.
- **Arrow to GPU works as decided**: float32 columns map to typed arrays with no parse
  (decode about 2 ms at any size); the only per-box JavaScript loop is the 16-float matrix
  fill. Writing the matrix columns on the server, or a vertex shader that reads
  `x, y, z, w, d, h` as instanced attributes, would remove even that.
- **No level of detail is needed for frame rate** at 15,000 or 60,000 boxes, nor at
  300,000, on this machine. All paths that ever existed in golang/go number 33,525
  (distinct paths in `changes`), so the 4x case covers the history layout of decision 5
  twice over. LOD in G2 stays, but as a readability feature (labels, clutter, far
  districts), and for weaker GPUs that were not tested.
- **Two things to do differently in G1**:
  - Picking: three's `InstancedMesh.raycast` tests every instance. Fine to about 75,000
    boxes (4 ms), 15 ms at 300,000, too slow for hover there. The treemap is flat in x and
    z, so a 2D grid over the layout columns (or GPU id picking) makes a pick constant time.
  - Bounds: `computeBoundingSphere` and `computeBoundingBox` loop over every instance (41 ms
    at 300,000). The server knows the city's bounds and sends them with the view.
- **Wire**: the Arrow stream is 3 times the Parquet of the same data uncompressed, and
  smaller than it with gzip (446 KB). The `/arrow` surface of RFC 0005 must send
  `Content-Encoding` gzip or zstd; 1.8 MB raw per view is too much over a network.

### What was not tested

Weaker or integrated GPUs, other systems, Safari and Firefox, a phone; a headed browser on
a 120 Hz display; a real network with compression; labels, edge `LineSegments`, the Web
Worker re-layout, tweens and camera flights; @react-three/fiber (plain three was used);
WebGPU; memory use; hover at real pointer rates; layout stability between commits; a
repository with hundreds of thousands of real files (16x is copies of golang/go).

### What ahto lacked for this (input to RFC 0005 chunk 2)

- `ahto query export` writes Parquet, CSV and JSON, not Arrow IPC, so a separate arrow-go
  program converted the Parquet. A `--format arrow` (IPC stream through
  `arrow.WriteIPC`) would have removed that step.
- `src/query`'s `Engine` has no `QueryArrow`; the DuckDB adapter has one only with
  `-tags=duckdb_arrow`, and `scripts/build.sh` builds without that tag, so the released
  binary cannot produce Arrow at all. RFC 0005 chunk 2 already plans the tag in the default
  build; the engine needs the method too.
- `files_at` returns the tree entry kind (`file`, `exec`), not Git's `blob`; a filter on
  `blob` returns 0 rows with no error. `ahto query schema` documents tables, not the
  columns of macros.
- No derived per-path churn or last change: computed here from `changes` and `commits` in
  the same query, cheap next to `files_at`. A `tree` view (decision 1) carries them.
- No treemap in Go yet (expected in G1); the throwaway one is about 100 lines.

### City v2 measured (2026-11-23)

The time-lapse city is in [`atlas/spikes/0006-code-city/`](../spikes/0006-code-city/README.md)
(`history.sql`, `layout -history`, `city2.html`); the README has the full numbers and how to
rerun it. In short, on the same Apple M4 Pro:

- **Size:** 27,329 boxes ever exist (16,518 buildings at head, not the 18k assumed). The
  layout and events streams are 2.3 MB and 3.3 MB raw, 0.53 MB and 0.96 MB gzipped. The
  history export takes 0.65 s and the layout 0.57 s.
- **Speed:** every frame draws all of the boxes in one instanced mesh, and the whole history
  plays at 60 fps (p95 16.7 ms, 4.7 ms per frame unthrottled). The first frame comes after
  0.22 s with warm shader caches.
- **Video:** in-browser MediaRecorder writes 32 s clips at 1920x1080 and 1080x1920.
- **Pitfall for G1:** three r187 caches programs by the text of `onBeforeCompile`, so each
  patched material needs its own `customProgramCacheKey`.

### City v2 world pass (2026-11-23)

The owner found the gray ground unfinished and asked for a developed world in space. The
spike README ("World: an island in orbit") has the details and numbers. What matters for G1:

- **A whole world costs little when it is static.** Trees, lots, benches and cars are seeded
  once and shown, hidden and grown by the same life-span shader as the buildings, so playing
  the history uploads nothing for them. 31k more instances (188k in all) and 8 more draw
  calls (60 by day, 73 at night) cost about 3 ms per frame; removing three's Sky addon for one
  dome shader (stars, nebula, planet, moon, sun and corona) had saved more than that, so the
  frame is still faster than before the pass (12 ms against 15 to 19 ms unthrottled).
- **Small things in the distance flicker unless they fade.** A tree crown a few pixels wide
  sparkles in the shadow map, so far trees stop casting and receiving shadow and fade to a
  flat colour. The spike measures this (`city.flicker`); the day orbit went from 6.5% to 5.6%
  of the frame area.
- **Every program, including depth materials, belongs in the precompile**, or the first
  frame that shows a new kind of object stalls.

### City v2 art pass (2026-11-24)

An art pass on the world, then the owner's notes on its first draft: remove the giant planet,
fit the island to the city instead of a flat disc with the city in a corner, lighten the dark,
noisy buildings, and centre the city in the load view. The spike README ("Art pass") has the
details and numbers. What matters for G1:

- **A tint per folder makes the structure readable from afar.** Each top-level folder (a big
  one split into its children) gets a muted OKLCH tint on its roofs and a little on its walls.
  From the wide view the districts read at once, which the old tint by language did not do.
  The palette leaves out orange-led hues so amber stays the one highlight.
- **The backdrop should frame, not compete.** A large planet drew the eye away from the city;
  space alone (stars, the galaxy band, a nebula, a small moon) does the job, with day and night
  changing only the sun and the light.
- **Fit the ground to the data.** The island now follows the union of the district plates,
  so the city sits in its middle whatever the repo's shape, and the load view frames it.
- **Lighting changes the measured flicker.** A strong rim light opposite the sun lit the shaded
  side of facades enough to shimmer in the close street test (0 to 2,996 spike pixels per
  frame); AO, shadows and bias were not the cause. Capping the rim at 0.35 brought it back to
  0. Any light change needs the flicker run, not only a screenshot.
- **The flicker metric needs a sky mask.** With space behind the city at every hour, a star
  one pixel wide moving with the camera counts as a spike, so the day orbit number rose (5.6%
  to 7.8% of the area) while the city itself flickered no more. The night orbit improved.
- **Costs stayed flat.** 66 draw calls by day, 79 at night, 19.2M triangles, 60 fps orbit,
  about 13 ms per frame unthrottled on a busy machine; the precompile now covers 50 programs.

### Code planet: the city as a globe (2026-11-24)

Asked (owner, 2026-11-24): what if the city were a globe you can turn and look into, shown as a
design preview; then, on seeing the first draft without it: the build time-lapse must be there,
so you watch the world get built week by week.

Built: `atlas/spikes/0006-code-city/globe.html`, one self-contained three.js r128 page with
sample data (eight folder names from the public golang/example repository, file counts and a
made-up three-year history from 2 January 2023). It is not wired to `ahto` yet.

- **The world:** a noise-shaped planet with seas, forests, hills and snow caps, clouds, an
  atmosphere, a sun and stars. Each top-level folder is a round district of city blocks with
  streets and parks; each building is a file. City lights come on on the night side.
- **The time-lapse:** play and pause (Space), a week scrubber with the date and year ticks,
  speed from one month to one year per second, files and districts built so far, the newest
  district, and a button that hides the bar. A district is founded on its week and grows from
  its core outward: forest clears, the ground turns to plaza, buildings rise over four weeks
  with a warm glow and cranes on the tallest, then parks are planted and lights come on.
  Labels and the legend follow the week.
- **How:** one uniform (the week) drives every shader; each building, tree, light and ground
  vertex carries its birth week (and a tree its clearing week) as an attribute. Scrubbing in
  either direction costs nothing on the CPU, which is how city2 does it too. Only the cranes
  are placed on the CPU, once per week, from blocks sorted by birth.
- **Framing:** the drawing buffer follows the canvas size each frame (`setSize(w, h, false)`),
  so the planet stays centred when the frame around the page changes size. The first draft
  set pixel sizes once and sat off-centre in the artifact frame.
- **Proof:** headless Chrome shots at 1440x900 and 390x844, weeks 3, 40, 90 and 155, landed on
  a district at week 12 (cranes up) and at night; no page errors.

Decided (owner, 2026-11-24): dropped. "I don't like this 3D stuff the globe ... city2.html what
we have here is much better so scratch this idea". `globe.html` is removed from the spike (it
stays in history at commit 02b9283); G1 keeps the flat floating island of city2.

### City v2 underside pass (2026-11-24)

Asked (owner, 2026-11-24, with a screenshot of the island from the side): the water looks bad,
and the rock layers are almost there but need to be sharper.

Found, from headless shots of the side, the waterfall, the rock and from below, by day and
night (scratch script `under.mjs`, not in the repository):

- The layers were two colours (warm and a grey that went navy under the blue sky light), the
  colour stepped where `floor()` changed, so edges were soft and jagged at once, and the noise
  came from the xz plane, which smears into vertical streaks on a cliff.
- The underside mesh had 34 rings, so the light showed facets.
- The waterfall hung as long parallel streaks ("combed hair"), teal like a pipe at the top,
  and ended in one big glowing mist blob.
- The thin glow shell around the island ran down the underside and read as water on the cone.
- After the first fixes: dashes along every seam and pale blotches on the cliff. The dashes
  came from a ledge bump sharper than a pixel, which the derivative-based bump samples once per
  2x2 block. The blotches came from the island mesh receiving shadows but not casting them,
  so the sun lit the cliff under the rim, dappled by the shadows of trees and buildings.

Built, all in `city2.html`:

- **Rock.** 110 rings under the rim. `rockLayer(L)` picks one of five rock colours per layer
  (sandstone, ochre, rust, pale limestone, warm dark shale) with its own brightness. The
  colour is box-filtered across the pixel, so a layer edge is one pixel wide at any distance.
  Thin dark seams and fine laminations use the same filtered `band()`. The noise is taken in
  the wall's own plane (from the smooth object normal). Each layer has an undercut lip as a
  bump, which fades out once a layer is only a few pixels tall.
- **Shadow.** The island casts its own shadow, so the cliff under the rim is in shade and only
  the faint light from below (`fEmit`) and the sky fill light it. The top surface showed no
  self-shadow artefacts in the day shot.
- **Waterfall.** A wider, curved sheet (60 by 16 segments, 24 widening to 84 half-width).
  It is glassy for the first metres with a highlight on the lip, then white water. Strands run
  at three scales with a slow wobble and ragged edges, and lower down they give way to round
  falling clumps that move faster than the sheet. The mist is fine spray along the lower
  curtain and at the lip, not one cloud at the foot.
- **Glow.** The glow shell fades out below the rim, so it rims the island from afar and no
  longer reads as water on the underside.

Proof: shot sets b to e at 1600x900 (side, waterfall, rock and below, day and night) and a top
view by day; no page errors (one missing favicon request). The lake surface was not changed in
this pass.

Not fixed: a few faint dashes remain along the far seams near the rim.

### City on torvalds/linux is slow (2026-11-25)

Asked (owner, 2026-11-25): the City lens of torvalds/linux at HEAD is "extremely slow".

Found, with the demo at HEAD 4dce97c6 (97,393 files):

- Data is not the bottleneck. `StreamFileStats` answers in 1.6 to 1.9 s on the server and in
  2.15 s through `https://demo.ahto.dev/api/v1` (2.7 MB with zstd, 23.7 MB raw). The lens reads
  the newest 400 commits with `StreamHistory` (paths on) and cancels it at 400. The cancel
  frame reaches the server, and the first 500 commits take 0.5 s. A full walk without a stop
  takes 75 s and 74 MB, so the stop matters.
- The layout costs 2 s in the browser. `layoutCity` (ui/app/src/views/city.tsx) groups files by
  folder with `by.set(key, [...(by.get(key) ?? []), f])`. That copies the folder's array once
  per file, which is quadratic: drivers/ alone has tens of thousands of files. In Node 24 on
  the real file list this step takes 2,044 ms, and `push` takes 4 ms. It runs again whenever
  the height or a Show toggle changes, because `city` is memoised on `shown` and the height.
- Not measured, but likely to cost more (the Chrome extension was not connected, so there is no
  browser profile):
  - Every hover and every pointer move during a drag re-renders all 1,200 buildings (up to
    3,600 polygons with their point strings) and re-sorts `order`.
  - Decoding 97k file rows with protobuf `fromJson` also takes time.

Decided: these are client fixes and belong to the ahto-ui session, which owns `ui/`, so they
were handed over on 2026-11-25. The fixes:

- group with `push`;
- memoise `order` and the building polygons on `city`, `turn` and `flat`, so a hover only
  restyles one building;
- move the hover to a pointer handler on the svg instead of one per building.

No change to the Go side: the file list arrives in about 2 s for the largest repository we
host. A folder-level aggregate from the server stays an option if the 2 s ever matters.


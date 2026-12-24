---
kind: study
number: 26
title: The canvas shows functions and their calls in every parsed language
status: done
date: 2026-11-29
public: false
summary: "The canvas drew only folders and file links outside Go; it now opens a file to its functions and draws the calls between them in C, Rust, TypeScript, JavaScript and Python too, with a 320 px helper card."
---

## The question

The owner, 2026-11-29, looking at the canvas on a C repository:

> this box is too big. And one thing the only thing I see is the folders and how they are
> connected. WHERE the fuck are functions and their connectivity on this canvas? What the heck fix that

and then: "AND RUST AND ALL FUCKING languages".

So: why did the canvas show folders but no functions or call edges, and what does it take
to show them for every language ahto parses, not just Go?

## What we believed

That the parser gave us no symbols outside Go. That was wrong: the lake has symbols and
call rows for every parsed language. The canvas threw them away.

## Method

Read `ui/app/src/code-graph.ts` and `ui/app/src/views/canvas.tsx` against the lake schema
(`source_get_schema`), then queried the lake for symbols and calls per language.

What we found:

- **Edges.** On main (07e58e2), the edge queries resolved calls only by Go's rules. They
  matched three cases:
  - a call within the same file;
  - a bare name defined in the same folder, which in Go is the package;
  - an import path under the Go module.

  Outside Go, nothing else matched: a call across folders, a C call into another file's
  function, `Type::method`, `module.name`, a Rust `use`. Those calls resolved to nothing,
  so the board kept the file and folder links and drew almost no function edges.
- **The helper card** was 340 px wide. It had a two-line title, the path on its own line
  and looser padding. It offered "Dig in" for every file, including LICENSE and others
  that have no symbols. It now says "Functions", with the count, and only on code files.
- **A C `typedef struct x {…} x;`** gives two symbols with the same qualified name
  (struct and type). Both became nodes with one id, which React reported as a duplicate key.

## Result

What was built (UI only; `ui/app/src/code-graph.ts`, `ui/app/src/views/canvas.tsx`,
`ui/app/test/code-graph.test.ts`):

- **Calls resolve by name within a language family** (`uniqueOf`, `byName`). The families
  are C with its headers, JS with TS, and Python. Every other language, Rust among them, is
  its own family by file extension. A call names a definition when that definition is the
  only exported one with that family, container and name. A header, `.d.ts` or `.pyi`
  that only declares the name does not count as a second definition. The call must also
  fit the way it was written:
  - a bare name the file imports, which must come from the file or folder the import
    names;
  - `Type.method` or `Type::method`;
  - `module.name` through an import;
  - Rust's `module::name`.

  A name defined twice gives no edge, so no edge is a guess.
- **Callers and callees in the side panel** use the same rule outside Go.
- **Which files are code** comes from one list (`CODE_EXT`, `isCode`). Only code files
  offer "Functions". A plain file's card says what it is and where it sits, for example
  "LICENSE file · the root folder". A code file the parser skipped says "not parsed"
  (`data-noparse`).
- **Opening a file** adds its functions and types, exported first, at most 24
  (`pickSymbols`). A name that appears twice gives one node, the first.
- **The helper card** is 320 px wide. A function's card is 320 × 155 px, for example
  "isinf function · exported · cJSON.c:74".

The tests ran on 2026-11-29:

- **Unit tests.** `pnpm typecheck` passed on the working tree, and 336/336 tests passed
  with `node --test test/*.test.ts`. A clean `git archive` of origin/main at 07e58e2
  (`#64`), with only these three files added, also passed tsc and 323/323 tests. The new
  test covers the `typedef struct` case.
- **Headless Chrome against real gateways.** Playwright 1.49.1 in Docker; the script
  opens each file from its helper card and counts symbol nodes and the edges between them.

| Repository (language) | Gateway | Function nodes | Call edges | Example edge |
|---|---|---|---|---|
| cJSON (C) | private | 48 | 24 | `get_item_from_pointer` → `decode_array_index_from_pointer` |
| cJSON (C) | public | 48 | 24 | same |
| ky (TypeScript) | private | 26 | 22 | `Ky.constructor` → `validateTimeoutOption` |
| itsdangerous (Python) | private | 47 | 41 | `Serializer.loads_unsafe` → `Serializer._loads_unsafe_impl` |
| rsdemo (Rust) | private | 7 | 6 | `main` → `net/client.rs#send` |

On every run there were 0 console errors, 0 email addresses on the page and no 4xx
responses, and the helper card was 320 px wide. On the Rust run, `mod.rs` has no
symbols and offers no "Functions" button.

## What it means

- The canvas is now a function graph in every language the lake parses, not a folder map.
- **Name resolution is a heuristic.** It is right for one definition per name in a
  family, so it draws nothing when a name is ambiguous. Exact edges need
  the parser to write the callee's file, as it already does for Go. That is gateway work
  (`src/parse`), sent to the ahto session.
- **`CODE_EXT` copies the extension list in `src/parse/languages.go`.** That is a duplicate.
  The fix is for `GetInfo` to serve the parsed languages so that the UI reads them. The
  request went to the ahto session; until it ships, a language added to the parser must
  be added to `CODE_EXT` too.

## 2026-11-29: no functions for torvalds/linux on the demo

### What was asked

The owner, on `https://demo.ahto.dev/#/code/github.com%2Ftorvalds%2Flinux/canvas/HEAD`:

> when I am here for example I do not see functions in submenu... Please fix this as
> background agent, should be quick fix

### What was found

All read from the public demo's API on 2026-11-29, between 19:30Z and 20:15Z:

- **C was never missing from the UI's list.** `c` and `h` were already in `CODE_EXT`, so
  linux's `.c` files did count as code. The card said "not parsed" because the lake had
  nothing for them.
- **The demo lake had no C parse for linux at HEAD.** HEAD was `4f069ab1ec24`. Source:
  `POST /api/v1/source/query` over `tree_files` and `parse_status`.
  - `.c`: 37,788 files, 0 parsed.
  - `.h`: 27,279 files, 28 parsed.
  - `.rs`: 0 parsed.
- **The parse status rows were Go only**, written by parser `go/parser go1.27.4 v1`.
- **The running build could parse C, but had not reached linux yet.**
  - `GET /api/v1/base/info` showed build `v0.1.1-12-ge4e6bf1`, started at 19:23:33Z. Its
    `parsed_languages` listed 17 languages, C (`.c`, `.h`) and Rust among them.
  - Linux was last crawled at 08:38:51Z, under the older build `v0.1.1-3-g455207c`.
  - `GET /api/v1/source/sync-jobs` showed linux's reparse queued since 19:23:33Z, behind
    rust-lang/rust's parse at 504,061 of 4,703,240. That step's detail read "Go files",
    although it was parsing Rust.
- **The UI's fault was the wording.** The card, the Inspector and the board banner all said
  "Not parsed on this server". That was wrong while the server lists C as a parsed
  language: the parse was waiting, not missing.

### What was decided

- No workaround in the UI for the missing parse. The parse belongs to the gateway, so the
  queued linux reparse, and the rust step's "Go files" detail, went to the ahto session.
- The UI now reads GetInfo's `parsed_languages`. This folds in the `CODE_EXT` duplicate
  named under "What it means" above:
  - `isCode` follows the gateway's own list.
  - `CODE_EXT` remains only as the fallback for a gateway too old to send that list.
- The card, Inspector and banner text comes from one function, `noParseText`. When the
  file's language is in the server's list, the text says the parse has not reached the
  file yet.

### What was built

UI only. Files:

- `ui/app/src/code-graph.ts`: `ParsedLanguage`, `isCode(path, langs?)` and `noParseText`.
- `ui/app/src/api.ts`: `Info.parsed_languages`.
- `ui/app/src/views/canvas.tsx`: the board loads `getInfo` once and keeps the languages in
  its cache. The card, Inspector and banner use `noParseText`.
- `ui/app/test/code-graph.test.ts`: the new tests.

The new text:

- card: "This server parses C but has not parsed this file yet. Its functions show once it
  does."
- board: "This server parses C but has not parsed these files yet. Functions and calls show
  once it does."

How it was tested:

- **Unit tests.** Against origin/main's `code-graph.ts`, the new tests fail: `noParseText`
  is not exported. After the change, all 338 tests pass and `tsc --noEmit` is clean.
- **Headless Chromium, demo data.** Playwright 1.49.1 in Docker, against vite with the
  demo's API, on linux `kernel/fork.c` and `init/main.c`.
  - Light at 1440 px, dark at 1440 px and light at 390 px all show the new card, Inspector
    and banner text.
  - Each run had 0 console errors and 0 email addresses on the page, with no horizontal
    scroll.
- **Headless Chromium, local lake with C parsed.** golang/go on an older local gateway that
  does not send `parsed_languages`, so the fallback list is used. The cards for
  `src/runtime/cgo/gcc_libinit_unix.c` and `src/crypto/internal/boring/goboringcrypto.h`
  offer "Functions" as before.

Still open:

- `C_EXT` in `code-graph.ts` keeps `.m` and `.mm`, which no parser lists.
- `CODE_EXT` keeps `.nr`, which the demo's list leaves out. The demo build has no Noir
  parser (ADR 0006).

## 2026-12-22: no edges on the demo, because the read timed out

Diagram: art-e885416fc3cbccc1c467 (artifacts/diagrams/canvas-edges-one-read-of-the-lake-per-table.json)

### What was asked

The public demo's canvas showed folders and functions of this repository, but no edges. Name
the query that times out, give its time on the demo's data before and after, and make the
error box readable at normal and phone width. A longer timeout alone is not a fix.

### What was found

All read from the public demo's query API on 2026-12-22, on this repository at `28935e52fccf`.

- The query is `edgesSql` in `ui/app/src/code-graph.ts`. The gateway stopped it at its
  ten-second limit and answered 504 after about 10.3 s, so no edge was drawn.
- The demo's lake holds 474 million rows in `symbols` and 1.4 billion in `calls`. The query
  read `symbols` four times: a plain `WITH` is inlined at each use.
- Calls outside Go are matched by name. That part ran in the same query, so a slow match by
  name also hid the exact edges.
- `callersSql` and `calleesSql`, the reads for one opened function, had the same shape.
- The error box shared a row with the board's buttons, which squeezed it to a narrow column.

| Read | Before | After | Same rows |
|---|---|---|---|
| edges, four boards | 504 at about 10.3 s | 2.3 to 4.4 s | yes, against the old query run in parts |
| edges by name | 8.26 s | 6.22 s | yes |

Correction, same day: the live page did not hold these times. See "the read still timed out on the live page" below.

For one function, eight reads were tried. Four could be compared with the old query and all
four gave the same rows. For three functions the old read of callers through imports times out
even alone, so there was nothing to compare with: the five callers of `DisplayName` and the
three of `edgesSql` match `git grep`; the callers of `NewServer` and the callees of
`edgesSql` were not checked against a second source.

### What was decided

- Read each of the two large tables once, and only for the few files the board shows: the
  files are picked first, in a `MATERIALIZED` step, and the tables are joined to them.
- Ask for the calls by name in a second query, `namedEdgesSql`, and only when the board has
  files outside Go. The exact edges no longer wait for it, and it can fail alone.
- The gateway's limit stays at ten seconds.

### What was built

UI only: `ui/app/src/code-graph.ts`, `ui/app/src/views/canvas.tsx` and
`ui/app/test/code-graph.test.ts`. The error box now has its own row.

A test counts how often each query reads `symbols` and `calls`. On the old `edgesSql` it counts
four reads of `symbols`; now it counts one. The whole UI suite passes (920 tests), and the type
check is clean. The pages were looked at 1440 and 390 pixels wide, with edges and with a failed
read.

### What is left

The read by name takes about six seconds on the demo, which is not far from the limit. When it
fails, the box says so and the exact edges stay.

## 2026-12-22, later: the read still timed out on the live page

Diagram: art-e885416fc3cbccc1c467 (artifacts/diagrams/canvas-edges-one-read-of-the-lake-per-table.json)

### What was asked

With the change above deployed, the demo's canvas still drew no edges on some loads. Find out
why, and make the read cheap enough to hold under normal load. A longer timeout is not a fix.

### What was found

Read from the public demo's page and query API on 2026-12-22.

- The default board of this repository asks for 325 files. The page's own `edgesSql` took 9.9
  to 10.3 s on some loads and was stopped at the ten-second limit. At other times the same
  text took 6.3 to 7.7 s and gave 2,482 edges. The 2.3 to 4.4 s above does not describe it.
- The cost grows with the number of files. The part that reads `calls` takes about 0.35 s and
  then about 10 ms for each file.
- `symbols` and `calls` are sorted by `blob_oid`, which is a hash, so 325 files lie in up to
  325 different places. A reader decodes a whole row group to get one file's rows, and a row
  group held 122,880 rows.
- The gateway runs a client's SQL with a quarter of the query memory, and on the demo with two
  threads. That limit protects the other queries and stays as it is (RFC 0004).

What a smaller row group does, on 23 million made-up `calls` rows with four threads
(Apple M4 Pro):

| Rows in a group | File size | One file | 40 files | Every callee |
|---|---|---|---|---|
| 122,880 (before) | 134 MB | 3.1 ms | 17.3 ms | 89.6 ms |
| 61,440 | 144 MB | 3.7 ms | 10.8 ms | 89.7 ms |
| **32,768** | 150 MB | 3.2 ms | 7.9 ms | 92.1 ms |
| 16,384 | 170 MB | 6.5 ms | 8.8 ms | 111.4 ms |
| 8,192 | 186 MB | 9.9 ms | 13.0 ms | 107.8 ms |

Every query also weighs every group, about 3.2 microseconds each. For the demo's 1.4 billion
`calls` rows that is about 37 ms now and about 137 ms at 32,768.

### What was decided

- Write `symbols` and `calls` in row groups of 32,768 rows: 40 files read 2.2 times faster,
  a full scan stays within 3 percent, and the file grows by 12 percent on this made-up data.
- One function, `Parquet.RowGroup`, gives the size for a table, to the crawl and to the
  compaction alike. Before, only the compaction had a rule of its own, for the read models.
- `lake.parquet.row_group_rows` stays the upper bound for every table, so a smaller setting
  still counts.
- Not chosen: more threads or memory for a client's SQL, a longer limit, and groups of 16,384
  or less, which make one file slower.

### What was built

`src/lake/settings.go` (`RowGroup`), `src/lake/writer.go` and `src/query/storage.go`.
`TestRowGroup` checks the size per table, and `TestSymbolsRowGroups` reads the groups back from
the files of a crawl and of a compaction.

`BenchmarkSymbolsRowGroups` runs ahto's own writer, compaction and query on 1,000,000 `symbols`
rows. Three rounds each, new and old by turns, on a machine that was busy with other builds:

| | 122,880 rows (before) | 32,768 rows (now) |
|---|---|---|
| Look up one file's symbols | 5.9, 5.9, 10.3 ms | 3.2, 3.5, 3.9 ms |
| Write, as a crawl does | 3.1, 3.1, 3.4 s; 3.1 GB allocated | 2.7, 3.0, 3.7 s; 1.9 GB allocated |
| Compact into one file | 0.71, 0.78, 0.99 s; 0.75 MB allocated | 0.67, 0.77, 0.94 s; 1.8 MB allocated |
| Size of the file | 139.4 MiB | 139.5 MiB |

The lookup is faster in every round. The times to write and to compact overlap, so they show no
difference.

### What is left

- Files written before keep their large groups until `ahto storage compact symbols calls`
  writes them anew. The demo has not been rewritten, so nothing is proven there yet.
- To prove it there: 20 loads of the default board in a row, after a deploy and again an hour
  later, none over 5 s, with edges on the page.
- If that is not enough: ask for fewer files in one read, or keep the answer for a commit.

## 2026-12-24: no lines between Go folders on the demo, because go.mod was read by SQL

Diagram: art-a477e782659ad6c41a42 (artifacts/diagrams/the-canvas-reads-go-mod-through-the-file-call.json)

Asked: a check of the live canvas after the demo's update found that its first question was refused
every time, for each repository tried.

Found: the page read `go.mod` with a join of the commit's files with `blob_contents`, the texts of
all files. The gateway refused it after about a second ("the query needs more memory than its cap
allows"). The page then went on as if the repository had no `go.mod`, so it drew no Go call and no
import between folders, and said "No go.mod, so imports cannot be matched to folders".

Decided: read it with `GetFile`, one file at a commit. The name card of the code view already had
such a reader, `goModule`, and the canvas had a second parser for the same line. The page now uses
`goModule`, there is one parser (`moduleOf`), and it takes a quoted module path too. A repository
with no `go.mod` still answers an empty name. Any other failed read is shown as an error and is not
kept, so a reload asks again.

Measured on 2026-12-24 against the live demo, the root board of ahto, one load each:

| | the live page | the page with this change |
| --- | --- | --- |
| `go.mod` | 429, refused | 200, two small reads |
| folders and files drawn | 47 after 7.7 s | 47 after 3.0 s |
| lines between folders | none; that question went to 504 | 4 after 10.5 s |

One load each shows that the lines are there. It says nothing about the speed: the server's load
differed.

Not done here: why the join runs out of memory for one row, for any client that asks it. Task
01MAJ1PY5TQ4HPJ9CCQ8XCZB9F has the questions that read a whole table.

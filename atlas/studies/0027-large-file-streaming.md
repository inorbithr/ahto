---
kind: study
number: 27
title: Large file streaming
status: done
date: 2026-11-30
public: false
summary: "Why large files open slowly or only as a download, measured on golang/go files of 10 KB to 4.5 MB: the UI read whole files and drew every row, the server repeats a lake query for every line window and cannot read a line over 256 KiB; phase 2 (the code view reads 2,000-line windows and draws only the rows near the screen) is built and previewed, phase 1 (server) is with the gateway side."
---

## The question

Files in a project open slowly, and a large file can only be downloaded, not read in the page. The owner
asked on 2026-11-29 for a design that reads a file chunk by chunk as it scrolls, and on 2026-11-30 asked for it
to be built and shipped. This study records what was measured, what was decided and what phase 2 (the UI)
built. Phase 1 (the gateway in `src/` and `proto/`) belongs to the gateway side and gets its own RFC.

## What we believed

That the gateway was slow to read blobs. It is a cost, but the larger one was the page: it read the whole
text and, after "Show all", parsed and drew every line.

## Method

- Measured on 2026-11-30 against a local gateway (`127.0.0.1:8080`) on the golang/go lake at commit
  `3fabb12ed431`, with files from 10 KB to 4.5 MB and an 11.7 MB minified JavaScript bundle. GetFile with
  `content`, `start_line` and `end_line` was called cold and warm, alone and eight in parallel. pprof ran on
  the gateway.
- Read the code paths: `src/source/service.go`, `src/source/raw.go`, MCP's `pageLines`, and
  `ui/app/src/views/code-file.tsx`.
- Previewed the built UI (`vite build`, served by `vite preview` with the same `/api` proxy) in headless
  Chrome over CDP at 1440×900, light and dark, on three files:
  - **L:** `src/cmd/compile/internal/ssa/rewrite/amd64/rewriteAMD64.go`, 117,759 lines, 2.8 MB.
  - **XL:** `src/cmd/compile/internal/ssa/ssaop/opGen.go`, 133,394 lines, 4.5 MB.
  - **Small:** `src/fmt/print.go`, 1,212 lines.

  The check script measured open time, rows drawn, row height, blank rows on screen, coloured pieces, the
  content requests made, a deep scroll, an address deep in the file (`#L50000-L50004`) with Blame turned
  on, and console errors.

## Result

### Where the time went (before)

| Cause | Where | Measured |
|---|---|---|
| Each new line window reruns the lake query: the metadata cache key holds the line range | `src/source/service.go:96` | 253–269 ms cold, 4 ms on repeat |
| Each read loads, copies and splits the whole blob; Range requests save nothing | `src/source/raw.go:92–241` | 4–17 ms warm per window |
| Reads in one repository queue on one cat-file stream | `src/source/raw.go` | 8 parallel reads answered at 18, 35, 49 … 123 ms |
| A line over 256 KiB can never be read: the answer is empty text with `next_start_line` equal to `start_line` | `src/source/raw.go` | 3 lines of the 11.7 MB bundle |
| The page made three calls in series, read the whole text, and "Show all" parsed and drew every row | `code-file.tsx` | 214 ms of Lezer for 118k lines, plus DOM time (not measured) |
| Above 4 MiB (`READ_MAX`) the page offered only a download | `code-file.tsx` | every file over 4 MiB |
| Nothing is compressed | gateway | gzip shrinks the 2.8 MB file about 20 times |

### The design

There is no new RPC: GetFile's line windows stay the only text path, for MCP and the UI alike.

- **Phase 1, gateway (`src/`, `proto/`):**
  - Key the metadata cache on repository, commit and path only.
  - Add a cache of line start offsets keyed by blob id (128 MiB in all, 32 MiB per blob), which `/raw` also reads.
  - Read on inside a long line with new byte fields:
    - request: `start_byte = 7`, `find = 8`;
    - answer: `next_start_byte = 11`, `text_offset = 12`, `find_lines = 13`, `find_more = 14`.
  - gzip JSON and plain-text `/raw`, but not Range answers.
  - `pageLines` follows `next_start_byte` too.
  - Done when a new window costs under 10 ms warm, the long line reads through, and 8 parallel reads take at
    most twice one.
- **Phase 2, UI (built here):** read a large text a window at a time and draw only the rows near the screen.
- **Phase 3:** find in file over GetFile's `find`, streaming of very large blobs, a second cat-file stream per
  repository.

### What phase 2 built

- `ui/app/src/file-windows.ts` (new):
  - A window is 2,000 lines (GetFile's own cap) from a line aligned on 2,000. It is joined from as many
    answers as the 256 KiB cap takes.
  - The page keeps the last 8 windows of a file and asks for each window once.
  - A line one answer cannot hold is marked long and shows "This line is longer than 256 KiB. Download the
    file to read it." until phase 1 reads it through.
- `ui/app/src/source.ts`: `getFileLines`, a GetFile for one line range.
- `ui/app/src/views/code-file.tsx`:
  - A text up to 4 MiB is still read whole. A larger one is read window by window, so the download card is
    left only for binaries and gitlinks.
  - A text over `FLAT` (3,000) lines draws only the rows on screen plus 200 each side, in steps of 100. The
    spacers above and below keep the scrollbar true at 19 px a row.
  - Colouring runs per chunk of 2,000 lines, with 200 lines read before each chunk so a string or comment
    that opens above it is coloured right. The last 12 chunks are kept.
  - The selected lines (`#L…`) are always drawn, so an address deep in a file opens there.
  - The old "Show all" is gone from the file page.
- `ui/app/test/file-windows.test.ts`: 10 tests against a fake server that cuts answers as `raw.go` does:
  - window alignment;
  - the drawn band;
  - joining answers cut at 256 KiB;
  - a long line;
  - a file without a final newline, and an empty file;
  - keeping the last windows;
  - a failed read and "Try again".

### Preview (2026-11-30, built UI, headless Chrome 1440×900)

| Check | L (117,759 lines, read whole) | XL (133,394 lines, windowed) |
|---|---|---|
| Open, cold / warm | 0.88 s / 0.30 s | 0.96 s / 0.12 s |
| Rows drawn at the top | 300 | 300 |
| Row height | 19 px every row | 19 px every row |
| Page height | 117,759 × 19 px | 133,394 × 19 px |
| Content requests on open | `/raw` once | `start_line=1&end_line=2000` only |
| Scroll to line 90,000 / 120,000 | rows 89,701–90,300 drawn, none blank on screen | filled in 647 ms cold, 102 ms warm; read only windows 118,001–120,000 and 120,001–122,000 |
| Coloured pieces on screen | yes | yes |

Other checks:

- **`#L50000-L50004` in XL:**
  - It opens in 0.88 s with lines 50,000–50,004 selected and in view, and reads only windows 48,001–50,000
    and 50,001–52,000.
  - Blame lines up with the rows.
  - The selection bar shows Blame, Why and Copy link.
- **Small file:** all 1,212 rows are drawn, so the browser's own find sees the whole file.
- **Dark mode:** the same rows, row height, coloured pieces and requests (it ran second, so its open times
  are the warm ones above).
- **Console:** no errors.

Test groups:

- `npx tsc`: clean.
- `node --test test/*.test.ts`: 357 of 357 pass.
- `mise run lint`: 0 issues.

A vite dev server whose dependency cache had gone stale answered 504 "Outdated Optimize Dep" for
`@codemirror/language` and `@lezer/highlight`, and the page then drew plain text. That is the dev server, not
the code: the built UI colours every view.

## What it means

- **Decided: `FLAT` is 3,000 lines.** Up to that, every row is in the page, so Ctrl+F still works. Above it,
  Ctrl+F sees only the drawn rows until phase 3's find bar lands.
- **Decided: no name card on a windowed file.** The name card reads the whole blob, which a windowed file
  does not have.
- **Decided: colour on the main thread.** Lezer took 214 ms for 118k lines, about 4 ms per 2,000-line chunk,
  so no worker yet.
- **Follow-ups:**
  - Phase 1 on the gateway, with its RFC.
  - Find in file (phase 3).
  - The compare view keeps its own size gate and "Show all" (`CUT_LINES`), a second copy of the file page's
    old gate: fold it onto windows once the diff reads windows too.
  - Long lines read through by the server.
- **Duplicates found:**
  - The UI reads text from `/raw` while MCP reads it from GetFile.
  - Four other cat-file readers: `src/lake/blobs.go:72`, `src/crawl/changes.go:112`,
    `src/crawl/ingest.go:253` and `src/query/people.go:85`, the last starting a process on every call.
  - These go to the gateway side with phase 1.
- **Security, sent with phase 1:**
  - pprof has no auth (`src/protocol/discovery.go:349`).
  - Public mode does not gate pprof (`settings.go:32–34`).

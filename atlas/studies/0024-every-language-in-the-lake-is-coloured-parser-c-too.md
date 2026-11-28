---
kind: study
number: 24
title: Every language in the lake is coloured, parser.c too
status: done
date: 2026-11-28
public: false
summary: "parser.c and many lake languages showed as plain text because of a 1 MiB colour cap, a 200k-character parser cap and no parsers for many languages; the code view now colours 138 languages, uses the lake's language and falls back to a generic code parser."
---

## The question

The owner asked on 2026-11-28 why tree-sitter's Solidity `parser.c` (in the ahto lake,
`third_party/treesitter/solidity/src/parser.c`) had no syntax colour in the code view, and asked for
every language to be coloured.

## What we believed

That `parser.c` was too large and nothing else was wrong. We also expected most other files to be fine.

## Method

- Read `ui/app/src/code-highlight.ts`, `code-highlight-parse.ts` and `views/code-file.tsx` on
  origin/main.
- Read the lake's language names with the gateway's `source_find_files` (127.0.0.1:9090). Each name was
  checked against the highlighter's names.
- Previewed each case in headless Chrome against Vite on :8097, which points at the local gateway.
  The files were in the ahto lake, golang/go and unpackdev/solgo. Main on :8081 was the control.
- Counted coloured spans and distinct colours per file, and looked for console errors.

## Result

There were four causes, not one:

1. **Size caps.** `code-file.tsx` drew no colour above `COLOUR_MAX` (1 MiB), and `code-highlight.ts` cut
   the parser off at `MAX_CHARS` (200,000 characters). `parser.c` is 2.4 MB and 74,633 lines, so it was
   plain on both counts.
2. **Lake names were unmapped.** The lake stores Linguist names such as "Unix Assembly", "Batchfile",
   "Go Module" and "Perl". The highlighter only knew its own short ids, so many of these names fell to
   plain text.
3. **The view ignored the lake's language.** On origin/main, `fileLang` took only the file's name. A
   file whose name the highlighter did not know, for example a script with no extension, stayed plain
   even when the lake had a language for it.
4. **Missing parsers.** Only 62 languages had a parser. Solidity, PHP, Vim script and others had none.

After the change:

- 138 languages have a parser, up from 62. Every one loads and cuts a sample in the tests.
- 562 lake language names resolve to one of them. The other 242 names get the generic "code" parser,
  which colours strings, comments, numbers and common keywords. They are no longer plain text.
- The view colours only the lines it shows (2,000, then "Show all"). `MAX_CHARS` is 4,000,000 and
  `COLOUR_MAX` is gone.

Preview on 2026-11-28, Vite :8097, headless Chrome, 0 console errors on every run:

| File (repository, lake language) | Coloured spans | Colours | Main on :8081 |
|---|---|---|---|
| `parser.c` (ahto, C, 2.4 MB) | 3,155 in the first 2,000 lines | 6 | 0 spans |
| `Dockerfile` (ahto) | 70 | 3 | same |
| `files.sql` (ahto) | 65 | 4 | same |
| `go.sum` (ahto) | 1,470 | 3 | same |
| `inorbit.toml` (ahto) | 49 | 4 | same |
| `.gitignore` (ahto) | 14 | 2 | same |
| `cache-delta.sh` (ahto) | 349 | 7 | same |
| `src/all.bat` (golang/go, Batchfile) | 22 | 2 | |
| `386.s` (golang/go, Unix Assembly) | 83 | 3 | |
| `make_perl_groups.pl` (golang/go, Perl) | 195 | 6 | |
| `mkall.sh` (golang/go, Shell) | 1,010 | 7 | |
| `AbiComplex.sol` (unpackdev/solgo, Solidity, 1,364 lines) | 1,901 | 6 | |

- `parser.c` was checked at 1280 px in dark and at 390 px in light. Lines down to 1,978 stay coloured
  after scrolling.
- "Show all" on `parser.c` colours all 74,633 rows (142,871 spans) in 12,670 ms. Main's "Show all",
  with no colour, takes 11,498 ms. So the time goes to drawing the rows, and colour adds about 1.2 s.
- Checks: `npx tsc --noEmit` is clean, `npm test` passes 315 of 315, and `pnpm run build` passes. The
  light half (`code-highlight`) is 20.71 kB (8.48 kB gzip). The parsers load lazily in
  `code-highlight-parse`, 305.19 kB (99.10 kB gzip).

## What it means

- Colour no longer depends on file size up to 4 million characters, and it no longer depends on whether
  the file has a known extension.
- A language the lake knows but the UI has no parser for still gets the generic colour. A new Linguist
  name therefore shows colour on the day it appears.
- Drawing all 74,633 rows of a file this big takes about 12 s with or without colour. Virtualised rows
  would fix that. It is a follow-up, not part of this change.

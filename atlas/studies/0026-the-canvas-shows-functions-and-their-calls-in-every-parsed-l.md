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

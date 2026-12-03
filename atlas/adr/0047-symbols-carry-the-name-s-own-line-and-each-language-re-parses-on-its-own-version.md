---
kind: adr
number: 47
title: Symbols carry the name's own line, and each language re-parses on its own parser version
status: accepted
date: 2026-12-03
public: true
summary: "symbols.name_line is the line of the symbol's name, written by the parser. query.DeclLineSQL reads it first and falls back to the line after the doc comment for older rows. Tree-sitter languages have their own TreeSitterVersion, so raising it re-parses them without re-parsing Go."
---

## Context

`query.DeclLineSQL` gave a symbol's declared line as the line after its last doc comment
line, else `start_line` (study 0009, "What changed"). That is right for Go, where nothing
sits between the doc comment and `func`. In Rust, Java and Python, an attribute,
annotation or decorator can sit there: `#[track_caller]`, `@Override`, `@property`. The
answer was then the attribute's line, one line or more above the declaration.

The History bench on tokio found it: `explain_symbol` put `interval_at`
(`tokio/src/time/interval.rs`) at line 107, the `#[track_caller]` line, where git and the
file say 108.

The parser already knew the right answer. Each row has `name_start_byte`, the byte where
the name starts. It did not have that byte's line, and SQL cannot turn a byte into a line
without the file.

Every parsed blob records its parser as `"<name> vN"` in `parse_status`. A blob is stale
when its N is below the language's version, and `ahto parse` parses stale blobs again.
Before this change, Go and the tree-sitter languages shared one number, `parse.Version`.

## Decision

- `lake.SymbolRow` gets `name_line`, the line of `name_start_byte`. The Go parser
  (`src/parse/scope.go`) and the tree-sitter parser (`src/parse/treesitter.go`) both write
  it.
- `query.DeclLineSQL` is `coalesce(name_line, <the line after the doc comment>,
  start_line)`. Rows written before this change read `name_line` as NULL (the parquet
  reader unions files by name), so they keep the old answer until they are parsed again.
- Tree-sitter languages get their own version, `parse.TreeSitterVersion` (now 3), and
  their parser string ends in it. `versionOf(lang)` returns `parse.Version` for Go and
  `TreeSitterVersion` for every other language. `candidates()` marks a blob stale against
  its own language's version.
- Go stays at `parse.Version` 2. Its old rows answer right through the fallback, since Go
  has no attributes between the comment and `func`. They pick up `name_line` the next time
  Go's version is raised for another reason.

## Consequences

- One `ahto parse` after upgrading re-parses every Rust, Java, Python, TypeScript and other
  tree-sitter blob once. On tokio that was 16,788 blobs in 5.7 s. Go blobs are not touched.
- The definition, callers, references and `exported_api` lines read through
  `DeclLineSQL`, so all of them move to the declaration's own line together.
- A parser change for one family no longer re-parses the other. Raising
  `TreeSitterVersion` costs Rust and Java repositories a re-parse, never golang/go.
- `symbols` has one more INTEGER column (RFC 0004).
- The proto comment on `SymbolHit.start_line` and the MCP instructions still say "after
  the doc comment". That is true for Go and for any code without attributes, and they are
  left for a change that regenerates the SDKs anyway.

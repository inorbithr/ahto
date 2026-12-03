---
kind: adr
number: 51
title: A Rust path names a directory, and macro bodies are read for calls
status: accepted
date: 2026-12-03
public: true
summary: "A Rust call written as crate::a::b::f() or tokio::a::f() resolves to the directory a/b or a, following pub use re-exports. Calls and use declarations inside a macro invocation's token tree are read. explain_symbol consume_budget in tokio lists 14 callers where it listed 0."
---

## Context

`explain_symbol consume_budget` at tokio `d64421a1` listed no caller, while a grep finds 14
call sites. Two causes:

- 8 sites are in the `calls` table but the callers query dropped them: a path written whole
  (`tokio::task::coop::consume_budget()`), a path through a re-export
  (`tokio::task::consume_budget()`), and a name imported from a module
  (`use tokio::task::coop::{consume_budget}`). The query only joined an import path to the
  directory that declares the callee, and a Rust path names a module, not that directory.
- 6 sites are not in `calls`: they sit in a macro's token tree (`tokio::join!(...)`,
  `tokio::select! {...}`, `rt_test! {...}`), which tree-sitter does not parse as code.
  The two `pub use` that re-export the function are also inside `cfg_rt! { ... }`, so the
  `imports` table had no row for them.

## Decision

- The Rust parser reads a macro invocation's token tree: calls (name, path, turbofish,
  method, nested macro) and `use` declarations, with `{}` lists, `as`, `*` and `self`.
  `rustTokens`, `rustTokenCall` and `rustUseTokens` in `src/parse/treesitter_lang.go` do it
  with the same shapes `rustVisit` and `rustUse` already produce. A call inside a macro at
  item level has no caller. `TreeSitterVersion` goes from 3 to 4 (ADR 0047), so Rust blobs
  re-parse.
- `rustOf(x, col)` in `src/source/agenttools.go` is the one SQL test for "this call's
  module path names the file that declares the callee". The module path comes from the
  qualifier, or the import path (minus the name, or plus the qualifier's tail). The head must
  be `crate` or the crate name (its directory's basename, `_` read as `-`), under the same
  `src/` root. The directory or `<mod>.rs` must be the module `modAt` names, or a module
  that re-exports the name (`rx`, a recursive table over `pub use`).
- `addUses(p)` adds the `rx`, `callers` and `refs` tables to a query. It replaces the two
  copies of the `callers`/`refs` pair that `explain_symbol` and `impact` kept.
- Callers whose only link is the module path say `module path` in the `how` column.

## Consequences

- tokio at `d64421a1`: `explain_symbol consume_budget` lists 14 callers where it listed 0
  (study 0009, "Rust callers through paths, re-exports and macros").
- `imports` has no `pub` flag, so a private `use` counts as a re-export. A call through
  that path would not compile, so no wrong answer follows.
- Not handled: `self::` and `super::` in a call path, a relative 2018-style `use` in call
  resolution, a crate whose directory is not named like the crate, a crate at the
  repository root without `src/`.
- Cairo and Sway share `rustVisit`, so they read macro bodies the same way; their goldens did
  not change.

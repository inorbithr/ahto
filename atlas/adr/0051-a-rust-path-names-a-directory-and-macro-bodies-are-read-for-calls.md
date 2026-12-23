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

## A bare call through a glob use (2026-12-23, task "bare Rust call through use super::*")

Asked: tie a bare Rust call whose name comes in through a glob use (`use super::*`,
`use crate::a::b::*`) to the function it calls, so callers, references, impact and
`relevant_tests` find it, with no new wrong callers.

Found: such a call has resolution `none` and no import path, so only the same-folder rule
could tie it. A count on 2026-12-23 over all parsed Rust versions in one lake gave 225,630
such bare calls in files with `use super::*`, 127,761 of them with the name of a top-level
function and 19,741 with one in the same folder. The `imports` table cannot say which
inline module a `use` stands in (an inline `mod` leaves no row), so a join at query time
cannot tell what `super` means.

Decided: the parser, which has the tree, writes on each unresolved Rust call the module
paths of the glob uses its own scope sees, comma-joined, in `calls.import_path`
(`src/parse/rustglob.go`); the resolution stays `none`. `rustOf` looks the callee up in
`rx` under each of them, so a name the module imports with `use` is found one step away.
`super` in an inline module is the module that holds it, and `super` at the top of a file
is the folder's module. No scope is written for a method call, a macro invocation, a name
bound in the function (parameter, `let`, pattern, closure, nested `fn`), a path that starts
with `crate`, `self`, `super`, `Self` or a child module of the file, or a call in a macro
body that declares a `mod`. A call already tied keeps its tie. `RustVersion` goes up, so
Rust blobs re-parse. `explain_symbol` shows a callee's import path only when the call has a
resolution.

Not handled: a chain of two or more `super` that leaves the file, `#[path]`, modules made
by a build script, visibility, type references through a glob (calls only), and an inline
module's own `use` still counts as a re-export of the whole file (`rx` is by file).

Not built: leaving out a Rust method call by its parameter's type, as is done for a Go
parameter. A Rust method's container is the impl type or the trait, and generics, trait
objects, aliases and `Deref` mean a different written type does not prove a different
receiver, so it is not a small change.

Diagram: art-80560e40666d221c08d7

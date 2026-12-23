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
A module a file imports counts too: `use crate::index;` in the parent makes `index::start()`
tie for a caller that sees the parent through `use super::*`. `rx` carries these rows for
one step, joined to its own re-export chain, never to another module import.
`super` in an inline module is the module that holds it, and `super` at the top of a file
is the folder's module. No scope is written for a method call, a macro invocation, a name
bound in the function (parameter, `let`, pattern, closure, nested `fn`), a path that starts
with `crate`, `self`, `super`, `Self` or a child module of the file, or a call in a macro
body that declares a `mod`. A call already tied keeps its tie. `RustVersion` goes up, so
Rust blobs re-parse. `explain_symbol` shows a callee's import path only when the call has a
resolution.

Each scope is worked out once: a module and a function have one result, which every call in
them shares, and a `super::*` takes the result of the outer module (2026-12-23, from the review:
six nested modules of 16 `use super::*` each took 2.7 s before, as every way that led to a
module was walked again for every call). A scope that sees more than 256 globs, or whose list is
over 8,192 bytes, writes none: its calls stay unresolved, as before this change, because half a
list could name the wrong function; a scope that takes in such a scope writes none either. Once the
lists of a file, each scope's counted once, hold more than 1 MiB, its further calls write none. The largest scope in 181,130 files of published crates sees 58
globs, in 953 bytes. The names that functions bind are read up to 8 times the size of the file, for
functions nested in functions. Proof: `TestRustGlobsOfManyScopes`, five shapes, four times the source
takes about four times as long, where three of them did not end in 20 s before; and in those
181,130 files every one of the 657,435 calls with a list has the same list as before. One file that starts
with `use ::*` now has no list where it had an empty one.

Not handled: a chain of two or more `super` that leaves the file, `#[path]`, modules made
by a build script, visibility, type references through a glob (calls only), and an inline
module's own `use` still counts as a re-export of the whole file (`rx` is by file). A module reached
by that one step is matched on its exact path, not on modules below it.

Not built: leaving out a Rust method call by its parameter's type, as is done for a Go
parameter. A Rust method's container is the impl type or the trait, and generics, trait
objects, aliases and `Deref` mean a different written type does not prove a different
receiver, so it is not a small change.

Measured (2026-12-23, a 551-file Rust repository, base against this change, limit 500):
of 179,915 untied bare calls 28,194 now carry a glob scope. Of 2,042 top-level functions
that some such call names, 1,822 had a caller before and 1,949 have one now. Caller rows
went from 15,504 to 18,952: 3,565 added (2,948 bare, 617 on a `module::name` path) and 117
dropped, all in two functions that reach the 500-row cap. `relevant_tests` on 20 sampled
files went from 324 rows to 325 with none dropped. Every added line holds a call of the
name. A random sample of 60 added bare callers, read by eye with each file's `use` lines,
had no wrong one. Targeted checks found 2 wrong ones, both in a test module included by
`#[path]` whose includer defines its own function of that name. 52 files there are included
that way. Seen on the base and unchanged: a `module::name` call can be tied to more than
one module of that name.

Speed (2026-12-23, `BenchmarkAgent*`, medians of six alternating rounds against the base):
trees without Rust stay within noise on ns/op, B/op and allocs/op. The one Rust tree,
`TestsMacros/ahto`, went from 67.6 to 74.7 ms/op (ranges overlap), 399 to 479 kB/op and
821 to 890 allocs/op, the price of the longer SQL. On the 551-file repository, explaining
the 2,042 functions took 189 s against 192 s.

Diagram: art-80560e40666d221c08d7 (artifacts/diagrams/rust-glob-use-ties-bare-calls.json)

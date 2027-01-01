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
- Not handled here: `self::` and `super::` in a call path and a relative 2018-style `use` in
  call resolution (both done on 2026-12-28, last section), a crate whose directory is not named like the crate, a crate at the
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

## Calls through relative paths and renamed imports (2026-12-28)

An agent asked who calls a function of a private Rust application and got a part of the
callers. A caller was missing when its path starts at the file's own module or above it
(`self::a::f()`, `super::f()`), at a module declared in the same file (`mod a; a::f()`), at an
alias (`use super::a as b; b::f()`), or when the function came in under another name
(`use super::a::f as g; g()`). `impact` and `relevant_tests` read the same join, so they missed
the same callers and tests.

Decision. Nothing new resolves paths; the parts that did are extended:

- The parser knows what each word of a path means where it is written: the `use`
  declarations and `mod` items its scope sees. `rustPaths` (`src/parse/rustglob.go`) writes the
  module of such a path into `calls.import_path` and `type_refs.import_path`, starting with
  `crate`, `self` or `super`, seen from the file's own module. A path written inside an inline
  `mod` is moved out of it first.
- A call or a type through `use f as g` keeps the name it is written with (`g`), as in every other
  language, so an answer shows no name that its line does not hold. The question matches it by the
  last word of the import path (`DefinedName`), and so does the head index of names (`HeadUses`).
- Only the query knows which module a file is, as one blob can sit at several paths.
  `RustUseMod` (`src/query/rustmod.go`) already read `self` and `super` for `use`
  declarations; it now goes one module up for each `super`. `rustOf` asks it for such a path.
- `RustVersion` goes up by one (17 to 18 in its comment's count). Cairo and Sway are unchanged.

What an answer says until a file is read again: a repository is read again by its next sync, with a
new commit or without one, and its new rows replace the old ones in one publish
(`TestUnchangedSyncReadsAgainAfterAParserChange`). Until then the old rows
stay, and the answer is the one of before. It is never empty because of the update.

Measured on that application (674 Rust files, one commit, read on a laptop):

| Functions | Calling functions in the text | Missing before | Missing now |
|---|---|---|---|
| 60 picked at random of 4,136 that are defined once and called | 173 | 25 (14 %) | 0 |
| the first 20 of those | 50 | 6 (12 %) | 0 |
| 22 picked because they are called through relative paths | 1,012 | 446 | 4 |

The text side is a search for `name(` with the calling function around it, so it has faults of
its own: of the 4, three name an inner function at its outer one and one is a word in a string.
The last one of the 60 came through `use a::{self as b}`, which was read as `a::self`; `rustLeaf`
reads it as `a` now, and the test holds that form.
Two modules with a function of the same name stay apart, through each of these forms, and so
does a second crate with the same layout (`TestRustCallersThroughRelativePaths`).

Speed against main, medians of three alternating rounds on a laptop (Apple M4 Pro): the Rust parser stays
within noise (8.9 ms for its 64 KB sample, the same bytes and allocations), and so does reading the
whole application (11.7 to 13.2 s). `explain_symbol` on it takes a median of 162 ms where main takes
152. `relevant_tests` on the one benchmark tree with Rust goes from 63 to 71 ms and from 537 to
629 kB, the price of the longer SQL; the other agent benchmarks stay within noise.

A file that `#[path]` mounts, mostly the tests of a module kept beside it, counts as the module that
is declared, both for a path that goes up from it (`super::f()`) and for one that goes down into it
(`tests::helper()`): `RustMountSQL` lists such files, with the `pathFile` that the joined tables
use. The application has 66 of them, 32 with tests.

Still not tied, each of them missing without a word in the answer:

- A path that a macro puts together.
- A function of a type that was imported: `use crate::shapes::Round;` and then `Round::make()`, with
  or without a new name for `Round`. Only the whole path written at the call is found, and it is
  credited to every type `Round` of the language, since a method is matched by its name. In the same
  application these are 1,397 of the 26,097 calls through an import. The rows hold what a rule needs,
  so it is a change of the query alone (task 01MAYP7TE05WCF4WGP960BTC5G).
- A new name given in a re-export: `pub use crate::gate::shut as closed;` in a facade, and a file
  that calls `closed()` from there. The call holds the new name only, so it is not looked at when
  someone asks for `shut`.

TypeScript and Python keep the gap for renamed imports; the graph in the web app matches by the
written name too.

Diagram: art-880828f37e751a756a06 (artifacts/diagrams/rust-callers-through-relative-paths.json)

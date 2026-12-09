---
kind: adr
number: 55
title: A Rust item is exported only when it is plain pub
status: accepted
date: 2026-12-03
public: true
summary: "The tree-sitter parser marks a Rust, Cairo or Noir item exported only when its visibility is exactly pub. pub(crate), pub(super), pub(self) and pub(in path) stay inside the crate and are not exported. TreeSitterVersion goes to 5, so one ahto parse re-parses the tree-sitter blobs."
---

## Context

`exported_api` lists a type's exported methods from `symbols.exported`. For Rust, the
parser set `exported` when an item had any `visibility_modifier` node. Tree-sitter gives
that node to `pub`, and also to `pub(crate)`, `pub(super)`, `pub(self)` and
`pub(in path)`, which are visible only inside the crate.

The History bench found it on tokio. "The public methods of `Notify`" counts `pub fn` in
inherent impl blocks, and `exported_api` answered 8 rows: the 7 public methods and
`pub(crate) fn lock_waiter_list`. An answer that is one row wrong is one a model cannot
trust, so it read `notify.rs` instead, over 800-line ranges, at several times the cost of
the one call.

The same test was used for traits, structs, enums, type aliases, constants, statics,
fields and functions, and by the Cairo and Noir visitors, which share Rust's visibility
syntax.

## Decision

- `tsx.rustPub(n)`: an item is exported when its `visibility_modifier` text is exactly
  `pub`. Every Rust, Cairo and Noir site that tested for the node now calls it. Trait
  members stay exported through the trait, as before.
- `parse.TreeSitterVersion` goes from 4 to 5 (ADR 0047), so `ahto parse` re-parses every
  tree-sitter blob once. Go keeps `parse.Version` 2 and is not re-parsed.

## Consequences

- `exported_api`, and every answer that reads `symbols.exported`, list a Rust crate's
  public surface only. Crate-internal items count as unexported, where a question about
  unexported or unused code now sees them.
- One `ahto parse` after upgrading: tokio's 16,788 blobs took 11.6 s.
- Sway reuses the Rust visitor and has only plain `pub`, so its answers do not change.

## Follow-up: private modules and trait impls (2026-12-03, issue #593)

### Asked

Two cases stayed wrong after the plain-pub rule: a `pub fn` inside a private `mod` was
still exported, and the items of `impl Trait for X` were unexported because they carry no
modifier.

### Found

- `rustVisit` had no `mod_item` case, so a module's visibility never reached its items.
  Cairo's `mod_item` had one but only set the module's own flag.
- An item in `impl Trait for X` has no `visibility_modifier` in the grammar, so
  `rustPub` was false for it. tokio and the Rust test fixture show it: `impl Shape for Point`
  gave `area` as unexported.

### Decided

- `tctx` gets `hidden` (inside a module that is not plain pub) and `traitImpl` (inside an
  impl of a trait). One helper, `tsx.rustExported(n, c)`, answers for every Rust and Cairo
  site: not hidden, and plain pub, a trait member, or in a trait impl.
- `tsx.rustMod(n, c, asSym)` is the one `mod_item` handler. A module that is not plain pub,
  or sits in one, sets `hidden` for everything below it, so `pub fn` in a private module,
  and in a `pub(crate)` module, is unexported. Cairo also lists the module as a symbol
  (`asSym`); Rust still does not, to keep its rows as they were.
- Trait impl items are exported. The parser sees one file and cannot know whether the trait
  and the type are public elsewhere, so it takes the trait impl as public unless it sits in
  a hidden module. Cairo's `impl X of Trait` follows the same rule.
- `TreeSitterVersion` goes from 5 to 6 (ADR 0047): stored rows change for trait impls.
- Noir takes the same helpers: `noirVisit` calls `rustExported`, its `module` node goes
  through `rustMod`, and an `impl Trait for Type` (two names) sets `traitImpl`.

- A plain `pub use` re-exports an item of a private module: `mod imp { pub struct Foo; }`
  with `pub use imp::Foo;` keeps Foo exported. `rustReexport` runs at the end of the file
  and matches each `pub use` path (a name, `{A, B}`, or `*`) against the pub items of an
  inline module by the module's last segment. A method or field follows its type.
  `pub(crate) use` does not count. Review of #604 found the regression this would
  have caused.

### Built

`src/parse/treesitter*.go` as above. `TestRustExportsOnlyPlainPub` now covers trait, enum,
type alias, static and const items, private, public, nested and `pub(crate)` modules, trait
impls, and the Cairo path (including `impl X of Trait`). `TestNoirExportsOnlyPlainPub`
(build tag `noir`) covers Noir trait impls and modules. The Rust, Cairo and Sway golden rows gain `exported` on their
trait impl methods.

### Not covered

- An out-of-line `mod x;` inside a private module does not hide `x.rs`: files parse alone,
  so the parser never learns the file is in a private module. A `pub use` in another file
  is not seen either. Needs the cross-file module tree (follow-up issue).

- An `impl Trait for X` where X or the trait is crate-private in another file is still
exported. Resolving that needs the cross-file symbol table.

## Follow-up: Rust exported across files (2026-12-03, issue #614)

### Asked

Close the two "Not covered" gaps above that need more than one file: an out-of-line
`mod x;` in a private module, and a `pub use` in another file. Also, a review of #604
found `rustReexport` too loose: it matched only the last segment of the use path.

### Found

- A parse result has no path (parse is per content-addressed blob), so the parser cannot
  know which module a file is. The cross-file join already lives in SQL, at query time:
  `rx` in `rustExportsSQL` resolves a `use` path to a module key (`modKey`, `srcRoot`,
  `modAt`) and joins on the `imports` table. This change reuses it. No second join.
- `rx` read `imports` without knowing whether a use was `pub`, and `mod x;` was not
  recorded at all.
- `rustReexport` took `other::imp::Foo` as a re-export of an inline `mod imp`.

### Decided

- The parser records the two missing facts in an optional `imports.kind` column (the
  `name_line` pattern: older rows read NULL). `pub_use` is a plain `pub use`. `mod` and
  `pub_mod` are an out-of-line `mod x;` at the top of a file (path `self::x`), private
  or plain `pub`. No new table, no new symbol rows. `TreeSitterVersion` goes to 7, so
  tree-sitter blobs parse again.
- `rustReexport` matches the full inline module path (after `self::` and `crate::`).
- `exported_api` applies the cross-file rule in SQL. A file is hidden when a private
  `mod x;` declares it, or a hidden module declares it (recursive, so `pub mod` below a
  private one is hidden). An item of a hidden file is exported only when a `pub use`
  (from a file that is not hidden) names its module and its name, or globs the module.
  Members follow their type. The use path is read with the helper `rustUseMod`, now
  shared with `rx` (it was inline there).
- `overFiles` also exposes the unfiltered tree as `t`, because the module tree needs
  files outside the `path` param. `imports` readers that do not want the mod rows
  (`top_imports`, `import_users`, `rx`, the callers join) filter on `importRow`.

### Built

`imports.kind`, `rustModDecl`, `rustUseMod`, `rustReexportsSQL`, `exportedSQL`, and the
`t` table in `overFiles`. Tests: the parser (kinds, full-path match) and
`TestExportedAPIAcrossRustFiles` (private mod, nested pub mod, pub use of one item, glob,
and a use whose last segment matches an unrelated item). They fail before the change.

### Cost of the Rust CTEs (2026-12-03)

The bench gate on the server held the first version: every `exported_api` call, any
language and any path, got slower, because the Rust CTEs read the whole tree and its
imports each time (tokio/src/sync 80 to 155 ms, etcd server 90 to 136 ms; crawl, parse
and RSS unchanged). Profile with `ahto query explain` found three costs: the CTEs cost
a fixed amount even when they read nothing (about 75 ms on README.md), the imports of the
crate were scanned three times (a recursive CTE and the CTEs that read it were
re-evaluated, not shared), and `imports` was read once per CTE.

Decided and built:

- `overRust` asks `Repo.HasFileExt` (one `EXISTS` over the tree files at the path) and
  `exportedAPISQL` leaves the CTEs out when the path has no `.rs` file. A SQL-only skip
  (an empty `crates` CTE) did not remove the fixed cost, so the check is in Go.
- On a Rust path the CTEs read only the crates (the `src` directories) of the `.rs` files
  in `f`, read `imports` once (`ri`) and are `MATERIALIZED`, so each runs once.
- `rustUseMod` takes the `super` parent from `dirOf(modKey(file))`, as `rx` does.

Measured on the server (tokio lake, one process per call, which includes about 150 ms of
start-up that both sides pay, p50 of 15 runs, load 12 to 20): tokio/src/sync 240 ms before
the change from #604, 305 ms with the first version, 268 ms now; README.md 216 ms before,
278 ms with the first version, 224 ms now. Without start-up the Rust path is about 1.3x
the old query, down from 1.9x. What is left is reading the crate's imports once.

### Resolved once, after parse (2026-12-03, bench gate, second round)

> Superseded in round six (2026-12-03): the derive described here ran at sync and wrote a `rust_hidden` table. It now runs lazily on the reader, on the first query that needs a tree, and nothing is persisted (see "Lazy derive, round six"). The rules and the covered cases below still hold.

The merge rule for parse and query changes is no slower than main on the bench. The
cheaper CTEs were still 1.3x main on Rust paths and README.md paid for the `HasFileExt`
lookup, so the cross-file answer moved out of the query.

Decided and built:

- A parsed blob is shared by every tree that holds it and the module layout differs per
  tree, so the answer is per tree. It is a derived read-model table, `rust_hidden`
  (`tree_oid, path, item`), written once per root tree. A row with `item ''` says the
  `.rs` file sits in a module hidden by a private `mod x;`. A row with an item name, or
  `'*'`, says a plain `pub use` elsewhere re-exports that item (or a glob) from the file.
  A row with an empty path and item marks the tree as done.
- `query.DeriveRustHidden` writes it from the imports, with the same SQL helpers the call
  resolver uses (`RustUseMod`, `ModKey`, `DirOf`, now in `src/query/rustmod.go` and
  aliased by `src/source`), so there is one resolver. `parse.Run` calls it when it ends
  (imports exist only after parse; `query.Derive` runs before it), also when nothing new
  was parsed, so a lake parsed before gets the table on the next `ahto parse`. It skips a tree with a `.rs` blob that is not
  parsed yet, so an unparsed tree is derived on a later run.
- The readers use one expression, `exportedIn`: the parser's `exported`, unless the file
  is hidden and no row re-exports the item. `exported_api`, symbol search and the search
  index all use it, which closes the search duplicate (#622). A tree with no rows answers
  as the parser's `exported`. `exported_api` is main's plain query again: no CTEs and no
  `HasFileExt` (removed).

Limit: a tree that is not in `tree_files` (a commit that is not a ref tip) has no rows
and answers as the parser's `exported`.

- A member written in another file than its type (#619) counts as exported only when its
  type is: the derive writes a row `'!' || type` for the path of each such member, and
  the reader tests it. The type is found by crate root and name.
- The reader tests uncorrelated sets of the tree's rows (`path IN (...)`), not a correlated
  `EXISTS` per symbol: the correlated form cost about 10 ms more on a path with no Rust.
- Later rules (#[path] mods, inline modules, re-export chains, a type by module path) belong
  in `rustHiddenSQL`, at derive time, not in the query.

### What the derive covers now (2026-12-03, round three)

> Superseded in round six (2026-12-03): the rules below still hold, but they run lazily on the reader (first query on a tree), not at sync, and nothing is persisted (see "Lazy derive, round six").

`rustHiddenSQL` writes rows for these rules, all at derive time, none in the query:

- a file in a module hidden by a private `mod x;`, also when the `mod` sits inside an inline
  module and when `#[path = "..."]` names the file (#620, #631);
- an item or glob re-exported by a plain `pub use`, through chains of re-exports and
  through aliases (`pub use a::B as C`) (#621, #630);
- an inline private module exported by a `pub use` in another file (row `'+' || start_byte`);
- the members (`impl`) of a crate-private type written in another file than the type
  (row `'!' || type`, #619).

`exported_api`, symbol search and the search index read them through one expression,
`exportedIn` (#622 is closed by that, so the ported search test lives in this PR).

### Reuse of rows across trees

> Superseded in round six (2026-12-03): the derive described here ran at sync and wrote a `rust_hidden` table. It now runs lazily on the reader, on the first query that needs a tree, and nothing is persisted (see "Lazy derive, round six"). The rules and the covered cases below still hold.

A blob is parsed once, but the layout answer is per root tree, so every tree that has
`.rs` files was derived again. `DeriveRustHidden` now builds a signature per tree (md5 of
the sorted `path:oid` pairs of its `.rs` files). A tree whose signature equals one that
already has rows copies those rows with one query and is not sent to `rustHiddenSQL`. Only
trees whose `.rs` files differ are derived. `TestExportedAPIAcrossRustFiles` checks it: a
commit that changes no `.rs` file keeps every answer.

Derive cost on tokio, one tree, about 200 ms: engine open 54, selection 14, signature
query 3, rules SQL 88, close 19, publish 21 (ms).

### Numbers (server, 8 cores, 2026-12-03)

Builds from origin/main at 1aed5711, this branch merged with it, and the stack top of the
search PR (#632, c26604094) merged with it. tokio lake and etcd lake (no Rust), 5 runs
each, medians; one process per MCP session, 30 calls per tool.

| Measure | main | this branch | stack top (#632) |
|---|---|---|---|
| tokio parse wall | 7.09 s | 7.30 s (+3.0%) | 7.13 s (+0.6%) |
| tokio parse max RSS | 597 MB | 664 MB (+11%) | 608 MB |
| etcd parse wall (no Rust) | 11.32 s | 11.28 s (-0.4%) | 11.43 s (+1.0%) |
| tokio sync of one commit that changes a .rs file | 2.35 s | 2.62 s (+0.27 s) | 2.36 s |
| exported_api tokio/src/sync p50 | 53 ms | 65 ms (+23%) | 214 ms (+304%) |
| exported_api tokio README.md p50 | 37 ms | 48 ms | 149 ms |
| exported_api etcd server/etcdserver p50 | 51 ms | 55 ms | 134 ms |
| exported_api etcd README.md p50 | 30 ms | 32 ms | 106 ms |
| explain_symbol, impact, get_file warm p50 | 1 to 2 ms | same | same |
| source_search, second distinct query on tokio | 49 to 53 ms | 66 to 68 ms | 202 to 209 ms |
| bench:mcp p50, count 10, 4 pinned cores | base | within 2% on every case | within 2% (one impact/warm outlier of +57% did not repeat: 1.50 against 1.50 ms in three paired reruns) |

The server was shared with other test runs, so p99 columns moved by 10 to 50% in both
directions and are not used. The parse of tokio sits at the 3% line. The sync is the cost
of deriving the one tree whose `.rs` files changed; reuse cannot help there, it helps
trees whose `.rs` files did not change. A non-Rust lake parses and answers as main.

The stack top (#632) gets its parse and sync cost back because it reads the rules with
CTEs at query time instead of the derived table, and pays for it at query time: every
`exported_api` and symbol search is 3 to 4 times main, also on a non-Rust path (etcd).
That is the cost the second-round gate rejected, so this PR keeps the derived table.

### Cutting the cost (2026-12-03, round four)

> Superseded in round six (2026-12-03): the derive described here ran at sync and wrote a `rust_hidden` table. It now runs lazily on the reader, on the first query that needs a tree, and nothing is persisted (see "Lazy derive, round six"). The rules and the covered cases below still hold.

Asked: the gate allows no regression against main, and round three measured tokio parse
+3.0%, parse RSS +11%, sync +0.27 s and exported_api +23%.

Found, with the tokio lake:

- The reader cost came from five subquery scans of `rust_hidden` per call. A tree with no
  rows (any non-Rust repo) paid nothing extra once the rows were read as constants, but on
  tokio the constants were the whole tree's rows (thousands of keys in the SQL text), which
  doubled a call (108 ms against 54 ms for main).
- The extra RSS was the derive's engine: it took the lake's default of half the machine's
  memory, and the parse's Go heap was still held when it opened.
- The sync cost is the fixed cost of one derive: open 54, selection 14, rules SQL 88, close
  19, publish 21 ms.

Built:

- `ExportedSQL` reads the tree's rows once, as constants, and a tree without rows uses the
  parser's plain `exported` (main's query). `ExportedSQLUnder` keeps only the rows whose path
  starts with the path of the call; `exported_api` passes its path. Search passes none.
- The derive opens its engine with a 128 MB limit, one query selects the trees and the rows
  of an equal twin tree, and the parse gives its heap back (`debug.FreeOSMemory`) before the
  derive opens.

Numbers (server, 8 cores pinned, load 10 to 27 from other jobs, builds interleaved per run,
medians of 5; sync is an incremental crawl of one commit that changes a `.rs` file into a
parsed tokio lake, a different method from the table above):

| Measure | main | before this round | after |
|---|---|---|---|
| tokio parse wall | 7.15 s | 7.51 s (+2.6%) | 7.36 s (+2.9%) |
| tokio parse max RSS | 585 MB | 651 MB (+12%) | 585 MB (0%) |
| etcd parse wall | 11.33 s | 11.59 s | 11.37 s (+0.4%) |
| etcd parse max RSS | 598 MB | 610 MB | 587 MB |
| tokio sync of one .rs commit | 0.42 s | 0.48 s | 0.51 s (+0.09 s) |
| exported_api tokio/src/sync p50 | 54 ms | 67 ms | 63 ms (+9 ms) |
| exported_api tokio README.md p50 | 41 ms | 43 ms | 35 ms |
| exported_api etcd p50 (both paths) | 61 and 33 ms | 64 and 33 ms | 61 and 32 ms |

Reached: parse RSS, and every non-Rust path (etcd and the README path on tokio) are at main.

Not reached, and why:

- tokio parse wall +0.2 s (+2.9%) and sync +0.09 s: this is the derive's fixed cost (about
  0.2 s on tokio, of which the rules SQL is 88 ms). The sync bench changes a `.rs` file, so
  its tree must be derived; skipping the derive for trees whose `.rs` files did not change
  is already done and cannot help it. Cutting it needs an incremental rules SQL over only
  the changed files' module scope, which reads the whole crate's `mod` and `use` graph
  anyway; left as a follow-up.
- exported_api on a tokio Rust path +9 ms (+17%): the rows of the asked path go into the
  SQL as constants, and that is the module rules at work, not a scan. A cache of the
  compiled condition per path would make repeat calls cheap; not built.

### Closing the last two gaps (2026-12-03, round five)

> Superseded in round six (2026-12-03): the sync cost described here (+0.09 s sync, +0.2 s parse) is gone: nothing derives at sync any more (see "Lazy derive, round six").

Asked: no regression for parse and query PRs, so close inside this PR the exported_api
+9 ms on a Rust path and the derive fixed cost (+0.2 s tokio parse, +0.09 s sync).

Found (tokio lake, server, 8 cores pinned, other jobs at load 10 to 130):

- The reader condition listed every row kind in one IN-list, so a path with many hidden files
  produced a long SQL and a long evaluation. `ExportedSQLUnder` was already cached per
  (tree, path) on the Repo, so the steady-state cost is the size of that condition.
- The derive's floor on one tree, from the profile spans (`rust.derive` and its children):
  engine open about 48 ms, selection 38 ms, rules 139 ms, close 25 ms, write 27 ms.
- A structural twin (skip the rules when the changed `.rs` blobs have the same imports and
  symbols, byte offsets included, as a parent commit's derived tree) was built and measured
  twice and removed: found among all derived trees it cost 380 to 420 ms per tree (more than
  the rules it saves), and scoped to the parent commit's tree with the fingerprints read by
  `blob_oid IN (...)` it still cost 59 ms when it hit and 85 ms when it failed. On the sync
  bench the second new tree fails it, so the total rose (370 ms against 245 ms). It does not
  pay, so it is not in the code. A line-diff skip ("no mod/use/pub line changed") is not
  safe: a comment that moves an inline module changes the `'+'||start_byte` rows.

Built: the reader splits the rows into four IN-lists (hidden files, re-exported items,
exported inline modules, private-type members) and drops a term whose list is empty; the
derive has perf spans (`rust.derive`, `.select`, `.rules`, `.close`, `.write`).
`TestExportedAPIAcrossRustFiles` now also covers a comment commit and a re-export commit.

Numbers (interleaved main, main2, new; the noise band is main against main2):

| Measure | main / main2 | this branch |
|---|---|---|
| tokio parse wall, two quiet rounds | 8.48 to 8.58 / 8.08 to 8.72 s | 8.23 to 9.00 s (inside the band) |
| tokio parse user CPU | 46.8 to 47.6 s | 47.2 to 47.9 s (+0.3 s) |
| etcd parse wall | 12.52 / 12.54 s | 12.56 s |
| tokio sync of one .rs commit (crawl+parse+derive) | 2.46 s / 2.46 s (band 2.40 to 2.52) | 2.69 s (+0.23 s) |
| exported_api tokio/src/sync p50 | 53 / 54 ms | 57 ms (+3 ms) |
| exported_api etcd p50 | 63 / 63 ms | 62 ms |
| MCP smoke (tokio, etcd) | 0 errors | 0 errors |

Reached: parse wall and CPU within noise on tokio and etcd; etcd exported_api at main.

Floor, not reached: the one-.rs sync is +0.23 s and exported_api on a tokio Rust path
+3 ms. The sync must derive the changed tree (a new tree cannot be answered without the
rules, and the twin shortcut costs more than it saves); the fixed cost is engine open 48 +
selection 38 + rules 139 + close and write about 50 ms. Making the rules incremental per
crate would cut at most the part outside the touched crate, and in tokio the touched crate
is most of the files; left out for that reason. The measurements on the loaded server have
about 0.05 s of noise on the sync and 5 ms on the reader.

### Lazy derive, round six (2026-12-03)

Asked: the owner's rule is no speed regression for parse PRs, and stability comes first.
Round five still added +0.23 s to a one-.rs sync. Take the Rust derive off the sync path.

Decided (option A): derive lazily. The reader runs `rustHiddenSQL` for one tree, on the
reader connection, on the first query that needs that tree's Rust rules. The rows are cached
per tree (`rustFull`, an LRU of 4 whole-tree row sets; `rustTree` keeps the per-path sets).
The first call is single-flight (`rustMu` plus a second check in `rustAll`), so eight
concurrent first calls derive once. Nothing is persisted: no `rust_hidden` table, no derive
call in parse, sync or storage. The derive SQL is the single copy. Option B (a background
pass after the sync commits) was not needed because the gate held.

Bug found and fixed: a snapshot can show the crawled files before their parse status is
written. Deriving then returned "no hidden items" and the empty answer was cached, so a
later query after the parse leaked a hidden member (`TestExportedAPIFirstQueriesRace` failed
under `-race -count 3`). `rustHiddenFor` now reports `ready=false` while any .rs blob of the
tree is missing from `parse_status`; nothing is cached then and the query answers as the
parser's `exported`. A tree with no .rs files is ready with no rows and that is cached.
After the fix the test passed `-race -count 5`.

Numbers (a Linux test host, 8 cores pinned, GOMAXPROCS=8, interleaved main, main2 and branch;
main2 is a copy of main and gives the noise band; load 9 to 17, so not perfectly quiet):

| Measure | main / main2 | branch |
|---|---|---|
| tokio parse wall, 5 rounds | 7.05 to 7.25 s | 7.09 to 7.25 s |
| etcd parse wall, 3 rounds | 11.23 to 11.45 s | 11.25 to 11.37 s |
| one-.rs sync, 5 rounds | 0.83 to 0.87 s | 0.84 to 0.88 s |
| exported_api tokio/src/sync, cached p50 | 51 to 52 ms | 54 ms |
| exported_api etcd server/etcdserver, cached p50 | 59 to 60 ms | 60 ms |
| first exported_api call, tokio | 98 to 110 ms | 216 ms |
| first exported_api call, etcd | 99 to 113 ms | 118 ms |
| MCP smoke, 150 calls over tokio and etcd | 0 errors | 0 errors |

The branch is inside main's band on parse and sync. The cost moved to the first
`exported_api` call on a new tree: about +110 ms on tokio (the derive), once per tree and
per server process; later calls hit `rustFull` and are at the cached p50. A tree with no
Rust (etcd) pays about +5 ms.

Method change: the sync bench no longer matches round five (2.46 s), so those sync numbers
are not comparable. Setup now: a local bare clone of tokio crawled as a `file:` path, one
commit appended that touches `tokio/src/sync`; each version parses its own base lake first
(the tree-sitter version differs between builds, so a shared lake would make the branch
re-parse everything).

### Rust warm-up on the head tree, round seven (2026-12-03)

Round six left the derive lazy, so the first `exported_api` on a new tokio tree cost 216 ms
against 98 to 110 ms on main. The ask: fill the `rustHiddenFor` cache from the head warm-up
that #652 added (`warmHeads`, e0c3b86c), single-flight with the lazy path, and not add to
the warm-up wait that a separate change is shortening.

Decision and build:

- No second warm-up. `Server.warmHeads` already runs after each sync in a goroutine; its
  last step is now `Engine.WarmRust`, after the head_reach warm-up. A query that arrives
  before it finishes takes the lazy path as before, so the warm-up wait and head_reach are
  unchanged.
- `WarmRust` calls `Repo.rustAll(ctx, tree)`, the same function the lazy path calls. It takes
  `rustMu` and checks the `rustFull` cache, so a query and the warm-up never compute the same
  tree twice; the second one waits for the first and reads its result.
- The tree comes from the `Repo.hf` head files #652 keeps (`hasExt(".rs")` skips repos with
  no Rust). A single-repo lake has no `hf` (ResolveHeads and IndexHeads skip lakes with fewer
  than two snapshots), so `WarmRust` falls back to `Head(ctx, "commit")` and `commitTree`.
  If a separate change moves IndexHeads after the wait, this fallback keeps it correct.
- `KeepFrom` carries `rustTree` and `rustFull` across syncs at the same snapshot, as it
  does for `hf`. The rows are a function of the tree and are cached only when ready.
- Non-head trees stay lazy.
- Test: `TestWarmRustFillsTheHeadTree` records no `rust.derive` span on the first
  `ExportedSQLUnder` after the warm-up and one span without it, with equal results.

2026-12-04, issue 819: `WarmRust` returned at the first `rustAll` error, so one repository whose
Rust rows could not be derived left every repository after it cold. Asked: carry on with the
next repository, report the failures, stop on context cancel, like `WarmHeads` in PR 817.
Found: the loop in `rustmod.go` was the only warm loop on main with this early return; the
caller in `source.go` already logs the returned error as a warning. Decided: collect the errors
(each named by the repository's display name) with `errors.Join`, keep going, and return the
context error first when the context ends. Not done: folding the four warm loops (`WarmHeads`,
the chain warm-up, `WarmAuthors`, `WarmRust`) into one helper. `WarmHeads` with the same fix
is still in PR 817, so the fold waits for it and is filed as a follow-up. Built:
`TestWarmRustContinuesAfterAFailingRepository` (a repository sorted first whose database is
closed, a good one after it; fails on the old code with "database is closed" returned unwrapped
and the good tree cold, passes now) with two hooks in `export_test.go`.

Numbers (a Linux test host, 8 cores pinned, GOMAXPROCS=8, interleaved main, branch and main2;
main2 is a copy of main and gives the noise band; load 10 to 19):

| Measure | main / main2 | branch |
|---|---|---|
| tokio parse wall, 5 rounds | 7.06 to 7.28 s | 7.07 to 7.26 s |
| etcd parse wall, 3 rounds | 11.32 to 11.53 s | 11.36 to 11.49 s |
| one-.rs sync, 5 rounds | 0.84 to 0.88 s | 0.84 to 0.86 s |
| exported_api cached p50, tokio, 3 rounds | 49 to 52 ms | 52 to 54 ms |
| exported_api cached p50, etcd, 3 rounds | 57 to 61 ms | 59 to 60 ms |
| first exported_api after warm-up, tokio | 66 to 82 ms | 77 to 85 ms |
| first exported_api after warm-up, etcd | 71 to 80 ms | 74 to 82 ms |
| head_reach warm-up log line, tokio (from start) | 578 to 912 ms | 582 to 892 ms |
| head_reach warm-up `took`, tokio | 92 to 104 ms | 89 to 100 ms |
| Rust warm-up `took`, tokio (after head_reach) | none | 100 to 119 ms |
| Rust warm-up `took`, etcd | none | 12 ms |
| RSS after warm-up, tokio | 458 to 481 MB | 522 to 538 MB |
| RSS after warm-up, etcd | 564 to 595 MB | 583 to 588 MB |
| MCP smoke, 150 calls per version, 3 rounds | 0 errors | 0 errors |

The first call after the warm-up is 216 ms in round six and 77 to 85 ms now, inside main's
band. The cost moved to a background step of about 110 ms on tokio and 12 ms on etcd, after
head_reach, so the head_reach wait is unchanged. The added cost is about +60 MB RSS on tokio
(the cached `rustFull` rows), none measurable on etcd. A query that arrives before the
step finishes still pays the lazy derive (about +110 ms once).

The one smoke error is `source_get_review {}` on etcd in round 3, on main, main2 and the
branch alike: the forge answered "rate limit is spent" (no GH_TOKEN), so it is not the branch.

Duplicates: one derive SQL, one `rustAll` for lazy and warm paths, one warm-up goroutine
(`warmHeads`); `headFiles.hasExt` is the only helper added.

### A tree not in tree_files is not ready, rounds eight and nine (2026-12-03)

Round eight removed a stray scratch archive, capped the per-path Rust row cache (`rustTree`) at 64
entries and moved the derive mutex into the cache shared across `KeepFrom`. Round nine fixed an
intermittent leak: after a docs-only commit `TestExportedAPIAcrossRustFiles` sometimes saw a
private module's items exported. The cause: `rustHiddenFor` read "no .rs file" for a root tree
that `tree_files` did not have yet (a sync shows the new head before the derive writes its
files), answered ready with no rows, and `rustAll` and `rustRows` kept that empty result for the
snapshot. A tree with no `tree_files` rows is now not ready and nothing is kept for it, so the next
query derives it. `TestRustRowsTreeNotInTreeFilesIsNotReady` forces that ordering (a crawled
repository whose tree was never derived) and fails without the fix.

### The flake was the test reading a transient state, round ten (2026-12-03)

`TestExportedAPIAcrossRustFiles` failed about 1 run in 15 under load at its "after a docs commit" step (`leak` and `member` answered exported). The server poller can swap in a state the crawl published before `query.Derive` wrote the new tree's `tree_files` rows (no files, not ready) or before the parse finished (one `.rs` file unparsed, not ready). Such a state answers as the parser does, by design (a partial result is never served as the derived one), until the next state. The code is right; the test queried before that next state. It now forces `refresh` after the crawl. Proof: 160 of 160 plain runs (four parallel loops), 50 of 50 with `-race`. `main` has no such test, so it cannot flake. The derive and warm path is unchanged, so no bench rerun.

### Search ranking reads the derived result, proven by a test (2026-12-03, issue 631)

Issue 631 asked whether `SearchSymbols` and the search index still rank by the parser's `exported` flag. They do not: both call `ExportedSQL`, the same `rustRows` path `exported_api` uses, with the same readiness rule, so no partial derived result is used. The ranking half was therefore already right on main (f5cd0969); no code changed. `TestSearchAgreesWithExportedAPIOnAnImplMember` now also covers the cross-file cases: an item in a file hidden by a private `mod x;` of another file ranks after the same name in a plain `pub mod`, and an item a cross-file `pub use` brings back ranks first, in `SearchSymbols`, in the index and in `exported_api`. With `ExportedSQLUnder` forced back to `s.exported` the test fails. Parse, query and the derive are untouched, so no bench or MCP smoke was needed.

### Still not covered

- A commit that is not a ref tip (its tree is not in `tree_files`) has no rows and answers
  as the parser's `exported`.
- `impl Trait for X` where X is a crate-private type in another file.
- Macro-generated items and `cfg`-gated modules are read as written.
- A tree is derived in full on the first `exported_api` query (about +110 ms on tokio),
  not incrementally; it is cached per tree in memory and not persisted.

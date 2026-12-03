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

### Still not covered

- `impl Trait for X` where X is a crate-private type in another file.
- `#[path = "..."]` mods, and `mod x;` inside an inline module.
- A `pub use` of an inline private module from another file, and re-export chains
  through a hidden file.

## Follow-up: module forms and private types (2026-12-03, issues #619, #620, #621, #630, #631)

### Asked

The three gaps #614 left in "Still not covered": an impl of a crate-private type in another
file (#619), `#[path]` mods and `mod x;` inside an inline module (#620), and a `pub use` of an
inline module of another file and chains of `pub use` through hidden files (#621). Two
leftovers of those, #630 (`pub use ... as Alias`, types matched by name) and #631 (the
children of a `#[path]` file), were taken in the same branch.

### Found

- All three live in the same SQL as #614 (`rustReexportsSQL`, `exportedSQL`); no second
  resolver is needed. `rustUseMod` already reads a use path, and an inline module is a module
  key like a file: the file's key, then the module path.
- `src/source/agenttools.go` had the directory expression `regexp_replace(x, '/?[^/]*$', '')`
  written out four times next to the helper `dirOf`. They now call `dirOf`.

### Decided

- #620: `rustModDecl` also records `mod x;` inside an inline module (path `self::a::x`,
  private when any module above is not plain pub) and `#[path = "f.rs"]` (the attribute value is
  the path). `modTarget` turns a row into the module key it is the file of: below the file's
  key, or the declaring file's directory plus the attribute value.
- #621: the parser records an item that is or would be exported inside an inline module as a
  `mod_item` import row (path the module, name the item or its type). `exportedSQL` exports a
  symbol whose `mod_item` module a `pub use` names, even in a hidden file. `rex` is now
  recursive: a `pub use` in a hidden module counts for what that module itself exports, so a
  chain through hidden files holds.
- #619: `rty` lists the crate's types with whether each is exported by the same rule, and
  `memberExportedSQL` exports a member of a Rust type only when its type is, or no type of
  that name is found in the crate (an outside type, as `impl Debug for Vec<T>`).
- #631: a file mounted by `#[path]` has its `mod x;` children read from its own directory,
  as Rust reads them (`pathkeys`, `pathBase`). The `#[path]` value is folded by `pathFile`
  (`./` and up to 8 levels of `../`), shared by `modTarget` and `pathkeys`.
- #630: `pub use a::Orig as Renamed` already re-exports `Orig`, because the item is the last
  segment of the path and not the alias; a test pins it. Matching types by path stays open.
- `TreeSitterVersion` goes to 8 (ADR 0047).

### Built

`rustModDecl`, `rustPathAttr`, `rustModItem`, `modTarget`, `rty`, `memberExportedSQL`.
Tests: the parser (inline `mod x;`, `#[path]`, `mod_item` rows) and
`TestExportedAPIRustModuleForms` (also: `../` one and two levels, `./a/./b`, `pub mod` with
`#[path]`, a cycle of glob `pub use`, a Go file left alone); they fail before the change.

### Bench gate: cost of the Rust CTEs (2026-12-03)

nevio-server bench held #629 at 2c8fd01: `exported_api` p50 on tokio `tokio/src/sync` was
513 ms against 54 ms on #623 and 21 ms on main, and 372 ms against 52 ms on etcd `server`,
which has no Rust. Found by ablation (one variant per change, 15 runs, p50):

- DuckDB did not share a CTE that is read several times: `t` (the whole tree) was evaluated
  once for each of `pathkeys`, `mods`, `uses` and `rty`. Marking the Rust CTEs `AS MATERIALIZED`
  took tokio from 426 to 102 ms and etcd from 259 to 74 ms.
- The `mod_item` EXISTS over `imports` for every symbol cost 28 ms on tokio; it now reads
  `mit`, the `mod_item` rows of the Rust files only, built once.
- The per-row `rty` subqueries (a regexp on the path per row, twice) are one grouped CTE `rt`
  and a join. The exported flag of each Rust symbol is computed once in `rsx`, over the Rust
  files of the path only; the final query takes `s.exported` for any other file, so a Go
  path reads no Rust CTE row.
- Result: tokio 89 ms, etcd 70 ms. Same rows as before the change.

The 423 to 391 rows on tokio are the #619 rule, as decided: the 32 rows are members written in
another file than their type, of a type that is private to the crate (`impl Link for Waiter`:
`as_raw`, `from_raw`, `pointers`, `Handle`, `Target`; `impl Future for Acquire`: `poll`,
`Output`; `impl Drop` of `Recv`, `RecvGuard`, `WaitersList`, `NotifyWaitersList`, `Inner`;
`fmt` of `State`; the loom test `OnClose` and `DropCounter`). None is reachable by a user of
the crate. Without the rule the count is 423, the same as #623. etcd has no Rust and no drop.

The #623 guard (no `.rs` file under the tree, skip the Rust CTEs) has not landed on the base
branch; the 20 ms left on a non-Rust path goes with it, and no second guard is written here.

### Still not covered

- A `#[path]` on a `mod x;` inside an inline module is resolved from the file's directory;
  Rust uses the inline module's directory. Known gap.
- `src/query` search ranking still reads the parser's `exported` alone.

### Follow-up: types by path (2026-12-03, issues #630, #631)

Asked: `exported_api` follows `pub use ... as Alias` and globs (#630), and a `#[path]`
file's own children are read from its directory (#631).

Found: the alias, the glob and the `#[path]` children were already done in the #619 to #621
branch and are pinned by `TestExportedAPIRustModuleForms` (`pub use ali::Orig as Renamed`,
`pub use cyc_a::*`, `elsewhere/real.rs` with `mod kid;`). The one real gap left was the type
match: a member of `impl Tr for S` looked up `S` by name in the crate, so with a private
`a::S` and a public `b::S` both impls were exported.

Decided: the type `rty` now carries its module (`mk`). An impl member matches the type of its
own module, the one its `use` names (`use crate::a::S`, or `use crate::a::S as T` then
`impl T`, resolved with `rustUseMod`), or the one its own path names (`impl Tr for
crate::a::S`; the parser now records that path as an `impl_path` import row, Rust
version 9, see below). Only when nothing is near does the old rule hold (exported when any type of that name is). No new
scan: the lookup is correlated and runs only for Rust members that have a container and a
same-named crate type; the main query and `rty` scan are unchanged apart from one column.

Built: `memberExportedSQL` and `rty` in `src/source/agenttools.go`; `rustImplPath` in
`src/parse/treesitter_lang.go`. The module-forms fixture gains `a.rs` to `j.rs`: `use` of a
private and a public `S` (`m1` false, `m2` true), same module with no `use` (`m3` false),
`use ... as` (`m4` false, `m6` true) and path-qualified impls (`m7` false, `m8` true). `m1`,
`m4` and `m7` fail on the name rule. Cost: after the bench gate on #629 the member rule is `memberRuleSQL`, read once per Rust
symbol in `rsx` (the Rust files of the path only), and the near test reads `uim`, the `use`,
`pub use` and `impl_path` rows of the Rust files built once, not `imports` per symbol. The
member rule still costs about twice #629 on tokio `tokio/src/sync` in the scratch bench (see
the PR); the gate has the number.

Still not covered: a glob `use crate::a::*` that brings the type in, and a `#[path]` on a
`mod x;` inside an inline module (resolved from the file's directory; Rust uses the inline
module's directory).

Version scope: the `impl_path` rows change only Rust, so the bump is per language.
`versionOf` (`src/parse/golang.go`) returns `RustVersion` (`TreeSitterVersion` + 1) for Rust
and `TreeSitterVersion` (still 8, as #629 left it) for every other tree-sitter language; the
stale check in `run.go` and the parser string in `treeSitterParser` both read `versionOf`.
Only Rust blobs parse again. Cairo shares the Rust visitor and so lacks `impl_path` rows
until its next re-parse; `exported_api` reads them for `.rs` files only.

### Search ranking (issue 622, 2026-12-03)

Found: `SearchSymbols` (`src/query/search.go`) and the in-memory `buildSymbols`
(`src/query/searchindex.go`) ordered by `NOT s.exported`, the parser flag alone, so an item
behind a private `mod x;` ranked as exported in search while `exported_api` said it was not
(two `probe` functions, one hidden: the hidden one sorted first by path).

Decided: one rule, not a second ranking path. The module-tree SQL moved from `src/source`
to `src/query/rustmod.go` (`RustReexportsSQL`, `RustMembersSQL`, `MemberRuleSQL`, `RustUseMod`, `ImportRow`, `PathBase`
and the path helpers, exported; the one copy, `src/source` keeps none) and both `exported_api` and the two search readers use it.
The rank signal is the same (`exported` before not); only its value is now the cross-file
one. The SQL path and the index path share the one fragment, so they still agree
(`TestSearchIndexMatchesSQL`).

Built: the move, the two readers, and `TestSearchRanksRustExportedAcrossFiles`, which
fails before (hidden `probe` first in both the SQL and the index) and passes after.
Cost: search now evaluates the module tree CTEs over the head tree; they filter on `.rs`
files first. Not measured on a large crawl (tokio, golang/go).

Member rule in search (restack on #634, 2026-12-03): a member written in another file than
its type is exported only when that type is. `exported_api` reads it from `rsx`; the search
reads the same `MemberRuleSQL` inline through `SearchExportedSQL`, only for the matched
symbols, so search and `exported_api` agree on an impl member
(`TestSearchAgreesWithExportedAPIOnAnImplMember`).
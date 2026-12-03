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

Numbers (server, tokio lake, one process per call with about 150 ms of start-up, p50 of 15
runs, load 25 to 50, main against this branch): exported_api tokio/src/sync 247 against 257
ms, tokio/src 257 against 262, README.md 216 against 223. Parse of the tokio lake, wall,
3 runs: main 3.21 to 3.25 s, this branch 3.46 to 3.64 s (the derive of one tree, about
0.25 s: the imports query and one parquet write). golang/go has no Rust tree, so the derive
reads `tree_files` once and writes nothing; it was not timed.

### Still not covered

- `impl Trait for X` where X is a crate-private type in another file.
- `#[path = "..."]` mods, and `mod x;` inside an inline module.
- A `pub use` of an inline private module from another file, and re-export chains
  through a hidden file.

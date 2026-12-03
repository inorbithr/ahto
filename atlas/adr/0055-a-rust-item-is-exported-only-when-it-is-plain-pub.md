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

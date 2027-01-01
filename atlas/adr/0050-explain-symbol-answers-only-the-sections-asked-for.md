---
kind: adr
number: 50
title: explain_symbol answers only the sections asked for
status: accepted
date: 2026-12-03
public: true
summary: "explain_symbol takes an optional section list and builds only those sections; empty answers every section as before. A test row says its calls apart from references."
---

## Context

`explain_symbol` answered all ten sections (definition, doc, caller, callee, reference,
test, history, owner, co_change, security) on every call. An agent counting the calls to
one function needs the caller and test sections only, and one asking where a symbol is
defined needs definition only, yet each paid for the commit history, the co-change count
and the security scan too. In a benchmark on golang/go the call-count question cost about
25k input tokens with `explain_symbol` against about 4k with plain grep (study 0009).
The measured change is in study 0009, "explain_symbol answers only the sections asked
for (2026-12-03)": `url.ParseRequestURI` with `limit=500` went from 133,154 bytes to
1,488 with `section=caller,test`.

The `test` section groups uses by test function and wrote `N use(s)`, which mixes calls
and references, so a call count could not be read from it.

## Decision

- `explain_symbol` gets `section`: a comma or space separated list of section names.
  Empty answers every section, unchanged. A name that is not a section is refused with
  the list of valid names (`sectionsOf` in `src/source/agenttools.go`).
- Skipping is in the SQL, not only on the rows: `u` is built from the branches asked for,
  and the tables only unasked sections read are not added. The first-parent change history
  (`h`, `v`, `w`, `x`, `sc`) is built only for history, owner, co_change and security; the
  commit bodies only for history; the all-history changes (`ha`) only for co_change with a
  path; `callers` only for caller and test; `refs` only for reference and test.
- `not_found` and `more` rows still appear when relevant.
- A test row keeps `N use(s)` and, only when some of the uses are references, appends
  ` (M call(s))`. A row with no reference reads as before, so `section=caller,test`
  gives the call count: the caller rows plus the calls of each test row.
- `explain_change` does not take `section`: its sections for a diff differ, and for a name
  alone its description points at `explain_symbol`.
- `listItems` is the one splitter of a comma or space list; `addChange`'s `paths` uses it
  too.

## Consequences

- An answer to `section=caller,test` skips the history, which is the costly part of the
  query on a large history, and has at most the rows of those two sections.
- The default answer is unchanged except that a test row with references gains the
  ` (M call(s))` suffix.
- The call count is: callers (non-test) plus, per test row, the calls it says, or its
  `N use(s)` when it says none.
- Tested in `TestAgentTools`: a section list returns exactly the rows the full answer has
  for those sections, an empty list equals the full answer, an unknown name is refused,
  and not_found stays.

## Amendment, 2026-12-05: the member section

- `section` also takes `member` (or `members`, `method`, `methods`, any case): one row per
  method and field of the type the name resolves to, with the declaration line as written.
  A Rust method exported only through a trait impl says ` (in a trait impl)`.
- The member section is answered only when asked for. An empty `section` answers every
  other section as before, so the default answer does not grow by a type's members.
- The rows come from `mb` (`addMembers`): the symbols whose container is a type the name
  defines, through `addSymbols`, and `mbt`, their files' lines. Both are built only when the
  member section is asked for. Tested in `TestAgentTools` and `TestExportedAPIRustModuleForms`; the
  bench run is in Study 0009, "A type's members in `explain_symbol`".

## Amendment, 2026-12-29: a shorter default answer

Diagram: art-3e8ded40566ece8c5706 (artifacts/diagrams/explain-symbol-several-names-code-section-history-on-request.json)

An empty `section` no longer answers every section. It leaves out `history`, `owner` and `co_change`, which read the
history and are most of a long answer (`askedSections` in `src/source/agenttools.go`). They come when `section` names
them, or with `section=all`. `member`, and the new `code`, still come only by name, also not with `all`. The last row of
an answer that asked for no section names what was left out. This replaces the sentence above that an empty `section`
answers every other section. The reasons and the times are in study 0157 and ADR 0061.

## Amendment, 2026-12-29: history and owner go on where a file was moved

Diagram: art-062294aa7c0c9fc36fcb (artifacts/diagrams/history-follows-a-moved-file.json)

The history of a definition ended at the commit that put its file at the path it has now, and that commit's author
was named as an owner. golang/go moved `src/pkg` to `src` on 2014-09-08, so ahto named the author of that move for
functions like `SplitN` in `src/bytes/bytes.go`, last changed by someone else in 2011.

- **What is a move.** A first-parent commit that adds the path and deletes another one with the same blob id. When it
  deletes several with that blob, the one with the same file name, and none when that does not leave exactly one. A copy
  that leaves the file in place is no move. An old path counts back to the commit that added it: what stood there before
  was another file. At most 16 moves of a file are followed (`spans` in `src/query/moves.go`).
- **What the answer says.** The `history` rows go on at the old path, each with the path of its commit. The move itself
  is no change of the symbol. `owner` counts the changes on all of these paths.
- **Not followed.** A file that is moved and edited in one commit: which file it was is then a guess. Its history starts
  at that commit, as before. `symbol_history`, `impact`, `explain_change` and `ahto history` do not follow moves.

Measured on golang/go with its whole history, 60 functions of `src` picked by hash, 0.2.19 and this change in turn on
clones of one lake: 4 have a longer history and 11 other owners, none a shorter history, no errors. The owners that
changed are the ones the older history names. `section=history,owner`, 54 names after 6 to warm up: middle 65 ms before,
83 now; nine of ten 93 and 120; worst 411 and 321. The security section
reads the older paths too when a fix changed one of the files, and an answer with all sections has it: with this change alone
one name with all sections took about 190 ms on golang/go, before it about 146. ADR 0061 (2026-12-30) takes that back.

nodejs/node with its whole history (551,743 file versions), the same way: 1 of 60 has a longer history and another owner;
middle 85 ms before, 95 now; nine of ten 144 and 162; worst 291 and 277. Names that stand in many files, one question
each with 20 rows a section, before and now: `toString` (76 files) 329 and 367 ms, `constructor` (775) 201 and 203,
`main` (1,135) 179 and 178, `run` (247) 140 and 179, `get` (246) 97 and 99, `Init` (133) 194 and 235.

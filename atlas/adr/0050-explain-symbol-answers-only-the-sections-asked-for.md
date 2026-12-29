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

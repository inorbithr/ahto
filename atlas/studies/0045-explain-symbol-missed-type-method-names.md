---
kind: study
number: 45
title: explain_symbol missed Type.Method names, named a tool that does not exist, and listed tests as callers
status: done
date: 2026-12-02
public: false
summary: "An MCP retest of main at 0c72dda found four faults in explain_symbol (issue 305). name Server.Call answered not_found because the name was compared whole to the symbol name, with no split of the method's type. The not_found detail named search_code, and the tool is source_search. Test files were listed as callers and again under tests. A wrong arg with no repository answered needs a repository. Each is fixed with a test that failed before."
---

## What was asked

Issue 305: make `explain_symbol` resolve `Type.Method`, name the right tool in its
not_found row, keep test files out of the callers, and check the args before the
repository.

## What was found

- **Type.Method.** `nameMatch` (src/source/agenttools.go) compared `name` whole to
  `symbols.name`, and the container only through the `container` param. The code has not
  changed since 73d7c8a (2026-11-27), and `git diff 895d603..HEAD` shows no change to the
  lookup, so no commit regressed it. The 2026-11-29 retest passed `container` and `name`
  apart, or the answer came from a different path; the git history gives no other cause.
  `symbol_history` and `similar_code` share `nameMatch`, so they had the same gap.
- **search_code.** The only mention was the not_found detail in `explainSymbol`; a search of
  the tree found no other. The tool is `source_search`.
- **Tests as callers.** The caller section ordered tests last but did not drop them, and
  the test section already lists them from the same `callers` and `refs` tables.
- **Argument order.** `Builtin.check` (src/function/builtin.go) tested the repository
  before `checkArgs`, so the message that names the args the function takes never showed.
- **Declaration line.** The history section and `symbol_history` printed `s.start_line`,
  the line of the doc comment, where the definition section uses `query.DeclLineSQL`
  (issue 294).

## What was decided

- One helper, `symbolName`, gives the name and container for `nameMatch` and `addHistory`:
  a leading star of the container is dropped, and `Type.Method` is split at its last dot
  into the container (the segment before it) and the name, unless a container is given.
- The caller and reference sections drop paths the existing `isTest` predicate matches;
  the test section keeps them.
- `check` validates the args first.
- The history rows read `DeclLineSQL`; the change detection still compares `start_line`.

## What was built

The changes above, with tests in `src/source/agenttools_test.go` and
`src/function/builtin_test.go`, each failing before the change. Live proof is in the pull
request.

## Follow-up: four gaps from the review (2026-12-02)

Found:

- `pkg.Func` split into container `pkg` and name `Func`, but plain functions have no
  container, so it answered not_found. No package symbol is indexed, so the only package
  evidence is the directory of the file.
- `name: "A.Run", container: "B"` looked up `Run` in `B` and dropped the prefix.
- `T..Run`, `.Run` and `T.` were either widened to any container or taken whole.
- The `T.Run` test compared only the row counts, and `symbol_history` and `similar_code`
  had no dotted-name case. C++ stores the last `::` segment as the container
  (src/parse/treesitter_lang.go), so `::` is a separator for the indexed languages too.

Decided:

- `symbolName` also answers whether the container came from the name only. Then the match
  has three tiers: the container (as before); else a plain function in a directory named
  `pkg`; else the plain function anywhere. A tier is used only when the one before it
  finds nothing in the tree. An explicit container never falls back.
- `::` is read as `.`. A name with an empty part, and a dotted name whose prefix is not
  the given container (a `*` before it is ignored), are refused with InvalidArgument,
  once, in `agentQuery`, so every agent tool refuses them the same way.
- The same condition (`symbolCond`) serves the definitions, the callers and the history,
  so the three cannot differ.

Built: the above in src/source/agenttools.go, with tests that compare whole rows (T.Run
against Run in T, `a.Open` against Open in `pkg/a`), the fallback tiers, the refusals for
all three tools, and dotted names for `symbol_history` and `similar_code`.

## Follow-up: second review (2026-12-02)

Found: the first follow-up's history query read the tree `f` without adding it (the
history tool registered only `h`), the "any Func anywhere" tier hid a wrong prefix, the
tier choice ignored `path`, and the directory-suffix idiom was written five times. The
earlier targeted test run was a subset; the full package is the proof.

Decided and built:

- The fallback to the bare name is dropped. `pkg.Func` is a container match, else the plain
  function in a directory named `pkg`, else not_found with a hint (no type or directory
  `pkg` holds `Func`; call again with name `Func` to search everywhere).
- One CTE, `rule`, decides it once per call, in the tree at the commit and inside the
  `path` param. Every row of explain_symbol, symbol_history and similar_code carries it in
  one `matched` column: name, container, directory, or none. The history reads older
  versions, but the tree at the commit decides the rule, so a function deleted since is
  found by its bare name or its type, not by `pkg.Func`; the `name` param says so.
- `underDir` is the one helper for "equals a directory or ends in it as a segment", used by
  the rule, the callers and the references; `inPath` is the one path-scope condition.
- CI lesson (2026-12-02): the first push of this follow-up failed `check` with "incorrect argument count": the
  rule CTE and the directory branch of `symbolCond` bind the container three times through
  `underDir`, which repeats its `?`. Fixed by passing the container for each placeholder. The
  local run before the push had not run the whole package with the `duckdb_arrow` tag; every
  proof run now names the tag. Tests that compare two spellings of one symbol drop the `matched`
  column first (`plain`), since it differs by design.
- Third review: symbol_history with an unknown prefix answered nothing, unlike the other two tools.
  It now answers one row: change `not_found`, the same hint in `subject`, `matched` none. The
  test that locked in the empty answer asserts the row (it failed before the change with
  "symbol_history nosuchpkg.Open = [], want one not_found row with the hint"). A path scope
  that holds no `a.Open` answers the same row. Race run: `go test -race -count=1 -tags
  duckdb_arrow ./src/source/ ./src/function/ ./src/protocol/...` passed.

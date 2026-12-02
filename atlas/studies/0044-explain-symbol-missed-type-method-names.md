---
kind: study
number: 44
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

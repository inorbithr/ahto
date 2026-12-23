---
kind: study
number: 151
title: check affected succeeds only when it knows
status: built
date: 2026-12-23
public: true
summary: "ahto check affected ended with success when it found no test for a code change. It now ends with exit 3, not sure, and CI runs the whole suite. A second part measures why tests are missed in flask, bytes and gin, and what two fixes would gain and cost; they are not built."
---

# What was asked

Diagram: art-52800422e1067756680e (artifacts/diagrams/check-affected-success-only-when-it-knows.json)

`ahto check affected` must never end with success when it does not know whether a test covers the change. Then: find why it misses tests, by class with counts, and propose fixes before building any.

# What was found

On 2026-12-23, with ahto v0.2.11 and public projects, one function was broken at a time and the failing tests were compared with the tests the command picked. In flask, bytes, gin and a fourth project it often left out a failing test; in cobra, the control, it left out none. Where it found no test it printed "no tests reach this change" and ended with exit 0, so a CI read that as a pass.

# What was decided

- Exit 0 means a known test covers each changed file that is not documentation, or only documentation changed.
- Exit 1 stays a failed test, or an error.
- Exit 3 is new: `ahto check affected: not sure: <reason>; run the whole suite`. It is given when a changed code, test, build or config file has no planned test, when `relevant_tests` names a test the command cannot run, and when the change cannot be asked about at all. Tests that can be run are run first.
- A job that passes without running a test is not sure too. `go test` says `[no test files]` or `[no tests to run]` for a package; `cargo test` says `running 0 tests` for every target. It counts as passed, not failed, and the package is named. A Go benchmark covers no file, since `go test` does not run it.
- "Covers" is asked for each changed file, from a new column `reaches` of `relevant_tests` (`reaches=yes`). A test listed only because it is in the directory of the change covers nothing.

# What was built

- `relevant_tests` takes `reaches`, default `no` (`src/source/agenttools.go`).
- `PlanTests` answers the reasons it is not sure, and reads deleted files (`src/check/affected.go`).
- `check affected` ends with exit 3 and says why, also with `--dry-run` (`cli/check_affected.go`).
- `RunJobs` reads each job's output for tests that did not run (`src/check/jobs.go`, `watchTests`).
- `docs/checks.md` says what each exit code means and how a CI uses it; `docs/commands.md` and `docs/querying.md` follow.

What this does not catch:

- Coverage is per file, not per function. A file with one covered and one uncovered changed function still ends with 0.
- A change some tests reach, while the test that would fail is not among them, ends with 0. The classes below are how that happens.
- `src/filerole` calls `security.go`, `history.py`, `changes.go` and code under `examples/` documentation, by name. `check affected` also asks the language type, so it does not treat such code as documentation; the roles themselves are unchanged.
- A pytest test id built from a helper function, a linked `conftest.py` row and a cargo name filter that matches no test can end wrongly, as before this change.
- A test that calls `t.Skip` counts as passed.
- A Go test behind a build tag that is off, in a package where another named test does run, is not noticed: `go test` reports the package as passed.
- `--dry-run` runs nothing, so it cannot know that a command would run no test.

# Why tests are missed

Method: 40 flask, 30 bytes and 30 gin changes, one broken function each, with the failing tests. 54 of them left at least one failing test out: 1,832 test ids in all (flask 1,445, bytes 232, gin 155). Each was put in one class from the symbol and call tables of the same commit. Call paths are followed by name only, so the "in between" counts are an upper bound.

| Class | flask | bytes | gin | All |
| --- | --- | --- | --- | --- |
| No path by name: the language or a library calls the code (`__call__` through WSGI, a property, a callback, an operator, a function kept as a value), or more than 15 calls | 631 | 18 | 38 | 687 |
| One or more calls between the test and the changed function | 350 | 31 | 116 | 497 |
| Only through a pytest fixture | 416 | 0 | 0 | 416 |
| The test is written by a macro, so it has no symbol | 0 | 157 | 0 | 157 |
| A special (double underscore) method called by the language | 29 | 0 | 0 | 29 |
| The changed code is inside a macro body, so it has no symbol | 0 | 25 | 0 | 25 |
| Name in the test's text, but no call row | 11 | 0 | 0 | 11 |
| The test calls the name itself and was still left out | 8 | 1 | 1 | 10 |

The fourth project (test files, not test ids) was not classified.

## What following more would gain and cost

"Found" is the share of the missed tests a fix would add. "Run" is the share of the project's test functions picked, mean over the cases with a miss. Name-only, so both are estimates and not the resolver's own answer.

| Follow callers to depth | flask found / run | flask with fixtures | gin | bytes |
| --- | --- | --- | --- | --- |
| direct (today) | 1% / 0% | 1% / 0% | 1% / 2% | 0% / 2% |
| 2 | 4% / 1% | 5% / 1% | 11% / 8% | 5% / 9% |
| 3 | 23% / 5% | 24% / 7% | 18% / 16% | 10% / 22% |
| 4 | 24% / 5% | 49% / 11% | 45% / 24% | 11% / 29% |
| 6 | 27% / 7% | 53% / 15% | 65% / 35% | 14% / 44% |
| 15 | 28% / 8% | 54% / 16% | 75% / 42% | 14% / 48% |

Going only through names defined once keeps the run small and finds little (5% in flask and gin). Allowing names defined up to three times gives, at depth 4, flask with fixtures 46% / 8% and gin 29% / 13%.

## Proposed, not built

1. Follow callers to a bounded depth of 4, with the same matching as today's one step. Class of 497.
2. Take a pytest test's parameters as calls of the fixtures with those names, in the same file or a `conftest.py`. Class of 416. It gains almost nothing alone: the path goes on through calls, so it needs the first.

Both widen what runs; neither makes the answer complete. Not proposed here: running a whole Rust test target when its tests are written by a macro (157), and reading a Python property as a use.

# Evidence


Proof, 2026-12-23:

- `go test ./cli ./src/check ./src/source ./src/protocol ./src/filerole` passed on the branch merged with main at `a03e076e`, on Linux; golangci-lint 2.15.0 on the three changed packages reported 0 issues. The same tests passed on macOS before the merge.
- The new command tests fail on the old code: it ended with 0 where 3 is expected (no test at all, directory tests only, code named as documentation, a build file, a removed file, a test no job runs, and dry runs), and a diff with no line ranges asked about no path. The new `PlanTests` tests do not compile against the old signature.
- The 54 flask, bytes and gin changes with a missed test were run again with `--dry-run`. Exit 3 in 27: flask 17 of 24, bytes 6 of 16, gin 4 of 14 (with the cases that no test reached: all 23 of them now end with 3). Exit 0 in the other 27. In most of those some failing test was picked, so a real run ends with 1; in 5 none was, so a run still ends with success although tests fail (flask 1 case, bytes 4). Those need the second part.
- Speed, median of 6 benchmark runs on a loaded Mac, old to new: an uncached `relevant_tests` answer took 16.7 to 100.3 ms before and 15.2 to 85.3 ms after, with allocations within 1 percent or lower, so no slowdown is seen. A cached answer stayed about 2.3 to 2.6 microseconds and grew by 416 B and 3 allocations, for the new column. `PlanTests`: 845 to 867 microseconds, 3,651 allocations both times.

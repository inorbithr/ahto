---
kind: study
number: 53
title: The head warm-up stopped at the first repository whose head did not resolve
status: done
date: 2026-12-04
public: false
summary: "Engine.WarmHeads walked the repositories in id order and returned at the first one whose head did not resolve. Every repository sorted after it kept an empty head_reach for the first query to fill, the rows inherited from the previous lake version stayed in memory, and source.Server.warmHeads returned before the Rust rows were warmed. It now walks every repository, returns the errors together and drops the inherited rows; warmHeads logs the error and goes on. A test that crawls a repository with an unresolvable head before a good one fails on the old code and passes on the new."
---

## What was asked

While looking at what the first calls after a restart still pay for (RFC 0043, ADR 0060),
check that the head warm-up loads every repository's `head_reach`, and that one
repository's failure cannot leave the others to the first query.

## What was found

Read on main at the time of writing (2026-12-04):

- `src/query/heads.go`, `Engine.WarmHeads`: for each repository id, in sorted order, it
  called `headReach`, and on an error it returned that error at once. The line that drops
  `headPrev` (the rows inherited from the previous lake version) came after the loop, so
  it did not run either.
- `headReach` resolves the head through `head()`: the default branch's ref, peeled to a
  commit in the lake; else a detached head; else the only crawled tip. A repository whose
  default branch points at a commit the lake does not have, and which has more than one
  crawled tip (for example one crawled with a branch selection that leaves the default
  branch out), has no head and `head()` answers not found.
- `src/source/source.go`, `Server.warmHeads`: on any error from `WarmHeads` it logged and
  returned, so the Rust rows, warmed next, were not loaded either.
- Repository ids are time ordered, so the repository crawled first is walked first: one
  such repository added early leaves every later one unwarmed.

The cost of an unwarmed repository is the walk itself, paid by the first head-form query
on it while it runs beside the rest of the warm-up (ADR 0060 measures the first calls).
Whether a repository on the demo's lake hits this path was not checked.

## What was decided

- Keep walking: one repository's head is that repository's problem. Each error is kept
  and `WarmHeads` returns them together with `errors.Join`, so the caller still sees them.
- Drop `headPrev` whatever happened, since it belongs to the previous lake version.
- A cancelled context still stops the walk at once; that is a shutdown, not a repository
  fault.
- `warmHeads` logs the error as a warning and goes on to the Rust rows. It returns early
  only when its own context has ended.
- Not chosen: skipping the error silently. The warning is the only sign that a
  repository's head does not resolve, and the first query on it still answers the same
  not found.

## What was built

- `src/query/heads.go` and `src/source/source.go` as decided above.
- `src/query/heads_warm_test.go`, `TestWarmHeadsFailingRepoDoesNotStopOthers`: crawls a
  repository whose default branch moved past the crawled `dev*` branches (two tips, head
  not in the lake), then a good repository that sorts after it. It checks that
  `WarmHeads` returns an error, the good repository is filled, the inherited rows are
  gone and `commits_of(good, 'head')` answers its 2 commits. It fails on the old
  `heads.go` and passes on the new one.
- ADR 0060 has a consequence describing this.

## Follow-up: one loop for the warm-ups (#822, 2026-12-05)

Asked: fold the warm-up loops (WarmHeads, the chain warm-up, WarmAuthors, WarmRust) into one
helper after #817 and #827 made "a failing repository does not stop the others" the rule.

Found (grep of `func Warm` in `src/`, 2026-12-05): no existing per-repository loop helper.
Three loops had the same shape: `WarmHeads` (over repository ids), `WarmRust` (over
repositories) and the chain warm-up in `source.warmHeads`. `WarmAuthors` is one repository's
read; its loop in `source.indexHeads` runs the repositories in parallel on purpose (the
warm-up wait measured 190 ms more when it ran serially, 2026-12-03), so it is not the same
loop and was left alone.

Decided: `query.WarmEach(ctx, items, fn)` in `src/query/warm.go`. It runs fn serially, keeps
each error, goes on, stops at once on cancel and returns the context's error (an error from
fn during a cancel is dropped), else the errors joined. Each caller keeps its own skips,
error wrapping and log lines inside fn. `WarmHeads` still returns before clearing `headPrev`
on cancel, as before.

Built: `warm.go`, `warm_test.go` (`TestWarmEach`: a failing item does not stop the others;
a cancel stops the loop and hides the item's error); the three callers use it. The tests of
#817 and #827 pass unchanged.

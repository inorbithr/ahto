---
kind: rfc
number: 40
title: The self-review suite senses, ranks and files ahto's own backlog
status: draft
date: 2026-12-01
public: false
summary: "A read-only self-review runs four sensing passes over a target repository through ahto's existing built-ins and lake (hotspots, duplicate code, weak tests, security/perf), normalizes and weights them into one ranked list keyed by signal+file+symbol, and upserts the top items as evidenced tasks in the PRD 0004 task tree — so re-runs update in place and a landed fix drops its item when the signal clears. No new analysis engine, no new MCP surface, no code changes made by the engine."
---

## Problem

PRD 0010 asks for one standing, ranked, evidenced answer to "what should ahto improve next,"
built from signals ahto already produces, filed as trackable work, and re-measured after a fix.
This RFC specifies the engine (sensing + ranking + filing) only. The build arm is out of scope.

## Design

### Shape: built-in sensing, orchestrated by one command

The four passes read the lake and the security service, which the **Go built-ins** already reach
(`hot_files`, `impact`, `explain_symbol`, the DuckDB engine, `security_list_findings`). A WASM
guest function sees only `read_blob`/`query`/`log_line`, so it could compute the SQL signals but
not the security pass. Decision: implement sensing as **built-in Go**, in a new `src/selfreview`
package, composed from the existing built-ins rather than re-deriving them (ADR to follow). The
suite is exercised two ways, both the same code path:

- `ahto self-review [--repo <id>] [--write-tasks] [--top N]` — prints the ranked list; with
  `--write-tasks` it files/updates tasks. Default repo is ahto's own.
- a scheduled run (nightly) calls the identical path with `--write-tasks`.

No new MCP tool: the backlog is read back through the existing `task_*` tools.

### The four sensing passes

Each pass returns `[]Finding{ Signal, File, Line, Symbol, Score float64 (raw), Evidence []Row,
Query string }`. Every Finding carries the exact built-in call (name + args) that produced it — an
item without evidence rows is dropped, the same discipline as the compare-evidence rule. The
passes **compose ahto's existing built-ins** (`src/source/builtins.go`, `agenttools.go`); none
re-derives a signal the lake already answers (owner's unify rule).

1. **Hotspots (churn × complexity).** Compose `hot_files` (columns `path, commits, authors,
   lines, last_time`; the churn axis) with `largest_functions` (`path, name, lines`; the
   complexity axis), joined per file. `raw = z(commits) * z(max_function_lines)` so a file that
   is both busy and intricate sorts first. Neither built-in is reimplemented; the pass runs both
   and multiplies the normalized columns.
2. **Duplicate / parallel code.** Compose `duplicate_functions` (columns `body_hash, copies,
   lines, places`; exact body-hash collisions, already `ORDER BY copies*lines DESC`) as the
   primary signal, and confirm/centre each cluster with `similar_code`/`impact` on its first
   place. `raw = copies * lines` scaled by the cluster's centrality. Exact-signal only in this
   cut — near-duplicate is a noted later pass — so it never cries wolf.
3. **Weak / missing tests.** Take `exported_api` (columns `path, kind, name, container, line,
   documented`; every exported symbol) and, for each, read `explain_symbol`'s "tests that reach
   it" section: a symbol with an empty tests section is untested. `raw = z(impact)` (callers /
   dependents) so the untested code the most things rely on sorts first. Composes two agent
   tools, writes no new coverage SQL.
4. **Security + perf regressions.** `security_list_findings` + `security_get_posture` mapped to
   findings with their own severity as `raw`; `todo_comments` and `parse_errors` fold in as
   low-weight hygiene signals. Perf: if a bench-regression table is present in the lake it is read
   the same way; if not, the pass yields only the security/hygiene findings and says so (honest
   about the thin signal rather than inventing one).

### Ranking

Per signal, min-max normalize `raw` to `0..1`, multiply by a per-signal weight (configurable;
defaults sum to 1: hotspots 0.3, tests 0.3, security/perf 0.25, duplicate 0.15). **Dedupe and
stack by `file:line`**: a line that is both a hotspot and untested gets both contributions, so
compounding problems rise. Output is one ordered `[]Ranked` with the component scores shown, so a
human can see *why* an item is where it is.

### Filing into the PRD 0004 task tree

A stable **key** per finding = `selfreview:<signal>:<file>:<symbol>`. Keys are unique: when two
findings would share one (a rule id, a tag or `parse-error` repeating in a file, an overloaded
name), only those get a salt, a short hash of their detail, then the line, then their position;
`File` refuses a list with a duplicate key. Keys are unique within one repository, not across
repositories: the epic is shared, so every list and reconcile is scoped to the run's repository
id (the task service filters on it, and `File` also skips any task of another repository). A run
for repo B therefore never closes or updates repo A's tasks, and two repos with the same path each
get their own task. On a `--write-tasks` run:

- ensure a `self-review` project/epic exists (created once);
- for each top-N ranked item, **upsert** a task under it keyed by the stable key — create if
  absent, else update score/evidence/body in place (no duplicate on re-run); evidence rows and the
  query string attach as the task's evidence;
- **reconcile**: any open `self-review:*` task whose key did not reappear in this run, and whose
  signal's pass completed (no error, no list limit or probe cap reached), has had its signal
  clear — mark it done with evidence "signal cleared on <date>: <key> no longer appears in the
  self-review run". No old score is stored: the score is relative to the rest of the run (min-max),
  so it is left out of the task body too, and a stable finding is not rewritten on every run.
  This is the close-the-loop mechanism: a landed fix that removes the signal retires its own
  task. A task of an incomplete pass stays open and is reported as held.

Tasks are filed `ready` with no dependency, so `task_list_next` surfaces the top of the backlog
with zero new code on the read side.

### Why this is safe

- **Read-only.** The engine calls only read tools plus task writes; it never edits source or opens
  a PR. The only writes are into the task tree, which already refuses a bad write (PRD 0004).
- **No new attack surface.** It adds a command and a package, not a network surface; it runs as the
  operator, over the operator's own lake.
- **No parallel store, no parallel analyzer.** Backlog = the task tree; signals = existing
  built-ins. Extending a signal means adding one pass, not forking a monolith.

## Alternatives considered

- **WASM guest function for the whole suite** — maximal dogfood, but can't reach `security_*`;
  rejected for the full suite, kept open for the three SQL passes later if we want them sandboxed.
- **A fresh findings store** — rejected; duplicates PRD 0004 and splits "what to do" across two
  places, against the owner's unify rule.
- **Let the engine open PRs now** — that is the build arm; deferred to its own PRD so the sensing
  engine can land and be trusted read-only first.

## Rollout

1. `src/selfreview` with the four passes + ranking + a `--write-tasks`-less dry run; unit tests on
   ranking and on each pass's query against a tiny fixture lake (fail-before/pass-after).
2. Task filing + reconcile against the task store; test the upsert-no-duplicate and
   signal-cleared-closes-task paths.
3. `ahto self-review` command; verify against the running gateway over ahto's own lake (owner
   spot-checks the top five). Then wire the nightly schedule: off by default, one setting
   (`self_review.nightly: true`) turns it on, to be set after the spot check agrees on four of
   five. The run is `ahto self-review --nightly` from the host's cron or systemd timer (the
   gateway scheduler is for repository syncs; no second scheduler).

## Status log

- 2026-12-01: drafted from PRD 0010 after owner intake (engine first; four signals).
- 2026-12-01: refined the four passes to compose the existing built-ins (`hot_files` x
  `largest_functions`; `duplicate_functions`/`similar_code`; `exported_api` + `explain_symbol`
  tests section; `security_list_findings` + `todo_comments`/`parse_errors`) after reading
  `src/source/builtins.go` and `agenttools.go` — the signals already exist, so the engine is a
  thin composing orchestrator, not a new analyzer (ADR 0036). Study 0051 to follow once the
  engine runs over ahto's own lake.
- 2026-12-03: rollout steps 1 to 3 built (PR 270). `src/selfreview` holds the four passes and
  the ranking (step 1), `file.go` the upsert and reconcile against the task service (step 2), and
  `ahto self-review [--repo] [--at] [--top N] [--write-tasks] [--gateway]` the command (step 3).
  The command reads security findings through the existing analysis (`analyse`, `WithCode`)
  before the lake is handed to the function service, then runs the passes through `callRows`.
  Decisions: a task is closed only when its key is absent from the whole ranked list, never
  because it ranks below the top N; a symbol the tree does not define is skipped in the weak-test
  pass, so a missing symbol is not read as an untested one. Tests: pass and rank
  unit tests on a fake Caller, filing tests on an in-process task store, and a CLI test that
  crawls a fixture repo and files its list twice (second run adds nothing). The nightly schedule
  and the owner's top-five spot check (Study 0051) are still open.
- 2026-12-03 (review fixes, PR 270): an independent review found three defects, all fixed.
  Keys could collide (see Filing): findings now carry a salt only when they collide, and `File`
  fails loudly on a duplicate key. A capped or failed pass could close live tasks (issue 513):
  `Sense` now returns a per-signal complete flag (`Result.Complete`) that is false when the pass
  errored, any list came back at its limit (50 hot files, 1000 functions, 50 duplicate
  clusters, 500 exported symbols, 100 parse errors, 200 comments), the weak-test probe cap was
  hit or an explain call failed, or the security source was absent or failed; `File` closes only
  tasks whose signal is complete. The score is no longer in the task body. Open: the nightly
  schedule (issue 514) and the owner's top-five spot check (Study 0051).
- 2026-12-03: second review fix (PR 270). Reconcile was listing open tasks by epic and label
  only, so a run for one repository saw another's tasks as absent and closed them. `openTasks`
  now sets the repository id on the list request and skips any task of another repository; a
  two-repository test files for A, runs B empty and then B with the same paths, and checks that
  A's open tasks are unchanged.
- 2026-12-03 (issue 514): the nightly run is built and off. `ahto self-review --nightly` exits
  at once unless `self_review.nightly` is true, then runs as `--write-tasks`. Study 0051 (renumbered
  from 0044, which two studies shared) holds the first live top five over ahto's own lake and the
  empty verdict lines for the owner; four of its five items are vendored tree-sitter parse errors,
  so a vendored/generated path filter is likely needed before the owner can agree.
- 2026-12-29: the weak-test pass asked `explain_symbol` with a `line` param it does not have, so every
  probe was refused and the pass found nothing ("N symbol(s) failed to explain" in its note). It asks
  with name and path now, and only for the sections it counts (`section=caller,test`). The tests' fake
  accepted any param; it refuses an unknown one now, as the built-in does. A method is asked for with
  its type, so a test of one `Close` does not hide that the `Close` of another type in the file has none.

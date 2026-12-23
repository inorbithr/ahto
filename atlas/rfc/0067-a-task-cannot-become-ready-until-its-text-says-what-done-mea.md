---
kind: rfc
number: 67
title: A task cannot become ready or doing until its text says what done means
status: accepted
date: 2026-12-22
public: true
summary: "A project can ask that its tasks say what done means before work starts. The setting is `form` on the root task: off (the default), tell or refuse. ahto reads only the title, the body and the acceptance lines. With refuse, AddTask, SetState and UpdateTask answer one FAILED_PRECONDITION, rule task_is_complete, that names every gap with its field and line and cannot be forced; an idea is always saved as backlog, and work under way is not stopped. Review and done are held for two gaps only, no Must line and no acceptance line, and the same SetState call may bring the missing text. With tell the write goes through and the answer carries the points. A merge from a peer is never refused."
---

# A task cannot become ready or doing until its text says what done means

PRD 0004 (a task tree in every node). Extends RFC 0020 (the task op log) and RFC 0047 (grants); reuses ADR 0014
(tasks merged per field).

Diagram: art-1ab1658c2a426b4862e5 (artifacts/diagrams/task-form-guard-done-must-be-said-before-ready-or-doing.json)

## Asked

An agent sets thin tasks to ready and the next one has to guess: of 63 drafts written in one evening (21 December
2026) none had a Must. The rules of the text are to be a program's work, not a habit:

- One answer names every missing point with its place.
- Saving an idea as backlog is never refused.
- A task already doing or in review is never stopped by this rule.
- Without the project's own setting nothing changes for anybody.
- Each refusal can be met by editing the task's text. A rule that needs a guess only tells.

Added the same day, after an audit of 309 real tasks:

- Review and done: a task with no Must line, or with no acceptance line, is refused with the same words as at the
  start ("this task does not say what done means"). A proof rule that only reads the lines that exist would pass it.
- Finishing an old, thin task takes one call, not two.

The second addition narrows "a task already doing or in review is never stopped": on a project set to refuse, a thin
task in doing now needs its Must and acceptance lines to go to review or done. It may bring them in that call, its
text can still be edited in any state, and nothing changes without the setting.

Not here: a proof for each acceptance line (the next step, not started), and checking paths and lines against a
folder. No model and no WASM in ahto.

## What exists, and what this reuses

| Existing | Where | Used for |
|---|---|---|
| The rules of a write and their refusal | `src/task/guards.go` | the new rule `task_is_complete` is one more, with the same `Refusal` detail |
| The writes | `src/task/write.go` | the rule is called there; no second write path |
| The admin-only field `issue_create` | `src/identity/authorize.go` | `form` is held the same way |
| The text rules and 20 task files, tried as a Rust prototype | `src/task/testdata/form` | ported to `src/task/form.go`; the files are the test data |

## The setting

`Task.form` (field 25) on a root task: `off` (stored as empty, the default), `tell` or `refuse`. It is set with
`UpdateTask` and the mask path `form` (CLI `ahto task update <root> --form refuse --expect <version>`, the same
call over REST and MCP). A non-root task or another value is invalid. A caller without `network.admin` is refused
with `PERMISSION_DENIED`. A task counts under the root it has at the time of the write, so a task moved to another
project follows that project from its next change. A value a node does not know holds nothing.

## Rules

A point is `{rule, field, line, message, only_told}`. `line` is the line of the body, or the number of the
acceptance line; the title and a missing list are line 1. Text inside code fences is not read.

A body may open with plain paragraphs for a reader, then a line `---` and the worker's part under
`**For the worker**`. Neither line is needed or hides anything: the Must lines are found under `**Must**` or
`## Must` wherever it stands. `must_first` still tells about a body laid out this way, because Must is not at its
start; whether it should is left to the written standard for that layout.

| Rule | Says | Refuses or tells, and why |
|---|---|---|
| `title` | the title is empty | refuses: the text shows it, one edit meets it |
| `must` | no Must lines `M1`, `M2` under `**Must**` or `## Must` | refuses: without them nothing says what makes the work wrong |
| `must_empty` | a Must line holds only a placeholder | refuses: it says nothing |
| `acceptance` | no acceptance line that says something | refuses: nothing says when it is done |
| `must_unproven` | no acceptance line names this Must | refuses: the Must has no way to be seen; naming it is an edit |
| `acceptance_copies` | a line only repeats its Must and holds nothing to look at | refuses: it adds no way to see it |
| `acceptance_vague` | a short line that says only that it is good ("works") | refuses: whole phrases only, at most 8 words, nothing to look at |
| `points_outside` | Must, Do or acceptance point at a chat ("as discussed") and name no source | refuses: the worker cannot have it |
| `must_first` | Must is not first | tells: the text still says what done means |
| `must_unknown` | acceptance names a Must the body lacks | tells: a slip that decides nothing |
| `title_long`, `title_two` | over 100 characters, or two results | tells: whether it is two tasks is a guess |
| `body_long`, `must_many`, `acceptance_many` | over 3,000 characters, 7 Musts, 9 lines | tells: a habit, not a proven number |
| `today` | no Today | tells: not every task has one |
| `loose` | "etc", "properly", "as needed" outside Why and Open | tells: whether it matters is a guess |

## When it is checked

| Write | With `refuse` | With `tell` |
|---|---|---|
| `AddTask` as backlog | never refused | points in the answer |
| `AddTask` as ready, doing or review | refused when a point refuses | points in the answer |
| `SetState` to ready from backlog, done or dropped; to doing from backlog or ready | refused | points in the answer |
| `SetState` to review or done from another state | refused with no Must line or no acceptance line; no other rule | those two points in the answer |
| `SetState` with `body` or `acceptance` that keeps a task ready or doing | refused as the same `UpdateTask` would be | points in the answer |
| `SetState` to doing from review, done or dropped; to dropped, backlog | not looked at | not looked at |
| `UpdateTask` of title, body or acceptance on a ready or doing task | refused only when the text was complete before and would not be after | points in the answer |
| `UpdateTask` on any other task | not refused | points in the answer |

A task with a child is a group and is not held. A group added as ready has no child yet, so it is held, and the
message says to add it as backlog first. Old thin tasks are held at their next change to ready, not before.
`force_reason` does not skip the rule: the way past it is to edit the text or to turn the setting off.

Issue sync is not held at review or done: it records what the forge did (a pull request opened or merged), which no
edit of the task can take back. It is told apart by the actor `forge-sync`, which only the sync sets and no request
can carry.

### One call to finish an old task

`SetStateRequest` gains `body` and `acceptance` (empty changes nothing). They are written with the state, or not at
all. Neither request could do this before: `UpdateTask` carries text but no state, and `SetState` carried `evidence`
but no text. `SetState` was extended because it already holds the state rules and the proofs (`evidence`,
`pr`); the CLI has `ahto task state <id> done --body ... --accept ... --evidence ...`. The text is stored as an
ordinary `set` op, so a node that does not know these request fields replays it like any edit.

### Next step

A proof for each acceptance line. It is not part of this change.

The refusal is `FAILED_PRECONDITION` with `Refusal{guard: "task_is_complete", forceable: false, points}`, and its
message lists the refusing points too, for a caller that shows only the message.

## Write paths

| Path | Goes through the rule |
|---|---|
| `AddTask`, `SetState`, `UpdateTask` over gRPC, REST, MCP and `ahto task` | yes |
| Self-review filing (`src/selfreview/file.go`): `AddTask` as ready, then `SetState` done | yes: on a project set to refuse its thin findings are refused at `AddTask` |
| Issue sync (`src/task/forge_sync.go`): review, done, dropped, reopen to doing, `pr` | it uses the same writes, and the actor `forge-sync` is not held at review or done |
| `AddTask` with `issue_create`, `CreateTaskIssue` | the add is held as above; writing the issue link changes no text |
| `Import` (a peer's log) | no: a merge applies no rule, so nodes never diverge; admin only |
| `MoveTask`, `RemoveTask`, links, comments, roles, artifacts | no: they change neither text nor state |
| `PlanTasks`, `GetChain`, `ListLate` | read only |

## Sync and older nodes

The setting is kept. It is one field of a `set` op in the task op log, and nodes exchange that log with `Export` and
`Import`, the only way tasks move between nodes. A node built before this change reads an op body as JSON, ignores
the `form` key it does not know and keeps the raw bytes, which the op hash covers. A write it makes to the root task
is a new op on other fields, and fields merge one by one (ADR 0014), so it cannot clear the setting.

`issue_create` is not a comparison for this: it is a flag of one request that a permission guards, and it is not
stored on a task.

The one way to lose it silently was a store that imported the setting while older and was upgraded afterwards: the
op was in the log and the new column empty. Migration 00027 closes that: when any op body holds `form`, it marks the
tasks for a rebuild from the log.

Tried on 22 December 2026 with a binary of commit fe88026f0 (before this change) and one with it:

| Step | Result |
|---|---|
| the older node imports the setting, renames the root task, exports; the first node imports that | title renamed, `form` still `refuse` |
| a new node with an empty store imports the older node's log | `form` is `refuse` |
| the older node's own file is opened by the new binary | renamed title, `form` is `refuse` |
| the older binary opens a file the new one has migrated | it reads; a write fails: `table "tasks" has 24 columns but 23 values were supplied` |
| the new binary opens that file again | `form` is `refuse` |

The fourth row is a downgrade of one file, not sync: the store writes all columns by position, so an older binary
needs `ahto migrate down` after any migration that adds a column. An older node also enforces nothing: what it
writes arrives by `Import`, which applies no rule.

## Cost

`ns/op`, `B/op` and `allocs/op` on an Apple silicon laptop, 200 iterations, median of three rounds, against
fe88026f0. The machine was loaded and the unchanged base itself ranged from 5.0 to 7.0 ms for `AddTask`, so the
times only say that nothing large changed with the setting off; the bytes and allocations are steady.

| Write | main | setting off | setting refuse |
|---|---|---|---|
| `AddTask` | 5.04 ms, 64.9 kB, 1529 | 5.78 ms, 65.3 kB, 1545 | 5.96 ms, 79.6 kB, 1843 |
| `SetState` | 4.71 ms, 46.4 kB, 928 | 4.87 ms, 47.0 kB, 948 | 5.62 ms, 60.6 kB, 1233 |
| `UpdateTask` | 4.62 ms, 47.4 kB, 932 | 5.35 ms, 47.8 kB, 950 | 6.48 ms, 75.2 kB, 1519 |

With the setting off a write costs 16 to 20 more allocations and under 1 kB, from the one more column of a task
row. With it on, about 300 allocations and 14 to 28 kB more.

Hot paths: `AddTask`, `SetState`, `UpdateTask`. While no root in the store has the setting, one flag in memory
(`Store.formed`) is read and nothing else. With the setting, a write walks to its root, asks for one child and
reads the text once.

## Not proven

- Two running nodes over a network: the sync answer was tried through `Export` and `Import` between two binaries.
- Issue sync against a real forge: it was tested with the in-process stand-in.
- `ahto task state --body --accept` and `ahto task update --form` have no CLI test, and MCP was not called.
- Times on a large store or a quiet machine.
- Whether the rules fit a team's tasks beyond the 20 test files: that is what `tell` is for.

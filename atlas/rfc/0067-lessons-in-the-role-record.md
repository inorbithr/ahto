---
kind: rfc
number: 67
title: Lessons in the role record, private by default, given when they apply
status: proposed
date: 2026-12-23
public: false
summary: "Agent memory without a new store: a lesson is one more kind of entry in the role record (RFC 0056), with a load rule, a scope and a proof. Ahto Term keeps the same journal locally, so lessons are given by its hook from a local file just before the matching step, also while the gateway is down. The table history_lessons of RFC 0053 is dropped in favour of this. A forget that removes the words from the append-only log comes before any old note is moved in. Sharing with a project, a role, a person or a network is a signed event of its own, later. Design only."
---

# Lessons in the role record, private by default, given when they apply

PRD 0018. Extends RFC 0056 (the role record, sections of 2026-12-18 and 2026-12-19). Changes one point of RFC 0053
(amendment 2026-12-23). Uses RFC 0058 (rights) and RFC 0066 (one signed log) as they are. ADR 0014.

Diagram: art-9902a0a5de8bd2f98fc5 (artifacts/diagrams/lessons-in-the-role-record.json)

## Asked

PRD 0018, "Asked". In short: a memory that is private by default, can be shared in parts or whole with the network,
can carry a rule, and helps against "lost in the middle". The owner approved building it on 2026-12-22 (ask-797aabab41):
documents first, then a small first step.

## What exists (ahto main at 3b5b9231, Ahto Term main at dfed8985, read 2026-12-23)

| Existing | Where | Used for |
|---|---|---|
| Role record: one holder, a lease, entries folded by kind and key | `src/task/role.go` | a lesson is one more kind |
| Entry with text (400 characters), why, refs, masked by `secscan.Redact` | `noteOf`, `clean` | unchanged |
| A role's parent and children | `resolveParent`, `roleChildren` | workers get the lessons of the role above them |
| Read-only callers get no log entries | `GetRole` restricted view, `isRoleOp` in `src/task/service.go` | kept |
| The same journal on the Mac, in a file, copied to the role record in the background | Ahto Term `handoff/journal.rs`, `handoff/rolesync.rs` | giving lessons with no call to the gateway |
| A hook that can add text at a start, before a tool, after a tool and at a subagent's start | Ahto Term `agents_home.rs`, `handoff/context.rs` | the moments |
| Before and after comparison of a change | Ahto Term `improver/helped.rs` | the count |
| Rules, workflows and reactors that can hold a call | Ahto Term ADR 0015 and RFC 0028 | checks |

### Two designs of one thing

RFC 0053's amendment of 2026-12-23 plans a table `history_lessons` (`scope, applies_when, rule, said, by, proof, since,
replaced_by, state`), following Ahto Term's study 0022, section 8. That is what the owner approved here as memory. The
better parts of both are kept, in one place:

| Point | Taken from | Result |
|---|---|---|
| Proof, the owner's own sentence, exact "when", at most three, the count | study 0022 | taken as they are |
| Home | here | the role record |
| Sharing with a network | here | possible, because the log is signed and is the one that will sync |
| A check that runs | study 0022 | no module inside a lesson; it points to a check in an engine that exists |

**Why not the history store.** It is never synced, by decision, so nothing in it could be shared. Only the owner's
credential reads it. It is not built and has a condition of its own first (a gateway in a container). The role record
exists, and Ahto Term already writes to it. The history store keeps what happened; a lesson points into it.

## Decided

1. **A lesson is an entry of kind `lesson`** in the role's log. No new table, log or service.
2. **One home, two copies of one log.** Ahto Term's journal is the first place written and the one lessons are given
   from. The role record is the copy that outlives the Mac. That is how the other kinds work today.
3. **Private means: given to its role only.** `GetRole` answers a lesson's fields to a call that carries the role's lease
   token, or has the admin grant. Everyone else gets their number (`lessons_withheld`). `ListHistory` and `WatchTasks` leave
   lesson events out for callers without the admin grant. `Export` stays complete, for whoever may read the full log today.
4. **The lesson says when, and only an exact fit counts.** No similarity.
5. **Term gives, ahto keeps.** ahto never pushes a lesson into a model's request.
6. **A lesson never holds a call by itself.** It is text. See "Checks".

### Limits of "private", said plainly

On one Mac all agents run as the same person. An agent that reads Ahto Term's files can read another role's journal.
So privacy between roles on one machine is about what is given, not a wall. The walls are between people (rights) and
between machines (nothing of this log syncs today).

## The entry

New fields of `RoleEntry` and `NoteRoleRequest`, refused on any other kind:

| Field | Meaning | Rule |
|---|---|---|
| `text` | what to do | at most 160 characters for a lesson |
| `when` | the load rule, below | required, with at least one condition |
| `said` | the owner's sentence, word for word | at most 400 characters, masked |
| `refs` | the proof | required unless `said` is set; the kinds that exist (`ask`, `test`, `commit`, `pr`, ...) |
| `scope` | `role` (default) or `project` | `project` is refused until step 4 |
| `expires_at` | no longer given after this | optional |
| `check` | the id of a check that does this in code | optional |

An entry with the same key replaces the older one, and `drop` takes it out of the record: the rules that exist.

**`when`** has these conditions. Every condition that is set must fit; within one, any value is enough.

| Condition | Fits | Example |
|---|---|---|
| `start` | the start of a session of the role | true |
| `files` | a path in the repository, as a glob | `src/rounding/**` |
| `commands` | the program, and the words after it if given | `git push`, `docker` |
| `tools` | the tool's name | `Edit` |
| `repeat_error` | the same error a second time | true |

ahto checks the shape: known conditions, at most 8 values each, 200 characters a value. It cannot check that a lesson is
right, or that a proof has to do with it. It also cannot look up an ask, which lives in Ahto Term; Term checks that one.

**When it counts.** In its own role at once, with a proof. In step 4: for a project at once only with the owner's own
sentence, otherwise as a proposal. For all projects or a network, always after the owner's yes. This is study 0022's rule
with one addition, the first sentence: a lesson that only its own writer's role gets needs no yes.

**When two disagree,** the newer one with the owner's sentence wins. If neither has one, neither is given, and he is asked.

## Giving a lesson

```mermaid
sequenceDiagram
  participant A as Agent
  participant H as Term hook
  participant J as Journal on this Mac
  participant R as Role record (ahto)
  A->>H: about to run "git push"
  H->>J: lessons whose "when" fits
  J-->>H: at most three
  H-->>A: the lessons, right before the call
  A->>H: corrected: writes a lesson with its proof
  H->>J: append, at once
  J->>R: NoteRole, in the background
  Note over J,R: gateway down: the journal waits and goes on
```

- **Moments:** the start, before a tool call, at the second same error, at a subagent's start (the lessons of the role
  above it that fit).
- **Budget:** at most three, about 120 tokens each. The owner's sentence goes along when there is one. Order: with the
  owner's sentence first, then the narrower "when", then the newer.
- **Once in a session** for each lesson. After the program shortened its conversation, those that fit are given again.
- **As data:** each line names the role, the key and the date. It gives no right to anything.
- **Cost:** the hook already runs at these moments. It reads one local file and asks no gateway. Target: at most 2 ms more
  at the 95th percentile with 500 lessons; to be measured.

### What this does against "lost in the middle"

Less text at the start; the text for a step stands next to that step, at the end of the context; and nothing depends on
the agent remembering to look. Whether that lowers repeated mistakes is not known. It is counted: how often the moment
came, and how often the same correction followed. A lesson given five times and corrected twice again is no longer given
and is shown to the owner. One not needed for 90 days rests. The counts stay in Ahto Term; they are not events of the log.

## Checks

A lesson that is always true should be a rule in code. The engines exist (rules, workflows, reactors), so a lesson gets
no module of its own; that part of the first sketch is withdrawn. `check` names the one that took over, and the lesson is
then no longer given as text. **A check only warns until the owner approved that exact version. Only then may it hold a
call** (the owner, 2026-12-22).

## Forgetting

`drop` hides an entry; its words stay in the append-only log. For a lesson with the owner's sentence that is not enough,
and RFC 0053 already promises that a lesson goes when its proof is forgotten. So, for every kind of role entry:

1. A new event `forget` names the ids of the entries.
2. In the same transaction the body of each named event becomes `{"forgotten":"<id of the forget event>"}`. Its id,
   author, number, time and signature stay, so the log has no gap and the signature over the id still holds.
3. The hash of such an event no longer fits its body. `checkOp` accepts that only for this exact body, and only when the
   same author's `forget` event naming it is in the same log. Otherwise a stranger could blank out somebody's entry.
4. Then `CHECKPOINT` and compaction, so the words leave the file as well (as in RFC 0053, "Forgetting").
5. Ahto Term does the same in its journal.

Not reached: backups, an export made earlier, what a model already read, and other machines once syncing exists.

Alternative: keep only a salted hash in the event and the words in a side table that can be deleted. It leaves `checkOp`
alone, but needs a table, a second write for every lesson, and an export format with two parts. Not chosen.

**Forgetting comes before old notes are moved in,** because those are the words most likely to be regretted.

## Sharing (later, only the shape is fixed)

- One event `share`: what (one key, a tag, everything) and with whom (`project`, a role, a person, a network); `unshare`
  ends it. A lesson then also has tags.
- Within one gateway this only widens who is answered. Rights are those of RFC 0058.
- With a network it waits for shared trees and the event format v3 (RFC 0056 sections 1 and 2, not built). The never-share
  list (RFC 0062) is asked first. Private lessons are not sent.
- Unsharing stops sending. What a peer holds stays there; the product says so before the first share.

## The other two answers of the owner

- **One clone, a worktree for each role; the SRE first.** After step 1: the agent program keeps its notes by repository,
  so in one clone those of all roles would mix. The trial is good when, after a week, the role had its lessons and its
  state at each start, no other tab's files changed under it, and it can go back by changing one line of its tab type.
- **The other product's hooks off in ahto sessions.** Done since 2026-12-21 by one wrapper that looks at the folder
  (tested 2026-12-23: silent in the folders of ahto and Ahto Term). It does not know worktrees on another disk: there the
  hooks still run. That must be closed before the trial.

## Steps, one PR each

| # | Where | What | Proof |
|---|---|---|---|
| 1a | ahto | kind `lesson`, the fields, the checks, `lessons_withheld`, CLI and MCP by the proto | refused: no `when`, no proof, 161 characters, the fields on another kind. Without the token: a number and no words, in `GetRole`, `ListHistory` and `WatchTasks`. An older log still folds the same |
| 1b | Ahto Term | kind `lesson` in the journal and `ahto_state`; the hook gives them | fits by file and command; never more than three; once in a session; again after compaction; all of it with the gateway stopped; the 2 ms |
| 2 | both | `forget` | the words are in no byte of the store's files or the journal; a foreign `forget` is refused; an export with a forgotten entry imports |
| 3a | Improver | goes through the old notes and proposes lessons, duplicates and contradictions listed. No bulk import | each role's holder or the owner says yes; the old files stay until then |
| 3b | Ahto Term, SRE | the one-clone trial | as above |
| 4 | both | tags, `share` with a project and a role; the count | another role gets a shared lesson, and none after `unshare` |
| 5 | ahto | sharing with a network | waits for RFC 0056's sync |

**Order of 1a and 1b.** An older ahto refuses the unknown kind, both in `NoteRole` and when importing a log. Ahto Term
therefore keeps lessons local until its gateway knows the kind, and one refused lesson must not stop the entries behind it.

## Hot paths

- `NoteRole`: the same write with a few more fields. Measured before: 1.7 ms. Target: at most 5% more.
- `GetRole`: the same fold. Lessons add lines to a log that is read whole; 500 lessons are within the measured range
  (100 lines: 0.8 ms), to be measured again.
- Ordinary task writes: untouched.
- Ahto Term's hook before a tool: the 2 ms above.

## Duplicates found

- `history_lessons` in RFC 0053: folded into this, with a line there.
- The first sketch's module inside a memory entry: folded into the engines that exist.
- The agent program's own notes for each folder: replaced role by role in step 3a, not touched before.

## Not proven

Nothing here is built. Not known: whether agents write lessons without being asked (they drifted from the structured
journal to free text within hours, measured 2026-12-19), whether lessons lower the number of corrections, the cost of the
hook, and whether every agent program shows text added before a tool call. Claude Code does.

## Open for the owner

None blocks step 1. Before step 4: may a lesson with the owner's own sentence count for a whole project at once, as study
0022 recommends? Recommended: yes, it is shown with a "Remove".

## Status log

- 2026-12-23: written from the owner's answers of 2026-12-22, the role record, and Ahto Term's study 0022. Docs only.

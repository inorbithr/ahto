---
kind: rfc
number: 68
title: Lessons in the role record, private by default, given when they apply
status: accepted
date: 2026-12-23
public: false
summary: "Agent memory without a new store: a lesson is one more kind of entry in the role record (RFC 0056), with a load rule, a scope and a proof. Ahto Term keeps the same journal locally, so lessons are given by its hook from a local file just before the matching step, also while the gateway is down. The table history_lessons of RFC 0053 is dropped in favour of this. A forget that removes the words from the append-only log comes before any old note is moved in. Sharing with a project, a role, a person or a network is a signed event of its own, later. Step 1a (the entry kind and its privacy in ahto) is built."
---

# Lessons in the role record, private by default, given when they apply

PRD 0018. Extends RFC 0056 (the role record, sections of 2026-12-18 and 2026-12-19). Changes one point of RFC 0053
(amendment 2026-12-23). Uses RFC 0058 (rights) and RFC 0066 (one signed log) as they are. ADR 0014.

Diagram: art-9902a0a5de8bd2f98fc5 (artifacts/diagrams/lessons-in-the-role-record.json)

## Asked

PRD 0018, "Asked". In short: a memory that is private by default, can be shared in parts or whole with the network,
can carry a rule, and helps against "lost in the middle". The owner approved building it on 2026-12-22:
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
3. **Private means: given to its role only.** `GetRole` answers a lesson's words to a call that carries the role's lease
   token. Everyone else, the admin grant included, gets their number (`lessons_withheld`). The admin grant gets the words
   only when the call asks for them with `include_private`; the owner's console does, and agents are not told of it.
   `ListHistory`, `WatchTasks` and `Export` follow the same rule. `GetTask`, `GetChain`, search and SQL never show them.
   Each way out gets a test. This is a check of its own: today's full view (`MayWriteTask`) is open to `tasks.write`.
4. **The lesson says when, and only an exact fit counts.** No similarity.
5. **Term gives, ahto keeps.** ahto never pushes a lesson into a model's request.
6. **A lesson never holds a call by itself.** It is text. See "Checks".

### Limits of "private", said plainly

On one Mac all agents run as the same person, and their calls to the local gateway count as the owner's. So between roles
on one machine this is about what is given, not a wall: an agent can read another role's journal in Ahto Term's files, and
one that sets `include_private` itself gets the words from ahto. What holds is that no ordinary call gives them by
accident. The walls are between people (rights) and between machines (nothing of this log syncs today).

## The entry

New fields of `RoleEntry` and `NoteRoleRequest`, refused on any other kind:

| Field | Meaning | Rule |
|---|---|---|
| `text` | what to do | at most 160 characters for a lesson |
| `standing` | `proposed` or `active` | set by the rule "When it counts" |
| `when` | the load rule, below | required, with at least one condition |
| `said` | the owner's sentence, word for word | at most 400 characters, masked |
| `refs` | the proof | always at least one. With `said`: the message it stands in, as `history` (new kind: a row id of RFC 0053) or `ask`. Without: what failed and then passed (`test`, `commit`, `pr`) |
| `scope` | `role` (default) or `project` | `project` is refused until step 4 |
| `expires_at` | no longer given after this | optional |
| `check` | the id of a check that does this in code | optional |

The body of every lesson also holds 16 random bytes, from the first version on. The id of a log entry is a hash over
fields that are known plus the body, so without them a short forgotten sentence could be guessed and confirmed.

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
right, or that a proof has to do with it. Asks and messages live in Ahto Term, so Term checks that the message exists
and holds the sentence. An agent can therefore not write a sentence as the owner's with nothing behind it.

**When it counts.** Study 0022's rule, unchanged: at once only with the owner's own sentence, within its role or project.
Every other lesson is a proposal until the owner says yes, and a proposal is not given. For all projects or a network it always
takes the owner's yes.

**When two disagree,** the newer one with the owner's sentence wins. If neither has one, neither is given, and the owner is asked.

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
- **Budget:** at most three, about 120 tokens together. The owner's sentence goes along when there is one. Order: with the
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

## Built: step 1a, in ahto (2026-12-23)

The rules of a lesson and its privacy are in `src/task/lesson.go`; the role record (`role.go`) calls them. No new table,
service or migration. What the code decides where this text left it open:

- **The token opens lessons in `GetRole` only.** `ListHistory`, `WatchTasks` and `Export` take only `include_private`: the
  holder reads its lessons from `GetRole` or from the claim, so a second way with a token has no use. Narrower than
  "Decided", point 3. A new holder gets them in the answer of `ClaimRole` or `TakeOverRole`; a release answers none.
- **The admin check is the gateway's**, one rule for every request with `include_private` (`src/identity/authorize.go`), next
  to the one for a task's form. With sign-in off there is no grant to ask for. A gateway open to other machines
  (`protocol.allow_remote`) then asks for its write token, by the rule a write meets (ADR 0071): where a caller sits proves
  nothing behind a proxy. A gateway that only this machine reaches answers its callers.
- **No tool's description names `include_private`** (MCP). It works when sent; see "Limits".
- **The token stays out of URLs:** `GetRole` has a second route, `POST /v1/roles/read`.
- **`WatchTasks` tells its number with the next event it sends**, so a client that expects an event in each message still
  gets one.
- **Lessons are counted apart from the other lines.** A new key such as `decision-7` comes from that count; a store restored
  from an export without lessons would otherwise give a key that is taken, and replace that entry. A lesson's own key is random.
- **Too long is refused, not cut,** for a lesson's words and the owner's sentence. Half a sentence is not the owner's.
- **A key is not private:** `drop` names it in an event that everybody with the full view reads. It must hold no words of the
  lesson.

**One way out this text had missed.** The gateway keeps the last 1,000 tool calls in memory for the Debugger, with the first
kilobytes of arguments and answers. That is where a lesson written or read over MCP would have stood, for any admin. It now keeps
neither for `NoteRole`, `GetRole`, `ClaimRole`, `TakeOverRole` and `ReleaseRole`, nor for a call with `include_private`, and of their errors
only the code, because a message can quote what was sent. The same holds for the calls that carry the task log
(`ListHistory`, `WatchTasks`, `Export`, `Import`): the notes of the roles stand in it, and what is forgotten later would
otherwise be in that memory until the restart. A test finds every such call from the api. It judges the decoded request, not its text.

**The request record.** A call with an `Idempotency-Key` leaves its answer in the gateway's request record on disk. Of
`ClaimRole`, `TakeOverRole`, `ReleaseRole` and `NoteRole` that record keeps the key only, for every kind of entry, because
`forget` may name any note; a test finds every call whose answer can hold an entry of a role. A repeat gets `answer_expired`: applied, not written again. The method option `secret` was not used for this:
it takes the key away as well, and a repeated note would be written twice. The cost: who loses the answer of a claim waits
until the lease lapses, at most 120 s, and claims with a new key. Answers from before are cleared at the start,
and the file is then written anew once with the helper of the history store (`duckdb.StoreFile.Rewrite`), because DuckDB
leaves the bytes of a dropped value in the file. That holds for answers that aged out before the update too, of which no row
may be left, so the rewrite does not depend on what the clearing finds: a mark says for which calls the file was written
anew, a file without it is written anew, and only a rewrite that worked sets it. A new file gets the mark at once. So a stop
in between is finished at the next start; a rewrite that fails is a warning and never stops a start. One case stays open:
an older ahto run on the file after the update knows no mark, and what it keeps and ages out itself is not noticed.

Measured on 2026-12-24 on Linux with a full record (a million keys, 64 MiB of answers, a file of 222 MB): 6 s, once, and
at most 446 MB on disk for that time. 178 processes were killed at points spread over the rewrite, the last 46 of them
on the version merged here; each next start finished it, with every row and every other answer as before. With the 128
to 192 MiB a node gives this store, DuckDB could not build the index of the keys and gave up the whole database, so the
rewrite alone may use 512 MiB, or half of the machine (or container) when that is less: a start killed for its memory
would be killed again each time. The shared helper now says closed in that case. The history store uses the helper too;
its own tables have no index, so this could hardly happen there.

**Measured** (Mac, other builds running, median of three rounds, main 1204104a against this; `src/task`, `src/protocol`):

| Path | main | step 1a |
|---|---|---|
| `NoteRole`, a note | 1.89 ms, 212 allocations | 1.92 ms, 215 |
| `NoteRole`, a lesson | none | 1.94 ms, 233 |
| `GetRole`, 100 notes | 1.27 ms | 1.27 ms |
| `GetRole`, 500 lessons | none | 2.61 ms |
| Renewal of a role | 1.44 ms | 1.35 ms |
| Call log, one tool call, small | 11.5 µs | 11.5 µs |
| Call log, 16 KiB of arguments | 36.7 µs | 38.0 µs |

A note is within the 5% asked for. The rounds themselves differ by up to 20%, so the times only show that nothing large changed.

## Forgetting

`drop` hides an entry; its words stay in the append-only log. For a lesson with the owner's sentence that is not enough,
and RFC 0053 already promises that a lesson goes when its proof is forgotten. So:

1. A new event `forget` names the entries. For each it carries the id, `seq`, `hlc`, `task_id`, `kind` and the entry's own
   kind. The writer needs the role's lease token or the admin grant, and each must be a **note** of the same role's record.
   A claim, takeover, release or parent is refused: the seat is worked out from them.
   **It takes a key, not one line.** The record is folded from its events, so blanking only the last version of an entry
   would bring the one before it back, and blanking a `drop` or a `done` would bring back what it closed. A `forget` of a
   key names every note of the role with that key, whatever its kind. For each it also carries the session and the epoch
   the note was written with. The fold reads a marker as that note without words: it counts for new keys and for the
   lease as before, and gives no entry. Otherwise a new key could meet an old one, or a claim that lost could win later.
   A later note may use the key again. The event does not repeat the key, only the ids it names (but see "Not reached").
   - **The `forget` event itself counts for nothing.** It is no note for new keys and does not renew the lease, neither in
     the live state nor in the fold. Otherwise the admin grant could stretch a lease it does not hold.
   - **A bound.** One event names at most 500 notes. A key with more gets several events in the same transaction, and each
     marker names its own.
   - The fold needs the `forget` events before it reads the notes, although they stand later in the log, and its query has
     to find markers, which hold no `"role"`.
   - The answer says how many notes went and of which kinds, because one key can hold a decision and a lesson. The tool's
     text says that it cannot be undone.
2. In the same transaction the body of each named event becomes exactly `{"forgotten":"<id of the forget event>"}`. Its id,
   author, number, time and signature stay, so the log has no gap.
3. **Import verifies signatures here, which it does nowhere today.** `checkOp` only works the hash out again, and `peer_id`
   is a field that anybody can write. Without this, whoever may import could blank another node's notes for good, and a
   marker has lost even the hash check. So `Import` verifies the signature of every `forget` event and of every marker
   against the key of its `peer_id`, and does not take one that is missing or wrong. A node without a key signs nothing: it
   can forget in its own store, but nobody else accepts that.
   `checkOp` sees one event and no log, so it only recognises the marker's exact body. After reading the whole batch,
   `Import` finds the `forget` event in the batch or in the store, from the same node, and compares the fields of point 1.
   The signature covers only the id, and without the body the id no longer proves `seq`, `hlc`, `task_id` or `kind`; the
   `forget` event does, under its own hash and signature. A marker that differs from its event is not taken.
   **Nothing about a forget refuses a whole import.** What is not proved is left out and counted (`left_out`), and the rest
   is read. Whole ops come in without a signature check, so a file can bring a note in anybody's name, also in this node's
   own. Its owner sees it and forgets it, and the marker then has a signature that fits nobody. If that refused the file, no
   store could read this node's export again, not even its own backup. So the rule is about every store: whatever an import
   took and the owner then forgot, the store's export can be read by all others, and the honest notes in it arrive
   (`TestForgetKeepsEveryExportReadable`). What still refuses a file is the form of a single op, and no store holds such an
   op, because `checkOp` read each one that came in and ahto writes its own in that form:
   - a marker outside a role's record: only notes of a role are blanked;
   - a `forget` event that names no note, more than 500, one twice, or without its details: `forgetKey` makes none;
   - a `forget` event in another spelling than ahto's: its own are written by the same code that checks them.
   **Notes of several nodes under one key** (a role that moved by export and import). In its own store a `forget` blanks
   all of them, whoever wrote them. At import:
   - A `forget` counts for the notes of the node that signed it. Signed by the importing node's own key it counts for all,
     and vouches for their markers whatever signature those have, so a node can read its own backup, and an older export
     does not bring the words back. The author of the note itself decides, not the one the event claims: anybody can
     sign an event that names somebody else's op. Such an event is stored and does nothing.
   - **A whole op proves itself by its hash, a marker proves nothing.** So where the whole op is there and the `forget`
     event says something else about it (author, number, time, role, session, epoch, entry kind, or that it is a note at
     all), the event does nothing and the whole op stands, in one file and in the store, in every order. Otherwise a node
     could take the id of another node's op, a task too, and keep it out for good, or sign something false about its own
     note and part the stores that have the note from those that have the event.
   - A marker of a note of another node than the signer is left out and counted in the answer. Nothing of that node's
     is blanked, and the rest of the export is read.
   - An event without a valid signature is left out with its markers, and blanks nothing. So is a marker of another node's
     event whose own signature is missing or wrong. A node without a key has a `peer_id` that holds none (`local-...`), so
     nobody can check its `forget`: the same. Read back into the same store nothing changes: it has those ids.
   - A `forget` event must be spelled as ahto writes it. JSON names are read in any case, and an event in another spelling
     would be taken and then not be found in the log.
   - Notes that were left out are not counted. So the record also keeps the highest number of a key it made, such as 7 of
     `decision-7`, and a new key goes above it. That number fills no line of the 20,000.
   - Adding rows is not transactional. So the mark that makes `Open` finish a rebuild after a stop also makes it finish the
     blanking and set the mark of point 5.
4. **Both orders.** `Import` skips an id it already has. So a `forget` event that arrives blanks the bodies it names, and an
   older export that brings the full entry after the `forget` event is stored as the marker. Otherwise the words stay, or
   come back.
5. **The file is written anew, because nothing else removes the words** (measured 2026-12-23, DuckDB driver v2.20001.0):
   after the update, `CHECKPOINT`, `FORCE CHECKPOINT` and `VACUUM`, and after a reopen, the old text still stands in the
   file, in a free block. A copy into a new file (`COPY FROM DATABASE`) does not have it. RFC 0053 asks for such a
   compaction too, and its copy is used for both: one helper beside `duckdb.OpenStore`.
   - The transaction of the forget also sets a mark in `schema_info`. While the mark is there, opening the store first
     copies it into a new file, flushes it, puts it in the old one's place and only then serves. A stop at any point
     leaves the old file with its mark, or the new one. The mark goes only from the new file, after the rename.
   - This runs with the file's lock held. If the copy fails (a full disk), the gateway starts with the old file, keeps
     the mark, logs it and tries again at the next start: a forget never keeps ahto from starting.
   - An import that brings a `forget` event sets the mark in its own store.
   - The request record had the same steps already. Both now call `duckdb.StoreFile.RewriteAtStart`: more memory for the
     copy alone (see "The request record"), the rewrite, and the file open again with the store's own limits.
   - Opening the task store also removes what a stop left beside it, a copy not finished or what DuckDB spilled, since
     that can hold the words too.
   - The running gateway does not swap the file under its readers. So the answer says which of the two is true: "left out
     now" at once, and "removed from the file" after the next start. A status shows an open mark and since when, because
     a gateway may run for weeks.
   - Measured 2026-12-25 on Linux with 2 threads and the 128 MiB a small node gives the store: a start with the rewrite
     takes 0.35 s for a store of 13 MB (11,000 ops) and 14 s for one of 893 MB (1.1 million ops), once; without it 0.05
     and 0.06 s. The large one needed 1.5 GB on disk meanwhile and came out at 618 MB. 222 processes were killed at
     random points of the rewrite: 152 with the copy half made, 34 before it, 36 with the new file in place. Each next
     start finished it, with the same log in the same order and none of the words on the disk.
   - **The proof must not search a large file for the words.** DuckDB compresses text, and with 20,000 rows the search
     finds nothing even before the forget. The test uses a small store and first shows that the words are found.
6. **Ahto Term** does the same. The words are in `state.jsonl`, in its fold `state.json`, and in a second session folder
   when a role moved. Its reader needs the same exception, because it silently leaves out a line whose hash does not fit.
   Its lock holds inside one process only, and two copies can live for a moment at a restart, so rewriting needs a lock on
   the file.

One limit: "the same node" is not "the same agent". All roles on one gateway write as one node.

Another: with sign-in off, or with the owner's sign-in, an agent that sends `include_private` by itself can forget the notes
of any role. No tool and no refusal names the field to it, and it gains nothing new: `TakeOverRole` gives the same caller a
token.

Not reached: **a short text can still be guessed.** The id of a note stays, and it is the hash of its fields. Only a lesson
carries random bytes. For every other kind somebody with the log can try a short text or a key and see whether the id fits.
When a note's own node has forgotten it as well, two markers can claim one id and nothing decides between them; the first
one stays. The same holds for the marker of a node that never wrote the note, when it arrives before the author's and the
whole note is not there. That moves only the count and the lease, never words.
Also not reached: backups, an export made earlier, what a model already read, and other machines once syncing exists.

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
| 1a | ahto | kind `lesson`, reference kind `history`, the fields with the random bytes, the checks, `entry_kinds`, `lessons_withheld`, CLI and MCP by the proto | refused: no `when`, no proof, `said` without its message, 161 characters, the fields on another kind. Without the token, also with the admin grant: a number and no words, one test for each way out named above. Two equal lessons have different ids. An older log still folds the same |
| 1b | Ahto Term | kind `lesson` in the journal and `ahto_state`; the copy to ahto with its new fields; the hook gives them | fits by file and command; never more than three; once in a session; again after compaction; all of it with the gateway stopped; the 2 ms |
| 2 | both | `forget` | after the next start the words are in no byte of the store's file, its log, the copy or DuckDB's temporary folder, also after a stop between copy and rename; they are in no byte of the journal or its fold; refused: a `forget` without the token, for another role's entry, for a claim; both orders of import end without the words. Import leaves out and counts: a forged or unsigned `forget` event, a marker with somebody else's signature, with a changed `seq` or role, or with no `forget` event. No forget makes a store's export unreadable |
| 3a | Improver | goes through the old notes and proposes lessons, duplicates and contradictions listed. No bulk import | each role's holder or the owner says yes; the old files stay until then |
| 3b | Ahto Term, SRE | the one-clone trial | as above |
| 4 | both | tags, `share` with a project and a role; the count | another role gets a shared lesson, and none after `unshare` |
| 5 | ahto | sharing with a network | waits for RFC 0056's sync |

**Order of 1a and 1b.** An older ahto refuses the unknown kind, in `NoteRole` and when importing a log. Ahto Term's copy
goes on after a refused entry but never sends it again, so a lesson written too early would stay on that Mac for good.
Therefore `ClaimRole` answers `entry_kinds`, the kinds this ahto takes (empty from an older one). Ahto Term holds lessons
back until `lesson` is among them, then sends them. 1a starts after the open change to `src/task` and the task proto has
merged; 1b starts when the field names of 1a are final.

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

Step 1a is built; no lesson has been given to an agent yet. Not known: whether agents write lessons without being asked (they drifted from the structured
journal to free text within hours, measured 2026-12-19), whether lessons lower the number of corrections, the cost of the
hook, and whether every agent program shows text added before a tool call. Claude Code does.

## Open for the owner

None blocks step 1. Before step 4: may a lesson with the owner's own sentence count for a whole project at once, as study
0022 recommends? Recommended: yes, it is shown with a "Remove".

## Status log

- 2026-12-23: written from the owner's answers of 2026-12-22, the role record, and Ahto Term's study 0022. Docs only.
- 2026-12-23: read by the leads of ahto and Ahto Term against both mains. Changed: who can forget what and both orders of
  import, the random bytes, every way out, `entry_kinds`, the proof behind a sentence, the budget, and a lesson without the
  owner's sentence stays a proposal.
- 2026-12-23: reviewed by the Manager. Changed: signatures are verified for forgetting, the `forget` event proves a marker's
  fields, and the admin grant alone no longer gets private words.
- 2026-12-23: step 1a built in ahto, on the owner's yes of 2026-12-22. See "Built".
- 2026-12-23: after the review of step 1a. A visitor of a public gateway is refused a read with `include_private` by the
  gateway too, before the rule that lets visitors read; the task service refused it already. A test holds that an op of
  another kind than a comment is no entry of a role. The call log was measured again in turn with main, on one quiet
  server: a small call 31.6 and 31.4 µs, 16 KiB 106.3 and 105.4 µs (main, then with lessons; median of ten).
- 2026-12-23: before step 2, measured what removes words from a DuckDB file. Changed: the file is written anew at the next
  start, not by `CHECKPOINT`, and the bar of step 2 says so. Agreed with the Manager.
- 2026-12-23: the request record keeps the key of a role's calls and not their answer. See "Built".
- 2026-12-25: before building step 2, read the fold again. Changed: a `forget` takes a key with all its versions, and its
  event carries what the fold needs of each (point 1), because one version alone would bring the one before it back.
- 2026-12-25: the store, the fold and the import of step 2 built, reviewed by the Manager and repaired: a marker or an event
  of one node kept another node's op out; a forget on a free role crashed; a new key could meet a kept one after an import
  that left notes out. Reading a role costs what it did (medians of five in turn on one server, main 9b23c752 and this): the
  fold of 2,000 notes 6.1 and 5.9 ms, `GetRole` with 100 notes 4.3 and 4.6 ms, with 500 lessons 8.2 and 8.2 ms, `NoteRole`
  7.9 and 8.5 ms, with the same allocations; single runs differ by more than that.
- 2026-12-25: the rewrite of the task store at the next start built (point 5). The order of the log stays, by which a
  stream that was cut off goes on.
- 2026-12-25: the call built: `ForgetRoleNotes` (`POST /v1/roles/forget`, `ahto task role forget`, the tool
  `task_forget_role_notes`). The holder's token, or the owner with `include_private`, the field that needs the admin grant
  everywhere and that no tool names to an agent. It answers how many notes went, by kind, and since when words wait in the
  file; `GetRole` says the latter too, until the start that takes them out. The log of tool calls keeps nothing of the call,
  because a key can be what somebody wants forgotten, and no refusal repeats the key. A wrong token is refused with the
  admin grant too: this cannot be undone, so a call that says it is the holder must be. A number in a chosen key above
  999,999,999 counts only when it is the next one, so the made keys never stand still. Still open: Ahto Term (point 6).
- 2026-12-25: reviewed by the red team before anything was pushed. Changed: nothing about a forget refuses a whole import any
  more, it is left out and counted; a `forget` event that is false about an op does nothing to it, whoever signed it and in
  every order; the log of tool calls keeps nothing of the calls that carry the task log.

---
kind: adr
number: 96
title: A kept answer lives as long as its repository does not change
status: accepted
date: 2026-12-23
public: true
summary: "A built-in's kept answer was dropped by every crawl of every repository, because ADR 0052 keyed it on the lake snapshot. It is now keyed on the version of the asked repository: the last manifest at which what the lake says of it changed. A manifest that only adds objects new to the lake, and what is known of them, changes no other repository."
---

Diagram: art-3102248284a3f4f2558a (artifacts/diagrams/kept-answers-per-repository.json)

## Context

ADR 0052 keys a kept answer on the lake snapshot, because a parse or a read model can change the rows
of a commit that was crawled before. It accepted that a crawl of any repository starts all answers over.

That is dear on a gateway that keeps several repositories current. Measured on 2026-12-23: one new
commit writes four or five manifests (the objects, `tree_files`, `path_changes`, the parse), and a
crawl that finds nothing writes one, for its `crawl_runs` row. A gateway with eleven repositories had
15 crawls in 41 minutes, none of them of the repository that was asked about, and each dropped its
answers. The same question then took 2 to 3 s again.

## Decision

- Each repository has a version: the last manifest at which what the lake says of it changed
  (`Server.repoVersion`). It takes the place of the lake snapshot in the key. What a built-in adds to
  its version (the advisory files) stays.
- With each new manifest a repository keeps its version when both hold:
  - Its state in the manifest is the same (`query.SameRepo`): the same last snapshot.
  - The lake has only grown since that version by objects it did not hold then, and by what is known
    of those (`Engine.SameSince`). No file is gone. Files were added only to tables of git objects, of
    parsed blobs, or with a repository id. Every added row of `parse_status`, `blob_contents`,
    `tree_files`, `path_changes` and `changes` names a blob, a tree or a commit that was itself added.
- An object that is new to the lake cannot belong to a repository whose snapshot is older. A row about
  an older object can: a parse that comes after the crawl, a repeated parse, a tree listed late. Then
  every repository of that version starts a new one.
- When it cannot be told, a new version starts: several lakes, more than 256 new files in a table, an
  advisory or dependency sync, a new repository in the list, a function's table, a read that fails.
- A repository that keeps its version also keeps its head uses index (ADR 0061), so its questions do
  not read whole tables while the index is filled again.

## Consequences

- With two gateways on copies of one lake, `impact` on a file took 2,001 ms on main after a commit in
  another repository, and 3 ms with this change. The first call after a start is not faster.
- A new manifest costs up to five reads of the id columns of the new files, once per version in use.
- A table added to the lake later is not in the list of known tables. It then starts new versions, which
  is slow and right, until somebody adds it.
- The kept answers are the same for every caller, as before; who may ask is decided before the call.

`TestAnswerVersionStaysWhenAnotherRepositoryIsCrawled` follows two repositories that share files through
every manifest of a crawl. It calls every cached built-in afresh and compares the rows. It fails without
the rule about new objects. `TestAnswerVersionMovesWithTheLake` of ADR 0052 still holds.

## Update 2026-12-28: the answers a page opens with

Diagram: art-471687be395ce3fc2276 (artifacts/diagrams/answers-outlive-restarts.json)

**Asked.** The first load of demo.ahto.dev had become much slower than it was. A visitor who came first
after a new commit waited about 20 s for a start page of 103 requests, the next one 2 s.

**Found** (measured on the demo on 2026-12-28, eight repositories, and read in the code):

- The version of this ADR was used for the built-ins only. The answers of the web page's own calls
  (`cached` in `src/source`) and of the Arrow routes were still dropped by every new manifest.
- The answers kept across manifests (ADR 0041) took the call without arguments only. The page names the
  commit, a page size, a bucket or a window, so it read the lake: 6 to 7 s for the file summary, 4.4 s for
  the history, 4.2 s for the activity, 4.0 s for the authors.
- The list of all files of a repository is 2 to 15 MB on the large ones. A cache refuses an entry over an
  eighth of its bytes, so it was read again at every visit: 5 to 10 s.
- After a restart all of it started from nothing.

**Decided.**

- The caches of `cached` and of the Arrow routes go on from state to state. Their keys have the version of
  the repository. A forge's review and a search over all repositories keep the lake snapshot in the key.
- A call about the head with the head's own commit id is the call without arguments. The first page of the
  history is cut from the kept one, and the months of the activity are kept. The page asks for its people
  in one call with `active_since` instead of two.
- The answers a page opens with (history, authors, months, file summary, root folder, list of files) are
  also written to `<lake>/warm/`, one file per answer and repository, with the format of ADR 0060's Rust
  rows (`keptfile.go`): repository, snapshot, schema and a checksum. The warm-up prepares the root folder
  and the list of files, as it did the others.
- These answers read only tables that a crawl writes with its snapshot, and the author accounts, whose
  files are in the key. A repeated parse does not change them. `ahto` deletes the files when it repairs
  names, and those of a removed repository at the warm-up and when it collects garbage.

**Looked at and not used:** a larger share of memory for the Arrow answers (eight lists would take 60 MB of
the 256 MiB), and the cache of the built-ins (it knows functions, not these calls).

**Result.** Copies of one lake of 8 GB, six repositories, the opening calls of all their pages together:

| Moment | main | now |
|---|---|---|
| right after a restart | 1.45 s | 0.47 s, of which 0.43 s is the loading of the heads |
| right after a commit in another repository | 1.05 s | 0.01 s |

The files take 11 MB there. A kept answer from memory takes 305 ns instead of 273 ns, with 5 allocations
as before: its key is 32 bytes longer.

**Limits.** The budgets of memory are the same. A repository has at most six files, and a list of files over
32 MB is not kept. The first start after the update has no files yet and makes them. Each new snapshot now
costs one read of the list of files ahead of a visit. A new repository in the list still starts all versions.

A list too large for its share of memory is read from its file at each visit: 15 MB in 4.1 ms, with one buffer
of its size.

An answer in a file outlives an update of ahto. `AnswersVersion` is raised when what a kept answer says changes, and
`TestKeptAnswersVersion` fails when that was forgotten. A call that names a commit never needs a head that
resolves (`TestCommitWithoutHead`).

Who may read is decided before a kept answer is looked up, as before. `TestKeptAnswersFollowGrants` asks as
an admin, a member with and without the grant, a member whose share was taken away and a caller without a
session, and after the repository was removed. `TestPageAnswersOutliveManifestsAndRestarts` follows the page's
calls through another repository's commit, a restart and public mode.

## Update 2026-12-30: the first lake

Since the update of 28 December a new state of the lake takes the caches of the state before it. A gateway that
starts without a lake has a state too, which says only why there is none, and that state has no caches. So the
first state with a lake was left without them, and the first call that keeps its answer ended the program: on a
new machine, right after the first repository was added. 0.2.18 and 0.2.19 have the fault. A trial of 0.2.20 with
an empty lake and one repository showed it, in 8 of 8 starts.

A state now takes the caches only from one that had a lake. `TestNoLake` asks for a history right after the first
crawl, which it did not before.

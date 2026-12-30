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

## Update 2026-12-30: a crawl with a greater depth

Diagram: art-1cc9ac66ede50ebafefd (artifacts/diagrams/kept-answers-deeper-crawl.json)

**Found** (by reading, then by tests; the first point also with the released 0.2.19). A snapshot is a hash of the refs. A
crawl with a greater depth, or of the whole history after a cut one, brings older commits with the same refs, so the
snapshot stays:

- The answers of the web page's own calls are kept under the snapshot, in memory and in `<lake>/warm/`. They showed the
  shorter history after every such crawl, and after a restart too, until a ref moved.
- A browser keeps an answer at a full commit id for a year, and the open tab for its life. The commit id stays as well.
- `SameSince` noticed the crawl only through the `changes` rows of the commit at the old edge. When that commit changes no
  file, or when a fork in the lake had brought the commits before, the built-ins kept their old answers as well.

A depth can be given on the command line (`--depth`), in the source service's add request, and in the app's form for a new
repository ("Recent commits").

**Decided.** What is kept past one state of the lake is kept under `Repo.Version`: the snapshot, and for a repository with a
shallow row in `repo_commits` also how many rows it has there (`Engine.LoadHistories`).

- The rows are counted, not the commits. A commit can be cut although its parent is there by a shorter branch. A deeper
  crawl then brings no commit, only a row that says it is no longer cut, and what it changed is known for the first time.
- The number only grows while the repository is in the lake: a crawl adds a row for each new commit and each changed mark,
  files put together keep every row, and only a removed repository loses its rows. With several lakes the files of all are
  read, because their view has only the latest row of a commit.
- The rows are read when a state opens, and only if the files of `repo_commits` changed. If that fails the state is served
  all the same: every repository gets the position of that state as its number, so nothing kept is used and nothing is
  kept for later. The next change of the lake reads them again.
- Over HTTP the answers about a repository that was ever cut have its Version in the ETag and `no-cache` in place of
  `immutable`. So have those about a repository that the state does not name: the call may still find it by the commit,
  or in a newer state. Their ETag has the position of the state, and without a state there is none. `immutable` is only
  for a repository that was found and never cut, as the state is when the answer is written.
- The open tab drops its kept answers about such a repository when the lake moves. It knows them by that header, so no
  message has a new field; event streams all have it, and do not count.
- Nothing in the lake changes. For a repository that was never cut the Version is the snapshot, so its kept answers, its
  ETags and its headers stay as they were.

**Looked at and not used:** a mark in `RepoState` (an older ahto refuses a manifest with a field it does not know); the
shallow commits in the hash of the snapshot (the whole history after a cut one gets the id that an older ahto gave the cut
one, and it is one more snapshot with all its refs for each depth); the repositories of the new `repo_commits` files in
`SameSince` (it mends the built-ins, not the page).

**Result.** `TestDeeperCrawlIsAChange` has five cases (an edge commit with and without a file, a fork, the whole history, a
cut commit that only gets its parent): the running server and one started afterwards answer what a server without any
kept answer does. With 0.2.19, a lake at depth 2 and then whole showed 2 of 7 commits; opened with this change it showed 7,
and 0.2.19 opened it again without an error, as it did a lake that this change had written. Counting takes 4 to 5 ms with
6 million rows and one cut repository of a million commits (4 threads, measured in the review).

In a real browser (headless Chrome, 2026-12-30), a tab stayed open on a repository at depth 2 while its whole history was
crawled. The history page went from 2 to 7 commits by itself within a second, over the socket and without one. With 0.2.19
it stayed at 2.

**Limits.**

- What a browser kept from an older ahto stays there until a hard reload or a new commit.
- In an open tab the Overview and the inspector beside a page read once for each commit. They show the longer history after
  the next change of view, not by themselves.
- A symbol's card in an open tab keeps its own answer until the tab is loaded again.

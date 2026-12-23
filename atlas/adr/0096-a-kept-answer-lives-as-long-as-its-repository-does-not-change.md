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

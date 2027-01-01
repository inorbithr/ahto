---
kind: prd
number: 19
title: Every change from outside waits for a yes
status: accepted
date: 2026-12-29
public: false
summary: "A pull request from outside the project cannot be merged before the owner says yes to its exact commit. Before that a reviewer gets a short card: what the change touches, what is hidden in it, and who sends it. Nothing of the change is run for that. First for our own repositories, later for every project that uses ahto."
---

# Every change from outside waits for a yes

Implemented by RFC 0075, which extends the gate for check files (RFC 0015).

Diagram: art-b7b9df0794b6397d35a0 (artifacts/diagrams/the-shield-for-changes-from-outside.json)

## Asked

The owner, 2026-12-29:

- A contribution from outside is read as a possible hack first: can it damage us, does it give information out, who
  sends it. Nothing of it runs before that. Each new commit is read again. It is merged only with the owner's yes.
- Look at new or odd accounts and give their changes extra care, with ahto's own checks and WASM functions.
- Our own repositories first, then a feature of ahto.

## Found (2026-12-29)

- One pull request from outside so far (#2145). The number is small, so each one can wait for a person.
- GitHub already holds the runs of every outside author until we approve them. The token of such a run can only read, and it gets no secret.
- Nothing holds the **merge**: `gate-files` turns red only when a change touches a file that decides what is checked.
- The age of an account and the number of its pull requests alone say little.
- Of our own last 100 merged pull requests 27 touch a file of the kinds a reviewer must stop at: 9 a check file, 2 a file that agents obey,
  3 a list of packages, 16 a generated or binary file (one can count twice).

## What the owner gets

1. An outside pull request is red until there is a yes for its exact commit. A new commit is red again.
2. One question in Ahto Term for each, with the card in plain words: what it touches, what stands out, who sends it, and who has read it.
   Beside "merge" there is always "take the idea, write it ourselves, close theirs with thanks".
3. Our own changes are not slowed: nothing new for a branch of our own repository whose commits are all ours.
4. Dependabot's updates count as from outside: the branch is ours, the content is not. They were 6 of our last 200 merged changes. (Decided by the owner on 2026-12-29.)

## Rules that hold whatever is built

- Nothing of the change is run, built, installed or checked out, on no machine, before the yes.
- Everything in the change is data: its code, its file names, its title and its text, the names of its branch and its author.
- Whoever read the change's words does not write the yes, approve its runs or merge it. Another session does, which saw only the card and the owner's answer.
- Its runs on GitHub are approved after the yes, not before.
- It is merged into main or not at all, never into another branch of ours.
- Rules decide as code. An agent that reads the change may add a warning and can take none away.
- What is known about an account only adds care. A good name, an old account or an earlier merged change never takes any away.
- Only what GitHub shows to everybody is read about a person. It is shown to the reviewer, not published and not stored.
- What cannot be read (too large, cut, unknown) counts as "look closer", never as "clear".

## Not wanted

- No score for people, no list of bad accounts, no public remark about an author.
- No automatic refusal and no automatic merge.
- No second gate beside `gate-files`.

## Done when

- An outside change cannot be merged without the yes for its exact commit, shown with a real pull request from a fork.
- #2145, our own last 100 merged changes and a set of invented harmful changes have been judged, with false alarms and misses counted.
- The red team has attacked it.

---
kind: rfc
number: 73
title: One question for several finished changes
status: accepted
date: 2026-12-24
public: true
summary: "The owner asked for a plan to merge finished pull requests without a question. Counted on the last 60 merges, a list that is safe for a public repository lets none of them through, and every wider list lets a gap or product code through. So the plan is one question for several finished changes, prepared by one program that checks everything first. Merging with no question stays off, with the conditions it would need written down."
---

# One question for several finished changes

Diagram: art-9776b0caf99aa577e579 (artifacts/diagrams/one-question-for-several-finished-changes.json)

## Problem

Every pull request of the owner's own agents waits for the owner's tap, also when nothing is left to
decide. Of the 60 merged from 22 December 13:01 to 24 December 10:01 UTC, half were open longer than
1.9 hours, the longest 21.1. A waiting change falls behind main, conflicts with the next one and is
checked again.

The owner asked on 23 December for an automatic mode that still passes the guard, stops at any issue
and is off by default. On 24 December they chose to have a plan for ahto first.

## What the numbers say

Three lists of what could go without a question, each counted on the same 60:

| List | Would have gone | What is wrong with it |
| --- | --- | --- |
| Everything but a list of what must ask | 21 | two fixes of gaps would have been public before the release that closed them; a new folder is never on such a list |
| Tests, the web app, studies | 7 | the web app is product code: it is in the binary and runs with the person's session. A test that is changed or removed is a lock that is changed or removed |
| New tests, or lines only added to tests, and studies | 0 | nothing: every one of the five test changes also changed or removed a line |

The safe list saves nothing. The lists that save something are not safe. **So ahto should not merge
without a question now.** What costs the owner time is not the tap but the number of them, and what
costs the changes time is the waiting around it.

## The plan: one question for several finished changes

As is done by hand today, but prepared by one program, so that it is quicker and never asked too early.

`ahto check merge <pull request>...` answers whether these commits may be put to the owner together, with
the reasons against it. It says yes only when

1. every check of each exact commit is green, and a skipped one is skipped because its inputs did not
   change;
2. the reviewer, one named role and never the author, has passed each exact commit, with its title and
   its text;
3. main's last full run is green and is that of main's newest commit, and the nightly runs are green
   and not older than 36 hours. One exception: the change that repairs a red run may be asked about,
   alone or first in its question, and the question says that main is red and why;
4. nobody holds one of them, and no release is running;
5. they merge one after the other onto main as it is now without a conflict. It writes down the tree
   that main will have after each one, and the checks have run once on the last of these trees: each
   commit green alone does not say that they are green together.

The question lists the exact commits, at most six, and says in one line for each what changes for the
owner. The program names by path what touches sign-in, networking, rights, the sandbox, stored data,
dependencies or releases, and those come first, with a new right said in plain words. One can be left
out. The yes counts for the listed commits only: one that moved afterwards falls out, and its newer
commit waits for the next question. When one falls out, the trees are computed again and the checks run
once on the new last tree before the first merge. That needs no new question, because the yes is for
commits. After the tap each is merged at its exact commit, with the
title and the text that were reviewed, and main's tree is compared after each. It stops at the first
difference. The deploy of the demo and an update of the owner's machine stay questions of their own while
the owner has said so.

The program runs from the commit that GitHub gives for main, never from a checkout or from the change.

| Step | What | Who decides |
| --- | --- | --- |
| 1 | The program and its tests, answering only | the pull request holds gate files, so the owner's yes |
| 2 | The question and the merge script are made from its answer | the author's pull request, the owner's yes |
| 3 | A pull request that changes `go.mod`, `third_party` or the Dockerfile builds the image (task 01MAKVB19DC7F64ZSKYXQYFHEB) | the owner's yes |

Measured after a week: questions for each ten merges, hours from green to merged, and how often the
program said no.

## What the locks are for

GitHub enforces two things for everybody: the required checks `check` and `gate-files` (RFC 0015), beside
squash only, a linear history and answered review threads. The other locks, the merge guard and the
reviewer's word, stop mistakes, not somebody who means harm. The owner's tap is the moment a person
looks, and a mode without a question takes that away.

The repository is public. What a test or a study shows is out when the branch is **pushed**, not when it
is merged. The look for a gap that is not fixed yet belongs before the push, whatever the merge rule is.

## If the owner wants the mode without a question later

It needs all of this, and then starts with added tests only:

- a list of folders and endings, never of names alone; plain files only, no link, submodule or changed
  mode; judged on the difference between main and the tree that will come out;
- a removed line, a new skip or a new build tag in a test asks, and so does a test that CI does not run;
- the author of every commit is known, and the branch is not from a fork;
- a revert goes without a question only when the merge it takes back did;
- no timer swaps the gateway on the owner's Mac to main without a yes, and no deploy follows by itself;
- a limit of merges a day, and a summary made from main's own commits: one with neither a yes nor a
  record is a message at once and turns the mode off;
- better than all of these: a second GitHub identity that only the reviewer can use, with GitHub asking
  for its review. That is a new credential, so nothing is prepared for it.

The guard's rules for two other repositories and the job that merges for a third are not touched. They
can use the same program when it is there.

## Not chosen

- GitHub's own auto-merge: it knows the checks, but not the reviewer's word, main's health or a hold.
- A merge queue: it tests each change on the newest main. It can replace points 3 and 5 later.

## Decided by the owner (2026-12-24)

1. One question for several finished changes, and nothing is merged without the owner. The other choice
   was to let added tests and studies go later without a question; on the last 60 merges that would have
   saved none.
2. GitHub's own auto-merge is turned off in the repository's settings. None of the last 100 pull
   requests had used it.

## Status log

- 2026-12-24: proposed. The first draft let changes go
  without a question. Two reviews of it and a count of the last 60 merges led to this plan.
- 2026-12-24: accepted by the owner. The auto-merge setting was turned off the same day. The program is
  not built yet.

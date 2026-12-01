---
kind: adr
number: 23
title: ahto bench run serves ahto in process, defaults to 3 questions and 1 seed, and asks before it spends
status: accepted
date: 2026-12-01
public: false
summary: "ahto bench run --repo runs the History bench of RFC 0031 on any repository. It picks the questions from the repository at run time, starts ahto's own MCP server in process on a free loopback port, defaults to 3 questions per family and 1 seed, lets security_fix come up empty, and prints the run count and a dollar estimate before it spends, asking on a terminal unless --yes."
---

## Context

The History bench of RFC 0031 ran on five pinned repositories.
Its tasks came from a seeded `make` over the lake's mirrors.
Running it needed a lake, a task file, and ahto serving MCP on a port.

People want the same comparison on their own repository:
plain files and git against ahto alone, on right answers,
dollars per question and seconds per question.
That should be one command, with only ahto and an agent signed in.

Four choices shape that command.

**Where ahto's tools come from.**
The ahto arms need ahto over MCP.
Asking people to start `ahto serve` in another terminal is one more step,
and it can serve another lake or another version than the one the bench reads.

**How many runs.**
Every run is a paid agent call.
The full run of RFC 0031 cost $0.023 per files_git run and $0.060 per ahto_only run.
Five families, two arms and N questions make 10 × N runs per seed.

**What a repository may not have.**
security_fix needs commit messages that name a CVE.
Most repositories have none.
The other families can also come up short on a small history.

**Spending without being asked.**
A wrong flag can multiply the runs.
The person should see the count and the price before anything is spent.

## Decision

1. **The pin comes from the repository at run time.**
   `ahto bench run --repo` resolves a URL, a local repository, or a repository already in the lake.
   It syncs the repository through the same code as `ahto crawl` and `ahto sync`.
   A repository already in the lake is synced in place, with its selection and depth kept, never copied.
   The pin is the head of its default branch after the sync.
   The questions are picked by the same `make` code (`Pin`, `MakeTasks`) with the bench's fixed seed.
   Their truths come from the same checker as `bench history check`.

2. **ahto serves itself, in process.**
   With no `--mcp`, the command builds the gateway as `ahto serve` does,
   listens on 127.0.0.1 on a free port, and stops it when the bench ends.
   It serves the lake the bench just synced, at the same version as the binary.
   Nothing listens beyond loopback, and no port is left open.
   `--mcp URL` still points the bench at a server someone runs.

3. **3 questions per family and 1 seed by default.**
   That is 15 questions and 30 runs, about $1.25 at the prices above.
   In the full run, pass@1 and pass^5 differed by 1.4 to 6 points per arm.
   A second seed doubles the cost and moves the answer less than a second question does.
   So the default spends on questions, not seeds.
   `--seeds` and `--questions` raise both for a finer answer.

4. **A family may have no question.**
   The pick is lenient: a family takes as many questions as the history gives, up to `--questions`.
   security_fix with no CVE in any message gets none, and the table says
   "none: no commit message names a CVE".
   Another family with none says the history at the pin gives none.
   Only a repository with no question at all is an error.

5. **It prices the run and asks first.**
   Before any agent call it prints the runs to do and an estimate of dollars and time.
   The estimate uses the runs already in `--out` for an arm when there are some,
   and the full run of RFC 0031 otherwise.
   On a terminal it asks `Run? [y/N]`.
   Without a terminal it stops and says to pass `--yes`.
   When every run is already in `--out`, there is nothing to spend and it does not ask.

6. **A missing agent fails fast.**
   Before the sync, it checks the claude agent the way `ahto agent` does.
   An `api_key` setup with no key fails with a message naming `AHTO_AGENTS_CLAUDE_API_KEY`.
   A claude CLI that says it is signed out fails with how to sign in.

## Consequences

- **Easier:**
  - One command gives anyone a comparison on their own code, with the same grading as the published one.
  - The ahto arms always talk to the same lake and version the bench synced.
  - The default run is cheap enough to try, and nobody spends by accident.
  - A second run with the same flags runs only what is missing.
- **Harder:**
  - One seed shows a single run per question.
    A difference of one question is noise, and the closing line says so only by its counts.
  - The estimate is rough until `--out` has runs of the same arms.
  - Repositories with no CVE in their messages never measure security_fix.
  - The gateway the bench starts holds the lake open for the length of the run.

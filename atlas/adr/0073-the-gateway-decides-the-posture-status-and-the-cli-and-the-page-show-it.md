---
kind: adr
number: 73
title: The gateway decides the posture status, and the CLI and the page show it
status: accepted
date: 2026-12-09
public: false
summary: "One function, query.PostureOf, computes five checks (findings, risky code, maintenance, ownership, advisory data) and the status as the worst of those that ran. GetPosture sends the status, the driving check and the checks; the CLI prints the same. Bus factor 1 stays a watch, so it needs attention (owner, 2026-12-09)."
---

## Context

Issue #1417 (2026-12-09, main 1c7dd660): for the same repository the page said "Needs attention" and `ahto security posture` said "Looks safe". The page took the worst of five checks, computed in ui/app/src/security-data.ts from GetPosture, GetUpkeep and GetSources. The CLI mapped the grade letter alone (`postureStatus`), so it saw findings only. Ownership is "watch" at bus factor 1, and the owner decided on 2026-12-09 to keep that rule.

## Decision

- One rule in the gateway code: `query.PostureOf` (src/query/posture_status.go). It builds the five checks and takes the worst level among those that ran: risk or watch gives "needs attention", good gives "looks safe", nothing run gives "not checked". Feeds never synced cap a good result to "not checked"; stale feeds cap it to "needs attention".
- GetPosture sends `status`, `status_check` (the check that drives a "needs attention") and `checks` (key, name, level, answer, why). The CLI calls the same function and prints the status and the driving check, and adds the checks to its JSON.
- Maintenance and ownership are read for the whole repository at the commit (`Repo.Upkeep`, as GetUpkeep). The grade letter stays in the answer for API clients.

## Alternatives rejected

- The CLI words its line "findings: looks safe": it would stay a second, narrower answer next to the badge.
- Keep the rule in the UI and port it to the CLI: two copies drift, which is what happened.

## Consequences

- The UI must read `status`, `status_check` and `checks` from GetPosture for the repository badge and drop its own worst-of-five for that badge (follow-up: the UI session). The Security lens at a folder path still asks GetUpkeep for that path, since GetPosture has no path; a path-scoped status needs a `path` on GetPostureRequest (not done here).
- GetPosture now reads the repository's upkeep (see Cost).
- Tests: TestPostureOfCaseTable (the shared table testdata/posture-status-cases.json), TestPostureUpkeepKept (src/source/security_test.go), TestPostureOf (src/query/posture_status_test.go), TestSecurityPostureStatus (cli/security_test.go), TestSecurityRoutes (src/source/security_test.go).

## Cost (bench, 2026-12-09)

What it reads: `Security.upkeep` calls `query.Repo.Upkeep` for the whole repository (path empty) at the commit, the same read as GetUpkeep. That is `Repo.AuthorsIn`, which walks the bitset of the commits reachable from the commit, counts each author, merges them by .mailmap and login, and `UpkeepOf` keeps the last change and the people active in 12 months. It uses the repository's own cached commit graph, per-commit author table and mailmap, which ownership, history and authors pages share. The first version read it on every GetPosture. The answer is now kept in `Server.kept` per snapshot and commit (as the analysis and the code scan are; an hour in the key made the request path walk the history again every hour, fixed 2026-12-10) and the security warm-up reads it with them, so a posture asks the history only when nothing warmed it. Callers that ask at once share one read (`Server.do`). The entry is bounded by the kept cache (1024 entries and the answer memory; `upkeepEntry` weighs it by its active authors). A read that fails is logged (gateway: warning `upkeep not read`; CLI: a line on stderr), and the posture answers with Maintenance and Ownership unchecked ("Could not ask"). What is kept is the repository's author facts, not the upkeep: `query.UpkeepOf` runs at each answer with the server clock, so months idle and the 12-month active window move with time without a new snapshot (a repository at 5 months idle turns to "Slowing down" at 6).

Measured with `BenchmarkGetPosture` (src/source/posture_bench_test.go, `AHTO_BENCH_REPO` names the repository) on a Linux test host, 48 threads, over a lake crawled from the ahto repository itself (1220 commits, 2136 files). Cold is the first GetPosture of a gateway that loaded the lake and ran no warm-up (7 runs); warm is the next call (3 to 5 runs of 3 s):

| | origin/main | first version | kept in `Server.kept` |
|---|---|---|---|
| cold, median | 732 ms | 789 ms | 783 ms |
| warm, median | 0.99 ms | 1.10 ms | 1.00 ms |

The cold gain of about 50 ms (7%) is the first read of the commit graph and the authors of 1220 commits; with the warm-up it is paid before the first visitor. Warm cost is now the same as main.

Scaling, from the code: the first read is per commit reachable from the commit (one SQL scan of `commits` for the repository for the author table, one walk of the bitset, memory per commit) and per distinct author (the merge); per-file cost is none. It is shared with the other pages that read authors, so a repository whose history pages were opened pays nothing extra. Warm cost is a map lookup. The largest demo repositories pay the first read once per snapshot, in the warm-up under the heavy-work lock, not in a visitor's call; the cold figure above was not measured on a large repository.

## Shared case table

`testdata/posture-status-cases.json` holds 31 cases (inputs per check, the expected status and `status_check`). TestPostureOfCaseTable runs `query.PostureOf` over it. The TypeScript copy (ui/app/src/security-data.ts: findingsCheck, codeCheck, maintenanceCheck, ownershipCheck, feedsCheck, safety) was read, not edited, and driven over the same table with node: the same status on all 31. One difference of shape, not of answer: the TypeScript has no single driving check; the badge names the one hot check or says "N checks", while the Go `status_check` is the first at the worst level in the order findings, code, maintenance, ownership, advisory data. #1419 removes the TypeScript copy; until then the table pins both to the same answers (the UI test that reads it comes with #1419).

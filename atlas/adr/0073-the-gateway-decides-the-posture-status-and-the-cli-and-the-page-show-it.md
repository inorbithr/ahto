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
- GetPosture now reads the repository's upkeep (an author walk of the lake); no bench was run for it.
- Tests: TestPostureOf (src/query/posture_status_test.go), TestSecurityPostureStatus (cli/security_test.go), TestSecurityRoutes (src/source/security_test.go).

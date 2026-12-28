---
kind: study
number: 153
title: An error was not judged by the rules of an answer
status: built
date: 2026-12-23
public: true
summary: "The gateway edited answers for a filtered caller and did not give an error's details to the same function. It does now, and an error that loses something has a fixed message."
---

# What was asked

Diagram: art-ba08f776d125c99a6e52 (artifacts/diagrams/an-error-passes-the-same-filter-as-an-answer.json)

An error follows the same rules as an answer (RFC 0062), with one filter for both.

# What was found

On 2026-12-23, at 3f7fb71e4: `Options.Redact`'s function was applied to answers only (`Stream.edit`,
`src/protocol/invoke.go:462`). The cause: the filter was attached to answers, and an error was not
treated as one.

# The fix

- `Stream.fault` gives each detail of an error to the same function. When that takes anything out, the
  message of the status and of the detail is one fixed sentence, after the rule's name when there is one.
  Nothing else changes: the code, the rule, and the message of an error that lost nothing.
- The two role refusals name the other role in a detail too, so the function can judge it.
- Tests: `TestErrorFollowsTheRulesOfAnAnswer` (`src/identity`), `TestFaultEditsErrorDetails` (`src/protocol`).

On 2026-12-24 two parts were added, as a precaution. An `ErrorInfo` holds its names in a map, which
the function did not read: it now judges the keys `repo`, `repository` and `candidates` as it judges a
field that names a repository. And the error for a call that names no repository, which lists the ones
there are, now has their ids in `candidates`, so an error is judged by all that its text names. No
call was found whose error needed either: 44 calls of the source, security and deps services, asked
as a visitor and as members, were refused before. Tests: `TestErrorInfoIsJudgedByItsRepositories`
(`src/identity`), `TestNoNameListsIDs` (`src/source`).

Cost for an answer without an error: one nil check for each message. `BenchmarkRedact` and
`BenchmarkRedactTaskList`, four alternating runs before and after it on an Apple silicon Mac, show no
difference: 100 repositories 12.7 and 12.1 us, a stream message 208 and 202 ns, the same allocations.

# What stays unproven

Not tried against two running gateways.

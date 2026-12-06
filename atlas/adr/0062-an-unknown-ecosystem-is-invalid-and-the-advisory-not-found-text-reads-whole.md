---
kind: adr
number: 62
title: An unknown ecosystem is invalid and the advisory not-found text reads whole
status: accepted
date: 2026-12-06
public: true
summary: "GetAdvisory answered `is not in the lake: no advisory \"X\"`, the sentinel text in front of a fragment. It now reads `advisory \"X\" is not in the lake`, through the same notFound helper the commit and object errors use, and still matches ErrNotInLake. ListDependencies, ListFindings and StreamFindings returned an empty 200 for an ecosystem such as bogus; they now return invalid_argument naming the ecosystems (query.CheckEcosystem, next to CheckKinds)."
---

## Context

Probed on a gateway built from main (2026-12-06):

- `GET /v1/security/advisories/NOPE` answered `is not in the lake: no advisory "NOPE"`.
  `query.Advisory` wrapped the sentinel with `%w: ...`, while every other not-found
  (`commit ... is not in the lake`) used `notFound`, which puts the subject first.
- `GET /v1/security/dependencies?ecosystem=bogus` (and findings, and the findings stream)
  answered 200 with no rows, while an unknown `kind` was already invalid_argument through
  `query.CheckKinds`.
- limit=0: the brief reported MCP refusing it. On this build it is the default on typed rpcs
  on both REST and MCP; only the built-in functions refuse it ("limit is from 1 to N") and they
  do so on both surfaces, so there was nothing to fix and nothing was changed.

## Decision

- `Advisory` returns `notFound("advisory %q %s", id, ErrNotInLake)`. `errors.Is(err,
  ErrNotInLake)` still holds, and the source layer still maps it to not_found.
- `deps.Ecosystems` lists the six ecosystems once. `query.CheckEcosystem` accepts an empty
  value or one of them (case-insensitive, as the filter already compares) and its error names
  the valid values. `ListDependencies` and the shared finding filter call it and return
  invalid_argument; StreamFindings now passes the ecosystem to the same filter.

## Consequences

`TestSearchAndDetail` pins the advisory text and `TestSecurityRoutes` pins 400 on all three
routes plus a lower-case valid value. Both failed on the old code. A new ecosystem must be added
to `deps.Ecosystems`; it already had to be known to the parsers.

---
kind: adr
number: 64
title: An unknown ecosystem is invalid and the advisory not-found text reads whole
status: accepted
date: 2026-12-06
public: true
summary: "GetAdvisory answered `is not in the lake: no advisory \"X\"`, the sentinel text in front of a fragment. It now reads `advisory \"X\" is not in the lake`, through the same notFound helper the commit and object errors use, and still matches ErrNotInLake. ListDependencies returned an empty 200 for an ecosystem such as bogus; it now returns invalid_argument naming the ecosystems (query.CheckEcosystem, next to CheckKinds). Findings and the findings stream keep accepting any value, because a finding's ecosystem comes from the advisory or is GIT."
---

## Context

Probed on a gateway built from main (2026-12-06):

- `GET /v1/security/advisories/NOPE` answered `is not in the lake: no advisory "NOPE"`.
  `query.Advisory` wrapped the sentinel with `%w: ...`, while every other not-found
  (`commit ... is not in the lake`) used `notFound`, which puts the subject first.
- `GET /v1/security/dependencies?ecosystem=bogus` answered 200 with no rows, while an unknown
  `kind` was already invalid_argument through `query.CheckKinds`. Findings and the findings
  stream also ignored a mistyped ecosystem, and the stream did not apply the filter at all.
- A `limit` of 0 is the default on typed rpcs on both REST and MCP; only the built-in functions
  refuse it ("limit is from 1 to N"), on both surfaces, so nothing was changed there.

## Decision

- `Advisory` returns `notFound("advisory %q %s", id, ErrNotInLake)`. `errors.Is(err,
  ErrNotInLake)` still holds, and the source layer still maps it to not_found.
- `deps.Ecosystems` lists the six manifest ecosystems once. `query.CheckEcosystem` accepts an
  empty value or one of them (case-insensitive, as the filter already compares) and its error
  names the valid values. Only `ListDependencies` calls it: a package comes from a manifest, so
  the six are the whole set.
- Findings and the stream do not check. A `vulnerable_commit` finding takes its ecosystem from
  the advisory (Linux, Maven and others the feeds hold) and falls back to GIT, so a hand list
  would refuse values the facet itself offers, and the lake has no list of them to check
  against. An ecosystem no finding holds is an empty answer. StreamFindings now passes the
  ecosystem to the shared filter, so the stream narrows like the list.

## Consequences

Breaking: a client that sent an unknown ecosystem to dependencies now gets 400 invalid_argument.
`TestSecurityRoutes` pins that 400 and a lower-case valid value; `TestCommitFindings` pins that
`ecosystem=GIT` stays filterable on findings and the stream and that a bogus one is empty, not
400. Adding a manifest parser for a new ecosystem means adding it to `deps.Ecosystems`, or the
dependency filter refuses it.

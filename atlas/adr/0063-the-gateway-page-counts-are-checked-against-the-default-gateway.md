---
kind: adr
number: 63
title: The gateway page counts are checked against the default gateway
status: accepted
date: 2026-12-06
public: true
summary: "docs/gateway.md said a gateway with no configuration has eight backends and 87 rpcs, and that sign-in adds a ninth; the gateway has eleven and 120, and sign-in adds a twelfth. The GetActivity row also left out the hour bucket the code accepts. A cli test now builds the default gateway, counts its backends and rpcs and fails when the page says otherwise, and a second test fails when the GetActivity row misses a bucket of query.Buckets."
---

## Context

A probe of the running gateway found two stale statements in `docs/gateway.md`:

- line 11: "eight backends ... 87 rpcs". `/readyz` of a gateway built from main (2026-12-06)
  lists eleven backends (base, source, security, deps, function, settings, agent, decide,
  task, debug, p2p), and the catalog of that gateway (`Gateway.Rpcs()`) holds 120 rpcs. Sign-in
  adds the identity service, so the twelfth, not the ninth.
- the GetActivity row of the REST table listed `day`, `week`, `month` or `year`. The code
  (`query.Buckets` in `src/query/find.go`) and the prose further down also accept `hour`.
  The proto comment on `GetActivity` had the same list (`ListHistory` and the time-lapse
  request already said hour); the generated Go, Python and TypeScript comments, the
  descriptor set and `ui/app/src/api-catalog.json` carried it too.

## Decision

- The page says what the code does: eleven backends, 120 rpcs, a twelfth with sign-in; the
  table and the proto comment list `hour`, and the SDKs were regenerated with `mise run proto`
  and `mise run proto:sdk`.
- `cli/docs_test.go` keeps them true. `TestGatewayDocCounts` builds the gateway the way
  `ahto serve` builds it (the helper in `cli/settings.go`), counts `Backends()` and `Rpcs()`, and
  compares them with the sentence on the page. `TestGatewayDocBuckets` checks the GetActivity
  row against `query.Buckets`. Both failed on the old page and pass on the new one.

## Consequences

Adding a service or an rpc now fails `TestGatewayDocCounts` until the page's numbers change,
which is the point: the number is a claim about the default build. No Go docs-consistency test
existed before; these are the first, kept small and in the package that builds the gateway.

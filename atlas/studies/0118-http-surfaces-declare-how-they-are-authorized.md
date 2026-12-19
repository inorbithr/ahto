---
kind: study
number: 118
title: HTTP surfaces declare how they are authorized
status: done
date: 2026-12-16
public: true
summary: "A surface that reads without Invoke declares the rpc each route mirrors. The gateway applies the rpc policy, the write gate and Options.Authorize for that rpc before the handler, an unmarked surface is not served while sign-in is on, and answers are privately cached. Design, tests as behaviour, and the raw-blob benchmark."
---

## What was asked

The HTTP surfaces (`/raw/v1`, `/arrow/v1` in the full and light builds, the built-in function
Arrow surface) follow the same authorization as the rpcs they mirror, through one gateway
helper and no second path.

## Design

- Each routed surface maps a request to the rpc it mirrors and that rpc's request
  (`protocol.NewRoutedSurface`): raw to `GetFile`; Arrow files, activity, stats and query to
  `FindFiles`, `GetActivity`, `ListFileStats` and `RunQuery`; the function Arrow surface to
  `Call`.
- `Gateway.AuthorizeHTTP` runs before the handler, in every mode: the rpc policy (404 when
  the rpc is not served), the write gate, and `Options.Authorize` when set, with the Caller
  the REST path builds. The handler serves the request the decision pinned.
- A surface made with `NewSurface` declares nothing and is not served while sign-in is on.
  `NewInvokingSurface` and `NewPublicSurface` name the rest (ADR 0086).
- With sign-in on, answers named by object or commit id are `private` with
  `Vary: Cookie, Authorization, Ahto-Session`.

## Tests as behaviour (`src/source/surfaceauth_test.go`, `src/protocol/surfaces_test.go`)

- `TestSurfacesAuthorize`: a gateway whose Authorize refuses gives the same refusal on every
  route as on REST.
- `TestSurfaceFollowsScopedGrant`: with a real identity service, a scoped member, an admin,
  no session and the share list get what the matching rpc gives.
- `TestRawConditionalRequest`: a conditional request is decided after the grant check; the
  answer is privately cached.
- `TestRoutedSurfaceFollowsRpcPolicy`: an rpc the policy leaves out gives 404 on its route,
  with sign-in off and on.
- `TestMountRefusesUnauthorizedSurface`, `TestFunctionArrowSurfaceAuthorizes`.

## Benchmark (`BenchmarkRawBlob`, raw blob GET through the router)

| arm | allocs/op | B/op |
|---|---|---|
| sign-in off, before | 63 | 160710 |
| sign-in off, after | 67 | 161233 |
| sign-in on, before | 63 | 160710 |
| sign-in on, after | 70 | 161341 |

ns/op was taken on a loaded laptop and is indicative only (about 47 to 51 us before, 70 to
83 us after). The extra work is one route parse and one request message per request.

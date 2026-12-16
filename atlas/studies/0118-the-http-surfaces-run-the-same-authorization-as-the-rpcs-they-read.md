---
kind: study
number: 118
title: The HTTP surfaces run the same authorization as the rpcs they read
status: done
date: 2026-12-16
public: true
summary: "The raw and Arrow surfaces read repositories without calling an rpc, so Options.Authorize, which runs in Invoke, did not apply to them. A surface now declares the rpc each route reads and the gateway authorizes it before the handler; a surface that declares nothing is not served while sign-in is on; answers are private-cached."
---

## What was asked

The HTTP surfaces (`/raw/v1`, `/arrow/v1` in `src/source` and `src/light`) must run the same
authorization as the rpcs, through one gateway helper that reuses the REST path's Caller and
`Options.Authorize`, with no second path.

## What was found (2026-12-16, origin/main f20c60bc)

- `Gateway.mount` (`src/protocol/surface.go`) mounted every `Surface` handler as it was.
  `Options.Authorize` ran only in `Invoke` (`src/protocol/invoke.go`), which a surface reaches
  through `Call`/`Invoke`.
- `rawSurface` (`src/source/raw.go`), `arrowSurface` (`src/source/arrow.go`), the light build's
  Arrow surface (`src/light/service.go`) and the built-in function Arrow surface
  (`src/function/surface.go`) read the lake or run a function directly. The rules of
  `identity.Service.Authorize` (roles, scoped grants, the share list, `never_share`) are
  applied where an rpc is called, so these handlers did not reach them.
- `raw` and `arrow` answered 304 on a matching `If-None-Match` ahead of any check, and set
  `Cache-Control: public, ..., immutable`. The source service's REST wrapper
  (`src/source/cache.go`) also answered 304 ahead of the call.
- Scoped grants pin the request's `repo` field to the repository's id in `authorize`
  (`src/identity/authorize.go`); a surface that reads the path again after the check would
  serve the text, not the pinned repository.

## What was decided

See ADR 0086. One helper, `Gateway.AuthorizeHTTP`; a surface declares its routes'
rpcs (`NewRoutedSurface`); the gateway authorizes before the handler and the handler serves
the pinned repository; `Gateway.mount` serves a surface that declares nothing as 403 while
sign-in is on, with an explicit public list; private caching with sign-in on.

## What was built

- `src/protocol/surface.go`: `Route`, `NewRoutedSurface`, `NewInvokingSurface`,
  `NewPublicSurface`, `AuthorizeHTTP`, `Authorized`, `Authorizing`, `SetImmutable`,
  `ImmutableCache`, and the guard in `mount`.
- `src/source` (raw, arrow, REST wrapper, webhook), `src/light`, `src/function`.
- Tests: `TestSurfacesAuthorize`, `TestSurfaceFollowsScopedGrant`, `TestRaw304NeedsAuth`,
  `TestFunctionArrowSurfaceAuthorizes` (`src/source/surfaceauth_test.go`) and
  `TestMountRefusesUnauthorizedSurface` (`src/protocol/surfaces_test.go`).
- Benchmark `BenchmarkRawBlob` (`src/source/surface_bench_test.go`).

## Not proven

Not run against a gateway with a real network of peers. With sign-in off and `allow_remote` on,
the existing write-token rule for RunQuery is unchanged on these surfaces and is a follow-up.

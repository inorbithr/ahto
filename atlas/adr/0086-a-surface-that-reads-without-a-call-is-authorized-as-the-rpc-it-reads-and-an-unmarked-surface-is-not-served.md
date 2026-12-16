---
kind: adr
number: 86
title: A surface that reads without a call is authorized as the rpc it reads, and an unmarked surface is not served
status: accepted
date: 2026-12-16
public: true
summary: "With sign-in on, a surface that does not call an rpc through Invoke declares the rpc each of its routes reads (protocol.NewRoutedSurface); the gateway runs Options.Authorize for that rpc, with the Caller the REST path builds, before the handler, and the handler serves the repository the decision pinned. A surface that declares nothing is not served while sign-in is on; the public ones are named. Answers carry private caching."
---

## Context

`protocol.Options.Authorize` ran inside `Invoke`, so a surface was checked only if its
handler called an rpc. `/raw/v1` and the Arrow routes of `/arrow/v1` read the lake without
one, and the surface list had no way to say which surfaces authorize. See study 0118.

## Decision

1. One helper, `Gateway.AuthorizeHTTP(r, rpc, req)`. It uses the Caller the guard already
   built for the request (the same one REST hands `Invoke`) and runs `Options.Authorize`.
   There is no second authorization path: `identity.Service.Authorize`, its scoped pin and
   its share list decide.
2. `protocol.NewRoutedSurface(name, path, route, handler)` is the one way a surface that reads
   without `Invoke` is mounted. `route` maps a request to an rpc and its request (raw to
   `GetFile`; Arrow files, activity, stats and query to `FindFiles`, `GetActivity`,
   `ListFileStats` and `RunQuery`; the built-in function surface to `Call`). The gateway
   authorizes before the handler runs, so nothing is answered first, a 304 included. The
   handler reads the request the decision pinned (`protocol.Authorized`).
3. `NewSurface` alone declares nothing. While `Options.Authorize` is set, `Gateway.mount`
   serves such a surface as 403 and logs it. `NewInvokingSurface` marks a surface whose calls
   all go through `Call` or `Invoke` (REST, MCP, JSON-RPC, WebSocket, GraphQL, MQTT, upload);
   `NewPublicSurface` marks the ones that answer the same to everyone or prove the caller
   themselves (the OpenAPI document, the guides, a signed webhook delivery). Health and
   readiness are not surfaces.
4. With sign-in on, an answer named by object or commit id is
   `Cache-Control: private, max-age=31536000, immutable` with `Vary: Cookie, Authorization,
   Ahto-Session`, never `public` (`Gateway.SetImmutable`). With sign-in off nothing changes.
5. The REST wrapper of the source service does not answer 304 ahead of the call while sign-in
   is on.

## Consequences

A program that adds a surface and forgets to say how it authorizes gets a 403 in a gateway with
sign-in, not an open route. A handler that serves a repository takes it from the decision,
not from the text of the path.

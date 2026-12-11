---
kind: study
number: 69
title: Wrong write tokens were not limited per client
status: built
date: 2026-12-11
public: true
summary: "Before this change nothing limited wrong write tokens per client: the request and call guards count every request alike, so a guess cost one of a 200-request burst. A per-client limit on wrong tokens (5 at once, then one per 12 seconds) now refuses even a correct token while it is over, and says when to retry."
---

Links: Issue 1488 (gateway half), ADR 0071 (the write rule, with its 2026-12-11 note), RFC 0035 (the write token), RFC 0032 (the rate limits).

## What was missing

With `protocol.allow_remote` on and sign-in off, every write needs the write token (ADR 0071). A client could try tokens as fast as the general limits allowed. Evidence on main at 870867a5, 2026-12-11:

- src/protocol/limit.go:290 `admitRequest` and :304 `admitCall` take one token of a per-client bucket for every request or call (burst 200, 20 a second by default). Neither looks at the outcome of a token check.
- src/protocol/invoke.go:70 `allowWrite` compared the token with `writeTokenOK` and returned a refusal; nothing recorded the failure.
- src/protocol/ws.go:130 did the same for the `/ws` auth frame, with no limit at all besides the connection itself.
- A wrong token and a missing token were also the same refusal under `allow_remote` (`remote_write`), so a client could not tell a typo from no token.

## The fix

`Limits.WrongToken` (a `Rate`, default 5 at once then one every 12 s) reuses the existing `limiter` (src/protocol/limit.go) with a non-spending `peek`. `Gateway.checkWriteToken` (src/protocol/invoke.go) is used by `allowWrite` and the `/ws` auth frame: a client over the limit is refused with `resource_exhausted`, the seconds to wait and `Retry-After`, even with the correct token (or the limit would not slow a guess); a wrong token costs one try and answers `write_token_invalid`. The compare stays `subtle.ConstantTimeCompare`. A request from this machine naming no client is not limited, as for the other limits.

## Proved

src/protocol/writetoken_info_test.go: `TestWriteTokenWrongAttemptLimit` (429 with Retry-After, a correct token refused inside the window, another client unaffected, a correct token works after the window), `TestWriteTokenNeverLogged`. Not run live.

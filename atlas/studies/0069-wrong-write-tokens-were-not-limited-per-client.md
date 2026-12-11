---
kind: study
number: 69
title: Wrong write tokens were not limited per client
status: built
date: 2026-12-11
public: true
summary: "Before this change nothing limited wrong write tokens per client: the request and call guards count every request alike, so a guess cost one of a 200-request burst. A per-client limit on wrong tokens (5 at once, then one per 12 seconds) now refuses a wrong token while it is over, says when to retry, and never limits a correct token."
---

Links: Issue 1488 (gateway half), ADR 0071 (the write rule, with its 2026-12-11 note), RFC 0035 (the write token), RFC 0032 (the rate limits).

## What was missing

With `protocol.allow_remote` on and sign-in off, every write needs the write token (ADR 0071). A client could try tokens as fast as the general limits allowed. Evidence on main at 870867a5, 2026-12-11:

- src/protocol/limit.go:267 `admitRequest` and :281 `admitCall` take one token of a per-client bucket for every request or call (burst 200, 20 a second by default). Neither looks at the outcome of a token check.
- src/protocol/invoke.go:70 `allowWrite` compared the token with `writeTokenOK` and returned a refusal; nothing recorded the failure.
- src/protocol/ws.go:130 did the same for the `/ws` auth frame, with no limit at all besides the connection itself.
- A wrong token and a missing token were also the same refusal under `allow_remote` (`remote_write`), so a client could not tell a typo from no token.

## The fix

`Limits.WrongToken` (a `Rate`, default 5 at once then one every 12 s) reuses the existing `limiter` (src/protocol/limit.go). `Gateway.checkWriteToken` (src/protocol/invoke.go) is used by `allowWrite` and the `/ws` auth frame. The constant-time compare (`subtle.ConstantTimeCompare`) runs first: a correct token always passes, takes nothing from the limiter and is not delayed. Only a wrong token takes from the client's budget; when it is empty the wrong token gets `resource_exhausted`, the seconds to wait and `Retry-After`, else `write_token_invalid`. A request from this machine naming no client is not limited, as for the other limits.

Why a correct token is never limited (revised 2026-12-11, same PR): an earlier draft of this PR also stopped the right token while the budget was spent. Clients behind one address (a proxy, an office) would then lock each other out, and an attacker who spent the budget on purpose could lock the operator out of writes. Refusing the correct token added nothing against guessing, so the head compares first and a correct token always passes and takes nothing.

What the limit is, and is not (security read, 2026-12-11): it slows the noise of wrong tokens and keeps their refusals to a trickle in the logs. It does not cap guesses: every request still gets a right or wrong answer, and a client that rotates addresses gets a fresh budget. The real protection is the token's length (the minted one is 32 random bytes, 256 bits, cli/settings.go `mintToken`) and the per-request limits. A token the person sets (`protocol.write_token`, `AHTO_WRITE_TOKEN`) is as strong as they make it, so `ahto serve` logs a warning at start when it is shorter than 32 characters (cli/settings.go `warnShortWriteToken`; no refusal, never the token or its length). Behind a proxy, the proxy must set or overwrite CF-Connecting-IP, X-Real-IP and X-Forwarded-For (src/protocol/limit.go `clientOf` reads them when the socket is loopback), else a client can rotate addresses or spend another client's budget; a correct token is not affected.

## Proved

src/protocol/writetoken_info_test.go: `TestWriteTokenWrongAttemptLimit` (HTTP: 429 with Retry-After for wrong tokens past the limit, a correct token passes at once with the limit spent, another client unaffected), `TestWriteTokenCorrectNeverConsumes` (HTTP, gRPC and the /ws auth frame: many correct calls, then 5 wrong ones are still allowed and the 6th is refused), `TestWriteTokenNeverLogged`; cli/writetoken_test.go `TestShortWriteTokenWarns` (warning for a short token, none for a long or minted one, the token text never in the log); `TestGetInfoWritesNeedToken` also covers a public gateway. Not run live.

---
kind: study
number: 112
title: The CLI session helper ends the idle session it replaces
status: done
date: 2026-12-16
public: true
summary: "liveSession in cli/mcpheaders.go signed in again when the kept session idled out and left the old one alive, so sessions piled up per key. It now ends the replaced session (RevokeSession, as the new session of the same key) when it knows its id; a failed end is logged and does not fail the sign-in. Not covered: a missing cache file or a cache for another gateway address, where no id is known, and a client label (issue 1636, item 2)."
---

## What was asked

Issue 1636: with several CLI and MCP helper callers, one key showed dozens of live sessions. `liveSession` kept one session per cache file and signed in again without ending the one it replaced. Wanted: end the replaced session when it is still known, touching only that session; a test that mints, invalidates and mints again; a failed end must not fail the new sign-in. A client label was also asked for.

## What was found

Checked on origin/main 06d29de5 (2026-12-16). `liveSession` (`cli/mcpheaders.go`) reads the cache, calls GetSession, and on an idle answer (OK with `NeedsReauth` or a passed idle expiry) signs in again and overwrites the cache. The idle session stays on the gateway until its life limit. Reused existing code: RevokeSession (`src/identity/sessions.go`, ends a session by id, a member only its own) and the way `endSession` in `cli/identity_addkey.go` uses it. No second revoke path was added.

The old id is only known when GetSession answered OK, so only the idle case is fixable on the client: a missing cache file or a cache for another address leaves nothing to look up. A session that GetSession no longer finds is already gone.

## What was decided

Keep the id from the GetSession answer in the idle branch, and after the new session is kept, call RevokeSession for that id under the new session (the same key, so the same person). An idle session may call only GetSession and SignOut (`idleOK`, `src/identity/authorize.go`), and SignOut would also clear the gateway's secret, so the new session does the ending. The call has a timeout (`revokeTimeout`); any error is logged and the new session is returned. No key, token file or credential is touched.

## What was built

`endReplaced` and a one-line id capture in `liveSession`; test `TestLiveSessionEndsTheSessionItReplaces` (ends the replaced session under the new session, a failed end is no failure, no kept session ends nothing). The test fails on origin/main and passes on the branch.

## Not done

The client label (issue 1636, item 2) and the piles from missing or foreign-address caches stay open.

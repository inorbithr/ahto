---
kind: study
number: 74
title: ahto mcp-headers kept a session that had idled out, because GetSession answers OK for one
status: built
date: 2026-12-12
public: true
summary: "liveSession kept a cached session whenever GetSession answered OK, but GetSession is one of the two calls an idle session may still make, so an idle session passed the check and the next real call failed Unauthenticated; liveSession now reads needs_reauth and idle_expires_at and signs in again."
---

# What broke

`liveSession` (`cli/mcpheaders.go`) asks the gateway `IdentityService.GetSession` and, on OK,
returns the cached session. In `src/identity/authorize.go`, `idleOK` lets an idle session call
`GetSession` and `SignOut` (lines 123 and 267 to 269), so a session past its idle limit still
answers OK. The caller then used it and the next call failed Unauthenticated with
"the session is idle past its limit: reauthenticate with its key" (errReauth).

# Evidence

The new `TestLiveSessionIdle` in `cli/mcpheaders_test.go` answers GetSession OK with an idle
session. On main (2026-12-12) it fails: liveSession returns the kept session. With the fix it passes.

# Decision and fix

Read the response: the session is ended when `needs_reauth` (field 8) is true or
`idle_expires_at` is set and in the past; then sign in again, as for any other answer. Identity
off (FailedPrecondition, Unimplemented) still gives "" and Unavailable still an error.

# Not proven

Against a live gateway whose clock passes the idle limit: the test answers from a fake
connection, and the gateway side is covered by `src/identity/authorize_test.go`.

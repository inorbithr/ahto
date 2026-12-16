---
kind: study
number: 115
title: The agent credential reads across repositories through a published port
status: done
date: 2026-12-16
public: true
summary: "Since #1701 a member whose read rests on the network-wide member role reads only what the share list shares, unless the caller is on the node's own machine. The ADR 0062 agent credential reaches a containerized gateway through its published port, so the gateway sees no local caller and refused source_list_repositories (agent path run 49776387259). The owner now writes a member grant on every repository (repoglob.All) for that credential when the helper makes a session, and the authorizer lets such a grant read across repositories. A member another owner admitted keeps the share-list rule."
---

## What was asked

Issue 1719: the agent path check fails on main after #1701. The agent's signed-in MCP
session was refused `source_list_repositories`.

## What was found (2026-12-16)

- The helper `setup` writes is `ahto mcp-headers --listen <addr> --member`: it signs in with
  the agent credential, a device key admitted as `read` (`cli/mcpheaders.go`, `memberSession`).
  It is a member, not the owner.
- The gateway runs in a container and the agent calls through the published port, so the
  socket peer is the container network's gateway address: `Caller.Loopback` and
  `SocketLocal` are false (`src/protocol/http.go`).
- In `authorize` (`src/identity/authorize.go`) the member branch refuses a `NEED_READ` call
  when `!own && !scopedMember && !c.IsLoopback() && !s.sharedRead(...)`; `ListRepositories`
  is in `spansRepos`, so `sharedRead` is false. The same call is what the skill examples
  start from, so steps 2, 3 and 4 failed.
- A source address cannot be the signal: any container on the same network has it. Headers
  and the `ahto-loopback` metadata are built by the gateway from the Caller it derived
  (`Caller.outgoing`), never copied from a request (test added).

## What was decided

The node's owner, on its own machine, writes a grant for the agent credential on the log:
member on `repoglob.All` (a new glob that matches every key, since `*` does not cross a
`/`). The authorizer lets a member holding it read across repositories (`readsAll`), in
`Authorize`, `Reauthorize` and `MayListRepositories`. It rests on the credential's grant in
the log alone, so a revoked session or grant ends a stream at the next re-check. A member
another owner admitted holds no such grant and keeps the share-list rule; an admin may give
the grant on purpose.

Not chosen: the node's own sign-in session counting as `own` (the helper is not the node
key), filtering `ListRepositories` (the other cross-repository reads, which the skill's
examples call, would still be refused), and passing the loopback flag (the gateway grants it
only to a socket on its own machine).

## What was built

`repoglob.All`, `identity.AllRepos`, `readsAll`, `memberSession` granting it when it makes a
session, and tests `TestAgentCredentialReadsAcrossRepositories`, `TestMatchAll` and
`TestForgedLoopbackHeaderIgnored`.

## Not proven

An agent credential whose session was kept before this change has no such grant until its
session is replaced (delete `mcp-session-member` beside the write token). The Docker run is
proven by CI (`agent-path`), not locally.

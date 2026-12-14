---
kind: study
number: 111
title: A member's reads ignored the share list
status: built
date: 2026-12-14
public: true
summary: "The authorizer let every session with the network-wide member role call every read rpc on every repository, so the share list (RFC 0034) held for dispatched runs only. A member read now asks Shares.Allows(network, repo, read) for the repository the request resolves to; calls that span repositories are refused for a member."
---

# What was asked

`docs/p2p.md` says nothing on the node goes to a network unless the node's settings share it.
Check that against the code that decides what a signed-in member may read.

# What was found

Read on 2026-12-14, main at e2fce6c8.

- `src/identity/authorize.go`, the final `switch` of `authorize`: `need == NEED_READ &&
  roles&RoleMember != 0` allowed the call. Nothing there looked at which repository the call
  reached.
- The scoped-grant block above it (`g.Scoped`) only adds roles for a matching glob; it never
  removes access the member role already gives.
- `Shares.Allows` had one production caller, `agent.Server.shareErr` (dispatch,
  `src/agent/dispatch.go`).
- So a member session from another machine could call `GetTree`, `GetFile`, `Search`,
  `RunQuery`, `ListRepositories` and the rest of the source reads for a repository the node
  never shared. The test reproduces it: the member cases fail before the change with a nil
  error where `PERMISSION_DENIED` is wanted.

# What was decided

One check, the one that exists: `Shares.Allows(network, key, AccessRead)`, asked in the
authorizer for a member whose read rests on the network-wide member role only. It uses the
`Resolve` hook of the scoped roles and pins the field to the resolved id. A caller on this
machine's socket, an admin and a scoped member grant that covers the repository are unchanged.
Calls that span repositories, or leave the repository field empty, are refused for such a
member, since filtering their answers needs the answering service and not the authorizer.

# What was built

`Service.Shares`, `Service.Network`, `sharedRead` and the `spansRepos` set in
`src/identity/authorize.go`; the wiring in `cli/settings.go`; `TestMemberReadFollowsShares`
(fails before, passes after); `BenchmarkAuthorizeAdmin`. Allocations on the admin and member
`base.Ping` paths are unchanged (4 B/op, 1 allocs/op before and after).

# What stays unproven

Not run against two real nodes. Task, monitor and function reads and the built-in functions
do not ask the list. The UI of a member, which lists repositories, now gets a refusal until
the list is filtered.

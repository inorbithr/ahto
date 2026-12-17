---
kind: study
number: 122
title: A relay or bootstrap node is a live member and must not get repositories
status: done
date: 2026-12-17
public: true
summary: "Shares.Allows answers for a network, a repository and an access level, and says nothing of who asks. A node admitted only as relay or bootstrap is a live member of the network, so a peer path that checked liveness and the share list would hand it repositories. Shares.AllowsNode now also requires the member role."
---

## What was asked

Any path that hands a repository, or data derived from one, to a peer must require the peer's node role `member`, not only that it is a live member (issue 1752, PRD 0017, RFC 0008, ADR 0084).

## What was found

- `Shares.Allows(network, repo, access)` (src/p2p/shares.go) takes no peer. Its two callers are credential paths: `Service.shared` in src/identity/authorize.go (a person's session, whose member role is checked there) and `Server.shareErr` in src/agent/dispatch.go (a dispatch from a signed-in person). Neither knows the calling node, so today no repository leaves a node on node role or on live membership alone.
- The roles of a node live in the membership logs (`Policy.roles`, src/p2p/relay.go; v2 `transportRoles`, v1 `Log.roles`). Liveness (`Policy.liveMember`, `Allowed`) ignores them. A node admitted as `relay` or as `relay` and `bootstrap` is live. No peer path that serves repositories exists yet (RFC 0008 chunk 5, split in RFC 0049), so the gap was latent: a public relay node holding only relay and bootstrap was safe because no path asked roles.
- An admit with no roles is stored as `member` (members.go, service.go `withClientRole`), so existing members keep working.

## What was decided

One check at the share rule, so every peer path inherits it: `Shares.AllowsNode(policy, peer, repo, access)` is `Policy.memberNode(peer)` (named by a log, live, not disabled, member bit set, client bit not set) and then `Allows` for the policy's own network. It reads the same two logs as the relay ACL and adds no state. Chunk 5 paths (and any later one that serves repository data to a node) call `AllowsNode`; `Allows` alone stays for the credential paths above, where the person's role is the check.

## What was built

`Policy.memberNode`, `Shares.AllowsNode`, and `TestSharesAllowsNodeNeedsMemberRole` on both log versions: a member node gets the shared repository; a relay-only node, a relay and bootstrap node and a stranger do not; a repository that is not shared is refused for a member. `BenchmarkSharesAllowsNode` shows zero allocations.

Review additions: the network is carried by the policy so a caller cannot mix a policy and another network's name; a client (phone) node is refused; `StreamProtos`, `ServeStream` and `serveRepos` make every registered stream protocol listed and force the repository ones through `AllowsNode`; the identity test shows the key of a relay and bootstrap node is no credential.

## What stays unproven

No peer path serves repositories yet, so nothing was run end to end; chunk 5 must call `AllowsNode` and carry its own proof.

## Follow-up 2026-12-17 (issue #1815): the guard sees every registration path

The first guard counted `.SetStreamHandler(` in `src/p2p/*.go` only. That left the listener path of the authority protocol (`gostream.Listen` in `src/p2p/authority/transport.go`, name "authority", not in `StreamProtos`), `SetStreamHandlerMatch`, and any handler registered in another package. Now: `p2p.ListenStream` is the listener variant of `ServeStream` (same listing, same refusal), "authority" is listed with ServesRepos false, and `TestStreamProtosAreListedAndGated` walks every non-test `.go` file under `src/` and fails with file and line on any `SetStreamHandler`, `SetStreamHandlerMatch` or `gostream.Listen` outside the three helpers in `src/p2p/sync.go`. `TestStreamRegistrationScanSeesEveryPath` proves the scan on a scratch tree (any package, any depth, tests and comments skipped). Negative control, scratch only: a direct `SetStreamHandler` in `src/function` failed the guard with `../function/zz_negctl.go:5`. Unproven: a registration built some other way (reflection, a wrapper around libp2p) is not seen.

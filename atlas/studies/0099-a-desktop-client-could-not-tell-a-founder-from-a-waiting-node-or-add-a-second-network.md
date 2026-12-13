---
kind: study
number: 99
title: A desktop client could not tell a founder from a waiting node, add a second network or join a psk network
status: built
date: 2026-12-13
public: true
summary: "GetSelf and ListNetworks now say is_member and holds_ca_key, CreateNetwork and a psk JoinNetwork pick listen addresses the settings check accepts, and /readyz waits for the authority's genesis; the client join request is left out with its proposed shape."
---

# What was asked

Issue #1583 (PRD 0013, RFC 0051, ADR 0008): five gaps a desktop client found against a scratch build on
loopback (2026-12-12). Fix 1, 2, 3 and 5 and add 4 only if small.

# What was found

Read on origin/main (d761ed89), 2026-12-13:

| Gap | Where | Finding |
| --- | --- | --- |
| 1 founder or waiting | `src/p2p/service.go` `GetSelf`, `ListNetworks`; `src/p2p/node.go` `Status` | The answers had counts and the peer id, nothing about the node's own place in the log. `Node.admin` (`holdsCA`, `src/p2p/join.go`) and `Log.Member` already hold both facts. |
| 2 second network | `src/p2p/settings.go` `Validate`; `cli/p2p_invite.go` `createNetwork` | `Validate` refused any server with two networks when one had no `listen`, so the first network (on `p2p.listen`) was refused as well as the new one. |
| 3 psk join | `src/p2p/settings.go` `Validate`, `psk_file` check | A network with no `listen` uses `p2p.listen`; with the QUIC listener there, a psk network is refused. `joinNetwork` wrote no listen. |
| 4 client join request | `src/p2p/join.go` `Node.Announce` | No caller outside tests. It needs a running node of the joiner in the network, and `JoinNetwork` returns `restart_required`. |
| 5 /readyz | `cli/settings.go` `NotReady` hook, `src/identity/service.go` | The hook only knew the source heads. `identity.ErrNoGenesis` is the sign-in refusal while the log has no first entry. |

No second implementation of any of these existed. One duplicate noted: `Settings.Listen` defaults appear in `SetDefaults` and in the new `TCPOnly`/`FreeListen`, which read the same addresses rather than copy them.

# What was decided

- Add fields, renumber nothing: `GetSelfResponse.is_member = 11`, `holds_ca_key = 12`; `Network.is_member = 12`, `holds_ca_key = 13`.
- One network may share `p2p.listen`; the second without a `listen` is refused (same text). A new network with none asks `Settings.FreeListen` (free TCP port and the same UDP port, not named by any saved network).
- A psk join with no `listen` writes TCP-only addresses (`pskListen`).
- `identity.Service.NotReady` feeds the existing `protocol.Options.NotReady` hook after the source reason. No second hook.
- Item 4 is not built: who dials, and when, is a design choice. Proposed shape is in RFC 0051, section "Client API gaps found by a desktop client".
- The TLA+ specs do not model these calls; none changes.

# What was built

The fields and `Log.liveMember`; `Settings.TCPOnly`, `Settings.FreeListen` and the relaxed check; `freeListenFor` and `pskListen` in `cli/p2p_invite.go`; `Service.NotReady` and its wiring in `cli/settings.go`; docs in `docs/p2p.md` and `docs/gateway.md`. Tests: `TestSelfSaysMemberAndCAKey`, `TestFreeListenAndSharedListen` (`src/p2p`), `TestSignInNoGenesis` (`src/identity`), `TestP2PServiceSecondNetworkPicksListen`, `TestP2PServicePSKJoinWithQUICListener` (`cli`). The two cli tests were run against origin/main and failed with the refusals named in the issue.

# What stays unproven

A real desktop client against the built gateway; `/readyz` over HTTP with a founding authority (the unit test covers the hook, not the 2 s window); a picked port is free when chosen, another process may take it before the restart.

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

# Review fixes (2026-12-13)

- **Validate regression.** A network on `p2p.listen` plus a second with an explicit listen on the same port passed `Validate` and failed at bind. `Validate` now claims `p2p.listen`'s addresses for the one network that uses it (in either order of the two networks), so the duplicate-port check names the clash (`... is also networks[n]'s`). Test: `TestValidateSharedListenPortCollides` (explicit after shared, explicit before shared, a different port passes).
- **/readyz over HTTP.** `TestReadyzWaitsForGenesis` (`src/identity`) serves the identity service behind the real gateway handler with the same `NotReady` hook `cli/settings.go` installs: 503 naming "the authority has no genesis yet", then 200 once `authority.Found` writes the genesis; identity off stays 200.
- **FreeListen and holds_ca_key.** `TestFreeListenSkipsTakenPorts` makes the OS probe offer, in turn, a port another network lists, a port `p2p.listen` lists, a port another process holds on UDP, and a free one: the result has equal TCP and UDP port numbers, is the free one, and the settings are unchanged. The probe is a package variable (`probeTCP`) for that test only. `TestListNetworksStoppedHoldsCAKey` covers a stopped network: founder true, waiting node false, list network false.
- **Disclosure.** `is_member` and `holds_ca_key` are returned by `GetSelf` and `ListNetworks`, which need `network.read` (`NEED_NETWORK_READ`): with identity on, a person holding `network.read` or admin; with identity off, whoever the gateway lets in (loopback owner, or a caller holding the write token when remote access is on). Such a caller can already read the network's CA, fingerprint, peer id, member count and shares from the same calls, and `ListMembers` shows every member of the log. The two booleans add one fact about this node: whether it holds the CA key (it can admit members) and whether the log lists it. That is what a client needs to offer "found" or "wait for admission"; it exposes no key material, only that a file exists. A caller without `network.read` gets neither call.

# Follow-up: a non-psk join with no listen (2026-12-13, issue #1651)

- **Found.** On main 569f40c4 a second non-psk `JoinNetwork` with no `listen` was refused with "each network sets its own listen". #1614 fixed `CreateNetwork` and the psk join only; `joinNetwork` in `cli/p2p_invite.go` wrote a listen for a psk invite alone.
- **Decided.** The join asks the same `freeListenFor(ctx, false)` that `createNetwork` uses, so it reaches `Settings.FreeListen` (TCP port and the same UDP port). No second picker. The first network on a node still gets none (it keeps `p2p.listen`), and a caller's explicit `listen` is used as given, so a colliding one is still refused by the settings check. The psk branch is untouched.
- **Built.** The `else` branch in `joinNetwork`; `TestP2PServiceSecondJoinPicksListen` (`cli`): two networks exist, an explicit listen on another network's port is refused and nothing is saved, then a join with no listen writes a TCP and a UDP address with equal port numbers, not shared with another network, and the settings of the existing networks are unchanged. It failed on origin/main with the refusal above. `TestP2PServiceSecondNetworkPicksListen` still covers the psk join (TCP-only).
- **Duplicates.** None new: `createNetwork` and `joinNetwork` both go through `freeListenFor`; `pskListen` stays the one psk variant (it also reuses `p2p.listen`'s TCP part).
- **Unproven.** A real desktop client joining a second network; the picked port may be taken by another process before the restart.

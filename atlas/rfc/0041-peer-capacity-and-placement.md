---
kind: rfc
number: 40
title: Peer capacity and placement
status: draft
date: 2026-12-01
public: false
summary: "A caller that sends an agent run to another peer today names the peer (`--on <peer>`). This RFC lets it say `--on auto`. Each peer reports what it can take now (free run slots per sandbox provider, the agents and models it allows, and its load) as a `capacity` section of the signed node snapshot of RFC 0037, so there is one way to report node state, not two. The caller pulls it over the signed-in gateway session it already uses to dispatch, keeps it for about 10 seconds, filters the configured peers by agent, model and provider, and picks the one with the most free slots. If a peer is full when the run arrives, the caller tries the next peer once. Docs only: nothing is built until this RFC is accepted."
---

# Peer capacity and placement

## Asked (2026-12-01)

A run can go to another peer today, but the person must pick the peer and learn it is full only
when the run is refused. Write the RFC for letting the caller say `--on auto`: what a peer
reports, how the caller pulls it, how it picks, what happens when nothing fits, who may be
picked, and what happens when the chosen peer fills up meanwhile. It reuses the signed node
snapshot of [RFC 0037](0037-signed-node-stats-snapshot.md) and does not add a second report.
Docs only; no code until this RFC is chosen.

## What exists (read 2026-12-01, main at 460cee2)

- **Dispatch to a named peer** ([RFC 0030](0030-agent-dispatch-to-a-peer-sandbox.md)). `agent run --on <peer>`
  puts `on` in the run request. `dispatchTo` (`src/agent/dispatch.go`) looks the name up in
  `agents.dispatch.peers`, dials the peer, signs in (the sign-in pins the peer ID), calls
  `AgentService.Dispatch` and follows the stream. `on` already reaches the CLI, the API, MCP
  and REST, because those are generated from the same request message.
- **The run row records the peer.** `runs.Store.Assign` moves a run from Queued to Assigned with
  a peer name, and `Refuse` moves it back with a reason. The recorder (`src/agent/runs.go`)
  already uses both when a peer declines.
- **A peer limits itself in one place.** `agents.dispatch.max_runs` (`DefaultMaxRuns` = 2) caps
  the dispatched runs a peer holds at once. `Server.hold` answers `RESOURCE_EXHAUSTED`
  ("this peer runs N dispatched runs at once") when the cap is reached. This is the only
  admission limit, so it is the only capacity a peer can report truthfully.
- **What a peer allows.** `agents.dispatch.accept` turns dispatch on. The peer's `Dispatch`
  handler resolves the model against the agent's allowed list and needs the agent enabled with a
  usable credential. The sandbox provider comes from the request, default `firecracker`.
- **Access.** AgentService and P2PService are admin-only when sign-in is on
  (`src/identity/authorize.go`); a caller reaches a peer only as the signed-in admin whose
  PeerID the dial pinned.
- **RFC 0037 and its chunk 1, PR 257** (open). `DebugService.GetNodeStats`
  (`GET /v1/debug/node/stats`) takes a `GetNodeStatsRequest` with `window_seconds` (0 is 10,
  clamped to 1..60) and answers a `GetNodeStatsResponse` with `schema` (`ahto.node.stats/v1`),
  `body` (a JSON string), `fingerprint` (the network's public fingerprint in hex), `key` (the
  node's log key in hex) and `signature` (base64 ed25519 over SHA-256 of `ahto/node-stats/v1\n`
  followed by `body`). The response carries no network name and no peer ID. Its access is
  P2PService's, not DebugService's: with sign-in on, an admin only (`PERMISSION_DENIED` for a
  member); with sign-in off, loopback only; a public or remote gateway without sign-in does not
  serve it; no node key gives `UNAVAILABLE`. It reports build, CPU, memory and disk, measured
  over the window. It has nothing about run slots, agents or models.
- **Nothing reports capacity.** No RPC says how many runs a peer can take, and `ListPeers`
  (P2PService) lists addresses and peer IDs only.

## Decision

1. **One report: the node snapshot grows a `capacity` section.** Capacity is node state, and
   RFC 0037 already is the signed node-state document. A second RPC and a second signed format
   would be two ways to report node state. This RFC asks for one additive section and one
   request field on `GetNodeStats`; it does not build `GetNodeStats` (PR 257 does), and it waits
   for PR 257.
2. **Capacity is admission state, read at call time, with no measuring window.** It is the
   peer's own counters and settings, so it costs microseconds. The CPU, memory and disk of 0037
   stay machine measurements for the proof page; placement does not use them in this version.
3. **The caller pulls it, on demand, with a short cache.** No push, no stream, no gossip. The
   pull uses the dial and sign-in dispatch already uses.
4. **`--on auto` is a reserved peer name.** A peer named `auto` in `agents.dispatch.peers` is
   refused at config validation, so the word can never mean two things.
5. **The rule is a filter, then a sort:** filter by agent, model and provider with a free slot;
   sort by most free slots, then least load, then name.
6. **A full peer is retried once.** Only `RESOURCE_EXHAUSTED` from the first choice moves the
   run to the next candidate, once. No queue.
7. **Only configured peers, only as a signed-in admin.** Placement never discovers peers
   itself.

## Design

### What a peer reports

A `capacity` object in the body of `ahto.node.stats/v1`, signed with the rest of the body:

```json
"capacity": {
  "accepts": true,
  "running": 1,
  "max_runs": 4,
  "providers": [{ "name": "firecracker", "free_slots": 3, "total_slots": 4 }],
  "agents": [{ "name": "claude", "models": ["sonnet", "opus"], "default_model": "sonnet" }]
}
```

- `accepts`: `agents.dispatch.accept` is on and a sandbox provider is available.
- `running`, `max_runs`: the dispatched runs held now (the counter `hold` uses) and
  `agents.dispatch.max_runs`. Load is `running / max_runs`.
- `providers`: per sandbox provider, `free_slots = max(max_runs - running, 0)`. `max_runs` is
  one cap shared by all providers, so each provider reports the same free count; the field is
  per provider so a provider-level cap can be added without changing the shape. Today
  `sandbox.Provider` exposes no slot count, so none is invented.
- `agents`: only an agent `Dispatch` would take now: enabled, credential usable. Each lists the
  models the peer allows and its default model (used when a request names none).
- No paths, host names, addresses or user names, and no network name or peer ID, as in PR 257. Absent means unknown: a peer that
  cannot tell leaves a field out, and the caller treats a missing field as "does not fit".

`GetNodeStatsRequest` today has only `window_seconds`, and the window never goes below 1 s. A
capacity-only pull would add a request field (`sections: ["capacity"]` on `GetNodeStatsRequest`)
that skips the measuring window, so a placement pull answers at once instead of after 10 s. With no
`sections`, 0037's behaviour is unchanged.

### Signed or not

Signed, because it is the same document. The signature proves the numbers are unchanged since
that node signed them. Placement does not rely on it: it already talks to a peer whose PeerID
the sign-in pinned over an authenticated session, and a peer that lies about capacity only
changes where the caller's own run goes, which that peer then accepts or refuses itself.
The caller therefore reads the body and does not check the signature on the hot path. It may
check it when a peer misreports, to say so in the error.

### How often

On demand and cached. A pull happens when `--on auto` is used and a peer's entry is older than
about 10 s. The caller keeps one entry per peer, drops a peer's entry when it answers
`RESOURCE_EXHAUSTED`, and subtracts one free slot from the cached count when it picks that
peer, so a burst of runs spreads before the cache is read again. The cache is in memory and
never persisted. A peer that does not answer within about 5 s is left out of that placement and
named in the error if nothing else fits. Peers are asked in parallel.

### How the caller places

`ahto agent run --on auto`, and `on: "auto"` in the API, MCP and REST, which already carry `on`.

1. Take `agents.dispatch.peers` (nothing else), sorted by name.
2. Pull each peer's capacity as above.
3. Keep a peer when all hold: `accepts`; the agent is in `agents`; the requested model is in its
   `models` (a request with no model needs a `default_model`); the requested provider (default
   `firecracker`) is in `providers` with `free_slots > 0`.
4. Sort the kept peers by `free_slots` descending, then load ascending, then name.
5. Assign the run row to the first with the existing `Assign`, dial it with the existing code,
   and dispatch.

The chosen peer is the run row's peer, as for a named peer. One run event, `placed`, says why:
`auto: picked alpha (3 free of 4)`.

### When no peer fits

The error lists every configured peer and why it was left out:

```
no peer can take the run (agent claude, model "opus", provider firecracker):
alpha: is full (0 of 2 slots free); beta: does not allow model opus; gamma: timed out
```

- `RESOURCE_EXHAUSTED` when at least one peer would fit except that it is full: trying again
  later can work.
- `FAILED_PRECONDITION` when no peer allows the agent, model or provider, or no peer is
  configured: trying again changes nothing.
- No queueing. The run is not created.

### Who may be picked

- Only peers in `agents.dispatch.peers`. A peer on the network that is not listed is never a
  candidate, however much room it has.
- Only as members: the dial pins the PeerID and the sign-in must succeed. A peer that does not
  accept the sign-in is left out with its reason.
- The caller must be an admin of its own node: `--on auto` goes through the same AgentService
  rules as `--on <peer>`. A non-admin member gets `PERMISSION_DENIED`, as today.
- The capacity pull needs the same rights as the dispatch it prepares: an admin at the peer.

### Access decision

- The capacity pull is allowed only for a caller signed in as an admin at that peer, over the
  PeerID-pinned dispatch session. A peer with sign-in off serves `GetNodeStats` to loopback only,
  so a remote caller cannot pull its capacity, and it could not dispatch to it either.
- **The pull goes to the peer's gateway, not over a p2p session.** Dispatch reaches a peer by
  `dialPeer` (`src/agent/dispatch.go`): gRPC to the gateway at the peer's `url`, TLS for
  https, then `SignIn`. The capacity pull uses that same connection and session, so it needs
  nothing new on the p2p side. PR 257 adds no route for `GetNodeStats` over a p2p session, and
  this RFC does not add one.
- **The peer needs sign-in on.** On a gateway that takes remote clients, `GetNodeStats` is
  served to a signed-in admin only; with sign-in off, both the deny list and the handler refuse
  it. Dispatch has the same need: the agent service is refused to remote callers without
  sign-in, so a peer with sign-in off cannot take a dispatched run either. Such a peer gives no
  capacity, which the caller reads as "unknown, does not fit" and leaves it out with the reason
  `capacity not served (sign-in is off there)`. This RFC does not loosen the sign-in-off
  refusal.
- It adds no member-level, non-admin or unauthenticated read. A member gets
  `PERMISSION_DENIED`, as for the rest of the snapshot.
- It changes nothing in `GetNodeStats`'s existing rules: the same access check covers the
  `capacity` section and the `sections` field, and no new method is added.
- The `capacity` section, like the rest of the snapshot, names no network and no peer ID. The
  caller ties the answer to a peer by the session it pulled over (pinned to that peer's PeerID
  at sign-in), never by a field in the body. The `key` and `fingerprint` of the response are not
  used to choose or name a peer.

### When the peer is full on arrival

Capacity is a few seconds old, so the peer can fill before the run arrives and answer
`RESOURCE_EXHAUSTED`. When the first choice does:

1. Drop its cache entry.
2. Return the row to Queued with the existing `Refuse` (reason: the peer was full), then
   `Assign` it to the second candidate, and dispatch there. The row's peer is now the second.
3. If that one also refuses, or no second candidate exists, fail with the same error as "no
   peer fits". Two attempts at most.

Any other error (sign-in refused, model refused, dial failed, the run started and failed) does
not retry: the run may have started, or the cause is not room. A dial or sign-in failure before
the run is sent is reported as it is today.

### Alternatives considered

- **A new `AgentService.GetCapacity` RPC.** Simple, answers at once, and it is where the slot
  counter lives. Rejected here because node state should have one report,
  and a second signed or unsigned report next to 0037 is the duplicate to avoid. It remains the
  fallback if RFC 0037 does not take the section.
- **Add capacity to `ListPeers`.** `ListPeers` is the membership view, with addresses; mixing
  in per-call load makes a cheap list slow and changes its access story.
- **Peers push capacity, or gossip it.** More moving parts and a protocol change (so a TLA+
  spec under [RFC 0036](0036-formal-specs-for-protocols.md)), for numbers that a pull gets
  within seconds.
- **Ask each peer to run the run and take the first yes.** No pre-filter, but it starts
  sandboxes speculatively and loads every peer for one run.
- **Weight by CPU, memory or cost.** Better placement for heavy runs, but it needs the 10 s
  window and a model of what a run costs. Not now.
- **Queue when all are full.** Needs a place to hold the run and a way to wake it; the run
  states have Queued but nothing drains it to peers. Not now.

## Chunks, each with its grouped tests (once chosen, and once PR 257 has landed)

1. **The report.** The `capacity` section and the `sections` request field in `GetNodeStats`,
   built from the existing counter, `max_runs`, the agent list and the allowed models. Tests:
   free slots fall as runs are held and never go below 0; an agent that is off or has no
   credential is absent; `sections: ["capacity"]` answers without the window; no path or host
   name in the body.
2. **The rule and the pull.** A placement function and a cache in `src/agent`, reusing `Dial`,
   `SignIn` and the recorder. Tests with in-process fakes: picks the peer with free slots and
   the right model; skips a peer that does not allow the model; all full gives
   `RESOURCE_EXHAUSTED` with each reason; none allows gives `FAILED_PRECONDITION`; a peer that
   is full on arrival falls back once, the row's peer is the second, and a third try never
   happens; a peer named `auto` is refused at config validation.
3. **The surfaces.** `--on auto` help text and the `on` field comments in the proto, the
   docs, the generated SDKs and the API catalog.

## Risks

- **Stale numbers.** A 10 s cache can send a run to a peer that just filled. The one retry
  covers the common case; a second miss is an error, not a loop.
- **A lying peer.** It can claim room and then refuse, or claim a model it will not run. It
  only wastes the retry, and the peer itself still enforces its own limits. The caller never
  runs anything a peer did not accept.
- **Information given away.** Slots, models and load are visible only under `GetNodeStats`'s
  rules: an admin signed in at that peer (or loopback with sign-in off), the same rights as
  dispatching to it. The RFC widens no access and adds no machine details, network name or peer
  ID.
- **A herd.** Many callers picking the same peer at once fill it together. The decrement and
  the single retry soften it; random tie-breaks do not help when load differs, so none is added.
- **Free slots are a rough measure.** Two runs can differ a lot in cost. A peer with more free
  slots can be the slower machine. CPU-aware placement is left to a later RFC.
- **Dependence on PR 257.** If `GetNodeStats` changes or is dropped, the report moves to its own RPC, with
  the same fields.

## Not decided

- Whether RFC 0037 takes a `capacity` section and the `sections` field, or wants
  capacity as its own RPC.
- If a pull must also work for a non-admin member, the narrowest option is a separate
  admin-gated read of the capacity alone; nothing here widens `GetNodeStats`.
- Whether the caller should check the signature on every pull, or only on a mismatch.
- The tie-break after load: name (predictable) or random (spreads herds).
- Whether a per-provider cap should exist, which needs `sandbox.Provider` to expose a slot
  count.

## Not in this plan

- Queueing a run when every peer is full, and waking it later.
- CPU-, memory- or disk-aware placement, cost or latency weighting.
- Pushed or streamed capacity, and discovery of peers that are not configured.
- Placement for anything other than agent runs.
- Changes to the TLA+ specs or to RFC 0037's own text.

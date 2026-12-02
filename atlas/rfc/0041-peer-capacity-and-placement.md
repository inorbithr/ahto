---
kind: rfc
number: 41
title: Peer capacity and placement
status: draft
date: 2026-12-01
public: false
summary: "A caller that sends an agent run to another peer today names the peer (`--on <peer>`). This RFC lets it say `--on auto`. Each peer reports what it can take now (free run slots per sandbox provider, the agents and models it allows, and its load) as a `capacity` section of the signed node snapshot of RFC 0037, so there is one way to report node state, not two. The caller pulls it over the signed-in gateway session it already uses to dispatch, keeps it for about 10 seconds, filters the configured peers by agent, model and provider, and picks the one with the most free slots. If a peer is full when the run arrives, the caller tries the next opted-in peer once. Only peers that opt in with `auto: true` can be picked, a peer's numbers decide order and nothing else, and every gate of the chosen peer still applies. Docs only: nothing is built until this RFC is accepted."
---

# Peer capacity and placement

## Asked (2026-12-01)

A run can go to another peer today, but the person must pick the peer and learn it is full only
when the run is refused. Write the RFC for letting the caller say `--on auto`: what a peer
reports, how the caller pulls it, how it picks, what happens when nothing fits, who may be
picked, and what happens when the chosen peer fills up meanwhile. It reuses the signed node
snapshot of [RFC 0037](0037-signed-node-stats-snapshot.md) and does not add a second report.
Docs only; no code until this RFC is chosen.

## What exists (read 2026-12-02, main at 7567d73)

- **Dispatch to a named peer** ([RFC 0030](0030-agent-dispatch-to-a-peer-sandbox.md)). `agent run --on <peer>`
  puts `on` in the run request (`cli/agent.go:54`; `task.GetOn`, `src/agent/service.go:113`).
  `start` sends a request with `on` set to `dispatchTo` (`src/agent/service.go:135`). `dispatchTo`
  (`src/agent/dispatch.go:164`) looks the name up in `agents.dispatch.peers` (`:166`), dials the
  peer with `dialPeer` (`:72`), signs in (`:196`; the sign-in names the peer ID), calls
  `AgentService.Dispatch` (`:239`) and follows the stream. `on` already reaches the CLI, the API,
  MCP and REST, because those are generated from the same request message. A remote admin may
  use `on` but not run an agent on the gateway's own machine (`service.go:129`).
- **The run row records the peer.** `begin` (`src/agent/runs.go:97`) creates the row and calls
  `runs.Store.Assign` (`src/runs/store.go:517`), which moves it from Queued to Assigned with a
  peer name; `Refuse` (`store.go:522`) moves it back with a reason (`src/runs/state.go:25-35` lists the
  moves). The recorder's `declined` (`runs.go:149`) calls `Refuse` and then moves the row on to
  Failed, because no other peer takes it today. A retry therefore needs its own recorder step
  that stops after `Refuse`. `Store.AddEvent` (`store.go:594`) appends an event of any kind
  but `state`.
- **A peer limits itself in one place.** `agents.dispatch.max_runs` (`src/agent/settings.go:96`;
  `DefaultMaxRuns` = 2 at `:104`) caps the dispatched runs a peer holds at once. `Server.hold`
  (`dispatch.go:500`) counts them in `s.running` and answers `RESOURCE_EXHAUSTED` ("this peer runs
  N dispatched runs at once", `:514`) when the cap is reached. It is the only admission limit
  on the number of runs, so it is the only capacity a peer can report truthfully. `hold` runs
  last: the peer's other gates (below) answer first.
- **What a peer allows.** `agents.dispatch.accept` turns dispatch on (`settings.go:85`; refused
  at `dispatch.go:339`). The `Dispatch` handler (`:332`) takes only the `claude` agent (`:393`),
  enabled (`:396`), with a usable credential (`:412`), and resolves the model against the agent's
  allowed list with `ResolveModel` (`settings.go:253`). A model default exists per job kind:
  `DefaultModel(job)` (`settings.go:232`; run and ask differ). The sandbox provider comes from
  the request, default `firecracker` (`DefaultProvider`, `dispatch.go:37`), and must be in
  `DispatchOptions.Providers` (`:44`); `sandbox.Provider` (`src/sandbox/sandbox.go:32`) has no
  slot count.
- **The peer decides which repositories it takes** (RFC 0030; PR 307). Before `hold`, `Dispatch`
  refuses a repository that is not in `agents.dispatch.repos` (`dispatch.go:367`), or that the
  share list of the network that signed the caller in does not give `run` access
  (`s.dispatch.Shares.Allows(..., p2p.AccessRun)`, `:369`; wired by `shareGate` in
  `cli/settings.go:447` inside `dispatchOptions`, `:399`), or an egress host outside
  `agents.dispatch.egress_hosts`. Each answers `PERMISSION_DENIED`. The sending side checks none
  of it (`docs/p2p.md:74`): it learns from the refusal.
- **Access.** AgentService, DecideService and P2PService are admin-only when sign-in is on, and so
  is `DebugService.GetNodeStats` (`adminOnly`, `src/identity/authorize.go:178`; the method name
  is at `:37`). A caller reaches a peer only as the signed-in admin whose PeerID the dial pinned.
- **RFC 0037 chunks 1 and 2 are merged** (PR 257 and the follow-ups; see the built notes in
  [RFC 0037](0037-signed-node-stats-snapshot.md)). `DebugService.GetNodeStats`
  (`GET /v1/debug/node/stats`) takes a `GetNodeStatsRequest` whose only field is
  `window_seconds` (`proto/ahto/debug/v1/debug.proto:613`; 0 is 10, clamped to 1..60 by
  `nodestats.Window`) and answers a `GetNodeStatsResponse` with `schema`
  (`ahto.node.stats/v1`, `src/nodestats/nodestats.go:32`), `body` (a JSON string), `fingerprint`
  (the network's public fingerprint in hex), `key` (the node's log key in hex) and `signature`
  (base64 ed25519 over SHA-256 of `ahto/node-stats/v1\n` followed by `body`; `Domain`, `:35`,
  signed through `p2p.SignDomain`). The response carries no network name and no peer ID. Its
  access is P2PService's, not the rest of DebugService's (`src/debug/nodestats.go:22`): with
  sign-in on, an admin only (`PERMISSION_DENIED` for a member); with sign-in off, a public
  gateway or one taking remote clients refuses it; no node key gives `UNAVAILABLE`. The body
  (`nodestats.Body`, `:59`) holds `measured_at`, `window_seconds`, `build`, `cpu`, `memory` and
  `disk`, measured over the window; `Snapshot` waits out the whole window and lets concurrent
  calls share one wait. It has nothing about run slots, agents or models, so no field this RFC
  proposes exists yet. `Verify` (`:320`) reads the body with `json.Unmarshal` and ignores a field
  it does not know, so an added section does not break `ahto node stats verify`.
- **Nothing reports capacity.** No RPC says how many runs a peer can take, and `ListPeers`
  (P2PService, `proto/ahto/p2p/v1/p2p.proto:38`) lists addresses and peer IDs only.

## Decision

1. **One report: the node snapshot grows a `capacity` section.** Capacity is node state, and
   RFC 0037 already is the signed node-state document. A second RPC and a second signed format
   would be two ways to report node state. This RFC asks for one additive section and one
   request field on `GetNodeStats`. `GetNodeStats` is built and merged (RFC 0037 chunks 1 and
   2), so chunk 1 of this RFC can start once this RFC is accepted.
2. **Capacity is admission state, read at call time, with no measuring window.** It is the
   peer's own counters and settings, so it costs microseconds. The CPU, memory and disk of 0037
   stay machine measurements for the proof page; placement does not use them in this version.
3. **The caller pulls it, on demand, with a short cache.** No push, no stream, no gossip. The
   pull uses the dial and sign-in dispatch already uses.
4. **`--on auto` is a reserved peer name, and a peer is a candidate only when it opts in.** A peer
   named `auto` in `agents.dispatch.peers` is refused at config validation, so the word can never
   mean two things. A peer entry takes `auto: true` (default false); only those entries are
   candidates. Listing a peer so that people can name it does not let unnamed work reach it.
5. **The rule is a filter, then a sort:** filter by agent, model and provider with a free slot;
   sort by most free slots, then least load, then name.
6. **A full peer is retried once.** Only a `RESOURCE_EXHAUSTED` answered by the `Dispatch` call
   itself moves the run to the next candidate, once, and that candidate must also have
   `auto: true`. `RESOURCE_EXHAUSTED` is also what the gateway rate limiter returns
   (`src/protocol/limit.go:262`) and what `hold` returns (`dispatch.go:514`); from sign-in or from
   the capacity pull it means "left out", never a retry. No queue.
7. **Only opted-in configured peers, only as a signed-in admin, and a peer's numbers decide
   order and nothing else.** Placement never discovers peers itself, adds no gate and skips
   none: the chosen peer runs every check it runs for a named run. Opting in has two
   consequences, stated here as such: a prompt may reach two opted-in peers (the first that
   answered full, then the second), and an opted-in peer that lies about its numbers can win
   every sort and so receive the unnamed runs. Do not set `auto: true` on a peer you would not
   send the prompt to by name.
8. **Where it lives in the code.** The `auto` bool is a new field of `DispatchPeer`
   (`src/agent/settings.go:124`); the reserved name `auto` is refused in `Dispatch.validate`
   (`:584`, next to the `ValidID` check at `:587`). The placement function calls the existing body of
   `dispatchTo` (`src/agent/dispatch.go:164-239`) for the chosen peer and does not copy it. The
   recorder step that stops after `Refuse` is made by splitting `declined`
   (`src/agent/runs.go:149`) into a refuse part and a fail part, which `declined` then calls in
   turn, so a named run behaves as before and there is one implementation.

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
- `agents`: only an agent `Dispatch` would take now: the `claude` agent, enabled, credential
  usable (the checks at `dispatch.go:393-412`). It lists the models the peer allows and its
  default models, `default_model` for a run and `default_ask_model` for an ask, used when a
  request names none (`DefaultModel`, `settings.go:232`).
- No paths, host names, addresses or user names, and no network name or peer ID, as in the rest
  of the snapshot. It also says nothing about which repositories the peer takes or which hosts a
  run may reach: those are the peer's own gates, not capacity. Absent means unknown: a peer that
  cannot tell leaves a field out, and the caller treats a missing field as "does not fit".
- A document asked with `sections: ["capacity"]` holds `schema`, `measured_at` and `capacity`;
  the measurement sections are left out. The full snapshot's bytes do not change (a chunk 1
  test), and the section is additive to `ahto.node.stats/v1`, since `Verify` ignores a field it
  does not know.

`GetNodeStatsRequest` today has only `window_seconds`, and `Snapshot` always waits out the window
(never below 1 s: `MinWindow` is 1 at `src/nodestats/nodestats.go:39`, applied by `Window` at `:127-132`). A
capacity-only pull would add a request field (`sections: ["capacity"]` on `GetNodeStatsRequest`)
that skips the measuring window, so a placement pull answers at once instead of after 10 s. With no
`sections`, 0037's behaviour is unchanged.

### Signed, and what a peer's numbers may be used for

Signed, because it is the same document. The signature proves the numbers are unchanged since
that node signed them; it does not prove they are true (RFC 0037 says the same). Placement
therefore does not lean on it: the numbers arrive over the PeerID-pinned, signed-in session the
dispatch uses, and the caller reads the body without checking the signature on the hot path. It
may check it when a peer misreports, to say so in the error.

What a peer's numbers decide, and what they never decide:

- They keep or drop that peer, and order the peers that are kept. That is all. They cannot add
  a peer: candidates come from the caller's own `agents.dispatch.peers` entries with
  `auto: true`. They cannot widen a gate, name another peer, or change the repository, model
  or provider of the run.
- A peer that lies can attract unnamed runs that would have gone to another opted-in peer. It
  receives nothing a named run to it would not: the same request, and the same checks at the
  peer. This is why a peer is a candidate only when its entry opts in, so the operator decides
  per peer whether it may receive work it was not named for. A peer that claims room it lacks
  costs one retry (below).
- The body is bounded before it is read: at most 16 KiB, 4 providers, 8 agents and 32 models
  per agent, names of at most 64 printable characters. Counts must be 0 or more, with
  `free_slots <= total_slots` and `running <= max_runs`. A body outside that is read as
  "unknown": the peer is left out with `capacity not valid`. A string from a peer is only
  compared with the request; it is never printed, so a peer cannot put text in the caller's
  error, the run event or the terminal. The reasons shown are the caller's own words, with
  the peer's configured name.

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

- Only peers in `agents.dispatch.peers` with `auto: true`. A peer on the network that is not
  listed, or is listed without `auto`, is never a candidate, however much room it has. Anything
  `--on <name>` refuses, `--on auto` refuses: it never reaches a peer through a path a name
  does not.
- Only as members: the dial pins the PeerID and the sign-in must succeed. A peer that does not
  accept the sign-in is left out with its reason.
- The caller must be an admin of its own node: `--on auto` goes through the same AgentService
  rules as `--on <peer>`, including that a remote caller may use `on` but not run on the
  gateway's machine (`service.go:129`). A non-admin member gets `PERMISSION_DENIED`, as today.
- The capacity pull needs the same rights as the dispatch it prepares: an admin at the peer.
- **The peer's own gates stay the peer's.** The chosen peer runs `Dispatch` as for a name:
  `agents.dispatch.repos`, the share list of its network at `run` access (PR 307), the egress
  hosts, the model list, `max_runs`. Capacity does not say which repositories a peer takes, so
  a pick can land on a peer that refuses the repository. That answer is `PERMISSION_DENIED`
  naming the peer, and it is final: auto does not search the other peers for one whose policy
  says yes, so a run never moves from a peer's refusal to another peer. Only a full peer
  (`RESOURCE_EXHAUSTED`, from `hold`, which runs after those gates) is retried.
- The repository goes to a peer that has not yet accepted it only as the run request. A peer
  that refuses on its repository or share gate has fetched nothing (`docs/p2p.md:62-66`: the
  refusal comes before any row or sandbox).

### Access decision

- The capacity pull is allowed only for a caller signed in as an admin at that peer, over the
  PeerID-pinned dispatch session. A peer with sign-in off serves `GetNodeStats` to loopback only,
  so a remote caller cannot pull its capacity, and it could not dispatch to it either.
- **The pull goes to the peer's gateway, not over a p2p session.** Dispatch reaches a peer by
  `dialPeer` (`src/agent/dispatch.go:72`): gRPC to the gateway at the peer's `url`, TLS for
  https, then `SignIn`. The capacity pull uses that same connection and session, so it needs
  nothing new on the p2p side. `GetNodeStats` has no route over a p2p session, and this RFC does not add one.
- **The peer needs sign-in on.** On a gateway that takes remote clients, `GetNodeStats` is
  served to a signed-in admin only; with sign-in off, both the deny list and the handler refuse
  it. Dispatch has the same need: the agent service is refused to remote callers without
  sign-in, so a peer with sign-in off cannot take a dispatched run either. Such a peer gives no
  capacity, which the caller reads as "unknown, does not fit" and leaves it out with the reason
  `capacity not served (sign-in is off there)`. This RFC does not loosen the sign-in-off
  refusal.
- It adds no member-level, non-admin or unauthenticated read. A member gets
  `PERMISSION_DENIED`, as for the rest of the snapshot.
- It changes nothing in `GetNodeStats`'s existing rules (`src/debug/nodestats.go:22`, `adminOnly` in `src/identity/authorize.go:178`): the same access check covers the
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
   The recorder's `declined` fails the row after `Refuse`, so this needs a step that stops
   after `Refuse`.
3. If that one also refuses, or no second candidate exists, fail with the same error as "no
   peer fits". Two attempts at most.

Any other error (sign-in refused, model or repository refused, dial failed, the run started and
failed) does not retry: the run may have started, or the cause is not room. A dial or sign-in failure before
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

## Chunks, each with its grouped tests (once chosen)

1. **The report.** The `capacity` section and the `sections` request field in `GetNodeStats`,
   built from the existing counter, `max_runs`, the agent list and the allowed models. Tests:
   free slots fall as runs are held and never go below 0; an agent that is off or has no
   credential is absent; `sections: ["capacity"]` answers without the window; no path or host
   name in the body; `free_slots` never exceeds `total_slots`.
2. **The rule and the pull.** A placement function and a cache in `src/agent`, reusing `Dial`,
   `SignIn` and the recorder. Tests with in-process fakes: picks the peer with free slots and
   the right model; skips a peer that does not allow the model; all full gives
   `RESOURCE_EXHAUSTED` with each reason; none allows gives `FAILED_PRECONDITION`; a peer that
   is full on arrival falls back once, the row's peer is the second, and a third try never
   happens; a peer named `auto` is refused at config validation; a listed peer without `auto: true` is never
   picked, even with free slots; a body that is oversized, has too many entries or has an
   unprintable or long string is read as unknown and its text never reaches an error or event;
   `PERMISSION_DENIED` from the chosen peer is returned naming the peer and is not retried;
   `RESOURCE_EXHAUSTED` retries at most one other opted-in peer, with a `placed` run event for
   each pick. Chunk 2 adds a recorder step that stops after `Refuse` (today `declined` fails the
   row) and does the pick before `begin`.
3. **The surfaces.** `--on auto` help text and the `on` field comments in the proto, the
   docs, the generated SDKs and the API catalog.

## Risks

- **Stale numbers.** A 10 s cache can send a run to a peer that just filled. The one retry
  covers the common case; a second miss is an error, not a loop.
- **A lying peer.** It can claim room to attract unnamed runs, or claim a model it will not run.
  The per-peer `auto: true` opt-in limits that to peers the operator chose to trust with unnamed
  work, the bounds above keep its text out of the caller, and the peer itself still enforces
  its own limits. A refused run costs the retry. The caller never runs anything a peer did not
  accept. A peer that is opted in and sees the prompt is the same exposure as `--on <name>`.
- **Information given away.** Slots, models and load are visible only under `GetNodeStats`'s
  rules: an admin signed in at that peer (or loopback with sign-in off), the same rights as
  dispatching to it. The RFC widens no access and adds no machine details, network name or peer
  ID.
- **A herd.** Many callers picking the same peer at once fill it together. The decrement and
  the single retry soften it; random tie-breaks do not help when load differs, so none is added.
- **Free slots are a rough measure.** Two runs can differ a lot in cost. A peer with more free
  slots can be the slower machine. CPU-aware placement is left to a later RFC.
- **Dependence on `GetNodeStats`.** It is merged (RFC 0037 chunks 1 and 2). If it changes or is
  dropped, the report moves to its own RPC, with the same fields.
- **A first peer that has seen the prompt.** When the first peer answers `RESOURCE_EXHAUSTED`
  it has already received the run request, as it would for a named peer. The retry goes to at
  most one other opted-in peer, so a prompt reaches two peers at most.

## Not decided

- Whether the maintainers of RFC 0037 accept the `sections` request field; if not, capacity moves to
  its own RPC with the same fields (see Alternatives). Nothing else in 0037 changes.
- Repository-aware placement. Capacity cannot know whether a peer's share list allows a repo,
  so a pick can land on a peer that refuses it. Asking each peer first would need a check
  that does not start a run; left for a later RFC.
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
- Changes to the TLA+ specs. RFC 0037's decision text is unchanged; when chunk 1 lands it gets a
  built note for the `sections` field, as chunks 1 and 2 of 0037 did.

## Checked

2026-12-02 against main at 7567d73 , re-checked after review (rate-limiter, `DispatchPeer` and window lines added): every file and line in "What exists" was read on main, the
relative links to RFCs 0030, 0036 and 0037 resolve, and number 0041 is unused on main.

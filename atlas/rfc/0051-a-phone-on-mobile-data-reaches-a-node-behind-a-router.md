---
kind: rfc
number: 51
title: A phone on mobile data reaches a node behind a router
status: proposed
date: 2026-12-12
public: false
summary: "First, a same-relay run (step 1): a relay client hook, an unconditional relay hop setting and relay limits with limited-connection streams, so a phone admitted out of band reaches a Mac behind a router. Nodes behind a router get a relay client (AutoRelay) whose relay candidates are the members the network's log names with the relay role; a relay serves only live members and with limits sized for a member session. QUIC stays on for networks without a pre-shared key and the gater is the membership gate; a network with a key stays TCP and is not mobile-friendly. The Hetzner module and the ansible role get an optional P2P port, off by default. iOS background behaviour is measured, not assumed. No code until the owner approves."
---

2026-12-12: the compare code is built as a pure function, `src/p2p/paircode` (commit and its check, the transcript hash, the six digits with the rejection loop, the peer id tail hint); 6d wires it into the `join` stream.
# A phone on mobile data reaches a node behind a router

PRD 0013. Extends RFC 0008 (the network, the log, the gater; ADR 0008, one binary). Status:
proposed; no code until the owner approves. Revised 2026-12-12: the v1 phone flow, the eight
gaps and a reordered step list (step 1 is the first same-relay run) are below the questions.

**In plain words (fresh read 2026-12-12).** The owner's first pairing of a phone on mobile data
cannot use the join-request stream: that stream is not served through a relay (Security read S1,
question 16), and the phone is not a member yet, so a members-only relay refuses it. What does
work in v1 is the out-of-band flow below: the phone makes its identity offline, the person carries
its peer id to the Mac, the Mac admits it, and only then the phone dials. The cost is one human
step and a short wait for the relay to hold the entry. Nothing here is built.

## Open questions for the owner

1. Do we drop the pre-shared key (pnet) for any network that wants a phone to reach it, and keep
   QUIC on? Recommendation: yes; a network with `psk_file` stays TCP only and the docs say it is
   not meant for phones. We do not patch QUIC to carry a key.
2. Who may be a relay: only members with the `relay` role in the log, and only nodes that are
   publicly reachable? Recommendation: yes; the bootstrap nodes get the role by default in the
   demo runbook, a laptop and a phone never do.
3. Limits per relayed circuit: 10 minutes and 64 MiB each way, one reservation per member, 32
   reservations, reservation lifetime 1 hour? Recommendation: start with these, make them
   settings, and replace them with the measured numbers from step 7.
4. May a relayed circuit carry more than the hole-punch handshake (it must, for a phone that
   cannot be punched through)? Recommendation: yes, but only the member-sync and gateway
   streams, never the bulk repository and lake fetches (RFC 0013), which wait for a direct link.
5. Is the first deployment the demo organization's bootstrap node (RFC 0008, `docs/p2p.md`), or a
   second small public node that does nothing else? Recommendation: the bootstrap node; one
   thing to run, and it already has the role.
6. Which program is the phone side: an ahto library inside the app, or the app talking to a node
   it can reach over a thin link? Recommendation: decide after the step 7 measurements; this RFC
   needs the first only for the measurement build.
7. Does the operator of a public relay accept the cost (bytes out) and the abuse surface of
   section 4 on the demo's server? Recommendation: yes with the default limits and the alert
   described there.
8. Turn the relay client on by default later, for server-mode nodes behind NAT? Recommendation:
   not in this RFC; ask after step 1 has run for a month on the demo.
9. Pairing (section 7): may the gater let a non-member in for the `join` protocol while a live
   invite exists? Recommendation: yes, with the limits of section 7 and the resource-manager
   allowlist (Security read S2); not through a relay (question 16).
10. Reload in the running gateway or start in the call? Recommendation: Reload.
11. Default invite ttl: keep today's 24 hours (see "Invite lifetime", question 15), also for a
    network with a psk? Recommendation: yes; the 10 minute default first drafted is dropped.
12. Does the invite name the CA-holding admin as the first bootstrap? Recommendation: yes.
13. Does `LeaveNetwork` delete key and log? Recommendation: yes, with `confirm_peer_id`.
14. Six digits or eight for the compare code? Recommendation: six.
15. Invite lifetime (the owner wished for longer invites): default 24 hours, at most 7 days, and
    an opt-in standing invite? Recommendation: keep 24 hours and 7 days now; add a standing
    invite (use count, label, listed, revocable, expires within 30 days, renewable), never one
    without expiry, only after RevokeInvite and a list of invites exist (section 7, "Invite
    lifetime").
16. Pairing through a relay: the phone is not a member yet, so neither the relay's gater nor its
    ACL lets it reach an admin that sits behind a router (section 7, Security read S1).
    Recommendation: v1 pairs only against a directly dialable admin address (public IP, port
    mapping, or the same Wi-Fi); a relay pairing lane is a later RFC, because it makes every
    relay an announce door for non-members.
    **Proposed answer, 2026-12-12 (a proposal for the owner to decide, not a decision; nothing
    is built).** The invite is the pass.
    - A small pass protocol on a relay node verifies the invite with the existing invite package
      (`invite.Open` in `src/p2p/invite/invite.go`: the CA's signature, the expiry, the genesis
      fingerprint) and the revoked-invite set of step 6c. A valid invite lets exactly that one
      peer through the relay's gater (`gater` in `src/p2p/gater.go`, which today refuses a
      stranger at `InterceptSecured`) and through `relayACL.AllowConnect` (`src/p2p/relay.go`)
      to the invite's admin only: one circuit, spent on first use. Every other destination stays
      refused by `Policy.allowCircuit`.
    - The pass runs under the limits the relay already has (`relayOptions`, the
      `relayCircuitsPerPeer`, `relayCircuitTime` and `relayCircuitBytes` values in
      `src/p2p/relay.go`) and under the per-IP connection rate (`connRate.allow` in
      `src/p2p/connrate.go`).
    - A customer who wants their own control puts their existing firewall in front of the relay
      port. ahto builds no firewall of its own.
    - Order: the phone link over the relay (RFC 0052 step 1, merged) first, relay pairing after.
    - Threats. (a) A leaked invite: anyone holding it gets one circuit to the admin, who still
      compares the six digits and admits by hand; invites expire and can be revoked. Residual: a
      pairing slot is used. (b) The relay as an oracle for invite validity: a pass attempt would
      reveal whether an invite verifies, so every refusal is answered the same way and at the
      same cost, and attempts are rate-limited per IP. Residual: timing and rate differences an
      attacker could still measure over many attempts. (c) Slot exhaustion: holders of valid
      invites fill the relay's reservation and pairing slots; passes are capped per invite and
      per relay and spent on first use. Residual: a holder of many valid invites can still
      occupy the per-relay cap until the passes expire.
    - Not changed: members-only relay use for everything else; the join protocol's own checks
      (the compare code and the admission by an admin); the defaults, which stay off.
17. Who may reject a join request, and does a standing invite's pending cap count per invite or
    per network? Recommendation: an admin can dismiss a request (`DismissJoinRequest`), which
    frees its slot; the pending cap is per invite (3) and per network (16).
18. A revoked invite is enforced only on the node that holds the CA key (v1 logs have no
    revoke-invite entry); a delegated admin node that never saw the revocation can still write
    an admit under that id. Accept, or require the v2 log for `RevokeInvite`? Recommendation:
    accept for v1 and say so in the docs; the admit is a human act, so the revocation guards the
    announce door, not the log.
19. Does the relay hop start unconditionally on a node whose operator says so
    (`p2p.nat.relay_service: always`)? Recommendation: yes, on bootstrap and relay nodes only;
    `true` keeps today's AutoNAT gate. Built with our own `relayv2.New`, not
    `ForceReachabilityPublic`, which would also change what the node announces about itself
    (section 1a).
20. Is the v1 phone flow (admission out of band, before the phone dials; "The v1 phone flow")
    the accepted way to join over mobile data, with the join-request stream left to directly
    reachable admins? Recommendation: yes; it needs no gater change and keeps the relay
    members-only (S1).
21. Should the phone's grant key import (a keyed network) be built at all, or is "not meant for
    phones" (question 1) final? Recommendation: build the import in step 4 only if a keyed
    network must be reached from a phone; otherwise leave it out and keep the refusal.
22. Is the importable invite package (step 2) allowed to take a public name under `src/p2p`
    that the phone side imports, which makes its API a stability promise? Recommendation: yes;
    one copy is worth the promise, and the API is the names step 2 lists.
23. A permanent relay on the demo network (section 4b): ahto's own demo node in the relay role,
    the hop started unconditionally (`relay_service: always`), member-session limits, members
    only, run by the existing service unit, the P2P port opened through `p2p_port`, the invite's
    `bootstrap` field naming it? Recommendation: yes, with the always-on hop turned on only once
    step 3 (the ACL) is built; before it, any live member can reserve and the worst case is the
    cap (16 GiB upload per 10 minutes, about 96 GiB an hour). Step 3 is built (step 3, "Built
    2026-12-12"), so that condition is met. Decided 2026-12-12, see step 5.
24. A leaked invite can keep the pairing door busy: an attacker with the link and fresh keys
    refills the 3 pending slots every time they expire (10 minutes) and delays the real phone
    until the admin revokes and issues a new invite. Accept for v1? Recommendation: yes; it
    never changes membership, and the answer (RevokeInvite, a new invite) is one call. Do not
    add a second typed secret until a real case shows up.
25. The permanent relay shares the `serve` process and unit with the demo's gateway (section 4b),
    so a relay flood or a crash restarts the gateway too. Put cgroup limits on that unit
    (`MemoryMax`, `TasksMax`, `LimitNOFILE`), or run the relay as its own unit? Recommendation:
    the same unit with the three limits now; split only if the step 5 measurements show
    contention.

## Asked (owner, 2026-12-12)

"RFC now; build after the owner approves it", titled along the lines of "a phone on mobile data
reaches a node behind a router". Cover a relay client, QUIC on private networks, relay limits,
the Terraform firewall, iOS background behaviour as stated unknowns, and the steps.

## The v1 phone flow: admission happens out of band, before the phone dials anyone

There is no pairing across a relay in v1 (Security read S1, question 16): a relay that lets a
non-member through is an announce door for strangers. So a phone on mobile data is admitted
first and dials second. The relay may refuse non-members and the flow still works, because the
phone is a member by the time it dials. The peer id crosses by hand, so both screens show its
last 8 characters and the admit screen shows the name the phone chose; the tail is a typo check,
not a binding (a vanity key can match a tail), and a wrong id only admits a key nobody holds.

1. (a) The phone runs Join offline. It checks the invite's signature and the fingerprint the
   person typed, pins the network, makes its own key and writes the genesis log. No network
   traffic. (This is `openInvite` and the genesis and key part of `joinNetwork`,
   `cli/p2p_invite.go:278-355,381-411`; step 2 makes them one importable package.)
2. (b) The phone shows its peer id. The person carries it to the Mac (paste into Admit).
3. (c) The CA holder admits that peer id, with the invite id: the existing `AdmitMember`
   (`src/p2p/service.go:128-145`, spends the id in the log, `members.go:456-458`). The entry must
   reach the relay member before the phone dials (cost below).
4. (d) Only then the phone starts and dials through the relay. It is already in the log, so a
   members-only relay lets it through (`gater.go:109-128,170`); it retries until the log has
   arrived at the relay and the phone's own sync has brought the rest. The phone's genesis log
   does not name the admin's peer id, so the phone's own gater (`gater.go:109-128`) lets it
   dial the admin through the circuit only after the sync from the relay (a pinned bootstrap
   peer, the relay, is allowed without an entry) has brought the admit; the test of step 1 covers
   that order.

The join-request and compare-code stream of section 7 is a convenience for admins that are
directly reachable (public address, port mapping, same Wi-Fi). It is not a requirement for the
mobile-data case, and nothing in the first test (step 1) depends on it.

What the admit costs before the phone can connect. Read 2026-12-12 on this branch (base: main at
0fd81a5e):

- The admin node takes the entry in at once: `AdmitMember` calls `ReloadLog`
  (`src/p2p/service.go:142-145`), which calls `changed` (`node.go:490-505`), and `changed`
  starts a sync with every connected peer but the source (`node.go:450-460`). A relay member
  the admin is already connected to therefore gets the entry within one sync exchange, which
  is bounded by `SyncTimeout`, 30 seconds (`sync.go:15`, deadline set at `:71`). No number
  for the typical case has been measured; the first run in step 1 records it.
- A relay the admin is not connected to: the admin node re-dials its members every
  `EnforceEvery`, 30 seconds (`node.go:44,557-566`, `goDialMembers`), a dial is bounded by
  `DialTimeout`, 15 seconds (`node.go:41`), and a connection the admin opens syncs once on
  connect (`node.go:293-295`). `changed` also calls `goDialMembers` at once (`node.go:454`), so the dial usually
  starts at the admit and not at the next tick; the tick is the fallback. Worst case before the
  relay holds the entry, if that dial fails: 30 + 15 + 30 = 75 seconds (an upper bound, not
  a measurement). A relay that is also behind a router, or off, is not reached at all
  until it is back; then the same intervals apply.
- A relay that did not get the entry in time closes the phone's connection at
  `InterceptSecured` (`gater.go:170-176`): the phone completes the transport handshake and is
  then dropped, with no stream. That looks like a network failure unless the phone says
  otherwise.

What the phone shows meanwhile: a typed state `not_yet_admitted_at_relay` (distinct from
`no_network`, `relay_unreachable` and `circuit_refused`), shown after the first dial that
completes the handshake and is then closed, with the retry backoff below, and the elapsed time
since the person pressed Start. Retry backoff: 2 s, 4 s, 8 s, 16 s, then every 30 s with jitter
(the 30 s matches the relay's own re-dial interval, so a retry never lands only just before the
relay would have caught up), for as long as the app is in the foreground. Whether the phone can
tell "handshake then closed" from a network error on iOS is unknown until measured (section 5,
T3); the fallback is one state, "waiting for the relay", with the same backoff.

## The eight gaps for the first phone test, and where each is covered

The phone side (a separate project, not in this repository) has a working prototype: it joins
from an invite line, has a circuit v2 relay client, and reached a Mac through a relay in a test
whose reservation and relay hop were made by hand (reported 2026-12-12; not checked here). Each
gap below was checked in this repository on 2026-12-12 (base main at 0fd81a5e, go-libp2p v0.52.0
from the module cache).

| # | Gap | What the code says | Covered in |
| --- | --- | --- | --- |
| 1 | No relay client, and `p2p.New` has no hook for one: the main blocker | `New(s Settings, n Network)` builds its libp2p options from `Settings` only, with no caller-supplied options (`node.go:117,220`); the only NAT options are `NATPortMap`, `EnableAutoNATv2`, `EnableHolePunching`, `EnableRelayService` (`node.go:194-205`). No `EnableAutoRelay...` anywhere in `src/p2p`. | Section 1, step 1 |
| 2 | The relay hop starts only after AutoNAT says public, so a firewalled VM may never relay | `libp2p.EnableRelayService` hands the options to `relaysvc.NewRelayManager` (`basic_host.go:282-290`), which creates the relay only on `EvtLocalReachabilityChanged` with `ReachabilityPublic` and closes it on any other value (`relaysvc/relay.go:47,65-80`). A host that stays `unknown` or `private` never relays. | Section 1a, step 1, question 19 |
| 3 | Relay limits are too small for a member session; streams over a relayed connection need the limited-conn option | Defaults 2 min and 128 KiB per direction (`relay/resources.go:62-68`); `WithLimit`, `WithResources`, `WithInfiniteLimits` set them (`relay/options.go:10,18,38`). A stream on a limited connection fails with `network.ErrLimitedConn` unless the context carries `network.WithAllowLimitedConn` (`swarm_conn.go:213-216`, `swarm.go:509-510`, `basic_host.go:550-553`). ahto's sync stream opens with `nd.h.NewStream(ctx, ...)` and no such option (`node.go:359`, and the walk-back at `:389`). | Section 3, step 1 |
| 4 | Keyed networks are TCP only and the invite carries no key | A key removes QUIC (`node.go:168-173`, `settings.go:185-190`; `quic/transport.go:74-77`). The invite has `NeedsPSK` and never the key; the admin wraps it to the joiner's grant key after admit (`cli/p2p_invite.go:55-57`, `cli/p2p_grant.go:177,216-219,420`). | Section 2 and 2a, step 4 |
| 5 | Pairing items | Join requests, compare code, `Reload`, `RevokeInvite`, `LeaveNetwork`. | Section 7, step 6; the v1 flow avoids them |
| 6 | The owner's local gateway runs in a container with no published P2P port | The local container is started with host networking and no P2P port is published or announced (checked 2026-12-12 in the local update script); `ListenFor` and `AnnounceFor` are what a node advertises (`settings.go:218-231`). | Section 4a, step 5 |
| 7 | The permanent P2P port with UDP in the Hetzner module; the relay as a real service | The module and provider open TCP only (`modules/server/variables.tf:18-21`, `providers/hetzner/main.tf:28,33`). | Section 4, step 5 |
| 8 | Duplicates: the phone project copied `nodeInvite`, `openInvite`, `signed`, `inviteDomain` and the genesis and key part of `joinNetwork`, because package `cli` cannot be imported | All five live in `cli/p2p_invite.go:40-72,278-355,381-411`; `joinNetwork` is "the one implementation behind the command and the service" (`:276-277`), so a second copy is a fork. | Step 2 |

go-libp2p v0.52.0 option names and defaults used above (module cache, read 2026-12-12):
`network.WithAllowLimitedConn(ctx, reason)` (`core/network/context.go:97-101`); relay limits
`relay.DefaultLimit()` = 2 minutes and `1 << 17` bytes (128 KiB) per direction
(`p2p/protocol/circuitv2/relay/resources.go:62-68`), reservation TTL 1 hour, 128 reservations,
16 circuits, buffer 2048 bytes (`:45-60`).

## What exists (read 2026-12-12 on origin/main)

In RFC 0008, the plan already says "static relays: the network's own bootstrap nodes, never
public relays" (`atlas/rfc/0008-p2p-networks-per-organization.md:325`) and defines the `relay`
role (`:156`, and in the log at `:176`). Neither was built. This RFC does not replace RFC 0008;
it builds the unbuilt half of that line.

In the code (`src/p2p/node.go`):

- TCP is always a transport (`node.go:156`). QUIC is added only when there is no key:
  `if psk != nil { libp2p.PrivateNetwork(psk) } else { libp2p.Transport(quic.NewTransport) }`
  (`node.go:168-173`, comment at `:169`).
- NAT options are `NATPortMap` (`:194-196`), `EnableAutoNATv2` (`:197-199`),
  `EnableHolePunching` (`:200-202`) and `EnableRelayService` (`:203-205`), each behind
  `s.NAT.*` (`settings.go:75-78`). There is no `EnableAutoRelay...` call and no static relay
  anywhere in `src/p2p` (searched 2026-12-12). So a node never asks a relay for a slot: it
  cannot be reached through one, and its circuit address is never announced.
- A client-mode node has `libp2p.NoListenAddrs` (`node.go:174-175`) and may not relay
  (`settings.go:330-332`). A server-mode default listen adds QUIC unless a network has a key
  (`settings.go:185-190`).
- Membership is enforced in the connection gater: `InterceptPeerDial`, `InterceptAddrDial` and
  `InterceptSecured` call `Policy.Allowed` (`gater.go:157-171`, `:109-128`); `InterceptAccept`
  lets every raw connection through (`gater.go:169`), so a stranger is stopped only after the
  security handshake has proven its peer ID.
- The roles `member`, `bootstrap`, `relay`, `client` exist (`members.go:38-44`), but nothing
  outside tests reads `RoleRelay` or `RoleClient` (searched 2026-12-12). Today any live member
  that reaches a public relay could use it.
- `docs/p2p.md:330-362` ("A demo organization") says the laptop reaches "the other members
  through the demo node's relay or a punched hole" (`:362`). The relay half is not true
  yet: with no relay client nobody holds a reservation. That text must change in step 5 (and step 1 makes it true for a node that opts in).
- Firewalls open TCP only: the Hetzner provider takes `ports`
  (`deploy/terraform/providers/hetzner/variables.tf:33`, description "TCP ports"), the module
  default is `[22, 80, 443]` (`deploy/terraform/modules/server/variables.tf:18-21`), and the
  rule resource hard-codes `protocol = "tcp"` per port (`providers/hetzner/main.tf:28,33`).
  P2P's default port 4100 is on UDP (QUIC) and TCP, and `docs/p2p.md:356` tells the operator
  to open it, which this module cannot do. Hetzner is the only provider
  (`deploy/terraform/providers/`, one folder). The same gap is on the host: the ansible role
  opens OpenSSH, 80/tcp and 443/tcp in ufw and nothing else
  (`deploy/ansible/roles/ahto/tasks/main.yml:48-58`).

Existing documents (checked 2026-12-12): RFC 0008 (network, relay role, relay_service,
static relays line), `docs/p2p.md` and `docs/networking.md` (how a node is reached; no mobile
text, searched for "mobile" and "phone"), Study 0029 (the network panel in the UI), Study 0007
(the demo server). None covers a relay client, relay limits, the firewall's UDP gap or a phone.
This RFC is not a duplicate; it is the follow-up RFC 0008 promised. Duplicates found while
reading: two RFCs numbered 0025 and two ADRs numbered 0036 in `atlas/`, and RFC 0008 still
says "go-libp2p v0.37" in its body (`:45`) and "v0.52" in its summary (`:8`).

## What we found in go-libp2p (version in `go.mod:21`, read 2026-12-12)

`go list -m github.com/libp2p/go-libp2p` gives v0.52.0, tagged 2026-11-14 (module cache
`.info`). I read the module source in the module cache for that version, not pkg.go.dev, and not
from memory.

- QUIC and a key: `quic.NewTransport` returns the error "QUIC doesn't support private networks
  yet" when it is given a key (`p2p/transport/quic/transport.go:74-77`). WebTransport does the
  same (`p2p/transport/webtransport/transport.go:98`). The key is applied by the upgrader to TCP
  connections before the security handshake (`p2p/net/upgrader/upgrader.go:160-170`).
- AutoRelay: `libp2p.EnableAutoRelayWithStaticRelays(static, opts...)` and
  `EnableAutoRelayWithPeerSource(source, opts...)` (`options.go:322-345`; the plain
  `EnableAutoRelay` is deprecated, `:313`). It "performs automatic address rewriting to
  advertise relay addresses when it detects that the node is publicly unreachable" (`:324-325`).
  Options: `WithNumRelays`, `WithMaxCandidates`, `WithMinCandidates`, `WithBootDelay`,
  `WithBackoff`, `WithMaxCandidateAge`, `WithMinInterval`, `WithPeerSource`,
  `WithStaticRelays` (`p2p/host/autorelay/options.go:64-228`). A static list is a peer source
  that may not be combined with another (`options.go:64-70`), so a list that follows the
  membership log is a peer source, not a static list.
- Relay service: `EnableRelayService` runs a circuit v2 relay "if we detect that we're publicly
  reachable" (`options.go:292-293`). Defaults in `relay.DefaultResources`
  (`p2p/protocol/circuitv2/relay/resources.go`): reservation lifetime 1 hour, 128 reservations,
  16 circuits per peer, 1 reservation per peer, 8 per IP, 32 per ASN, and a per-circuit limit of
  2 minutes and 128 KiB each way (`DefaultLimit`). Options: `WithResources`, `WithLimit`,
  `WithACL`, `WithReservationAddressFilter`, `WithInfiniteLimits` (`relay/options.go`).
- Access control: `relay.ACLFilter` has `AllowReserve(peer, addr)` and `AllowConnect(src,
  srcAddr, dest)` (`relay/acl.go:10-16`), called in `handleReserve` (`relay/relay.go:196`) and
  when a circuit is opened (`:296`).
- A circuit with a limit is a "limited" connection. A stream over it is refused unless the
  caller's context carries `network.WithAllowLimitedConn` (`core/network/context.go:97-101`;
  `p2p/host/basic/basic_host.go:550-553`); hole punching sets it itself
  (`p2p/protocol/holepunch/holepuncher.go:188`). So ahto code that opens a stream to a phone that
  is only reachable over a relay must set it, or the stream fails.

## Design

### 1. Relay client

A server-mode node that AutoNAT reports as private gets a reservation on one to two relays, so a
phone (or any member) can dial `<relay addr>/p2p/<relay id>/p2p-circuit/p2p/<node id>`.

- Setting `p2p.nat.relay_client`, off by default (`auto`, `off`; later `auto` may become the
  default, open question 8). Needs `autonat: true`; config validation refuses it otherwise.
- Candidates are a peer source, not a fixed list: the live members of the network whose log
  entry carries the `relay` role (and have at least one dialable address in the peer store), plus
  the pinned bootstrap peers that carry it. This is RFC 0008's "the network's own bootstrap
  nodes, never public relays", made dynamic so a revoked relay drops out on the next log read. No
  address outside the network's log is ever a candidate.
- `WithNumRelays(2)` so a lost relay does not drop the node, `WithMinInterval` and
  `WithBackoff` so an unreachable relay is not hammered, and the reservation connection is
  protected from the connection manager (autorelay does that itself, `relay_finder.go:632`).
- The phone dials the node's circuit address, learned from a member that has it (the private DHT
  or the relay), and DCUtR (hole punching, already on) upgrades to a direct link when it can.
- A phone is a `client`: it dials out, never relays and never gets a reservation (reservations
  are for nodes that listen). Whether a `NoListenAddrs` client can hole-punch at all is an
  unknown (section 5, test T3); the fallback is the relayed circuit.

What a relay learns (it cannot read content; the circuit is secured end to end between the two
members, TLS or Noise over the relayed stream, because the relay only forwards bytes): the peer
ID and public IP of each side, which member talks to which, when, for how long and how many
bytes, and which members hold reservations (the reservation list is the list of nodes behind
NAT). It also learns that the phone's address is a carrier address. A relay is a member the
operator chose, so this is metadata the operator already has from the log; the docs say so.
What a member learns: which relay a node uses (the node's announced circuit address, visible
to every member that asks the DHT), and, after a hole punch, the other side's observed public
address. A non-member learns nothing: it never completes the gater (below).

How membership gates a reservation: a reservation request is a stream on a connection, and a
connection of a non-member is closed at `InterceptSecured` before any stream opens
(`gater.go:170-172`). That already holds for every network on a node because the node makes one
libp2p host per network. On top, step 3 adds the relay ACL, so the rule is stated where the
relay is, not only implied by the gater: `AllowReserve` is true only for a live member that is
not `client` and not disabled; `AllowConnect` is true only when `src` is a live member and `dest`
holds a reservation (which makes `dest` a member too). The policy cannot answer the role
question today: the gater's `memberView` returns name, live and named only (`gater.go:64-65`),
and the v2 view names nobody (`:77-80`). Step 3 adds a role accessor to both views; until it
exists the ACL would have to fall back to "live member", which is what the first draft assumed
without saying so (Security read S6). A node the pinned bootstrap list names is `Allowed`
without a log entry on a v1 network (`gater.go:109-128`); the ACL asks the log for the role and
a bootstrap peer with no entry gets no reservation and no circuit.

#### 1a. The relay hop without AutoNAT's word

`libp2p.EnableRelayService` cannot be told to start: its manager waits for AutoNAT to report
`ReachabilityPublic` (`relaysvc/relay.go:65-80`), so a VM whose cloud firewall is open but which
AutoNAT cannot confirm (no peer that can dial it back, a new node, a mapped port) relays
nothing. Two ways out: (a) `libp2p.ForceReachabilityPublic()` (`options.go:347-352`) makes the
manager start the relay, but it also tells autorelay and the address manager that the node is
public, which is wrong for a node we only want to relay on; (b) call `relayv2.New(h, opts...)`
(`relay/relay.go:69`, the same call the manager makes at `relaysvc/relay.go:75`) once after
`libp2p.New`, with our limits and, in step 3, our ACL, and close it with the node. Recommendation:
(b), behind `p2p.nat.relay_service: always`, so `true` keeps today's meaning, and `always` is
refused on a `client` (as `true` is, `settings.go:330-332`) and logged at start with the
address list. It still needs a port a member can reach: step 5 opens it.

### 2. QUIC on private networks

Facts: with a key the node is TCP only (`node.go:168-173`, `settings.go:185-190`); go-libp2p
v0.52.0 refuses a key on QUIC (`transport.go:74-77`) and has no hook to add one. A key is
checked before the security handshake and costs a stranger a connection that never speaks.

| Option | What it gives | Security cost |
| --- | --- | --- |
| A. No key on a mobile-reachable network; QUIC and TCP on; membership at the gater | QUIC (one UDP port, 1-RTT start, connection migration when the phone moves from Wi-Fi to mobile data, better hole punching) | A stranger can complete a QUIC/TLS handshake before the gater refuses it (`InterceptAccept` cannot see a peer ID yet, `gater.go:169`; the check is `InterceptSecured`). Cost: CPU and a slot per stranger, and the port answers as a libp2p node to a scanner. The key's "second lock" is gone. Mitigated by the resource manager's per-IP limits (`node.go:142-145`), a handshake and connection rate limit, and the log's short expiry. No content or member list is exposed: every stream needs a live member peer ID. |
| B. Keep the key, stay TCP, use the relay | A second shared secret in front of every connection (stops scanning and strangers before the handshake) | No QUIC: no connection migration (a phone that changes network must redial and redo TLS and the relay hop), TCP hole punching (simultaneous open) works less often than UDP, mobile carriers filter more, and the relay carries more traffic when the punch fails (cost, section 3). The key has no revocation: removing a member does not rotate it (RFC 0008, `:139-140`). |
| C. Patch or fork QUIC to carry a key | Both | A private fork of the transport to maintain, an unreviewed crypto-adjacent change, and no upstream support. Not recommended. |

Recommendation: A for a network that wants phones; B stays for TCP-only sites that already use
a key, with the docs saying "not meant for phones". The default is already A (the key is
optional, RFC 0008 `:139-140`), so nothing changes for existing networks. To make A safe: a
security read in step 4 that checks the handshake cost of a stranger with the resource limits on,
a connection-rate limit before `InterceptSecured`, and an `InterceptAccept` that applies the
per-IP limit and the existing `private_only` address rule. The relay node's own port is the
exposed one, so it gets the same limits.

#### 2a. A keyed network and a phone: the grant-key import

The invite carries `NeedsPSK` and never the key (`cli/p2p_invite.go:55-57`). After the admit the
admin seals the key to the joiner's grant key (`cli/p2p_grant.go:177`, `openGrant`), which `join`
made next to the node key (`:216-219`). For a phone on a keyed network the phone must (1) hold
its grant key (an X25519 key made at Join, shown with the peer id in step (b) of the flow), (2)
accept the admin's grant, the sealed key, by paste or link (`finishJoin`, `:420`), and (3) start
only then, on TCP only. The relayed inner connection is upgraded by the same upgrader
(`circuitv2/client/transport.go:86`), which applies the key (`upgrader/upgrader.go:160-170`), so
the relay and both ends must hold it; I have not run that and no test of it exists. The
recommendation stays option A (question 1); this path is step 4's second half, built only if
question 21 says yes.

### 3. Relay limits, abuse and cost

- Reservations for members only: the gater already holds it (section 1); step 3 adds the ACL, no setting turns it off.
- Proposed limits for a member session on a relay (all settings under `p2p.nat.relay_limits`,
  all start values to be replaced by step 7 measurements; step 1 ships the settings and these start values): reservation lifetime 1 hour (library
  default); 32 reservations (a network of tens of members, not the 128 default); 1 per peer;
  4 concurrent circuits per peer (default 16); a circuit lasts at most 10 minutes and carries at
  most 64 MiB each way (default 2 minutes and 128 KiB, which is enough only for the
  hole-punch handshake, and would cut a session reading code answers). A phone session that
  needs longer redials.
- Streams the relayed circuit may carry (open question 4): the hole-punch handshake, member
  sync, and the gateway's own streams; the bulk fetch (RFC 0013) waits for a direct link. The
  code sets `WithAllowLimitedConn` only on those.
- Abuse: a member (or a stolen member key) can fill reservations and pass bytes until the limits
  bite; the ACL and the log bound who, the limits bound how much, and revoking the member in the
  log closes its circuits (RFC 0008, `:250-251`). The log line for every refused reservation and
  every cut circuit, with the peer's name and no address, is the alert source; a monitor on
  "reservations at the cap" is part of step 3.
- Cost: worst case is 32 reservations times 4 circuits times 64 MiB times two directions
  through the relay's upload; the operator reads the cap as bytes per hour before turning the
  service on, and `relay_service` stays off by default (`settings.go:77`).
- A relay must be publicly reachable; libp2p turns the service on only when AutoNAT says so
  (`options.go:292-293`), and a `client` may not enable it (`settings.go:330-332`).

### 4. Terraform and the host firewall

- `deploy/terraform/modules/server/variables.tf`: a variable `p2p_port` (number or null,
  default null: nothing changes). When set, the module exposes `udp_ports = [p2p_port]` and
  `tcp_ports = ports + [p2p_port]` as outputs, next to `ports` (`outputs.tf:6-9`), and
  validates it as 1 to 65535.
- `providers/hetzner/main.tf`: the rule resource takes the protocol from the list it loops over
  (today `protocol = "tcp"` at `:33` and one loop over `module.server.ports` at `:28`), so the
  UDP rule is added with the TCP rule for the same port. This is also the queued firewall fix:
  the module can express more than TCP, and a P2P node can then be opened with one variable.
- `allowed_cidrs` (default the whole internet, `variables.tf:45-49`) applies to every rule today
  and the README says to narrow it for a private server. P2P rules must not inherit it: an
  operator who narrows it to the office range for ssh would silently cut off every phone, whose
  carrier address nobody can list, and one who leaves it open for P2P opens ssh too. So the
  module gets `p2p_allowed_cidrs`, default the whole internet, used only by the P2P rules, and
  the README says the P2P port is a public door by design: membership is the gater, not the
  firewall (Security read S10).
- `deploy/ansible/roles/ahto/tasks/main.yml:48-58` adds the same two ufw rules (`proto: any`
  for the one port, or two rules; ufw's `limit` is not used, as it would cut a busy relay) when a variable
  `ahto_p2p_port` is set, so the cloud firewall and the host firewall cannot disagree. Hetzner is
  the only provider today; the README's "Add a provider" rule (`README.md:51`, open exactly the
  ports in `module.server.ports`) is extended to the UDP list so a new provider cannot repeat
  the gap.
- The example (`examples/hetzner`) shows `p2p_port` commented out. Nothing in this RFC runs
  `terraform plan` or `apply`; the PR that builds it proves `terraform validate` and `fmt` only
  (the owner's rule: no apply without an approval).

#### 4a. What a Mac needs for a real join

A Mac behind a router, with the gateway in a container that publishes no P2P port, cannot be
reached by anyone: the node listens inside the container, announces nothing a phone can dial
(`node.go:176-192`, `settings.go:218-231`) and, with no relay client (gap 1), holds no
reservation. For a real join the Mac needs one of:

- a listen address the phone can reach: a published port (UDP and TCP, `DefaultPort` 4100,
  `settings.go:40`) with `announce` naming the address the phone dials, so it is the
  reachable address and not the container's;
- or the relay path: `relay_client: auto` (step 1), the relay member in the Mac's bootstrap or
  log, and no published port at all; the phone dials `<relay>/p2p-circuit/p2p/<mac>`.

On a Docker host the port must be published to the machine, not to the container's own network;
with the host-networking mode the local container uses today it is the container host's network,
which on a desktop VM is not the Mac's. Whether that holds for the owner's setup is to be
measured in the first run (step 1), not assumed here.

#### 4b. A permanent relay on the demo network

Owner question 23 (below). The proposal, in one place; nothing here is built or applied.

Recommendation: yes, but only in this order: step 3 (the ACL) ships first, then the demo turns
the hop on. Step 3 is built (step 3, "Built 2026-12-12": the ACL was already on main from step 1,
`src/p2p/relay.go`), so the condition is met; the demo's first run is decided in step 5.

What "permanent" means, setting by setting:

- Who relays: ahto's own demo node in the `relay` role (open question 5), not a separate lab
  relay; one thing to run, and the role is already in the log.
- The hop: `p2p.nat.relay_service: always` (step 1b, section 1a), started at boot with no
  AutoNAT result; the demo's config sets it, the default stays off.
- Limits: the member-session values of section 3 (`p2p.nat.relay_limits`: 32 reservations, 1 per
  peer, 4 circuits per peer, 10 minutes and 64 MiB each way per circuit, reservation 1 hour).
- Who may reserve: members only. The gater already refuses non-members; the ACL of step 3 adds
  live member, not `client`, role `relay` enforced at last.
- Run as a service that restarts: the unit the deploy already installs,
  `deploy/ansible/roles/ahto/templates/ahto.service.j2:13-14` (`ExecStart=... serve`,
  `Restart=always`, `RestartSec=2`); the relay is a part of `serve`, so no second unit and
  nothing new to start on boot.
- The port: UDP and TCP on the P2P port through the optional `p2p_port` variable of the Hetzner
  module (section 4; default null, nothing opens), and `ahto_p2p_port` in the ansible role.
- How invites name the relay: through the invite's `Bootstrap` field (`cli/p2p_invite.go:53`,
  JSON `bootstrap`): the demo node's `/p2p/<id>` multiaddr, so a joiner dials it, and the relay
  client's candidates are those bootstrap peers plus the log's `relay` members (step 1a). No new
  invite field is needed; `createInvite` already refuses an empty list (`:164`) and checks the
  address is TCP-dialable (`:158`).

Cost, from the proposed limits (section 3); none of these is a measurement:

| Quantity | Value |
| --- | --- |
| One circuit, at the cap | 64 MiB each way in and 64 MiB each way out of the relay: 128 MiB of upload and 128 MiB of download on the relay, within 10 minutes |
| Rate that reaches the cap | about 0.9 Mbit/s each way (section "Per option"), so about 1.8 Mbit/s of relay upload per saturated circuit |
| One member (4 circuits) | up to 512 MiB of upload per 10 minutes |
| Whole relay, every slot saturated | 32 members x 4 circuits = 128 circuits: 16 GiB upload and 16 GiB download per 10 minute window, about 96 GiB each way per hour, and about 230 Mbit/s of upload at the instant; the server's link, not the limits, is the real ceiling then |
| A normal demo day | a few phones and Macs: each session moves a few MiB, so the cost is far below the cap; the cap is the worst case the operator reads before turning the hop on |

The operator compares the per-hour worst case with the plan's included traffic before step 5.

Who can reserve and what a stranger can do:

- Before the ACL step: any live member of the network can reserve and pass bytes (the gater is
  the only gate, as for `relay_service` today), a bootstrap peer with no log entry is `Allowed`
  (`gater.go:109-128`), and a member without the `relay` role is not refused. The reservation cap
  (32) and the circuit limits still bound the cost; the set of who is not. That is why the
  recommendation is not to enable the always-on hop on the demo until the ACL ships.
- After the ACL step: only a live member that is not a `client` can reserve, and the 33rd is
  refused. What stays: a member that is not hostile-proof. One admitted member can still open
  the 4 circuits of a reserved peer as source and so block others from reaching it, and can
  spend the worst case above; the cap bounds the cost, revoking the member ends it. The relay
  also sees which member addresses connect to which and when (not the content, which is
  end-to-end encrypted): a metadata exposure the docs say plainly.
- The relay runs inside `serve`, so a handshake flood or a relay crash shares the process, the
  memory and the file descriptors of the demo gateway (open question 25). The QUIC handshake
  cost for a stranger and whether quic-go's address validation is on for our listener are not
  checked here; step 4 reads both.
- A stranger (no log entry): the transport accepts the connection (`InterceptAccept` returns true,
  `gater.go:169`) and the gater refuses it when the handshake completes (`InterceptSecured`,
  `:170`), so a stranger costs one handshake per attempt and gets no stream, no reservation and no
  circuit. What it can still do: send handshake traffic, and the usual AutoNAT and identify
  exchanges are not reachable to it, because those are streams on a connection the gater
  has closed. The resource manager's connection and handshake limits are what bound a flood of
  attempts; the connection-rate limit of step 4 is the added control, and the "Security read
  S10" note stands: the P2P port is a public door by design, and membership is the gater, not the
  firewall.

What the deploy script must do and check (step 5):

1. Open the P2P port (UDP and TCP) only when the variable is set; with `p2p_port` null the rules
   do not exist and the script says so.
2. After the roll, verify the hop is up through a loopback-only status call (the node's `self`
   endpoint, `GET /v1/p2p/networks/<id>/self`, extended in step 1 to report that the relay hop is
   running and its reservation count), never through the public address.
3. Fail loudly if the setting is `always` and the status says the hop is down, or if the port
   is set and the status shows no listen address on it.
4. Never print the host or its address: the check names the network id and the result only.
5. Leave the setting off, and the port closed, on every other deploy.

Monitors: (for the later code PR) hop up (the status call above, per network), reservation count
against the 32 cap, bytes relayed per hour (against the worst case above), refused non-member
attempts (the gater's refusal count, rate), and circuits cut by the byte or time limit.

Performance: a relayed byte crosses the relay twice, in and out, through a 2048-byte pooled
buffer with no splice and no zero copy (`relay/relay.go:510-515`, `:536-539`, `:560`; "Where bytes
are copied"). The added latency of one relay hop is the detour, not the copy: expected added
round trip = RTT(client to relay) + RTT(relay to node) - RTT(client to node direct), which for a
relay in the same region as the Mac on a mobile link is expected to be tens of milliseconds
(an expectation, not a result), while the relay's own forwarding adds about a buffer copy per
2048 bytes, microseconds. It is measured by the test of "Per option" (relayed instead of
direct): a 1-byte ping stream, direct versus through the circuit from the same phone, p50 and p99,
and `BenchmarkReachViaRelay` and `BenchmarkRelayCircuit` in step 1.

### 5. iOS background execution and reconnect: stated unknowns

I do not state any iOS behaviour here. What the system lets a backgrounded app do with open
sockets, how long a connection survives, and what a network change does is Apple's to say and
changes with versions; each item below is unknown until measured on a device.

Unknowns:

- U1: how long an open relayed or direct connection survives after the app goes to the
  background, with and without a background task, on the oldest and the newest iOS we support.
- U2: whether a connection survives the screen locking, a Wi-Fi to mobile-data change, and a
  carrier's address change; and how long a QUIC connection with migration versus a TCP
  connection takes to be usable again.
- U3: the time from the app coming to the foreground to the first answer from the node (cold:
  dial the relay, hold the circuit; warm: reuse a link).
- U4: what the relay reservation of the node costs on the node's own battery and data when the
  node is a laptop (reservation refresh each lifetime).
- U5: whether a carrier blocks UDP (so QUIC fails) or rewrites TCP, and how often; and whether a
  `NoListenAddrs` client can be hole-punched at all.
- U6: whether the OS keeps the app alive for a push-woken reconnect; the repository has no push
  channel (RFC 0050 open question 13 says the same).

Test plan (a measurement build, step 7; results go into a Study with date, device, iOS version
and carrier, never a number from memory):

- T1 (U1): connect over the relay, background the app, then every 5 seconds for 5 minutes send a
  ping stream from the node; record the time the ping first fails, with a background task and
  without. Repeat locked and unlocked.
- T2 (U2): foreground app on Wi-Fi; switch to mobile data; record the time to the next answer;
  repeat with QUIC and with TCP forced (the setting from step 4), and with Wi-Fi off in
  Control Centre versus walking out of range.
- T3 (U3, U5): from a cold start, time to the relay hop, to the node's first answer, and
  whether DCUtR upgraded to a direct link (the node's log line); with the client in
  `NoListenAddrs` mode and with a listener.
- T4 (U4): a node behind a router for 24 hours with `relay_client: auto`; record bytes through
  its reservation and the battery figures the laptop reports.
- T5 (U5): from three carriers and one hotel network, whether a UDP 4100 dial succeeds.
- T6 (relay cost): replay the largest answer ahto returns in a phone session over a relay with
  the proposed limits and record how often the 64 MiB or 10 minute cut fires.

The relay node counts bytes and cuts in its log; the phone build writes one JSON line per
attempt. Nothing is proven by this RFC.

### 6. Steps, one PR each

Reordered 2026-12-12 so that step 1 is the least that lets the owner run the first test: a phone
on mobile data, a Mac behind a router, one relay, switching networks, suspend and resume. Each
step is one PR with tests, a security read in the PR text, the performance proof (the existing
benches against main, named per step in "Existing benches and the plan per step") and the new
setting off.

1. **First same-relay run** (gaps 1, 2 and 3 of "The eight gaps"): (a) a relay client hook in
   `p2p.New` and `p2p.nat.relay_client` (section 1), fed from the pinned bootstrap peers and the
   log's `relay` members, with the circuit address in `GET /v1/p2p/networks/<id>/self`; (b) the
   unconditional relay hop, `p2p.nat.relay_service: always` (next to `true`, which keeps the
   AutoNAT gate), made by calling `relayv2.New` ourselves once at start instead of waiting for
   AutoNAT (section 1a); (c) `p2p.nat.relay_limits` with the member-session values of section 3,
   and `network.WithAllowLimitedConn` on the member-sync stream and the gateway streams only,
   never the bulk fetch. Tests: three in-process hosts (a relay with `always` and a forced
   private reachability on the other two): the node gets a reservation and a member reaches it
   through the circuit; a stream without the option fails with `network.ErrLimitedConn` and
   with it succeeds; a circuit past the byte or time limit is cut; `always` starts the hop with
   no AutoNAT result. Security read: any live member of the network can use the relay until step
   3 (the gater is the only gate, as today for `relay_service`); a bootstrap peer with no log
   entry is `Allowed` (`gater.go:109-128`), so step 1 is for a network whose operator accepts
   that, and the three settings are off by default. The owner's test needs no more: the phone
   already has its own invite and relay client.
2. **One importable invite and join package** (gap 8): move `nodeInvite`, `signed`,
   `inviteDomain`, `openInvite` and the genesis and key part of `joinNetwork` out of package
   `cli` into one package under `src/p2p` (name chosen in the PR; one implementation, the CLI
   imports it, the phone side imports it, no second copy anywhere). It is not in step 1 because
   the first test runs on the phone's existing copy and the move changes no behaviour; it comes
   straight after, before any step that edits the invite (step 4 adds a key-import path to it).
   Tests: the existing `cli/p2p_invite_test.go` cases pass unchanged against the moved code and
   run once more from the new package; a golden invite signed by the old code verifies in the
   new. The phone project is asked to delete its copies when this lands and to report any other
   duplicate it finds. Off: nothing to turn off, no behaviour change.
3. **Relay hardening**: the ACL (live member, not `client`, role `relay` enforced at last), the
   role accessor on both policy views, the cap alert line. Tests: three in-process hosts (a
   relay, a member, a stranger with no log entry): the stranger gets no reservation and no
   circuit; a `client` gets no reservation; the 33rd member is refused. Security read: what the
   relay logs, that no address is logged. Off: `relay_service`.
   Built 2026-12-12: most of this was already on main from step 1 (`relayACL`, `Policy.roles` over both
   logs, `allowReserve`, `allowCircuit`, `relays`, the stranger and `client` tests). Step 3 adds the cap
   alert line (`relayStats.ReservationRequestHandled`: a warning with the reservation count, no peer, no
   address, on the library's `RESERVATION_REFUSED`) and the tests that a member past the cap is refused
   (cap set to 2 so the run is fast; the 32 default is asserted) and that the line holds no address.
   The ACL path is unchanged and allocates nothing. Review follow-up 2026-12-12: the cap line is
   written at most once per minute (one atomic last-write time, compare-and-swap, no allocation,
   nothing on the granted path), so a member past the cap that retries cannot fill the log.
4. **Keyed networks and phones** (gap 4): the validation that refuses `relay_client` or
   `mobile` on a network with a key and says why (the default for a phone is a network without a
   key, option A); a connection-rate limit in the gater path; the security read of option A with
   a handshake-cost test against the resource limits; and, only for a keyed network, the
   grant-key import path (section 2a): the invite carries no key and nothing in it names where
   the grant goes, so the phone must hold its grant key and accept the admin's grant by paste,
   a link or a scan before it can start. Off: unchanged defaults.
   2026-12-12: 4a built (the `relay_client` validation on a keyed network, `limits.max_conn_rate`
   in the gater's `InterceptAccept`, off by default (0; a positive value per second per IP turns it on), the stranger handshake-cost and soak tests); the grant-key
   import (2a) is held. 2026-12-12: the limiter counts an IPv6 source by its /64 (the first 8
   bytes), IPv4 and IPv4-mapped IPv6 per address, so one host holding a /64 has one budget.
5. **Terraform, ansible and the relay as a service** (gaps 6 and 7): the permanent P2P port with
   UDP in the Hetzner module and the ansible role (section 4), the relay run as a real service on
   the bootstrap node (the setting from step 1 turned on in the demo's config, with the alert of
   step 3), the docs fix in `docs/p2p.md` (the relay sentence at `:362`, the "Open UDP and TCP"
   line now has a variable, and what a Mac needs for a real join, section 4a) and the README
   rule for new providers. Tests: `terraform validate` and `fmt`, an ansible lint, and a
   plan-free review; the security read is about `allowed_cidrs` defaults. Off: `p2p_port` null.
   Decided 2026-12-12 (owner): run the relay on the demo host now so a phone on mobile data reaches
   the owner's Mac. The owner chose the fastest way: open port 4100 by hand once, keep the default
   caps, and let the deploy change follow as its own PR. Verified against the code on 2026-12-12:
   - Config (merged over the role's base through `ahto_config_overrides`, no role change needed for
     it; a hand edit of `/etc/ahto/ahto.yaml` is overwritten by the next role run, the template task
     is `deploy/ansible/roles/ahto/tasks/render.yml:2-7`, so the same keys go into the overrides
     before the next role run): `p2p.enabled: true`, `p2p.mode: server`,
     `p2p.dir: /var/lib/ahto/p2p` (the unit is `ProtectSystem=strict` and writes only
     `/var/lib/ahto`, `ahto.service.j2`), `p2p.nat.relay_service: always` with
     `p2p.nat.relay_limits.member_session: true` (`always` without it is refused,
     `src/p2p/settings.go:509-510`), one network with `id`, `ca`, `listen` (udp 4100 quic-v1 and
     tcp 4100) and `announce` (the same with the public address), no `psk_file` (QUIC stays on),
     no `share`, and `p2p.limits.max_conn_rate: 5` (default 0, off; `settings.go:215`).
     `max_conns_per_ip` stays at its default 8. `public: true` is unchanged.
   - Members only: the relay ACL refuses a peer the log does not name as a live member and refuses
     a reservation to a `client` (`src/p2p/relay.go:126-151`, `:188-203`). A circuit needs both ends
     to be live members. The phone is admitted as `client`: it may dial a circuit, never reserve.
   - Identity: the host makes its own node key (`ahto p2p init --network <id>`, which prints only the
     peer id); the CA key stays on the owner's Mac; no private key is copied. The owner admits the
     host from the CA machine with `ahto p2p admit <peer id> --network <id> --role bootstrap --role
     relay` and `ahto p2p publish` (flags in `cli/p2p_members.go:419-423`, `:464-470`). A host with no
     log yet starts with an empty one (`ReadEntries` returns none for a missing file,
     `src/p2p/members.go:562-565`), and it would refuse the Mac's publish because the Mac is not a
     bootstrap peer of the host, so the signed log file (`<id>.members`) is copied to the host's
     `p2p.dir` once. Public data, no secret in it.
   - Ports: 4100 over UDP (QUIC, the mobile path) and TCP (fallback), opened in ufw by hand once, no
     `ufw limit`. The role opens only OpenSSH, 80 and 443/tcp today
     (`deploy/ansible/roles/ahto/tasks/main.yml:48-58`) and has no `ahto_p2p_port`; a rule added by
     hand is not removed by ansible (not confirmed), so rollback deletes it by hand.
   - Default caps, all settings (`src/p2p/relay.go:20-30`, `:89-104`): 32 reservations, 1 per peer,
     reservation 1 hour, 4 circuits per peer, 10 minutes and 64 MiB each way per circuit. Worst case
     about 96 GiB an hour each way (section 4b); a demo day moves a few MiB.
   - Proven in process only: `TestRelaySoak`, the opt-in `TestRelayPerf`, the ACL, cap and revoke
     tests, and the phone stream across a circuit. Not proven: a real network or carrier, QUIC under a
     stranger's load, the relay's cost inside the demo process, egress at the cap, iOS in the
     background.
   - Risks: Cloudflare proxies HTTP only, so peers learn the origin address from the announce, and
     80 and 443 become reachable on it directly (check the origin certificate and any
     Cloudflare-only rule). A stranger can finish a QUIC/TLS handshake before the gater refuses it:
     CPU per attempt, no stream. Measured 2026-12-12 (study 0095): go-libp2p already limits a QUIC
     source address before the handshake (per-address cap, rate, QUIC Retry); `max_conn_rate` covers
     TCP only; step 5 needs no new per-source limit, see "Step 5 prerequisite" below.
     The relay shares the `serve` process, so a flood or crash restarts the gateway (question 25;
     no `TasksMax` or `LimitNOFILE` yet, `MemoryMax` is shared). The demo makes no invites, so the
     pairing door stays shut.
   - Pairing over a relay is not allowed in v1, so a phone on mobile data is admitted out of band: it
     shows its peer id, the owner admits it as `client` on the Mac, publishes, and the phone then
     dials through the relay (a re-dial can take up to about 75 s). Compare-code pairing still needs
     the same Wi-Fi.
   - The Mac sets `p2p.nat.relay_client: true` (needs `nat.autonat`, on by default), preferably
     `nat.reachability: private`, and the demo in the network's `bootstrap`.
   - Left for its own PR (not part of this decision's first run): the role's `ahto_p2p_port`
     variable (ufw tcp and udp, default empty), `TasksMax` and `LimitNOFILE` in `ahto.service.j2`
     (today only `MemoryMax` and `CPUWeight`), and a post-roll check; the check cannot use
     `GET /v1/p2p/networks/<id>/self` on the public port, because a public gateway without sign-in
     denies `p2p.*`, so it reads the `p2p: node up` log line or runs on loopback. Rollback: restore the
     config backup, restart and wait for `/readyz`, delete both ufw rules, optionally revoke the
     host's peer id and publish.
6. **Pairing** (gap 5, section 7, steps A to C there): `Reload`, then `RevokeInvite` and
   `LeaveNetwork`, then the `join` protocol. Not needed for the first test or for the v1 phone
   flow; it makes admission possible without the person carrying a peer id, for an admin that
   is directly reachable.
7. **The iOS measurement build and Study**: the six tests above, results written with device
   and date, and the limits of step 1 replaced by the measured numbers.
8. (Later, own RFC) a default for `relay_client`, and the phone app's link.

What stays off by default everywhere: `relay_service`, `relay_client`, `p2p_port`, any
mobile setting.

### 7. Pairing a phone: join requests, no restart, a compare code

Added 2026-12-12 (owner brief). The relay (sections 1 to 6) lets a member phone reach a node;
this section is how a phone becomes a member without the owner typing a peer id into a
terminal. Nothing here is built. The terminal app builds against the names below.

#### What exists (read 2026-12-12 on origin/main, head deb08d27)

- Invite, join, admit, publish and finish-join are `P2PService` methods already
  (`proto/ahto/p2p/v1/p2p.proto:32,45,62,77,89,102`), backed by `Ops` closures the CLI owns
  (`src/p2p/service.go:41-48`, `cli/p2p_invite.go:595-`). Admission is `AdmitMember`
  (`p2p.proto:77`), which takes `invite_id` and spends it in the log (`members.go:456-458`,
  `ErrInviteSpent`). It stays the only way in.
- An invite is a stateless CA-signed token: id, network, genesis, bootstrap, expiry, signature
  (`cli/p2p_invite.go:49-62`, built at `:176-191`). The gateway stores and logs none
  (`p2p.proto:42`). So the admin cannot list its open invites, and cannot revoke one: there is
  no revoke-invite call. The v2 log has `KindRevokeInvite` (`logv2.go:58`, applied at
  `snapshot.go:933`) but nothing issues it and v1, the format in use, has no such entry.
- The default ttl is 24 hours (`cli/p2p_invite.go:43,145-148`), at most 168 hours
  (`inviteMaxTTL`, `:44`; refused at `:149-151`). The proto comment (`p2p.proto:352-353`) and
  `docs/p2p.md:95` say "1 hour for a network with a pre-shared key", but no code does that:
  `createInvite` has no psk branch (checked 2026-12-12; the first draft of this section repeated
  the claim). The docs and the proto comment are wrong and are fixed with the constant.
- `AdmitMember` does not check the invite it names: `admitMember` copies `invite_id` into the
  entry as text (`cli/p2p_invite.go:667`); the only check is that no other peer was admitted
  under the id (`members.go:456-458`). An admin who types any id, or none, is admitted.
- A node never learns of a join until it is admitted: a stranger is stopped in the connection
  gater at `InterceptSecured` (`gater.go:170-176`, `Policy.Allowed` `:109-128`), so a joiner
  cannot even open a stream to the admin. Only the log file reaches the running node, and only
  by SIGHUP or by AdmitMember's own `ReloadLog` (`service.go:142-145`, `node.go:490-505`).
- No restart today: `CreateNetwork`, `JoinNetwork` and `FinishJoin` save the settings and say
  the network starts "at the next restart" with `restart_required` always true
  (`p2p.proto:28-29,56,99,399-405,409-422,512-519`; `cli/p2p_invite.go:623`). SIGHUP
  (`cli/p2p.go:76-129`, `reloadPeers`) only gives each already running node its new peer list
  and log; the `nodes` slice is fixed at startup (`cli/p2p.go:60-72`). `ListNetworks` lists
  only running networks (`service.go:222-244`), so a saved network that has not started is
  invisible.
- Typed errors: gRPC code plus an `ErrorInfo` reason in snake_case with metadata, as in
  `agent.proto:270-276`, `src/agent/detached.go:13-26`. `p2p` uses codes and message text only
  (`service.go:64-73`, `opError`).
- Leaving: no `LeaveNetwork` or network-remove exists in `P2PService`, the CLI or
  `docs/p2p.md` (searched 2026-12-12). `ahto p2p revoke` signs a peer out of the log
  (`cli/p2p_members.go:438-449`); that is the admin removing a member, not a node leaving.
- Duplicates found: (a) the requested "typed restart_needed" already exists as
  `restart_required` on three responses; this design reuses that name and adds it to
  `Network`, no second field. (b) the invite ttl default lives twice, in the CLI constant
  (`cli/p2p_invite.go:43`) and in the proto comment and `docs/p2p.md:95`; one constant
  feeds both. (c) `reloadPeers` and the startup loop (`cli/p2p.go:40-72`) both build and set
  up a network's node; the reload below folds them into one function.

#### Design

**(1) Join requests.** A new libp2p stream protocol `Proto(network, "join")`
(`sync.go:21`, so `/ahto/<id>/join/1.0.0`), served only by a node that holds the CA key.

- The joiner has run `JoinNetwork`; its node dials the invite's bootstrap addresses and opens
  the stream. The first message carries the whole invite (the bytes the joiner already has, no
  re-encoding), a chosen name (at most 64 bytes, NFC text with no control or format characters, so no bidi
  override can reorder what the admin reads; shown as untrusted text, and never written to a log,
  metric or event, per the customer-data rule), a device
  kind and a commit (below). The admin checks the signature against its CA, the expiry and a
  revoked-invite set, with no stored list of invites (the signature is the proof of a live
  invite). The peer id is the authenticated libp2p id of the secured connection, not a field.
- The gater change this needs, and the largest cost of the section: today a stranger never
  gets past `InterceptSecured`. The change: while at least one live invite exists on a node
  (a count kept by CreateInvite and cleared at expiry or revoke, in memory), the gater lets a
  non-member secured connection through into a "pairing" state in which the only protocols the
  host serves it are `join` and identify. Today membership is enforced only at the gater: the
  host's other handlers (DHT, relay hop, autonat, hole punch, `members`) serve any peer that got
  past it, and `peerconn.Wrap` covers only the `members` stream (`node.go:420`). So the pairing
  state cannot rely on each handler checking. The one choke point is the resource manager the
  node already installs (`node.go:140-146`): a wrapper whose stream scope's `SetProtocol`
  (called for every inbound stream after negotiation, `basic_host.go:359` in v0.52.0, also for
  the built-in protocols) returns an error for a peer in the pairing set unless the protocol is
  `join` or identify; the host then resets the stream. The wrapper also gives pairing
  connections a small scope. The change applies to inbound connections only; our own dials keep today's
  rule. A pairing connection may open one `join` stream at a time (a second is reset) and the
  handler reads at most 64 KiB, so a stranger cannot hold more than the 8 pairing connections of
  "Abuse limits". The connection closes after the exchange, after 5 seconds without a first message, or after 30 seconds. A
  test opens every protocol the host registers from a pairing peer and expects a reset for all
  but `join` and identify. With no live invite the gater is unchanged
  (a node with no invite open behaves exactly as before, as PRD 0013 line 4 asks). This is
  open question 9.
- A request admits nothing. The admin sees it, and `AdmitMember` (`p2p.proto:77`) with the
  request's `peer_id` and `invite_id` stays the only way into the log. `AdmitMember` changes
  in one way: it clears that request.
- `P2PService.ListJoinRequests(network)` and `WatchJoinRequests(network)` (server stream,
  `long_lived`, REST SSE at `.../join-requests/watch`, the same shape as `ListPeers` and
  `WatchPeers`, `p2p.proto:130-145`). `NEED_ADMIN`, and with identity off loopback only, as
  every writing method (`p2p.proto:10-12`). `WatchJoinRequests` sends the whole list first,
  then a message per change (an announce, an admit, an expiry), each a full list as
  `WatchPeers` does, so a client replaces what it has.
- The list is in memory, never written to disk and never to the log; a restart empties it
  (the joiner announces again). It is capped at 16 per network, oldest evicted when a request
  from a new invite arrives and refused with RESOURCE_EXHAUSTED otherwise. Each entry expires
  with its invite, and no later than 10 minutes after it arrived, and goes when the invite is
  revoked or the peer is admitted or revoked.

**(2) No restart.** One function, `Reload`, replaces the fixed startup loop and the SIGHUP
body: it reads the settings, diffs them against the running nodes, starts the nodes that are
new (the code `cli/p2p.go:40-72` runs at startup), restarts the node of a network whose key
file changed (`FinishJoin`), gives the others their peer list and log (what `reloadPeers` does
now), and swaps the server's node list in one step. SIGHUP calls it. `CreateNetwork`,
`JoinNetwork` and `FinishJoin` call it after they save, and answer `restart_required=false`.
Chosen over starting in the call because there is then one place that starts a network, a
SIGHUP gives an operator the same result, and the response of each call is the result of the
real start, not a second copy of it. The cost: the server's node list becomes an
`atomic.Pointer` to an immutable slice (a copy-on-write on a join, which is rare), so every
read path pays one atomic load and no lock (`service.go:222-244` and every `s.node(...)`).
Reload runs under one mutex, and the same mutex covers the settings save of `CreateNetwork`,
`JoinNetwork` and `FinishJoin` (read, change, write, Reload), so two calls cannot overwrite each
other's settings and a SIGHUP always reads a complete file (SIGHUP and a `JoinNetwork` can arrive
together). A node whose key file changed is closed first and started second, never both at once:
the new node binds the same listen addresses, and the second bind would fail while the old one
holds them. For that restart the network is briefly down; its in-flight unary calls finish or
end after 5 seconds, a `WatchPeers` or `WatchJoinRequests` stream ends with UNAVAILABLE reason
`node_restarted` and the client watches again. A network that is only new, or only gets a peer
list, drops nothing. Reload refuses a second
network that would run the authority member (`cli/p2p.go:34` allows at most one), and closes
a replaced or removed node only after its in-flight calls return or after 5 seconds, so a
reader holding the old slice never uses a closed node. A Reload that fails leaves the old
nodes running and answers FAILED_PRECONDITION
`reload_failed`; the settings stay saved and `restart_required` is true, so the old behaviour
is the fallback.

Until `Reload` is built (a first PR, with no pairing): `restart_required` stays as it is on
the three responses (reused, not a new field), and `Network` and `ListNetworks` get the same
field. `ListNetworks` also lists a saved network that is not running, with `restart_required`
true, its peer id read from the key file, and counts of 0, so a client sees a network the
settings hold and the node does not run.

**(3) The compare code.** The libp2p handshakes (Noise, TLS, QUIC) expose no handshake hash
to the application, so the transcript is the application's own, on the `join` stream:

1. joiner to admin: `commit = SHA-256("ahto/p2p-pair/v1/commit\n" || Nj)`, with `Nj` 32 random
   bytes, together with the invite, name and device kind (the commit is a 32-byte message of
   exactly that length; the admin refuses another);
2. admin to joiner: `Na`, 32 random bytes (the admin has checked the invite first);
3. joiner to admin: `Nj`; the admin checks it against the commit.

Both sides then compute, with SHA-256 (already in the binary and the log's hash, `logv2.go:11,515`,
so no new dependency), over length-prefixed (a 4-byte big-endian length each) fields:

`T = SHA-256("ahto/p2p-pair/v1\n" || network || invite_id || joiner_peer_id || admin_peer_id || name || device_kind || commit || Nj || Na || signing_key)`

(`signing_key` is the tenth field, added 2026-12-12 for RFC 0052: the joiner's 65-byte P-256 key as it sent it, or the empty field for a device that sends none; the first message of the `join` stream carries the key and a 64-byte proof of possession as its last two frames, each empty when there is no key.)

(peer ids as their binary form from the authenticated connection, so a field cannot be spoofed
in text). The first draft left out the name, the device kind and the commit: then the name the
admin reads on the screen was not bound to the code, and a forwarder could pair a different
name with the same exchange. They are in now, so every value the admin sees is covered. Both
screens also show the last 8 characters of the joiner's peer id next to the code, as a hint only:
an attacker can grind a key whose tail matches, so the code, not the tail, is the check. Six digits without bias: read `x` as the first four bytes of `T`, big endian; if `x`
is at or above 4 294 000 000 (the largest multiple of 1 000 000 under 2^32) take the next four
bytes, up to the thirty-second byte of `T` (eight words); if all eight are rejected (each is
rejected with probability 967 296 / 2^32, about 2.3 x 10^-4, so all eight about 10^-29) hash
`T || counter` and continue. (The first draft stopped at the eighth byte, which is two words and
a rejection probability of about 5 x 10^-8: not negligible over a network's life, and the
fallback was then reached in practice. Fixed here.) The code is `x mod 1 000 000`, left padded with zeros. A transcript hash over the
whole stream is also the digest the "transcript hash" asks for: the `T` above covers every value
both sides contributed.

The admin returns the code with each request (`JoinRequest.compare_code`); the joiner's
`JoinNetwork` and `AnnounceJoin` responses carry the same code (`compare_code`), which the
joiner's screen shows. The human compares the two.

What the code defends, and what it does not. libp2p already authenticates each end's peer id,
and the phone dials the admin by the id in the invite, so a relay or a network attacker cannot
sit between them without being seen as a different peer id. The code defends the step the
transport cannot: that the peer id the admin is about to admit is the device in the owner's
hand. The attacks it stops: (a) a leaked or photographed invite used by someone else (the
admin sees two requests with two codes and only one matches the phone); (b) a node that is
not the admin answering the phone's dial (the bootstrap list is inside the CA-signed invite,
`cli/p2p_invite.go:65-72,406`, so it cannot be swapped without the signature failing; but the
invite lists several bootstraps and today names none as the CA holder, so the phone could
announce to a member that is not the admin: step C adds a signed `admin` peer id to the invite,
the phone dials only that id and refuses another, and the admin's id is in the code); (c) a
node that forwards the phone's announce to the real admin under its own identity (the
admin lists that node's peer id, and the session differs, so the codes differ). The commit step stops a joiner-side attacker from choosing
`Nj` after seeing `Na` to grind a chosen code. Guessing: an attacker who must match a code he
cannot see succeeds with probability 10^-6 per request; with the limits below (one request per
peer per 10 seconds, at most 3 pending peers per invite, 16 requests listed) an attacker has
at most 3 attempts at a time, about 3 in a million; each attempt is a visible extra request and a
request that does not match the phone is dismissed, which frees a slot. So over N visible,
dismissed attempts the chance that one matches is at most N x 10^-6, not a fixed 3 in a million
(the first draft said "whatever the invite's lifetime", which a dismiss-and-retry loop breaks).
Rule for the admin screen: after a request that does not match, revoke the invite and issue a
new one before admitting anything under it. The attacker cannot see the phone's code, so a miss
tells him nothing, and the nonces are fresh per session, so a recorded exchange cannot be replayed
(its `Na` would differ and the joiner peer id is bound). The numbers assume the admin
compares: a request the admin admits without comparing is not defended. The code is not a secret and not an authenticator: it is shown on both
screens, and an admin who admits without comparing gains nothing from it. It does not defend
a compromised phone or admin node.

2026-12-12: the compare code is built as a pure function, `src/p2p/paircode` (commit and its check, the transcript hash, the six digits with the rejection loop, the peer id tail hint); 6d wires it into the `join` stream.

2026-12-12: step 6d built: the `join` protocol, the pairing gate, `ListJoinRequests` and `WatchJoinRequests`, wired to `paircode`. Code: `src/p2p/join.go` (handler, `Announce` for the joiner, name check), `pairing.go` (gate, resource-manager wrapper, request list), `joinservice.go` (the two rpcs). Decisions and deviations: (1) the invite package imports `src/p2p`, so the node cannot import it; the command line passes `Ops.OpenInvite` (`invite.Open`) and `Server.Attach` gives it, with the revoked set, to each node it makes; a node serves `join` only when `<id>.ca.key` exists in its data directory (existence only, the key is never read there). (2) The live-invite count is kept by `Server.CreateInvite` (it opens the invite it just made to read id and expiry), one `time.AfterFunc` per invite clears it at expiry, `RevokeInvite` clears it and drops the invite's requests (`pending_dropped` is now real); at 1024 live invites the one expiring soonest leaves the count. A restart empties it with the request list. (3) The gate: `InterceptSecured` lets a non-member inbound connection through while the count is above zero (one atomic load, only on the refused path); `InterceptUpgraded` makes it a pairing connection (at most 8; a second connection of the same peer replaces the first) with a 5 s timer for a first join stream and a 30 s life; `enforce` and the connect event leave pairing peers alone. `pairingRM` wraps the node's resource manager: `OpenStream` returns a scope whose `SetProtocol` refuses everything but join (once per connection) and identify, with a 256 KiB memory cap; for any other peer it returns the manager's scope after one atomic load. (4) Wire: length-prefixed frames, first message at most 64 KiB (invite text, name, kind byte, 32-byte commit), `0||Na` or `1||reason`, `Nj`, `0` or `1||reason`; the admin keeps the connection open until the joiner closes its side (at most 2 s) so the last answer is not lost to the close. (5) Not built here, still open: `DismissJoinRequest`, `AnnounceJoin` and the `JoinNetwork` announce fields, and the signed `admin` id in the invite. (Built on the same branch the same day, see the next sentence: the abuse limits and the answer key of RFC 0052 step 4.) `InviteJoin.tla` gets `RevokeInvite` and `Announce` and the invariants `RequestsOnLiveInvites` and `RequestsBounded`. 2026-12-12 (later): the "Abuse limits" are built in `src/p2p/joinlimit.go` and `pairing.go`: one announce per peer id per 10 s (`join_rate_limited`), at most 3 pending requests per invite (`join_requests_full`), failed invite checks 5 per second per node and 2 per second per remote IP (the /64 for IPv6; a bucket that is spent refuses without the Ed25519 verify; only a failed check draws on it), all on the one lock-free, allocation-free cell-rate type `cellLimit` that also limits the per-IP connection rate of the gater (`src/p2p/connrate.go`; `ipKey` is the one /64 helper, writing into the caller's stack array); `InviteJoin.tla` gets `MaxPerInvite` and the invariant `RequestsPerInviteBounded`. RFC 0052 step 4 is built with it: `signing_key` and its proof in the wire message and in `T` (tenth field), `JoinRequest.signing_key` and `key_id`, `AdmitMemberRequest.signing_key` and `signing_key_changed`.

**(4) Revoke, leave, ttl, typed errors.**

- `RevokeInvite(network, invite_id)`: new, because no call exists. It adds the id to a set the
  admin node keeps in memory and in a small file beside the log (ids only, written before the
  call answers, so a crash cannot forget a revoke; dropped at their expiry, so the file cannot
  grow past the live invites), checked by the `join` handler and by `AdmitMember` on this node
  (see open question 18 for a delegated admin node), refuses an announce under it,
  drops its pending requests and, for a v2 log, may also append `KindRevokeInvite`
  (`logv2.go:58`). An invite id carries no expiry and the node stores no invites, so the
  request names the id and the revoked entry lives until now plus the 168 hour maximum (the
  longest any invite lives), or until the invite's own expiry when the caller passes the token
  (`expires` field); the file is capped at 4096 ids and a further revoke is refused with
  RESOURCE_EXHAUSTED. The first draft said the entry was dropped at the invite's expiry and
  answered NOT_FOUND `invite_unknown` for an id the node cannot place: a stateless node cannot
  do either, so `invite_unknown` is used only for an id that is not a well-formed invite id, and
  revoking an unknown well-formed id is recorded and answers OK. `AdmitMember` checks the set only
  when it is given an `invite_id`; an admit with none, or any text, is not stopped (S3): the
  admit is a human act. `NEED_ADMIN`.
- `LeaveNetwork(network)`: new, because none exists; `ahto p2p revoke` is the admin side.
  It stops the network's node through `Reload`, removes the network from the saved settings
  and deletes its key, log file and psk file. The paths come from the saved settings
  (`s.LogPath(n)`, `s.PSKPath(n)`), never from the request, and each is removed by exact path
  after the node is closed (no glob, no directory delete), and only if `Lstat` says it is a
  regular file (a symlink or a directory is refused, nothing is followed) and its cleaned path
  lies under the node's data directory. The order is: close the node, write the settings without
  the network (atomic rename), then delete the files; a crash between the last two leaves
  files no settings refer to, which a repeat call removes, never settings that point at deleted
  files. It asks for `confirm_peer_id` in the
  request so a mistyped call cannot delete another network. `NEED_ADMIN`; because an agent
  can call it through MCP, the MCP tool is marked destructive and needs the same confirm. It does not tell the admin: the
  admin revokes the member as today. A node that is the only holder of the CA key is refused
  with FAILED_PRECONDITION `last_ca_holder` unless `force` is set, and `force` also needs
  `confirm_ca_fingerprint` (the log's fingerprint, `docs/p2p.md`), because deleting the only
  CA key ends the network for good.
- Default ttl: unchanged at 24 hours, maximum 168 hours (see "Invite lifetime"; the 10 minute
  default of the first draft is dropped on the owner's wish for longer invites). The constant
  `inviteTTL` (`cli/p2p_invite.go:43`) is the one source for the CLI flag default, the RPC
  default, the proto comment and `docs/p2p.md:95`; the proto comment and the docs line drop
  "1 hour for a pre-shared key", which the code never did.
- Typed errors: each new refusal is a gRPC code and an `ErrorInfo` with domain `ahto.p2p.v1`
  and a snake_case reason, with metadata, as `agent.proto:270-276`. Existing calls keep their
  codes; they get reasons where a client needs to branch.

#### The names, for the terminal app

| What | Name | Fields (field numbers follow on the existing ones; none reused) |
|---|---|---|
| rpc | `ListJoinRequests(ListJoinRequestsRequest) returns (ListJoinRequestsResponse)` | request `network`; response `repeated JoinRequest requests` |
| rpc, server stream | `WatchJoinRequests(WatchJoinRequestsRequest) returns (stream WatchJoinRequestsResponse)` | request `network`; response `repeated JoinRequest requests`, whole list each time |
| message | `JoinRequest` | `peer_id`, `name`, `device_kind` (enum `DeviceKind`: `DEVICE_KIND_UNSPECIFIED`, `PHONE`, `TABLET`, `LAPTOP`, `SERVER`), `invite_id`, `compare_code` (six digits), `received` and `expires` (Timestamp) |
| rpc | `AnnounceJoin(AnnounceJoinRequest) returns (AnnounceJoinResponse)` on the joiner | request `network`; response `announced`, `compare_code`, `admin_peer_id`; the retry for an admin that was offline |
| field | `JoinNetworkRequest.name`, `.device_kind` | what the joiner announces; empty name takes the host name |
| field | `JoinNetworkResponse.announced`, `.compare_code` | the announce result, as `AnnounceJoinResponse` |
| rpc | `RevokeInvite(RevokeInviteRequest) returns (RevokeInviteResponse)` | request `network`, `invite_id`; response `pending_dropped` (uint32) |
| rpc | `LeaveNetwork(LeaveNetworkRequest) returns (LeaveNetworkResponse)` | request `network`, `confirm_peer_id`, `force`; response `restart_required` |
| field | `restart_required` (existing, reused) | on `CreateNetworkResponse`, `JoinNetworkResponse`, `FinishJoinResponse`; new on `Network` |
| change | `ListNetworks` | also lists saved networks that are not running, with `restart_required` true |
| reasons | `invite_expired`, `invite_revoked`, `invite_unknown`, `invite_spent`, `join_requests_full`, `join_rate_limited`, `pairing_closed`, `commit_mismatch`, `reload_failed`, `last_ca_holder`, `confirm_mismatch` | `ErrorInfo.reason`, domain `ahto.p2p.v1`; codes: FAILED_PRECONDITION for expired, revoked, spent and pairing_closed; RESOURCE_EXHAUSTED for full and rate limited; NOT_FOUND for unknown; INVALID_ARGUMENT for commit and confirm mismatch |

REST: `GET /v1/p2p/networks/{network}/join-requests`, `GET .../join-requests/watch`,
`POST /v1/p2p/networks/{network}/invites/{invite_id}:revoke`, `POST /v1/p2p/networks/{network}:leave`,
`POST /v1/p2p/networks/{network}:announce`. MCP tools follow the names as `AdmitMember` does
(`p2p_admit_member`, `docs/p2p.md:98`).

#### Invite lifetime (owner question 15)

The owner wished for longer invites. The facts first, then the options. Read 2026-12-12 on
origin/main.

- Today `CreateInvite` defaults to 24 hours (`cli/p2p_invite.go:43,145-148`) and refuses anything
  over 168 hours, 7 days, or at or below zero (`:44,149-151`; the flag text says the same,
  `:84`). There is no never-expires invite.
- What makes a longer or standing invite safe, each checked in code:
  1. It grants nothing by itself. An invite is a CA signature over id, network, genesis,
     bootstrap and expiry (`cli/p2p_invite.go:48-72`); `createInvite` writes no log entry
     (`:140-205`); a joiner only checks the signature and the expiry (`openInvite`,
     `:381-411`). Admission is an `ActAdmit` entry signed by the CA or a delegate
     (`members.go:444-447`, applied at `:487-496`), written by `AdmitMember` (`service.go:128`,
     `cli/p2p_invite.go:658-680`) from a peer id the admin gives. The gater lets in only
     `Allowed` peers (`gater.go:109-128,170`). Until this RFC's step C an invite lets a peer do
     nothing on the network; with step C it lets a stranger announce and wait (section 7).
  2. Revocable by id: not today. There is no revoke-invite call; the v2 log has
     `KindRevokeInvite` (`logv2.go:58`, `snapshot.go:933`) but nothing issues it and v1, the
     format in use, has none. `RevokeInvite` (this RFC) needs state the stateless invites do
     not have: a revoked-id set on the CA node, written to disk before the call answers (a
     standing invite also needs a record of the invites issued: id, label, created, expiry,
     use limit, so a list can show them and a revoke can name one).
  3. Lists its uses: the log's spent map holds one peer per invite id (`members.go:138,495`),
     so today it shows who used a one-shot invite and nothing for many. A standing invite for
     several devices therefore needs a different spend: the admin writes `invite_id` as
     `<id>:<joiner peer id>` in the admit entry (the field is free text, `members.go:78-80`,
     and `AdmitMember` does not validate it, `cli/p2p_invite.go:667`); the existing check then
     spends per device, refuses the same device under another entry, and a count of entries
     with the id prefix is the number of uses. The use limit is enforced by the admin node at
     announce time, since the log does not enforce it.
  4. Spent per device on admit: true for one id and one device today (`members.go:456-458`,
     same peer re-admitted is allowed, a second peer is `ErrInviteSpent`); the per-device key
     above keeps that rule.
  5. Join-request rate and list caps so a leaked link cannot flood the admin: new in section 7
     (not built): one announce per peer per 10 seconds, 3 pending per invite, 16 per network, 5
     failed checks per second per node, 8 pairing connections. A longer life does not change
     the caps, but a standing invite needs the cap to count pending requests (question 17).
  6. The six-digit compare code as the check against a wrong device: new in section 7 (not
     built). Today there is no compare at all: the admin types a peer id that the invitee sent
     by some other channel. With the code, a leaked invite gives an attacker a visible,
     mismatching request, not an admission.
- What a leaked standing invite still costs: the bootstrap addresses and the genesis it carries
  (not secret within the network, but they name the admin's address), and request spam that the
  caps bound and an admin who admits without comparing can turn into an admission. Safe enough
  only with points 2, 3, 5 and 6 built; without them a long invite is a long-lived link that
  cannot be recalled.

| Option | What it gives | Risk |
| --- | --- | --- |
| A. Default 24 h (today), at most 7 days | No change; no new state; covers "send it tonight, join tomorrow" | A leaked 7-day link cannot be revoked until `RevokeInvite` exists; it grants nothing by itself |
| B. A. plus a standing invite: a use count (say 10), a label, expiry within 30 days, renewable by signing a new one with the same label, listed and revocable | One link for a family of devices or a team onboarding | Needs `RevokeInvite`, a list of invites and the per-device spend (points 2 and 3); more state on the CA node |
| C. B. without an expiry | Never expires | A forgotten link lives for ever, and the log cannot enforce its use limit; not recommended |

Recommendation (one line): keep the 24 hour default and the 7 day maximum now, and add option B
after `RevokeInvite` and a list of invites exist, never option C.

#### Abuse limits, and what a request reveals

- Who may announce: only a holder of a live, unexpired, unrevoked invite signed by this
  network's CA, shown in the first message; the gater lets a stranger in only while a live
  invite exists on the node, for the `join` protocol only, for 30 seconds, with 8 pairing
  connections at once and 64 KiB per message. Anyone else is closed at the first message.
- Rate: one announce per peer id per 10 seconds; at most 3 pending peer ids per invite (an
  invite admits one node, `members.go:456-458`, so a third and later request under it is
  almost certainly an attack; the oldest are kept and the rest answer `join_requests_full`; `join_rate_limited` is for the per-peer 10 second rule); at
  most 16 listed per network. The cap is on pending requests, not on all requests ever, and the
  admin can dismiss one (`DismissJoinRequest`, open question 17); a cap that only counts up
  would let a leaked link fill the 3 slots with the attacker's keys and lock the real phone
  out for the invite's life (Security read S4). Failed checks (bad signature, expired,
  revoked, spent) are limited to 5 per second per node and 2 per remote IP, and only they
  draw on that bucket, so an attacker without a valid invite cannot starve a real announce
  (a first draft counted every check). Pairing connections: 8 at once and 2 per remote IP
  (the per-IP rule of `node.go:142-145` already counts connections), 5 seconds to the first
  message. A failed signature costs one Ed25519 verify, before any allocation of an entry. An
  attacker holding a valid invite can still keep 2 connections per IP busy for 30 seconds; the
  effect is a delayed pairing, never a membership change, and the answer is to revoke and
  issue a new invite.
- Already spent: the admin also looks the invite id up in the log's spent set
  (`members.go:138,495`) and answers `invite_spent` for a different peer, before the request
  is listed; the same peer announcing again is fine.
- What a request reveals, and to whom: the peer id, the name the joiner chose, a device kind,
  the invite id and the code, to the admin over `NEED_ADMIN` and loopback, never to other
  members, never in the log, never gossiped. The invite itself is not stored or listed
  (`p2p.proto:42`) and not echoed; the joiner's IP address is not in the request (the admin sees
  it in `ListPeers` while the connection is open). The joiner learns the admin's peer id and
  the code, nothing about the network's members.

#### Performance

Hot path: none of the existing hot paths changes (`Policy.Allowed` on dial and `peerconn`
reads keeps its cost; the pairing state is one extra branch behind the gater's existing
refusal, so a refused stranger pays nothing more when no invite is live). The new path is
cold: a person pairs once. What is measured: the latency of `WatchJoinRequests` from announce
to the admin's screen. It is event driven, not polled: the stream handler hands the request to
a channel the watchers read, so the latency is the announce's network time plus one Ed25519
verify and the push; there is no one second compare loop as `WatchPeers` has
(`service.go:317-344`). Measured as `BenchmarkJoinAnnounce` (in-process admin and joiner, from
`Write` of the first message to `Send` on a watcher, reporting ns/op, B/op, allocs/op; target
under 1 ms and under 20 allocs on loopback) in `src/p2p`, with the real round trips added on a
device in step 7 (target: under 2 round trips plus 50 ms from the dial to the code on both
screens). Copies on the path: the invite bytes are verified in place from the message buffer and
the entry keeps the parsed fields, not the invite; the peer id is the one the connection holds;
the list sent to a watcher is built once per change and shared by every watcher (a `proto`
message sent to each stream, not rebuilt per watcher). `Reload` starts a node once per join and
swaps a pointer; it adds one atomic load to each read path and no lock.

#### Steps for this section, one PR each

A. `Reload` and the response fields (`restart_required` on `Network`, saved networks in
`ListNetworks`): no pairing, no gater change; proof is a test that a `JoinNetwork` makes a
running network with no restart and the benches of section 6 unchanged. B. `RevokeInvite`,
`LeaveNetwork`, `DismissJoinRequest`'s store, the docs fix for the invite ttl, typed reasons. C. The `join` protocol, the gater's
pairing state, `ListJoinRequests`, `WatchJoinRequests`, the compare code, `AnnounceJoin`;
security review before merge, the benches above attached.

#### New open questions (numbered on in the list at the top)

9. May the gater admit a non-member secured connection for the `join` protocol while a live
   invite exists? Recommendation: yes, with the limits above; it is the only way a phone can
   announce, and the alternative (the admin dials the joiner) fails for a phone behind
   carrier NAT.
10. Reload in the running gateway (one function) or start in the call? Recommendation: Reload;
    one place starts a network, SIGHUP gets it too.
11. Is a 10 minute default ttl right for a network with a pre-shared key, whose join needs the
    grant round trip (`p2p.proto:96-101`)? Recommendation: yes, the grant has its own ttl
    (24 hours), the invite only has to reach the announce.
12. Does the invite name the admin as the first bootstrap address so the announce reaches the
    node with the CA key? Recommendation: yes; `CreateInvite` defaults `bootstrap` to this
    node's own dialable address (relay address when it is behind a router) when the network
    has no other, and refuses an invite whose bootstrap names no CA holder.
13. Does `LeaveNetwork` delete the node's key and log, or keep them for a re-join?
    Recommendation: delete, with `confirm_peer_id`; a re-join is a new invite and a new peer
    id, which is what an admin who revoked the old one expects.
14. Is the six digit code enough, or eight? Recommendation: six; it defends a human-visible
    mismatch among at most 3 requests, not a guess in private, and six is what a person
    compares at a glance.
15 to 18, 24. Invite lifetime, pairing through a relay, dismissing requests, revocation on a
    delegated node, a leaked invite keeping the door busy: stated in full in the list at the top
    of this document.

## Performance and how we measure it

No number below is a result. Each is a cost named from the source (go-libp2p v0.52.0, read
2026-12-12) with the measurement that will put a figure on it.

### Per option

| Choice | Expected cost | How it is measured |
| --- | --- | --- |
| Relayed instead of direct | One more hop: the RTT is phone-to-relay plus relay-to-node, so at least the sum of two paths and often more than the direct path; the relay's upload is the throughput cap for the pair; each circuit has a byte and time budget (section 3). | Same stream, same payload, direct versus circuit, from the same phone: p50 and p99 RTT of a 1-byte ping stream, and time to move 1, 16 and 64 MiB. Relay side: the bytes and cut counters of step 1. |
| Hole-punched direct (DCUtR) | After the punch, the direct path's RTT; before it, the relayed path. The punch itself costs a few relayed round trips (a Connect/Sync exchange over the circuit) and may fail, which leaves the circuit. | Time from circuit up to direct up, success rate per carrier and per transport (T3, T5), and the RTT before and after. |
| TCP versus QUIC (options A and B) | TCP + TLS 1.3 or Noise: one round trip for TCP, then the security handshake and the muxer negotiation before the first stream; with a key, the key exchange first. QUIC: security is in the transport handshake, one round trip, and streams start at once. On a lossy link one lost TCP segment stalls every yamux stream on that connection (head-of-line blocking); QUIC stalls only the stream that lost data. A QUIC connection survives a network change; a TCP connection must be redialled. | Time to first answer from cold, and after a Wi-Fi to mobile-data change, over TCP forced and QUIC forced. Loss: run the same transfer with 0, 1, 3 and 5 percent induced packet loss (a link conditioner on the test Mac and the phone's network-link tool) and compare the p99 of a small request that runs beside a bulk stream. |
| The proposed limits (64 MiB, 10 minutes, 4 circuits per peer) | A member session is bounded by 64 MiB each way per circuit and 10 minutes. The relay copies through a 2048-byte buffer by default (`relay/resources.go`, `BufferSize`), so a large buffer is a setting to test, not a free gain. A circuit that moves 64 MiB in under 10 minutes needs about 0.9 Mbit/s each way; below that the time cut fires first. | T6: the largest answers a phone session reads, over a relay with the limits on and with `BufferSize` at 2048, 16 KiB and 64 KiB: throughput, CPU on the relay, and how often each cut fires. The limits are changed only to what this shows. |

### Where bytes are copied

- Relay forwarding: the relay reads from one stream into a pooled buffer and writes it to the
  other (`relay/relay.go:510-515` and `:536-539`, `copyWithBuffer` at `:560`, buffers from
  `go-buffer-pool`). That is one read and one write per chunk plus the kernel's own copies on both
  sockets; there is no splice and no zero copy, and the bytes cross the relay twice (in and out).
  Both directions run in their own goroutine. A direct path has no relay copy and no relay
  upload cap.
- Security: the relayed circuit is encrypted end to end (the circuit connection is upgraded with
  the same security, `p2p/protocol/circuitv2/client/transport.go:77`), so a byte is encrypted and
  decrypted once at each end and only forwarded, never re-encrypted, by the relay. Each framed
  record is a copy into and out of the cipher's buffer on every path, direct or not.
- Stream framing: yamux over TCP copies into its frame buffer, QUIC streams are framed by
  quic-go in the transport; neither is zero copy in Go. What we own is thin: the only protocol
  in `src/p2p` is the log exchange on `members` (`node.go:256`, `:359`, `:389`), which goes
  through `peerconn.Wrap` (`node.go:420`), a wrapper that asks the policy on each read and write,
  so each read and write pays one more function call and a policy lookup, not a data copy.
- The gateway's stream handling: no gateway rpc travels over a libp2p stream today (searched
  `src/` outside `src/p2p`, 2026-12-12), so how a gateway stream copies is unknown until step 1
  writes it. The rule for step 1: a stream's body is handed to the existing reader and writer
  of the rpc, with no whole-body buffer, so a bulk answer is bounded by the pipe and not by
  memory. A direct path saves the relay's two socket copies and the second network traversal,
  and nothing else; the copies at the two ends are the same.

### Existing benches and the plan per step

- `src/p2p` has benches only for the membership log (`logv2_bench_test.go`: `BenchmarkParseVerifyV2`,
  `BenchmarkAuthorizeV2`, `BenchmarkAppendV2_100k`, `BenchmarkEncodeV2_100k`, `BenchmarkLoadV2_10k`,
  `BenchmarkLoadV1_10k`, and others) and none for streams, relays or transports (searched
  2026-12-12). `BenchmarkAuthorizeV2` is the one that bears on the gater, since `Allowed` runs on
  every dial and every `peerconn` read; reuse it and add to the same file, one style.
- Step 1 runs the existing `BenchmarkAuthorizeV2` and the log benches against main (it changes
  no gater or log code; the numbers must not move) and adds `BenchmarkReachViaRelay` (dial to
  first answer through a circuit) and `BenchmarkStreamCopy` (allocs per MiB through a stream,
  direct and relayed) because no existing bench covers streams, plus the relay settings'
  throughput run `BenchmarkRelayCircuit` (in-process relay, a member, a payload of 1, 16 and 64
  MiB, buffer sizes 2048, 16 KiB, 64 KiB; reports MB/s and allocs).
- Step 2 moves code and has no performance claim; the existing cli invite tests must stay green
  unchanged.
- Step 3 checks that the ACL adds under one microsecond per `AllowConnect` (it calls
  `Policy.Allowed`).
- Step 4 adds `BenchmarkHandshake` for TCP+TLS, TCP+Noise and QUIC between two in-process
  hosts (time to the first stream) and the stranger-handshake cost test of its security read.
- Step 5 has no performance claim.
- Step 6 (pairing) carries `BenchmarkJoinAnnounce` (above).
- Step 7 runs T1 to T6 on a device, adds the RTT and loss runs above, and writes the table with
  device, iOS version, carrier and date. In-process benches run on the server host the owner's
  rule names for heavy runs (`mise go`), with `-count` high enough to compare against main; a
  change that makes the existing p2p benches slower is a finding.
- A PR that touches the dial, gater or stream path attaches the bench result against main in its
  Proof section, as the owner's "stability and speed first" rule asks.

## Security read 2026-12-12

An independent read of the whole RFC as it stood after the invite-lifetime text, checked
against the code named in each row (origin/main, head deb08d27 for section 7; go-libp2p
v0.52.0). Verdict: HOLD for step C (pairing) until S1, S2 and S3 are built as written; PASS for
the relay, QUIC and firewall steps (1 to 5) with S6, S9 and S10 applied (the step numbers
were renumbered on 2026-12-12; S6 now lands in step 3). Each finding was fixed in the
text above where text can fix it; what is left is a question.

| # | Finding | Where checked | Resolution |
| --- | --- | --- | --- |
| S1 | Pairing through a relay cannot work as drafted: the phone is not a member, so the relay's gater refuses its connection at `InterceptSecured` and the relay ACL refuses `AllowConnect` for a non-member `src`; section 7's "relay address as bootstrap" and question 9's "carrier NAT" reason contradicted section 1. | `gater.go:109-128,170`; section 1 ACL | Section 7 now says v1 pairs only against a directly dialable admin; open question 16 asks the owner; question 9 cut back. |
| S2 | The pairing state said "every other handler resets the stream", but membership is enforced only at the gater: DHT, relay hop, autonat, hole punch and `members` handlers serve any peer past it, and `peerconn.Wrap` covers only `members`. A non-member in pairing state could use the node's relay and DHT. | `node.go:150-210,256,420`; `basic_host.go:359` | One choke point: a resource-manager wrapper whose `SetProtocol` refuses everything but `join` and identify for a pairing peer, plus a test over every registered protocol. Text in section 7(1). |
| S3 | The admit does not check its invite: `admitMember` copies `invite_id` as text, so `RevokeInvite`, expiry and use limits are enforced only where the announce is accepted, not at the log. | `cli/p2p_invite.go:658-680`; `members.go:456-458` | Stated in "What exists"; `AdmitMember` on the CA node also checks the revoked set; per-device spend key for standing invites; question 18 for delegated nodes. |
| S4 | A cap of 3 distinct peer ids per invite, counted forever, lets a leaked link fill the slots with the attacker's keys and lock the real phone out; the 5 checks per second per node could be starved by an attacker with no valid invite. | section 7 limits | Cap counts pending requests; `DismissJoinRequest` frees a slot (question 17); the 5 per second bucket counts only failed checks and also 2 per IP; 2 pairing connections per IP and a 5 second first-message deadline. A valid-invite holder can still delay a pairing; recorded, answer is revoke. |
| S5 | The compare-code transcript did not bind the name, the device kind or the commit, so the name on the admin's screen was not covered by the code. Also attack (b), "swapped bootstrap", cannot happen without breaking the CA signature, and the invite names no CA holder among several bootstraps, so a non-admin bootstrap could be the node the phone announces to. | `cli/p2p_invite.go:48-72,406` | `T` now covers name, device kind and commit; screens show a peer id tail; the invite gains a signed `admin` peer id and the joiner dials only it (step C); attack list corrected. Commit-reveal re-derived: neither side can adapt its nonce to the other's, and the code is per session, so a forwarder's two sessions differ. Rejection sampling re-checked: 4 294 000 000 is 4294 x 10^6, the largest multiple of 10^6 below 2^32, so `x mod 10^6` is uniform. |
| S6 | The relay ACL needs the member's role, but the policy cannot answer it (the view returns name, live and named only; v2 names nobody), and a pinned bootstrap peer is `Allowed` without a log entry on a v1 network. | `gater.go:64-80,109-128` | Step 3 adds a role accessor to both views; a bootstrap peer with no entry gets no reservation. Text in section 1. |
| S7 | The "1 hour with a psk" default for invites is in the proto comment and the docs but not in code (24 hours always); section 7 repeated it. | `cli/p2p_invite.go:145-148`; `p2p.proto:352-353`; `docs/p2p.md:95` | Corrected in "What exists"; docs and proto comment fixed with the constant; the 10 minute default is dropped (question 15). |
| S8 | `Reload` with a copy-on-write node list: two Reloads at once (SIGHUP and a join), a node closed under an in-flight call, and a second authority-member network were not covered. | `cli/p2p.go:34,60-72` | One mutex, close after in-flight calls or 5 seconds, a second authority member refused (section 7(2)). |
| S9 | `LeaveNetwork` deletes key, log and psk: paths and force were under-specified. A forced leave of the only CA holder is unrecoverable, and an agent can call it over MCP. | section 7(4) | Paths from the saved settings by exact path after the node is closed, never from the request; `force` also needs the log's fingerprint; the MCP tool is destructive and needs the same confirm. |
| S10 | The firewall rules reused `allowed_cidrs`: narrowing it for ssh would cut off phones silently; leaving it open for P2P opens ssh. | `providers/hetzner/variables.tf:45-49`; `main.tf:28-36` | Separate `p2p_allowed_cidrs`, default open, README says the door is public by design; ansible rule for the one port without `ufw limit`. Section 4. |
| S11 | Checked and found sound: QUIC without a key leaves a stranger a handshake but no stream (`gater.go:169-176`); the relay relays only end-to-end secured circuits; the relayed stream needs `WithAllowLimitedConn`; the compare code is not a secret and the text says so; a request is never written to the log. | as cited | No change. |

Not changed and still an owner decision: questions 15 to 18. Not proven: nothing in this read ran
code; each row is a reading of the cited lines on the dates above.

## Fresh read 2026-12-12

A second read by a reader who wrote none of it, aimed at section 7, the v1 phone flow and
section 4b, against `src/p2p/gater.go`, `node.go`, `members.go`, `service.go` and go-libp2p
v0.52.0 (`basic_host.go:359` is the inbound `SetProtocol`). Verdict: PASS for the v1 phone flow and
for section 4b (with open question 25); HOLD for step C (pairing) until the fixes below are built
as written. Nothing ran; each row is a reading of the cited lines.

| # | Finding | Severity | Resolution |
| --- | --- | --- | --- |
| F1 | Rejection sampling read "up to the eighth byte": that is two 4-byte words, so the fallback is reached with probability about 5 x 10^-8, not 10^-28 | medium | Sampling runs over the 32 bytes of `T` (eight words), about 10^-29; text fixed in section 7(3) |
| F2 | "About 3 in a million whatever the lifetime" is wrong with dismiss-and-retry: each dismissed visible attempt is a fresh 10^-6 | medium | Now at most N x 10^-6 over N attempts; admin rule: revoke after a non-matching request |
| F3 | The peer id tail on both screens can be ground into a matching tail | low | Text says it is a hint, not a binding |
| F4 | `RevokeInvite` said its entries drop at the invite's expiry and answered `invite_unknown` for an unplaced id; a stateless node knows neither | medium | Entry lives to now plus 168 hours (or the token's expiry), file capped at 4096; `invite_unknown` only for a malformed id; `AdmitMember` checks the set only when given an id |
| F5 | `Reload` closing and starting the same network: two nodes on one listen address, settings read-modify-write races, dropped watch streams | medium | Close then start; one mutex also covers the settings save; watch streams end with `node_restarted`; fixed in 7(2) |
| F6 | `LeaveNetwork` path safety: symlinks, directories and order of delete versus settings write | medium | `Lstat` regular file only, path under the data directory, settings written first, then files |
| F7 | Pairing state: inbound only, one `join` stream per connection, 64 KiB read, not stated | medium | Added to 7(1) |
| F8 | Name shown to the admin: "printable" allows bidi overrides; names must not reach logs | low | NFC, no control or format characters, never logged |
| F9 | Cap error reasons disagreed (`join_rate_limited` for the per-invite cap vs `join_requests_full`) | low | Per-invite cap answers `join_requests_full` |
| F10 | A leaked invite plus fresh keys can refill 3 pending slots each 10 minutes; per-peer rate is no help since keys are free | medium | Accepted with revoke as the answer; open question 24 |
| F11 | S1: the first pairing of a phone on mobile data is impossible through the join stream; the document said so only in the body | high (clarity) | Plain statement at the top; v1 out-of-band flow confirmed to avoid S1 (the phone is a member before it dials) |
| F12 | v1 flow: `changed` dials members at once (`node.go:454`), so 75 s is an upper bound; the phone's genesis log does not name the admin, so it dials the admin only after the relay sync | low | Text states both; step 1 tests the order |
| F13 | Propagation intervals (30 s, 15 s, 30 s) and the cap arithmetic (16 GiB per 10 minutes, 96 GiB an hour, about 229 Mbit/s) recomputed and right | none | No change |
| F14 | Section 4b: a hostile member can fill a reserved peer's 4 circuit slots as source and cost up to the cap; relay metadata (who connects to whom) is visible; the relay shares process and unit with the gateway; QUIC address validation not checked | medium | Stated in 4b; open question 25 (cgroup limits); step 4 reads quic-go validation |
| F15 | Stranger before admit: `InterceptAccept` true, `InterceptSecured` refuses, so no stream, reservation or identify; with a live invite only `join` and identify survive the resource-manager `SetProtocol` check | none | Confirmed for today's code (`gater.go:169-176`); the pairing state remains unbuilt and its test covers every registered protocol |

## Step 5 prerequisite: strangers on the open UDP port (2026-12-12)

Question: before UDP 4100 is opened on the demo host, does a QUIC stranger load refuse a member?
Studied in study 0095 (PRD 0013, ADR 0008), measured on one Mac with the opt-in
`TestStrangerLoad` and `TestStrangerMembers` (`AHTO_STRANGER_SOAK=1`).

- go-libp2p v0.52.0 calls the resource manager's `OpenConnection` from quic-go's `ConnContext`,
  before the handshake, so the per-address cap (`max_conns_per_ip`) and go-libp2p's own connection
  rate limit apply to QUIC; `VerifySourceAddress` asks a source past half its cap for QUIC Retry (`conn_limiter.go:304-330`)
  (`config/config.go:395-420`, `rcmgr.go:350-390`). Both skip loopback. One source address of 1000
  strangers held 8 slots, not 128.
- The earlier "per-IP cap does nothing for QUIC" reading came from the soak's strangers, which
  always sent from 127.0.0.1; its LAN rows changed only the destination.
- What is real: strangers on enough source addresses to fill the pool (stood in for by loopback,
  which is not limited) hold all 128 slots, and then every member dial is refused (0 of 8 to 0 of 40).
  The peer ID is only known after the handshake, so no check before it can tell a member.
- Built: the member lane (`src/p2p/memberlane.go`), the one pre-handshake member preference
  go-libp2p offers: a live member's inbound source address is added to its resource manager's
  allowlist, which has its own pool. With it, members from a known address got 7 of 8 dials through
  while the general pool was full.
- Not built, and why: a new per-source limit (it exists), our own Retry (go-libp2p's rate-based one
  is on), a higher inbound ceiling (measured: 1024 slots filled by the same 1000-stranger rounds,
  RSS 174 MiB, members still refused).
- Residual risk, stated plainly: a public relay with the lane still cannot withstand (1) a flood
  from many sources against a first-time member, a phone on a new network, or a relay that has just
  restarted (the lane is empty until members connect again); (2) strangers on a carrier-NAT address
  that once hosted a member, who share that member's lane; (3) spoofed packets from known member
  addresses (QUIC Retry makes a source prove its address once it has used half its cap, but that
  was read, not exercised); (4) a rogue member that rotates IPv6 /64s to push other members'
  addresses out of a full table (least recently seen goes first; an active member refreshes its
  own); (5) any increase in capacity: the lane only reserves part of what exists. The relay's own
  bandwidth and circuit limits are unchanged. Not measured on a remote host.
- Follow-up for the restart window: seed the lane from the saved member-addresses file at start.
- The lane is a setting (`limits.member_lane_sources`, default 1024, -1 off) and its pool is sized
  by us (`limits.max_peers` inbound connections, 128 handshakes), not by go-libp2p's defaults.

## Decision

Pending the owner's answers at the top. Nothing is built.

## Status log

- 2026-12-12: security read of the lane applied: least-recently-seen eviction, revoke removes an address, own pool sizes, a setting, residual risk listed.
- 2026-12-12: "Step 5 prerequisite" added: QUIC strangers are limited per source by go-libp2p; the
  member lane keeps members connecting from known addresses when the pool is full (study 0095).
- 2026-12-12: proposed. Facts checked against origin/main and go-libp2p v0.52.0 (tag of
  2026-11-14) on 2026-12-12.
- 2026-12-12: "Invite lifetime" added to section 7 (open question 15) and an independent
  "Security read 2026-12-12" (verdict HOLD for step C until S1 to S3 are built as written);
  the 10 minute invite default is dropped; questions 16 to 18 added.
- 2026-12-12: section 7 added, pairing a phone: join requests, Reload without restart, the compare
  code, RevokeInvite, LeaveNetwork. Facts read on origin/main head deb08d27.
- 2026-12-12: added "The v1 phone flow" (admission out of band, before the phone dials), "The
  eight gaps for the first phone test" with code citations, sections 1a, 2a and 4a, and
  reordered the steps so step 1 is the first same-relay run (relay client hook, unconditional
  relay hop, limits and limited-connection streams); the importable invite package is step 2;
  questions 19 to 22 added. go-libp2p v0.52.0 defaults re-read in the module cache.
- 2026-12-12: step 5 gets the owner's decision for the demo's first run (relay by hand, default caps,
  members only; study 82); questions 23 and 4b no longer wait for step 3, which is built.
- 2026-12-12: section 4b added, a permanent relay on the demo network (cost, abuse surface, deploy
  checks, monitors, performance); open question 23.
- 2026-12-12: step 1 built (relay client hook, `relay_service: always`, member-session relay limits
  with a members-only ACL and limited-connection streams, all off by default; keys
  `p2p.nat.relay_client`, `p2p.nat.relay_service`, `p2p.nat.relay_limits.*`). Findings: a client-mode
  node has no circuit transport unless `libp2p.EnableRelay()` is added (`NoListenAddrs` turns it
  off); a node reached only through a relay is kept out of the DHT routing table, because the
  DHT's streams otherwise wait on a direct connection (go-libp2p swarm `waitForDirectConn`). Step 3's
  ACL is included here; the gateway streams do not exist yet, so only the membership sync sets
  `WithAllowLimitedConn`. Proof is in the PR.
- 2026-12-12: security read of step 1 followed up. Fixed: the ACL is now also applied to a held
  reservation at each enforce (a member changed to `client` loses it and its circuits);
  relay candidates follow the v2 log over v1 and skip disabled peers; `relay_service: always`
  needs `member_session`. Open, not fixed (L1): go-libp2p caps circuits per peer at 4 as source
  and as destination, so a live member can hold 4 circuits to one victim for the circuit
  duration (10 minutes) and starve other members' access to it through this relay. Candidate
  fixes: a per-destination cap in the ACL, a shorter duration, a second relay.
- 2026-12-12: question 4 for the gateway and phone streams over a relay is answered by the design in
  RFC 0052 (the phone link protocol is allowed on limited connections between members).
- 2026-12-12: step 2 built. The package is `src/p2p/invite`: `Invite`, `Invite.Signed`, `Invite.Encode`,
  `Open` (decode, version, CA signature, expiry, fingerprint; returns the one-entry log),
  `WriteGenesis`, `NodeKey`, and the constants `Version`, `Domain`, `TTL`, `MaxTTL`. It moved out
  of `cli/p2p_invite.go` (`nodeInvite`, `signed`, `inviteDomain`, `openInvite`, the TTL constants
  and the genesis and key part of `joinNetwork`); the CLI and the P2PService call it and keep the
  settings and CA-key parts. Same format, same domain, same error text. A golden invite made by
  the pre-move code opens here and re-encodes to the same bytes. Its imports are the standard
  library, `src/p2p` and the libp2p peer and crypto types `src/p2p` already uses; no `cli`, no
  DuckDB, `CGO_ENABLED=0` builds it. The phone side drops its copy and imports this package.
- 2026-12-12: step 1 follow-up, `p2p.nat.reachability: auto|private|public` (default auto, unchanged).
  Gap: AutoRelay reserves only after AutoNAT reports Private (`relayClientOption`, go-libp2p
  AutoRelay), and a Mac whose only peer is the relay may stay at Unknown, so the phone has nothing
  to dial. `private` passes `libp2p.ForceReachabilityPrivate`, `public` passes
  `ForceReachabilityPublic`, at node start only. `relay_service: always` is left on its own start
  path: it starts the hop with no reachability check, so the setting does not change it (with
  `relay_service: true`, `public` makes libp2p start the hop at once). Cost of a wrong value:
  `public` behind NAT, no reservation and unreachable; `private` on a reachable node, relayed
  where direct works (the detour and relay load of section 3; only loopback numbers exist, from step 1:
  RTT p50 direct 24-90 us versus relayed 50-290 us; none on a real network yet). `public` with
  `relay_service: true` and no `member_session` is refused at validation, like `always`.
- 2026-12-12: the phone's node key can stay in memory. `p2p.NewWithKey(s, n, key crypto.PrivKey, extra...)`
  starts a node from an Ed25519 key the caller holds; it does not read, make, check or write the key
  file, and refuses another key type with "p2p: the node key is not ed25519". `New` loads the file as
  before and calls it. Start-up only, no hot path. Other readers of the key file, not changed:
  `invite.NodeKey` (src/p2p/invite/invite.go:134, makes the file on join), `cli/p2p_invite.go` 130, 307,
  329, 496, `cli/p2p_members.go` 298, 583, 818, `cli/p2p_grant.go` 393 (+ the `.x25519` grant key
  beside it, 217), `cli/p2p_guardian.go` 355, `cli/ui.go` 259, `cli/settings.go` 800, `cli/p2p.go` 221
  and `cli/mcpheaders.go` 276. The CA key readers (`cli/identity.go` 131, `cli/p2p_members.go` 385, 497)
  are separate and the phone has no CA key.
- 2026-12-12: step 6a built (section 7, "No restart", the part before `Reload`). `Network` and
  `ListNetworks` carry the existing `restart_required` field. `ListNetworks` re-reads the saved
  settings and also lists a network they hold that no node runs, with `restart_required` true, its
  peer id read from the key file by `LoadKey` and counts of 0; a running network answers false.
  Settings that do not load add nothing. No `Reload` (step 6b).
- 2026-12-12: step 6b built (section 7, "No restart", `Reload`). `cli/p2p.go` has one `apply` that
  `serveP2P` runs at startup, SIGHUP runs, and `CreateNetwork`, `JoinNetwork` and `FinishJoin` run
  after they save (`p2p.Server.Reconfigure`: read, change, write and Reload under one mutex); each
  answers `restart_required` from whether the network runs afterwards. The server's node list is an
  `atomic.Pointer` to an immutable slice (`Nodes`, `Swap`): `s.node(...)` is an atomic load of the
  list plus a hold on the node (below), 0 B/op and 0 allocs/op, no lock. A network whose psk file changed is taken out of the list, drained
  and closed, then started again; a network with a psk file not written yet waits; a network that
  is gone from the settings is closed; a new network that would run the authority member is refused
  (the gateway's identity is built once, at startup). Streams on a retired node end with
  UNAVAILABLE `node_restarted` (`Drain`, at most 5 s). A failed Reload answers FAILED_PRECONDITION
  `reload_failed` with the settings saved and the old nodes running. 2026-12-12 (later): in-flight unary calls are now waited for. `s.node` adds to one of 256
  cache-line stripes of the node's counter (`inflight`, random stripe, same stripe on leave),
  re-reads the list to prove no `Swap` ran in between, and returns a `held` node the handler
  defers `leave()` on; `Drain` closes the stream signal and then waits, up to 5 s, for the stripe
  sum to reach zero (one wait for streams and calls), so a node closes only after its in-flight
  calls return or after 5 s. `BenchmarkServerNode` goes from 4.6 to 9.3 ns single-thread and from
  about 0.7 to about 7 ns per op over 14 cores, 0 B/op, 0 allocs/op.
- 2026-12-12: step 6c built (section 7, "(4) Revoke, leave, ttl, typed errors": `RevokeInvite` and
  `LeaveNetwork`, REST and MCP as the names table says; the MCP tools are destructive). Local admin
  state and a local delete: no wire, log or gate change, so no TLA+ change (`InviteJoin.tla` models
  the signed invite and the log, not the admin's revoked set).
  `RevokeInvite` (`src/p2p/revoke.go`): per network an in-memory set (an atomic pointer to an
  immutable map, replaced whole by a revoke) and `<id>.revoked` beside the log, lines `<id>
  <expiry unix>`, written by atomic rename before the call answers. Entries live until the
  request's `expires` or 168 hours from now, whichever is sooner (the spec's "the token" is the
  `expires` field of the request, taken on the caller's word, never longer than 168 hours), and are
  dropped at the next revoke or read. Cap 4096 live ids per network, then RESOURCE_EXHAUSTED
  `revoked_invites_full`; a malformed id is INVALID_ARGUMENT `invite_unknown` (the spec's NOT_FOUND
  is for the join handler's later use); an unknown well-formed id answers OK. `AdmitMember` checks
  the set only when it has an `invite_id` and refuses with FAILED_PRECONDITION `invite_revoked`.
  The lookup is 0 allocs. `pending_dropped` is 0 until the join protocol exists. `KindRevokeInvite`
  is not appended: it names a token hash and a v2 log, which a v1 invite id is not; follow-up.
  `LeaveNetwork` (`src/p2p/leave.go`): refusals first and nothing changed by them: paths from the
  saved settings only (key, log, psk, and the `.revoked` file; the CA key only with `force`), each
  opened through `os.Root` on the data directory (a `..`, an absolute path outside, or a link on
  the way is refused) and `Lstat` must say a regular file (FAILED_PRECONDITION `path_refused`);
  `confirm_peer_id` must equal the peer id of the key file (INVALID_ARGUMENT `confirm_mismatch`);
  a CA key file needs `force` and `confirm_ca_fingerprint` equal to the log's fingerprint
  (FAILED_PRECONDITION `last_ca_holder`). Then under the reload mutex: `Ops.Forget` writes the
  settings without the network (the saved file's atomic rename; the last network also sets
  `p2p.enabled` false), `Reload` stops the node, and only when no node runs the network are the
  files removed. Deviation from the spec's order: the settings are written before the node is
  closed, because `Reload` closes a node by seeing it gone from the settings; the files are still
  deleted last, after the close. A failed reload keeps the files and answers `reload_failed`; the
  repeat call finds a network that is in no settings and removes the files by the default names
  (`<id>.key`, `.members`, `.revoked`, `.ca.key`); a custom `key_file` or `psk_file` of a network
  already out of the settings cannot be found again (follow-up: record the paths). A network set
  in a config file rather than the saved file is refused by the settings writer, as `CreateNetwork`
  is.
- 2026-12-12: step 6d built (section 7, "(1) Join requests" and "(3) The compare code"): see the dated line under the compare code; proof in the pull request.
2026-12-12 (merge of #1544 and #1543): the duplicate is folded. `connRate` and the join table were the same generic cell rate algorithm; `cellLimit` (`src/p2p/connrate.go`) is now the one type, built with an interval, a burst and a slot count (4096 for connections, 1024 for each join table), and `ipKey` the one key helper (IPv4 per address, IPv6 per /64, copied once into a caller's `[16]byte` so nothing reaches the heap). Wire names and reasons are unchanged; `BenchmarkGaterAccept` and `BenchmarkJoinLimits` stay at 0 allocs.


Shared files (review change, 2026-12-12): two networks may name one `psk_file` or `key_file`
(a gateway set up so before this change must still start), so `Validate` does not refuse it;
`Settings.SharedFiles` names each one and the gateway logs one warning at start. `LeaveNetwork`
keeps a file another saved network also names: it is left out of the delete plan, the other
files are deleted, and one log line per kept file says the kind, the name and the network that
names it (the response has no field for it; adding one would change the proto). `path_refused`
stays for a path outside the data directory, a link and a non-regular file.

2026-12-12 (security read of the join requests): `InterceptUpgraded` refuses an inbound stranger when no invite is live (a stranger let in by `InterceptSecured` just before the invite ended no longer stays connected, unregistered). `AdmitMember` reads the pending request of the peer itself: its invite id is the one checked against the revoked set, its signing key must be echoed whenever it has one, an expired request is not found, no running node with a key given is an error, and a successful admit deletes the request. A refused `add` changes nothing; the joiner's error shows an admin's reason capped at 64 printable ASCII bytes; the invite is checked again for expiry and revocation just before the request is listed. Left to #1562: a stranger holding a pairing slot for 5 s, and an invite holder filling its 3 slots.
2026-12-12 (#1562, study 0076): a full pairing table gives the slot of its oldest idle connection (no join stream, held 1 s) to a newcomer, so strangers cannot keep the phone out; one invite lists one request per source IP and a request never replaces another peer's (a newcomer from a source that holds a slot is refused with `join_requests_full`; the same peer re-sending replaces its own), so a holder with made-up peer ids fills one of the 3 slots and cannot delete a device's request; a relayed connection has no source (it used the relay's IP bucket). Left: three hosts holding a live invite still fill its slots (revoke).

2026-12-12 (second connection of a joining peer): `pairing.register` keeps a pairing connection that carries a join in flight and refuses the same peer's newcomer (the gater closes only that one); an idle pairing connection is still replaced by the newcomer. Fixes #1572; study 0078. The TLA+ spec models requests, not connections, and is unchanged.
- 2026-12-13 (a revoked peer learns why, issue 1596, study 0098): the cut of a revoked peer is no longer silent. `cutIfDenied` opens one stream on the connection the peer already has, protocol `/ahto/<network>/revoked/1.0.0`, sends the CA-signed `revoke` entry (JSON, one entry, at most 4 KiB), waits at most 2 s (`RevokedNoticeTimeout`) for the peer to close, then closes the peer. The node never dials for it and reads nothing from the peer but its close; a peer without the handler is closed at once. A node or phone that calls `Node.OnRevoked` checks the entry with `Log.VerifyRevoked`: action revoke, this network, this peer, signed by the CA or an admin the log holds, and not older than the node's own latest admission; nothing is appended, so a behind log is enough. Not chosen: letting the revoked peer sync once (it opens the members protocol and every later entry on a connection the gater refuses) and a bare reason on the phone stream (nothing to verify). Opens nothing else: during the window the members, phone and other streams are refused as before and a reconnect is refused after; works over a circuit (`limitedProtocols` has `revoked`) and the relay ACL and reservation cut are unchanged. No TLA+ spec changes: the log, its entries and its rules are as they were; the notice carries an entry and changes no state. Follow-ups: a phone offline at the cut (a bounded notice-only connection), the v2 log's revokes, a delegated admin's revoke when the phone lacks the delegation.
- 2026-12-13 (a revoked peer learns why, review fixes): the notice is a hint, never a verdict. An old CA-signed revoke still verifies on a phone that was admitted again but has not synced the re-admit yet (`VerifyRevoked` only knows the phone's own log). A receiver therefore re-syncs the membership log before it logs out or wipes anything, and never deletes or replaces a key on the notice alone. In the window the authority group's handlers (lease, co-sign, raft accept) also refuse the peer: `Layer.Gate` takes the node's `Allowed` as a second condition of `voter`, wired in `authorityMember`.
- 2026-12-13 (a joining computer sends its own join request, issue 1626, study 0105): `P2PService.AnnounceJoin{network, invite, name, device_kind}` returns `{compare_code, admin_peer_id}` and calls `Node.announce` (what `Node.Announce` is), the one join path the phone library uses, so the admin lists the request with the same code through `ListJoinRequests` and `WatchJoinRequests`. The joiner dials the bootstrap addresses the invite names (`InviteInfo.Bootstrap`, new). `DeviceKind` gets `DEVICE_KIND_COMPUTER = 5` (the enum had phone, tablet, laptop and server only) and `DeviceKinds` the same name. The joiner's refusals are typed through `protocol.ReasonStatus`: `invite_unknown`, `invite_expired`, `invite_revoked`, `join_name_refused`, `join_rate_limited`, `join_requests_full` (the admin's reasons, mapped to a code), and three new ones: `already_member` (the joiner's log names it live), `network_not_running` (restart case below) and `admin_unreachable`. The grant is `network.admin`, the need `JoinNetwork` has. Restart: `JoinNetwork` reloads the gateway in process (section 2), so the network runs and AnnounceJoin works at once; when that reload failed `JoinNetwork` answered `restart_required` and the network is only saved, so AnnounceJoin answers `network_not_running` with metadata `restart_required` (the saved settings are read through `Ops.Saved`) and works after the restart. Status: `GetJoinStatus{network}` on the same service, chosen over a field on `ListNetworks` because the joiner may ask the admin, which a list read must not do, and over a watch because a person polls at the speed of the admin's own limit; one `Node.JoinStatus` keeps the last announce and answers it. It returns admitted when the joiner's own log names it live (no wire), else, at most once per `JoinPeerInterval` (the admin's per-peer limit), it opens a pairing connection and a join stream whose kind byte is 255 (`joinQueryKind`): the admin answers pending (it lists the request), declined (its log names the peer revoked, `ahto p2p revoke <peer id>`) or expired (neither). An admitted peer is no pairing peer, so the admin never answers admitted; the log reaching the joiner does. A decline reaches the joiner only while an invite is live on the admin (the pairing gate), after that the joiner reports expired at the request's end (the invite's expiry or `JoinRequestLife`, whichever is first). Declined is the log's own revoke: there is no separate decline call; the admin clients' Decline button would sign that entry (follow-up). Spec: `InviteJoin.tla` notes the query reads only and adds no action.

## Client API gaps found by a desktop client (2026-12-13, issue #1583, study 0099)

A desktop client run against a scratch build on loopback (2026-12-12) found five gaps in the calls this RFC owns (`CreateNetwork`, `JoinNetwork`, `GetSelf`, `ListNetworks`, `/readyz`). Decided and built:

- **Founder or waiting.** `GetSelfResponse` gains `is_member = 11` and `holds_ca_key = 12`; `Network` gains `is_member = 12` and `holds_ca_key = 13` (nothing renumbered). `is_member` is true when the node's own peer id is a live member in its log (`Log.liveMember`: admitted, not revoked, not expired); a founder no entry names is false. `holds_ca_key` is `Node.admin` (`holdsCA`: the CA key file exists); for a network no node runs it is read from the same file. Reused: `Status`, `holdsCA`; no new store.
- **A second network picks its own listen.** `Settings.Validate` now lets one network use `p2p.listen` (the second without a `listen` is the refusal, same text), so the first network need not be edited. `createNetwork` with no `listen` asks `Settings.FreeListen`, which takes a TCP port and the same UDP port the OS has free now and no saved network names. The port is chosen at save time, not held: it is a pick at a moment, and the node binds it at the restart.
- **A psk network joins TCP-only.** `joinNetwork` of a `needs_psk` invite with no `listen` writes TCP-only addresses: the TCP part of `p2p.listen` when no other network uses it, else a free TCP port (`pskListen`).
- **/readyz waits for the authority.** `identity.Service.NotReady` says "the authority has no genesis yet" while identity is on and the log has no first entry (the state that answers `ErrNoGenesis`); `protocol.Options.NotReady` (one hook, as the source heads use) returns the source reason first, then this one under the `identity` backend. Identity off is ready. A member that never gets a genesis stays 503 with the reason in `/readyz`, which is the truth about sign-in.
- **Left out: a client join request (Node.Announce).** `Node.Announce` has no caller outside tests because the joiner must run a node in the network (the dial needs the joiner's key, the saved network and its host), while `JoinNetwork` returns `restart_required`. Proposed shape: after the restart, `JoinNetworkRequest` gains `name` and `device_kind`, the running node calls `Announce` to the invite's bootstrap admin and `JoinNetworkResponse` (or a `GetJoinStatus`) returns the compare code; `ahto p2p join --announce` runs it. That choice (who dials, and when) is not made here.

The TLA+ specs (`atlas/specs/`) model join requests, grants and the authority, not these calls or the listen settings; none changes (RFC 0036). Proof is in the pull request.

- 2026-12-12: question 16 has a proposed answer (the invite is the pass on a relay, with threat notes); a proposal for the owner to decide. Docs only, nothing built.
- 2026-12-16 (an admitted phone is not dialed, issue 1620, study 0114): the gateway dialed an admitted phone every round and logged "member not reached ... set announce on it", though a phone announces no address and dials out. The log keeps no device kind, so `AdmitMember` gives an admit that answers a pending phone join request the existing `client` role (with `member` when none was named), and `dialMembers` skips a live client member with one debug line the first time. A phone admitted earlier keeps `member` until it is admitted again. Tests: `TestDialSkipsClientMember`, `TestWithClientRole`, `TestAdmitMemberGivesAPhoneTheClientRole`. No TLA+ spec changes: the log, its entries and its rules are as they were.
- 2026-12-16 (decline a join request, a re-announce after a restart, issue 1650, study 0105): `P2PService.DeclineJoinRequest{network, peer_id}` (admin grant) signs the revoke entry `ahto p2p revoke` signs, through the new `Ops.Revoke` (the one `signEntry` of the command line), drops the request, wakes the watchers and reloads the log, so the joiner's next `GetJoinStatus` reads declined (`answerJoinQuery` already read a revoked peer as declined). Typed refusals: `join_request_unknown` (NOT_FOUND), `already_member` (FAILED_PRECONDITION, the log admitted the peer), `not_admin` (FAILED_PRECONDITION, no CA key on this node). The per-peer announce limit lets a peer through when it has a waiting request under the same name and, once the invite is opened, the same invite id (`pairing.waiting`); the new exchange replaces the old request, so both sides show a fresh compare code (the old code cannot be repeated: it hashes the joiner's nonce, which a restart lost). Another name or invite, and every peer with no waiting request, still get `join_rate_limited`. Not built: keeping the joiner's record across a restart.

## Addendum 2026-12-17: a relay-only run for a host set up another way

The deploy role writes the whole `ahto.yaml` from its template, so `--tags ahto_config` on a host with hand-tuned
values (parse workers, query memory, dated comments) would replace them. Decision: `--tags ahto_relay` (tagged
`never` as well, so a normal run skips it) adds or updates one marked `p2p:` block at the end of the existing file with
`blockinfile`, after a backup; every other line stays byte for byte. The block comes from `ahto_p2p_section`, the same
value the template uses (one merge of `ahto_p2p_relay` and `ahto_p2p_network`). The result must parse as YAML and have
exactly one top-level `p2p:` (checked on the controller) before ahto restarts (the repo has no `ahto check` of a config file to call). ahto
restarts only when the file changed; if `/healthz` does not answer in 30 tries 2 s apart the backup is restored, ahto
restarted and the run fails. The ufw rule task carries the tag so 4100 opens in the same run. Proof:
`deploy/ansible/tests/relay-only.yml` (kept lines, added block, backup, no change on a second run, a second `p2p:` key
refused), run by `scripts/deploy-check.sh ansible`. Not proven on a host: the restart, the wait and the rollback with a real systemd.

## Relay addresses for the phone (2026-12-18, issue 1807)

Found: a phone that joined with an invite whose only bootstrap is a home LAN address knows the relay's peer id from the
membership log, but the log carries no addresses and the phone's peer store does not survive a restart. Relay candidates
(`Policy.relays`, "Relay client" above) need a dialable address in the peer store, so the phone had none and could not
reach the gateway on mobile data.

Decision: the gateway hands the paired phone the relay addresses it knows, in the messages the phone link already has.
No new RPC.

- **The field.** `repeated string relay_addrs` on `PhoneHello` (field 9) and on `StatusUpdate` (field 3), the two frames
  the gateway sends the phone (`PhoneFrame.hello`, `PhoneFrame.status`). Each entry is a multiaddr ending in
  `/p2p/<relay peer id>`. The hello carries the list at connect; a status frame carries it again, with the app's status
  value when one is held, to the connected phones whenever the list changes (checked on every enforce tick and log change;
  a same list sends nothing). Clearing the app's status keeps the relays; with neither, the phones get the empty status
  once. `PhoneStatus`, the app's own value, is not changed. The phone saves the list per network and passes it as the
  relays when its node starts.
- **Where the addresses come from.** One source, `Node.relayEntries` in `src/p2p/relay.go`, the same list the AutoRelay
  peer source reads: the live members the log gives the relay role (the v2 log first), else the pinned bootstrap peers
  of a network with no log; never this node, never a disabled peer. Its addresses are the peer store's (learned) and
  the bootstrap entry's (configured). A member that is not a relay, and a relay with no address, are never sent.
- **The filter** (`Node.RelayAddrs`, `outsideDialable` in `src/p2p/phonerelays.go`). A learned address must be one a phone
  away from home can dial: no loopback, link-local (`localOnly`, `src/p2p/addrs.go`), unspecified, private (RFC 1918,
  unique local), carrier-grade NAT (100.64.0.0/10), multicast, relay circuit, `localhost` or `.local` name. An address
  the operator configured (the bootstrap list) is kept as set, even a private one, because the operator chose it; only a
  circuit or an unspecified address is dropped from it. The list is sorted, without duplicates and at most 8.
- **Agents never handle them as text.** The addresses exist only in the hello and status frames of the phone stream. No MCP
  tool, REST field or event carries them (`PhoneStatus`, `ListPhones` and `WatchLinkResponse` are unchanged), and a log line
  says at most how many there are.
- **Cost.** The hello and the status are built once per connect or change, not per frame, so they are not a hot path. Build
  of the status frame (`BenchmarkPhoneStatusFrame`): main 268 ns, 184 B, 4 allocs; this change with no relay 276 ns, 216 B, 4 allocs
  (the hub keeps the status value to rebuild the frame); with 8 relay addresses 432 ns, 584 B, 4 allocs. The hello (`BenchmarkPhoneHello`)
  is 1050 ns, 2152 B, 19 allocs on main and 2168 B, 19 allocs with no relay.

Proof: `TestPhoneHubRelayAddrs` (hello, status on change, none with no relay), `TestOutsideDialable`,
`TestPhoneRelayAddrsFilter` (private, non-relay member, no address, configured, cap) and
`TestPhoneReachesGatewayThroughRelayFromHello` (a phone gets the field on the LAN path, drops the LAN path and its
addresses, and reaches the gateway through the relay address alone). Not proven: a real phone on mobile data, and the
phone-side saving of the list (the phone app is a separate repository).

## Relay reservation visible on the node (2026-12-21)

Diagram: art-ea0c47afa4910a11fec4

**Asked.** A phone off the home network could not tell whether the Mac held a relay reservation: the node's log said
nothing when a reservation was made, refused or ended, and `GetSelf` did not list its circuit addresses.

**Found** (go-libp2p v0.52.0, read 2026-12-21).
- autorelay's metrics tracer (`autorelay.WithMetricsTracer`) reports a request finishing (with the relay's error) and a
  reservation ending, but not which relay. The error is a `circuitv2.ReservationError` carrying the relay's status
  (`PERMISSION_DENIED` for the relay ACL, `RESERVATION_REFUSED` at the cap) and a reason. The client is not told which
  relay answered, and the reservation's expiry is not exposed, so neither is logged.
- autorelay protects the connection of each relay that holds a reservation (tag `autorelay`). That names the relay.
  It is not lifted when the connection closes, so the node lifts it itself when it sees the reservation gone.
- `EvtAutoRelayAddrsUpdated` and the host's own address list are no source: autorelay drops private and loopback relay
  addresses, and an `announce` setting replaces the host's list, circuit addresses included. Peers therefore do not learn
  a circuit address from a node that sets `announce`; the phone does not need one (it builds it, see above).
- autorelay starts on a reachability event only. AutoNAT with one or two peers (a node in a container behind NAT) never
  sends one, so with `nat.reachability: auto` a relay client never looked for a relay.

**Decided and built.**
- `relayClientOption` wraps autorelay's own tracer (`reservationTracer`, `src/p2p/relay.go`). Each finished request or
  ended reservation compares the relays that hold a reservation now (`heldRelays`) with the last set and writes one INF
  line per change: `p2p: relay reservation held` (relay), `lost` (relay, likeliest reason), and `refused` (status and
  reason, once per distinct answer until a reservation is held again). No line per refresh; event driven, nothing runs on
  a request path.
- With `nat.relay_client` on and `nat.reachability: auto`, the node sends one stateful `Unknown` reachability event at
  start (`startRelayFinder`), so autorelay looks for relays while AutoNAT has no answer; AutoNAT's own answer replaces it
  and `public` stops the finder. A relay-role member added to the log later is taken up by the next peer-source call, with
  no restart. Chosen over `ForceReachabilityPrivate`, which would keep a reachable node on relays for good.
  The reachability change line (`p2p: reachability`) already existed, once per change.
- `GetSelf` has `relay_client` and `relay_addresses` (each held relay's address with `/p2p-circuit`); each `bootstrap`
  entry has `addrs` (its configured addresses ending in `/p2p/<id>`). `ahto p2p status` prints the relay addresses or
  `no relay reservation`.
- `Node.RelayAddrs` (was `phoneRelayAddrs`) is exported: one source for the phone link and the mobile app.

**Proof.** `TestRelayReservationLoggedAndInGetSelf` (held line once, circuit address in `GetSelf`, then the relay's ACL
refuses the node: lost line, one `PERMISSION_DENIED` refused line, no address), `TestRelayClientReservesWhenRelayAppearsInLog`
(a relay role added to the log while the node runs, default reachability), `TestReachabilitySetting`, `TestRelayAddrsExported`,
and `TestP2PStatus` for the text. Not proven: a real node behind a home router and a phone on mobile data.

## Add or remove a bootstrap peer on one network (2026-12-22)

Diagram: art-11502c4998cfd171f5c1

**Asked.** An admin must be able to add or remove a bootstrap peer of one saved network without rewriting the whole
`p2p.networks` list. The bootstrap was set only when a network is made, joined or invited; `UpdateSettings` replaces the
whole list. A founder who adds a relay server needs its TCP and QUIC address in the network's list.

**Found** (read 2026-12-22).
- `cli/p2p_invite.go` has one edit of the saved file, `editNetworks` (read, change, trace the result, atomic write), used
  by `saveNetwork`, `forgetNetwork` and `pinNetworkFingerprint`. No second writer exists, so none was added.
- `Settings.Validate` already parses each bootstrap with `peer.AddrInfoFromString` (and `CheckTCPBootstrap` on a keyed
  network), so the saved-file trace refuses a list that would not load (`settings_invalid`).
- `Reload` restarts a node only when its psk file changed (`restartKey`); a changed bootstrap list is not applied live.
- The edit rewrites the file with `config.Edit`, so comments in the saved file are not kept (as for the existing saves).

**Decided and built.** `SetNetworkBootstrap` (admin, `POST /v1/p2p/networks/{network}/bootstrap`, MCP
`p2p_set_network_bootstrap`) and `ahto p2p bootstrap add|remove`, over `setBootstrap` in `cli/p2p_invite.go` and the pure
`p2p.ChangeBootstrap`. Each address must parse and end in `/p2p/<id>`; this node's own id in the network is refused;
a duplicate add is a no-op; removing an absent address is `bootstrap_not_found`; an unknown network is NOT_FOUND. The
answer is the list after the change and `restart_required: true`. No hot path: an admin call.

**The by-hand hint names the edit (added 2026-12-22, review note on #1960).** When a config file sets `p2p.networks`, ahto
does not touch the list and tells the person what to write. `editNetworks` always said "add the network there by hand",
also for a removed bootstrap peer, for leaving a network and for a pinned fingerprint. Each caller now names its own
edit ("remove these from the network's bootstrap") and shows the matching lines; making and joining a network keep
their text. `TestEditNetworksSaysWhatToDoByHand` covers all four callers.

**Not proven live.** A restart of a real gateway dialing the new address.

## Admit finds the waiting join request by the decoded peer id (2026-12-22)

Diagram: art-2fc3c3e7d1b1dcbee4ae (artifacts/diagrams/admit-request-lookup.json)

**Asked.** `AdmitMember` and `DeclineJoinRequest` must treat the two text forms of one peer id (base58 and CIDv1) the
same way, and the enforce step must have one rule for a peer that is in a pairing slot.

**Found** (read 2026-12-22). `peer.Decode` reads both forms and the membership log keeps the decoded id, while the
lookup of the waiting join request took the text of the call. The pairing slot holds one connection of a peer; the
enforce step looked at the peer, not at its connections.

**Decided and built.**
- `AdmitMember` decodes the peer id first (a bad one is INVALID_ARGUMENT); `pending` and `drop` in `src/p2p/pairing.go`
  take the decoded id, so admit, decline and the App Attest note read one key.
- An admit that names an invite, for a peer whose request waits under another invite, is refused
  (FAILED_PRECONDITION `join_request_unknown`). An admit of a peer with no request works as before.
- When the log changes, the enforce step keeps the pairing slot's own connection and closes the peer's other
  connections if the peer is not allowed. It logs "p2p: disconnected outside its pairing slot, no longer allowed".

**Proof.** `src/p2p/admit_form_test.go` and `src/p2p/enforce_slot_test.go` run both forms through admit and decline, an
admit under another invite, a peer with two requests, and a peer with a slot connection next to a second one.

**Not proven live.** A phone that pairs with a real gateway on this build.

## Remove a member over the API (2026-12-22)

Diagram: art-679c535c469d09b8958e (artifacts/diagrams/remove-a-member-over-the-api.json)

**Asked.** An app that manages a network must be able to remove a device from it. Only the command `ahto p2p revoke`
could, on the machine that holds the CA key, and the running gateway did not notice until something told it to.

**Found** (read 2026-12-22).
- `ahto p2p revoke` signs the entry into the log file. The running node applies it on SIGHUP, on a restart, or when it
  next saves its log; until then the removed peer stays connected.
- `DeclineJoinRequest` already does the whole job for a peer that is not admitted: it signs with `Ops.Revoke` (the code
  the command runs) and calls `Node.ReloadLog`, which closes the connections of revoked peers and starts a log sync with
  the connected members. It refuses an admitted peer (`already_member`).
- When a network also has an identity log, that log decides first for every peer it names, so a revoke entry in the
  membership log would not remove such a peer.

**Decided and built.** `RevokeMember` (admin, destructive, `POST /v1/p2p/networks/{network}/members/{peer_id}:revoke`,
MCP `p2p_revoke_member`) in `src/p2p/joinservice.go`. The checks both calls need (`revokeTarget`) and the sign and reload
steps (`revokePeer`) are now shared with `DeclineJoinRequest`; there is no second signer. Refusals carry a reason:
`member_unknown`, `own_node`, `identity_member` and `not_admin`, and none of them signs an entry. A peer the identity log
admits is refused rather than given an entry that changes nothing. The member stays listed as revoked and can be admitted
again. The command `ahto p2p revoke` works as before. No hot path: an admin call.

**Proof.** `src/p2p/revokemember_test.go`: a connected member is cut with no signal or restart, another connected member
stays and its log holds the entry, the removed one cannot come back, and an admit lets it in again. A second test covers
each refusal and that the log did not grow.

**Limit.** A removed peer that still holds a pairing slot gets no signed notice on its other connections: they close, and it
learns of the removal from the join status. The slot itself can live up to 30 s.

**Not proven live.** A removal on a real network with members on other machines. A member that is offline at that moment
learns of the entry when it next connects.

## A warning when no other host can dial a node or an invite (2026-12-22)

Diagram: art-dc01339dc02b40832afa (artifacts/diagrams/invite-reach-warning.json)

**Asked** (issue #1621). A gateway in a container makes invites that carry the container's inside address. A phone cannot
dial it and gets no reason. The node should say so at start and name the setting, and `CreateInvite` should refuse or flag
such an invite.

**Found** (read 2026-12-22).
- `src/p2p/addrs.go` already tells loopback and link-local addresses apart (`localOnly`) and reports `private_only` on
  `GetSelf`. Neither knows a container's address from a LAN address: both are in the private ranges.
- `src/internal/container` already says whether the process runs in a container, so no second check was written.
- An invite carries the bootstrap addresses given with it, else the network's `bootstrap`.

**Decided and built.** Warn, never refuse, so no existing setup stops working.
- `hostOnly` is the one test. An address is host only when it is loopback or link-local, or when the process runs in a
  container and the address is a private one of its own interfaces that `announce` does not name. A DNS name, a relay
  address, a public address and another host's private address all count as reachable.
- At start a node whose addresses are all host only, on a network with no relay, logs one warning that names `announce`.
- `CreateInviteResponse.host_only` is true when no address in the invite can be dialed from another host.
  `ahto p2p invite` prints a warning for it.
- No hot path: the test runs once at node start and once per invite.

**Limits.** A container on the host's own network looks the same as one behind a bridge, so it gets the warning until the
address is announced. A virtual machine's own NAT range cannot be told from a LAN and is not flagged. A relay counts by
being in the network, not by a held reservation.

**Not proven live.** A real container with a phone outside it. The web UI and the apps do not show `host_only` yet.

## A network's creator is its first member (2026-12-22)

Diagram: art-64fd607b0b18601a9eae (artifacts/diagrams/creator-is-a-member.json)

**Asked.** Creating a network should also write the creator's own member entry, and a network created before this change
needs a clear way to add it.

**Found** (read 2026-12-22).
- `CreateNetwork` with `takes_invites` made the CA key and the log's founding entry, and signed nobody in. The creator could
  invite others but was not in its own log.
- A relay and every other member admit by the log, so they refused the creator. A test with a real relay shows it: without
  the change the creator is not a live member and gets no reservation.
- `AdmitMember` already accepts the gateway's own peer id on the machine with the CA key, but nothing said it was needed.

**Decided and built.**
- `admitSelf` signs this machine's node in as a plain member through `signEntryHeld`, the one place entries are signed.
  `CreateNetwork` calls it right after the CA is made and before the identity founding. A failure undoes the creation.
- `ahto p2p admit --self` does the same for an existing network. It takes no peer id, role or expiry.
- A node the log already names keeps its entry, live or not. A removed or expired node comes back only when an admin admits
  it by its peer id, so a repeated command cannot undo a removal.
- `ahto p2p ca init` does not admit its own machine: a CA is often kept on a machine that is not in the network. Its text
  now names `--self` for the case where it is.
- No API change and no hot path: the code runs once per creation or command.

**An existing network.** On the machine that created it: `ahto p2p admit --self --network <id>`, then `ahto p2p publish`. A
relay on another host lets the node in once it has the new log.

**Proof.** `TestP2PCreateNetworkAdmitsItsCreator` creates a network with and without the identity authority and takes a
reservation on a real relay. It fails without the change. `TestP2PAdmitSelf` covers the older network, the repeated command
and the removed node.

**Not proven live.** A network created on one machine with its relay on another host.

## When a member was last seen (2026-12-22)

Diagram: art-aba5a376f0cb9199319c (artifacts/diagrams/when-a-member-was-last-seen.json)

**Asked.** An app that lists the devices of a network wants to point out one that has not been seen for two weeks, so its
owner can remove it. `ListMembers` said only whether a member is connected now.

**Found** (read 2026-12-22).
- `Node.watch` already hears when a peer's last connection ends (`EvtPeerConnectednessChanged`), and did nothing with it.
- The only per-member state a node writes is the addresses file (`<id>.addrs`), a plain map from peer to addresses. A
  time in it would change a format that older versions read.
- `PhonePeer.last_seen` on the phone link is held in memory and starts empty after a restart.

**Decided and built.** `Member.last_seen`: when the member's last connection to this node ended.
- It is unset while the member is connected, and when this node knows of no connection to it. A client that flags a device
  after two weeks must read unset as "not known", never as "not seen for a long time".
- It is kept over a restart, in a file of its own: `<id>.seen` in `p2p.dir`, a map from peer to time (`src/p2p/seen.go`).
  A gateway that is updated often restarts often, so a time held only in memory would never reach two weeks.
- The file is saved where the addresses file is saved: on every dial run, and as the node closes. It is written only when
  it changes. A member that is connected, also only through a relay, is saved as seen at the last full hour, so a node
  that dies loses at most an hour and a quiet one writes once an hour. As the node closes, every connected member is saved as seen now.
- A peer the log does not name, a bad peer id and a time ahead of the clock are dropped when the file is read. An
  unreadable file is logged, ignored and then replaced.
- Reading and writing a saved map is one pair of functions (`readSaved`, `writeSaved`) for this file and the addresses file.
- `LeaveNetwork` deletes the file, and the addresses file (`<id>.addrs`), which it left behind before. Both go also when the
  node writes them for the first time as it closes. `files_removed` now counts
  only files that were there to delete.
- It is what this node saw. A member that talks only to other members has no time here.
- Whoever may read `connected` may read it: polling `connected` already gives the same time.
- Only peers the membership log names are recorded, so strangers that reach the join protocol cannot grow the map.
- No hot path: one map write when a peer's last connection ends, one lookup per offline member in `ListMembers`, one small
  file compared on each dial run.

**Proof.** `TestServerListMembers` in `src/p2p/service_test.go`: unset before the first connection and while connected,
set after the member leaves, unset for a member never connected, and nothing recorded for a peer the log does not name.
`src/p2p/seen_test.go`: the times are the same after two restarts, also for a member still connected as the node closed
(both fail when the file is not read); what is dropped from the file; the full hour for a connected member, also for one
reached only through a relay (`TestSeenThroughRelay`, fails when only direct connections count).
`TestLeaveNetworkDeletesSavedState`: both files go with the network.

**Not proven live.** A real network with devices that come and go.

## Networking on, off and left without a restart (2026-12-28)

Diagram: art-ba90200826651ced5016 (artifacts/diagrams/networking-on-off-and-left-without-a-gateway-restart.json)

**Asked.** A first network must be easy to set up, with a switch for on and off. Today three steps need a restart of the
gateway: the first network, the switch, and leaving the last network.

**Found** (runs on fresh gateways and reading, 2026-12-27 and 28).
- `CreateNetwork` on a gateway that never had networking saves the network and answers `restart_required: true`. A second
  network on the same gateway starts at once. Cause: `serveP2P` makes no server that can reload while `p2p.enabled` is off.
- `p2p.enabled: false` was saved and named under `restart`, and the node went on. SIGHUP did nothing and logged nothing,
  because `apply` returned at once with networking off. `ListNetworks` did not show the change that waits.
- `LeaveNetwork` of the last network saved the settings, then answered `reload_failed` ("still running; no file was
  deleted"). After a restart the same call worked. Same cause.
- The calls of the P2P service worked on the settings of the gateway's start. A network left and made again under the same
  name was refused as existing already.
- `UpdateSettings` and the P2P service both write the saved file, each under a lock of its own: a setting saved in the
  moment a network was made lost the network.
- The phone link and the task store's identity are made once, at the start.

**Decided.** One runtime, always there, empty while networking is off. Four parts, each with tests that fail before:

| Part | What | State |
|---|---|---|
| a | off stops every node; the last network is left in one call; `p2p.enabled` applies when saved | built |
| b | the first network starts live | built |
| c | the phone link starts and stops live; off is allowed with the phone link on, whose own setting stays | built |
| d | the task store takes id, signature, network, sequence and chain heads in one step | built |

**Part a, as built.**
- `apply` reads "off" as "no network": the way a removed network goes already, `Swap`, `Drain` (5 s), `Close`, all nodes
  in parallel. No second way to stop a node.
- A gateway whose sign-in lives on a network (`authority.member`) keeps running it: `apply` answers an error, and the
  save answers `restart: ["p2p.enabled"]`. Its identity is built once at the start (RFC 0059).
- `settings.Options.Apply` is told which keys changed and may name some that wait for a restart after all. When it fails,
  the saved file is put back, so the next start does what the running gateway does. Before, a failed apply left the
  change saved.
- `settings.Options.FileLock` is the lock of the P2P service's edits, held from the read to the write and not while the
  change is applied: a reload takes its own lock first and this one second, so the other order would stop both.
- `settings.Options.InEffect` asks the P2P server whether networking is on, because `CreateNetwork` and `LeaveNetwork`
  change it too. `ListSettings` shows no change that waits when none does.
- `Network.running` is new, and optional: a gateway older than the field says nothing, which is not "no".
  `restart_required` keeps its meaning (saved and not running, also while networking is off), because clients read a
  false one as "it runs". The web app says "Not running".
- `LeaveNetwork` refuses the network that carries the gateway's sign-in before it saves anything (`sign_in_network`): it
  saved first, so the file and what runs would differ until a restart.
- The calls of the P2P service read the saved settings at each call.

**Part b, as built.** `serveP2P` always makes the runtime; with networking off it is empty: no port, no dial, no file.
- Networking is one switch. A network made or joined while it is off turns every saved network on; `also_started` in the
  answer names the others, and `ListNetworks` shows them before (`running` false).
- SIGHUP while networking is off: with a terminal the gateway ends by the signal, as before (it takes its handler away and
  sends the signal again, so a program started with SIGHUP ignored still ignores it); without one it reads the settings.
- The admin port and the main port now serve one P2P server. With networking off each had its own, with its own lock.

**Part c, as built.** One phone link is always served; `Setup` puts `p2p.phone` into effect at each reload.
- Off (the link, or networking) takes the phone protocol from each node and ends the network's hub: every phone's stream,
  a stream still in its hello, and the app's `WatchLink`, which answers `node_restarted` so the app asks again. A call
  then answers `phone_link_disabled`, or `networking_off` when the link is on and networking is not. On makes a new hub: a phone is let in only after
  the app has named the paired phones again.
- `p2p.phone.enabled`, `agents`, `terminals` and `requests` apply at once. Terminals off ends every open terminal
  (`DISABLED`, at the phone and the app); agents off takes the table and the status back. The check is under the hub's
  lock, so a publish cannot pass the switch.
- Push and App Attest are read when the link starts, so a change of them waits for the link's next start or a restart.
- `phone.enabled` no longer needs `p2p.enabled`, nor the other phone settings `phone.enabled`: they stay as set and do
  nothing while the link is off.

**A network that cannot start is not made.** Create, join, finish and leave are undone when the networks do not start with
the change: the saved file is put back (`settings.Edit`, the rule the settings service uses) and the files the call made
are removed (`p2p.DirMark`), never one that was there before nor one outside `p2p.dir`; when the folder was not read whole,
is another one now, or a path goes through a link, the files stay and the log says so. The answer is `network_not_started` with the cause, and `failed_network` in its metadata names the network that failed,
which may be another one. Turning networking on is all or none and answers the same way.
Before, the call answered success with `restart_required`, and the next start of the gateway failed on the saved network.
When another writer changed the saved file in between, nothing is undone, the log says so and the old answer stays.
A network that waits did not fail and stays saved, alone, while the others start and stop: one without its pre-shared key
yet, and one founded with sign-in (`authority.member`), whose identity is built at the next start (`restart_required`).

**Part d, as built.** The task store's `SetIdentity` takes the node id, its signature, the next number and the heads of both
chains in one step under the lock that orders the writes, read from the log as at a start. A write is before or after it.
- `Server.OnApplied` calls it after each reload, before the call that caused the reload answers; the node stats follow the
  same way, so `GetNodeStats` works after a live first start.
- Off and leave go back to the store's own local id. The numbers of an artifact's versions count per author, so they start
  at 1 for the new one, as after a restart today. With two networks and no sign-in the store uses the local id, as today.
- The run table keeps the id it had at the start: it labels the runs of this process.
- The shares and `never_share` are swapped as one value (`Shares.Replace`), before a node dials.

**Proof** (`cli/p2p_onoff_test.go`). `TestLeaveTheLastNetworkInOneCall` (also: made again under the same name,
and it makes an invite), `TestNetworkingOffAndOnWithoutARestart` (three rounds, the port is closed, the same peer comes
back), `TestNetworkingOnThatFailsSavesNothing`, `TestSettingsAndNetworksSavedAtOnce` (loses networks without the shared
lock), `TestNetworkingWithSignInWaitsForARestart`, `TestTheFirstNetworkStartsWithoutARestart`,
`TestMakingANetworkWhileOffNamesWhatElseStarts`, `TestHangupWithP2POff`,
`TestANetworkThatCannotStartIsNotMade`, `TestNetworkingOffAndLeaveWithThePhoneLinkOn`,
`TestPhoneLinkOffAndOnWhileTheNetworkRuns`, `TestPhoneSwitchesGoOffLive`,
`TestAnUndoneChangeKeepsOlderFiles`, `TestDirMark`, `TestTheNodesKeyFollowsNetworking`,
`TestIdentityChangesWhileTheStoreIsWritten`. The first two fail with the old early return.
No hot path: saves by an admin. A call that reads a node still does one atomic load.

**Not proven live.** A gateway with a paired phone or another member connected while networking goes off and on.

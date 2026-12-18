---
kind: study
number: 82
title: The demo host relays for phones on mobile data, first run by hand
status: proposed
date: 2026-12-12
public: true
summary: "The decision for RFC 0051 step 5's first run: the demo host runs a members-only P2P relay with default caps, port 4100 opened by hand once, its own node key and an out-of-band admit from the CA machine; what the code proves, what no test has shown on a network, and the risks (the origin address becomes visible to peers); the role change follows as its own PR."
---

# What was asked

The owner decided on 2026-12-12 to run the relay on the demo host so a phone reaches the owner's Mac
over mobile data: open port 4100 by hand once, default caps, the deploy change follows. This study
records the plan and checks it against the code. Docs only; nothing is applied by this change.

# What was found

- The relay ACL is built: `allowReserve` takes only a live, named, non-`client` member and
  `allowCircuit` needs both ends live members (`src/p2p/relay.go:126-151`, `:188-203`). RFC 0051
  question 23 and section 4b still said "do not enable until step 3 ships"; step 3 is built (RFC
  0051 step 3, "Built 2026-12-12"). Fixed in the RFC.
- `relay_service: always` is refused without `relay_limits.member_session: true`, and a members
  network needs a CA (`src/p2p/settings.go:509-510`, `:638`).
- Defaults: 32 reservations, 1 per peer, reservation 1 h, 4 circuits per peer, 10 min and 64 MiB each
  way per circuit (`src/p2p/relay.go:20-30`, `:89-104`). `limits.max_conn_rate` is off (0) and
  `max_conns_per_ip` is 8 (`src/p2p/settings.go:210-215`).
- The unit writes only `/var/lib/ahto` and sets only `MemoryMax` and `CPUWeight`
  (`deploy/ansible/roles/ahto/templates/ahto.service.j2`); the role opens OpenSSH, 80 and 443/tcp and
  has no P2P port variable (`deploy/ansible/roles/ahto/tasks/main.yml:48-58`). `docs/p2p.md` "Open UDP
  and TCP 4100" is therefore by hand today; the doc now says so.
- The config file is rendered by the role (`deploy/ansible/roles/ahto/tasks/render.yml:2-7`), so a
  hand edit lasts only until the next role run; the same keys belong in `ahto_config_overrides`.
- A missing membership log reads as empty (`src/p2p/members.go:562-565`); a peer the host's log does
  not name is refused unless it is a configured bootstrap peer, so the signed log is copied to the
  host once rather than published into it.
- The CLI flags used: `ahto p2p init --network`, `admit --role` (repeatable), `publish --to`,
  `revoke`, `status` (`cli/p2p.go:351-377`, `cli/p2p_members.go:419-470`, `cli/p2p_status.go`).
  `AHTO_P2P_DIR` sets the key folder (`.env.example`, `src/p2p/settings.go:52`).
- A public gateway without sign-in denies `p2p.*` on its port, so `ahto p2p status` and
  `GET /v1/p2p/networks/<id>/self` are not a check there; the `p2p: node up` log line is
  (`cli/p2p.go:187`).

# What was decided

Members-only relay on the demo host: the settings and steps in RFC 0051 step 5, ports 4100 tcp and
udp by hand, default caps, the host's own node key, admit with roles `bootstrap` and `relay`, the
phone admitted as `client` out of band (pairing over a relay is not allowed in v1). The role's port
variable, `TasksMax` and `LimitNOFILE`, and a post-roll check follow as a separate PR. No monitors
on the demo (owner rule 2026-12-11): logs and a manual check.

# Not proven live

- No run on a real network or carrier; in-process proofs only (`TestRelaySoak`, the opt-in
  `TestRelayPerf`, the ACL, cap and revoke tests, the phone stream across a circuit).
- QUIC under a stranger's load, address validation in quic-go, and whether `max_conn_rate` covers
  QUIC are not checked. The relay's cost inside the demo process and egress at the cap are not
  measured. iOS in the background is not measured.
- Risk: Cloudflare proxies HTTP only, so the announced origin address is visible to peers and ports
  80 and 443 become reachable on it directly. A flood or a crash of the relay restarts the gateway.

# Follow-ups

- Role PR: `ahto_p2p_port` (ufw tcp and udp, default empty), `TasksMax`, `LimitNOFILE`, a post-roll check.
- Measure relay cost and a soak with pprof on the host before raising the caps.

# A local rehearsal of the phone relay chain (2026-12-17)

What was asked: run the chain the phone needs once on a laptop, in a throwaway lab, so the first
real run only repeats what already worked. Released binary v0.2.6 (the demo runs v0.2.6-4). Three
nodes, each with its own `XDG_*`, `HOME`, `AHTO_P2P_DIR` and loopback ports: `mac` (holds a new lab
CA, admitted `member,bootstrap`), `relay` (`mode: server`, `nat.relay_service: always`,
`relay_limits.member_session: true`) and `client` (a second member that joined by invite;
`relay_client` and `autonat` on, `reachability: private`). The lab was deleted afterwards. Nothing
outside it was touched.

## Results by step

| Step | Result | Key output |
|---|---|---|
| 1. relay starts without a key | pass | `ahto: p2p: no key at .../lab.key; run `ahto p2p init` (a CA key: `ahto p2p ca init`)`, exit 1 |
| 2. `p2p init`, peer id | pass | `ahto p2p init --network lab` prints the peer id; `ahto p2p id --network lab` prints it again, read only |
| 3. admit as relay and bootstrap | pass | `admit <relay id> --network lab --name relay --role relay --role bootstrap`; `ahto p2p network` lists `relay,bootstrap`, no `member`, no `client` |
| 3b. publish the log to the relay | fail as written, works by copy | `ahto p2p publish --to <relay>` ends `the peer closed the connection; this node is not on its list`: a node with no log refuses every peer. Copying `lab.members` to the relay's p2p dir first works (the relay then reads 4 entries) |
| 4. a reservation on the relay | pass, seen only in debug logs | mac and client: `adding new relay relay_peer=<relay>` (autorelay); relay: `reserving relay slot remote_peer=<mac>` |
| 5. client reaches mac through the relay | pass, forced | `ahto p2p status` on the client: `mac  outbound  .../p2p/<relay>/p2p-circuit`; on mac: `client  inbound  .../p2p-circuit`; `GET .../members` on the client: mac `connected: true` |
| invite and join (the client) | pass | `ahto p2p invite --bootstrap <relay addr>`, `ahto p2p join <invite> --fingerprint ...`, `admit --invite <id>` |

## Commands that worked, in order (no hosts)

1. CA machine: `ahto p2p ca init --network <id>` (prints the `ca:` line), `ahto p2p init --network <id>`,
   `ahto p2p admit <own id> --network <id> --name mac --role member --role bootstrap`.
2. Relay: config with `p2p.enabled`, `mode: server`, `nat.relay_service: always`,
   `nat.relay_limits.member_session: true`, the network's `id`, `ca`, `listen`, `announce`. Start: refused
   without a key. `ahto p2p init --network <id>`; `ahto p2p id --network <id>`.
3. CA machine: `ahto p2p admit <relay id> --network <id> --name relay --role relay --role bootstrap`;
   `ahto p2p network --network <id>` to read the roles. Copy `<id>.members` to the relay's
   `p2p.dir`, then start (or SIGHUP) the relay.
4. Each member: `nat.relay_client: true`, `nat.autonat: true`, `nat.reachability: private`, and the
   relay's address with `/p2p/<relay id>` in `bootstrap`.
5. Client: `ahto p2p invite --network <id> --bootstrap <relay addr>` on the CA machine; `ahto p2p join
   <invite> --fingerprint <fp>` on the client; `ahto p2p admit <client id> --network <id> --name client
   --invite <invite id>` on the CA machine; copy or publish the log.

## What differed from what the docs say

- `publish` cannot hand the log to a relay that has none (step 3b). `docs/p2p.md`, "A demo
  organization" step 2, says "copy the log to the demo node or `publish` it once it runs"; the second
  half is true only after the first copy. This study already said the log is copied once; the lab
  confirms it.
- `ahto p2p join` refuses a config file that sets `p2p.enabled: true` with no network
  (`p2p is enabled with no network`). Put `nat.*` and `mode` in the layered config and let `join` write
  the network into the saved settings.
- There is no CLI, REST or MCP view of reservations. `Node.RelayStats()` (`src/p2p/relay.go:83`) has
  no caller. The only evidence is go-libp2p's debug log: run the node with
  `GOLOG_LOG_LEVEL="error,autorelay=debug,relay=debug"` and read `adding new relay` on the member and
  `reserving relay slot` on the relay. A follow-up should surface the counters (`ListMembers` or
  `p2p status`); the `NO_RESERVATION` refusal at the relay is the only other trace.
- A member does not advertise a circuit address when the relay's own addresses are loopback or
  private: go-libp2p's autorelay keeps only public relay addresses (`addrsplosion.go`,
  `cleanupAddressSet`). So on a laptop `GET .../self` shows no `/p2p-circuit` in `addrs`, and the
  client found mac only because mac's circuit address was in the client's `bootstrap`
  (`<relay addr>/p2p/<relay id>/p2p-circuit/p2p/<mac id>`). On the demo the relay announces a public
  address, so a member's circuit address is advertised; that part is not exercised here.
- Start order matters once: a client that dials mac's circuit before mac has reserved gets
  `error opening relay circuit: NO_RESERVATION (204)` and a dial backoff. With mac started first the
  dial worked; a real phone retries.
- `lab.addrs` in `p2p.dir` remembers peers' addresses between runs: an old run's direct addresses
  made mac and client connect directly until the files were deleted.

## How the circuit was forced

On loopback a direct dial wins (the first runs showed `mac  outbound  /ip4/127.0.0.1/tcp/14103`).
Forced by giving mac and the client an unreachable `announce` (`/ip4/127.0.0.1/tcp/1`), deleting
`lab.addrs` and putting the circuit address in the client's `bootstrap`. Then the only path between
them was the relay, and both nodes listed the peer's address as `.../p2p-circuit`. The relay announced
a link-local address (`169.254.77.1`, never dialled: the relay was already connected); that did not
change the result.

## Not proven by a laptop lab

- A real NAT (hole punching, port mapping, a router that rewrites ports) and the UDP path of QUIC
  through a firewall or a cloud security group: the circuit ran over TCP on one loopback.
- A phone on a carrier network: CGNAT, IPv6-only paths, iOS background limits, a radio that changes
  network. The phone stream (`DialPhone`, `PhoneSession`) was not run; only the member dial.
- A public relay address advertised by identify, and AutoNAT deciding `private` by itself
  (`reachability: private` was set on the members).
- Relay cost, the caps under load and `max_conn_rate` (the section above, "Not proven live", still
  stands).
- That the firewall of the real host is open.

## Real run (no hosts or addresses)

Same as the commands above, with the relay's real announce address and `nat.relay_service: always`
from the deploy role (`--tags ahto_relay`), then on the Mac `nat.relay_client: true` and
`nat.autonat: true` (and `reachability: private` if the Mac stays in AutoNAT's unknown state). Read
`adding new relay` in the Mac's log with `GOLOG_LOG_LEVEL=autorelay=debug`, and `reserving relay slot`
on the relay with `relay=debug`.

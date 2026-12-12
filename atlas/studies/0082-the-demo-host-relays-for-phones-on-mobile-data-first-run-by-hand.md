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

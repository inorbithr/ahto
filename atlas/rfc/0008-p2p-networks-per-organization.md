---
kind: rfc
number: 8
title: P2P networks per organization
status: accepted
date: 2026-11-24
public: false
summary: "ahto nodes that find each other like a blockchain's: a key per node, several bootstrap nodes, a private DHT, and each node knows its own addresses and reachability. Each organization runs its own closed network, admitted by a membership log its CA signs. go-libp2p v0.52, no pnet. Cross-organization links come later as signed grants, never a merged network."
---

# P2P networks per organization

## Asked (owner, 2026-11-24)

"What I want is a server and a client in P2P like blockchain does where client can connect
to multiple bootstrap nodes and be aware of itself. For example I can have different
organizations connected to and each has its own local P2P that is secured of course. but idea
is that via P2P companies can use and then we'll see what we are going to do. Can you plan
something? proper configs, proper docs, researching the best paths in Nov 2026 to do it"

An earlier message the same day asked for a P2P server and client that "mimic the behavior and
cryptography of a blockchain", and asked to crawl a private prior project of the owner into the
lake first so the plan could learn from it.

This RFC is the plan. No code yet; building starts when the owner agrees.

## What exists (read 2026-11-24)

In ahto:

- No P2P code. `grep` for p2p, libp2p, peer, federation, mesh and bootstrap in `src/`, `cli/`
  and `proto/` finds nothing related.
- One gateway port serves every rpc as gRPC, REST, MCP, JSON-RPC, WebSocket, GraphQL and MQTT
  (`src/protocol`). It has no authentication and listens on 127.0.0.1 unless
  `protocol.allow_remote` is set. `protocol.Policy` (`rpcs.allow`, `rpcs.deny`) already picks
  which rpcs are served.
- Settings: `cli.Settings` with one YAML section per part, `AHTO_*` variables for dotted keys
  (`src/config/source.go`), `ahto config` prints the result. Go 1.27 in `go.mod`.
- `public` mode (RFC 0005) hides engine detail from errors; email addresses are masked in query
  answers.

In the owner's prior project (crawled into the lake 2026-11-24, read through ahto's own query
API):

- go-libp2p v0.37 with its default transports, muxers and security, NAT port mapping and an
  optional relay. The identity key comes from the node's account.
- A Kademlia DHT in server mode, bootstrapped from a list of `/p2p/` multiaddresses; a node
  marked as bootstrap skips dialing. Discovery by advertising a service tag, plus mDNS.
- Gossipsub for broadcast and one stream protocol for direct messages.
- Roles per node through RBAC, and several signature schemes (ed25519, secp256k1, Schnorr, BLS,
  threshold BLS with DKG) for the chain itself.
- No admission check: any peer that knows a bootstrap address and the protocol can join. That
  is the main thing this plan adds.

## What we found (researched 2026-11-24)

Versions from the Go module proxy and release pages, read 2026-11-24.

| Module | Latest | Date | Notes |
|---|---|---|---|
| `github.com/libp2p/go-libp2p` | v0.52.0 | 2026-11-14 | MIT, monthly releases, `go 1.26.0`; bundles quic-go v0.64.1, webtransport-go v0.13.0, yamux v5.1.0 |
| `github.com/libp2p/go-libp2p-kad-dht` | v0.43.1 | 2026-11-21 | v0.43.0 keeps the routing table across restarts |
| `github.com/libp2p/go-libp2p-pubsub` | v0.19.0 | 2026-10-23 | gossipsub up to v1.3; peer scoring |
| `github.com/quic-go/quic-go` | v0.66.0 | 2026-11-24 | ahead of what go-libp2p pins |

Sources: https://github.com/libp2p/go-libp2p/releases,
https://github.com/libp2p/go-libp2p-kad-dht/releases,
https://github.com/libp2p/go-libp2p-pubsub/releases, https://proxy.golang.org.

What go-libp2p gives at v0.52.0 (read in its source at the tag):

- Transports TCP, QUIC v1, WebSocket, WebTransport and WebRTC-direct; Noise and TLS 1.3
  handshakes; yamux is the only muxer (mplex is gone).
- Identity: the peer ID is the hash of the node's public key (ed25519 by default), and every
  connection proves it. So "who is this peer" is solved; "may this peer join" is not.
- Self-awareness: identify tells a node the address its peers see (observed addresses);
  AutoNAT v2 (`EnableAutoNATv2`, since v0.42.0, 2025-06-18) checks each address for
  reachability; Circuit Relay v2 and DCUtR hole punching reach nodes behind NAT.
- Resource manager (limits per peer, per IP, connection rate) and a connection gater whose
  `InterceptSecured` sees the proven peer ID before any stream opens.
- Private networks (pnet, one pre-shared key): still exists, still TCP and WebSocket only. QUIC,
  WebTransport and WebRTC refuse to start with it ("doesn't support private networks yet").
- libp2p's own docs: it authenticates peers but "does not provide an authorization framework";
  the application maps peer IDs to rights
  (https://github.com/libp2p/docs, security-considerations).

What others do for admission and bootstrap (their source at HEAD, 2026-11-24):

- IPFS Cluster: pnet "cluster secret", and so no QUIC; trusted peers for its CRDT state.
- Filecoin Lotus: public network, a blocklist gater, a DHT with a per-network protocol prefix,
  a built-in bootstrap list.
- Ethereum Prysm and Optimism op-node: discv5 for discovery, gaters with IP filters, bans and
  peer scores; no membership.
- Celestia: per-network bootstrapper lists, a block/unblock gater.
- None of them has signed membership at the transport. A closed network is something we build
  on top: our own gater plus our own signed records.

Alternatives compared:

| Option | Fit for ahto | Why not first |
|---|---|---|
| Nebula v1.12.0 (2026-10-29, MIT) | a CA per org, lighthouses as bootstrap, several CAs for cross-org | an L3 overlay (a TUN device), embedding API changes between releases |
| Tailscale tsnet v1.106.0 (2026-11-23, BSD-3) with headscale v0.29.7 | best NAT traversal | a control server per org; headscale serves one network only; cross-org sharing is SaaS |
| NetBird v0.83.2 (2026-11-20) | embeddable client | management server is AGPLv3; many 2026 advisories |
| iroh v1.5.0 (2026-11-19, Rust) | strong, ed25519 endpoint IDs | Go only through an experimental cgo binding |
| NATS v2.15.3 (2026-11-11, Apache-2.0) | the cleanest per-org accounts and export/import | a broker, not P2P; twelve advisories fixed 2026-11-12/13 |
| discv5 (go-ethereum v1.17.10, LGPL-3.0) | Ethereum's discovery, network ID in the packet | discovery only, no admission; LGPL |
| wireguard-go | small | keys, discovery and NAT are all ours |

Security advisories in the last 18 months (GitHub and OSV, read 2026-11-24):

- go-libp2p and kad-dht: none since 2025-05.
- go-libp2p-pubsub: GHSA-8q2h-wjwc-w56m (high, 2026-08-10), fixed in v0.17.0.
- quic-go: four DoS or crash fixes (CVE-2025-29785, CVE-2025-59530, CVE-2025-64702,
  CVE-2026-40898), the last fixed in v0.59.1.
- webtransport-go: four fixes, the last in v0.11.1.

The lesson: keep quic-go current, which the standing rule on Go modules already does.

## Decision

go-libp2p v0.52 with kad-dht v0.43 is the base, and pubsub v0.19 once something needs
broadcast.

Why:

- It is the only maintained, pure-Go, MIT stack that does all of these:
  - key identity;
  - bootstrap lists;
  - a private DHT;
  - observed addresses;
  - AutoNAT v2;
  - relay;
  - hole punching.
- It needs no cgo, no TUN device and no control server.
- It is what the owner's prior project used, so the model is familiar.

Admission is ours: a membership log signed by the organization's CA, checked by a connection
gater. We do not use pnet as the gate. It is one secret for everyone, with no revocation, and
it turns QUIC off. It stays an option for TCP-only sites that want a second lock.

Nebula is the fallback if the owner later wants a whole-host overlay rather than ahto-to-ahto
links.

## Design

### Words

| Word | What it is |
|---|---|
| node | one running `ahto serve` with P2P on |
| network | one organization's closed P2P network, named by an id such as `acme` |
| CA | the organization's ed25519 key pair. Its public key is in every node's config; its private key stays offline with an admin |
| member | a node whose peer ID the CA admitted |
| bootstrap node | a member with a public, stable address that others dial first. A network should run two or three, on different hosts |
| relay | a member that relays for members behind NAT. Usually the bootstrap nodes |
| client | a member that only dials out: DHT client mode, never relays, never serves the DHT. A laptop |

### Identity

- Each node has an ed25519 key in a file (mode 0600), made by `ahto p2p init`. The peer ID is
  derived from it.
- One key per network by default. A node in two networks is then not the same peer ID in
  both, so the two organizations cannot link it.
- `ahto p2p id` prints the peer ID. An admin needs it to admit the node.

### Membership log: the blockchain part

Membership is an append-only log, hash-chained like blocks:

- Each entry holds:
  - its index and the hash of the entry before it;
  - the network id;
  - a time;
  - an action:
    - `admit` (a peer ID, a name, roles from `member`, `bootstrap`, `relay` and `client`,
      and an expiry);
    - `revoke` (a peer ID);
    - `delegate` and `undelegate` (an admin key that may sign entries; for later).
- Each entry carries an ed25519 signature by the CA or by a delegated admin key.
- Entry 0 is the genesis: the network id and the CA public key. Its hash is the network's
  fingerprint, printed by `ahto p2p network`.
- A node accepts an entry only when:
  - the signature is valid;
  - the signer was a CA or delegated key at that point in the log;
  - the previous hash matches;
  - the index is the next one.
- One signer, the CA, orders the log. There are no competing writers, so no consensus is
  needed.
- Two different entries at the same index are a fork. A node refuses the second one, logs it
  as an incident and keeps its own chain.
- The log is a few hundred bytes per member, so a network of thousands of members fits in
  memory and in one file.
- Nodes keep the log in the lake's state directory. They exchange it on
  `/ahto/<network>/members/1.0.0`: "my head is index N, hash H; send me what follows".
- An admin with the CA key makes entries offline:
  - `ahto p2p ca init`
  - `ahto p2p admit <peer-id> --name --role --expires`
  - `ahto p2p revoke <peer-id>`
  Then they push the new entries to any bootstrap node with `ahto p2p publish`. The entries
  spread from member to member.
- A later step, not now: threshold signatures in place of one CA key, as the owner's prior
  project did with BLS and DKG, so no single admin can admit alone.

### Membership log v2 format

Built on the `log-v2` branch, not yet merged (2026-11-26); the design is RFC 0014
(proposed). Code: `src/p2p/logv2.go` (the codec) and `src/p2p/snapshot.go` (the log and
what it grants).

- One entry, every kind in the same layout, so a reader steps over a kind it does not know:
  - a 68-byte header: `ver kind flags | index time expires arg` (8 bytes each, big endian)
    `| prev` (32 bytes) `| n`;
  - up to 3 fields, each a uint16 length then its bytes (at most 1024 bytes a field);
  - the signer key with a tag byte: 1 is ed25519 (32 bytes), 2 is P-256 (65 bytes,
    uncompressed);
  - a 64-byte signature over `sha256("ahto/members/v2\x00" + network + "\x00" + body)`,
    where the body is every byte before the signature. A P-256 signature must have a low
    `s`, so it has one encoding only.
- A reader refuses an unknown kind unless its entry sets the non-critical flag; the other
  flag bits are reserved and must be zero.
- The file is the entries in order, each framed by a uint32 length. A file cut at a frame
  boundary loads as a shorter log; cut anywhere else, it is refused.
- Loading verifies every signature in parallel, then applies the entries in order. A fork
  is judged by the admins in force at its index.
- A person admitted again after a revoke starts with no nodes or credentials; the old ones
  stay revoked.

Measured on an Apple M4 Pro, `go test -bench -benchmem`, 2026-11-26:

| | v2, 10k entries | v1, 10k entries |
|---|---|---|
| load, default `-cpu` (14) | about 42 ms | about 340 ms |
| load, `-cpu 1` | about 283 ms | about 332 ms |
| memory per load | 5.9 MB, 22 thousand allocations | 60.7 MB, 280 thousand allocations |

Most of the speed-up at the default `-cpu` comes from verifying in parallel, not from the
format: on one core v2 loads only about 15% faster. The format's own gain is memory, about
ten times less. Parsing and verifying one entry allocates nothing, and an authorization
check takes about 12.5 ns with no allocation.

### Admission at the transport

A connection gater per network enforces membership:

- `InterceptSecured` lets a peer in only when its proven peer ID is a live member: admitted,
  not revoked, not expired.
- Before a node has the log, the bootstrap peer IDs pinned in its config are let in, so it
  can fetch the log from them.
- A peer that fails the check is closed before any stream opens.
- When the log revokes a peer, open connections to it are closed.

Further limits:

- Each DHT, member-sync and ahto protocol checks the member's roles again. A `client` member
  is never asked to serve the DHT or to relay.
- The resource manager sets tight limits per peer and per IP.
- The DHT runs with `ProtocolPrefix("/ahto/<network>")`, plus a `RoutingTableFilter` and a
  `QueryFilter` that keep only members. A stray public DHT peer is never even dialed.
- Optional `psk_file` on a network adds pnet. Such a network then listens on TCP only, and
  config validation says so.

### Peer list in the config (owner, 2026-11-24)

Asked: "make sure that there's a way to whitelist or disable or enable a specific peer in case
we want to keep private P2P that no one can join if config does not allow it".

Each network in a node's config has its own peer list, and an `admission` mode:

- `admission: list`: only peers enabled in the node's `peers` list, plus its pinned
  bootstrap peers, may connect. The CA log is not needed. This is a fully closed network that
  nobody joins unless the config names them. It is the default when `ca` is empty.
- `admission: members`: the CA log alone decides (changed 2026-11-26): live members of the
  log are let in, and a `peers` entry only says where to dial. A listed peer that is not
  live in the log, revoked or never admitted, is refused, with one warning at load. Pinned
  bootstrap peers still connect, so a node can fetch the log. The default when `ca` is set.
- A peer with `enabled: false` is refused and its open connections are closed, in both
  modes, even when the CA admitted it and even when it is a bootstrap peer. A node can thus
  shut out one peer without waiting for the CA to revoke it.
- There is no open mode. A network with no `ca` and no peers listens but lets nobody in.
- The list is read on start and again on SIGHUP, so a peer is enabled or disabled without a
  restart. The gater reads the current list on each connection; a disabled peer is
  disconnected at once.
- The list is the node's own: it decides who connects to this node. Others in the network
  keep their own lists.

### Bootstrap, discovery and self-awareness

On start, a node:

1. Dials every bootstrap address in its config in parallel. These are `/p2p/` multiaddresses,
   so each bootstrap peer ID is pinned. It needs at least one to answer, and retries the rest
   with backoff.
2. Syncs the membership log.
3. Joins the private DHT. The routing table is saved across restarts (kad-dht v0.43), so a
   restart does not depend on the bootstrap nodes.
4. Advertises itself under `/ahto/<network>/nodes`.

A bootstrap node is an ordinary member with the `bootstrap` role and a stable address. It has
no special code path. A network survives losing any one of them.

What a node knows about itself:

- its peer ID and network fingerprint;
- its listen addresses;
- its observed addresses (identify);
- its reachability per address (AutoNAT v2: public, private or unknown);
- its relay addresses when it is private;
- the membership log head;
- its peer count;
- which bootstrap nodes answered.

mDNS is off by default. It is opt-in for a LAN, and still gated by membership.

### Transports

- QUIC v1 and TCP; Noise and TLS 1.3; yamux.
- WebTransport and WebRTC-direct stay off until a browser peer is wanted.
- Default port 4100 on UDP and TCP, separate from the gateway's port. The gateway stays on
  127.0.0.1.
- NAT handling:
  - UPnP port mapping (on by default, can be turned off);
  - AutoNAT v2;
  - hole punching;
  - static relays: the network's own bootstrap nodes, never public relays.

### How it plugs into ahto

- A new package `src/p2p`. It holds:
  - the host;
  - the gater;
  - the membership log;
  - discovery;
  - a `Node` with `Start`, `Close`, `Self` and `Peers`.
  `cli/serve` starts it when `p2p.enabled` is true.
- A new service `ahto.p2p.v1.P2PService`:
  - `GetSelf`;
  - `ListPeers`;
  - `WatchPeers` (stream);
  - `ListMembers`;
  - `GetNetwork`.
  It is registered in the gateway like the others, so every surface gets it, MCP included.
  It is read-only. Admitting and revoking stay in the CLI, because they need the CA key, which
  never touches a server.
- `ahto p2p status` prints `GetSelf` and the peer list.

What crosses the network, in later steps:

- Snapshot announcements on a gossipsub topic per network.
- Lake files fetched by content hash over a stream protocol. Parquet files are immutable, so a
  hash is a safe name.
- Remote rpcs forwarded through the gateway's existing invoke path. A member may call only:
  - the rpcs the network's `rpcs.allow` names;
  - with public mode forced;
  - with emails masked.
  P2P exposes nothing that `protocol.Policy` would not.
- The owner said the gateway has no authentication, and that stays. P2P adds network
  membership, not user accounts.

### Between organizations, later

Each organization's network stays closed and separate. DHTs are never merged.

- A link is a pair of `grant` entries, one in each organization's log. Each grant names:
  - the other side's genesis fingerprint and CA key;
  - which of the other side's peers may connect (by peer ID, or "any member with role X");
  - which protocols and rpcs they may use;
  - an expiry.
- A node in both networks, or a designated gateway node, carries traffic between them.
- Either side ends the link by revoking its own grant.

This is the shape of NATS account export/import and of Nebula's trust in several CAs. It is
not built in this plan.

## Configuration

A new top-level `p2p` section in `cli.Settings`. Defaults are shown; P2P is off unless
enabled.

```yaml
p2p:
  enabled: false                 # AHTO_P2P_ENABLED
  mode: server                   # server: listens and serves the DHT; client: dials out only
  dir: ~/.local/share/ahto/p2p   # keys, membership logs, the saved routing table
  listen:
    - /ip4/0.0.0.0/udp/4100/quic-v1
    - /ip4/0.0.0.0/tcp/4100
  announce: []                   # addresses to advertise in place of the detected ones
  nat:
    port_map: true               # UPnP / NAT-PMP
    autonat: true                # AutoNAT v2
    hole_punching: true
    relay_service: false         # relay for other members; set on bootstrap nodes
  dht: true                      # the network's private Kademlia DHT; false starts none
  mdns: false
  limits:
    max_peers: 200
    max_conns_per_ip: 8
  networks:
    - id: acme                   # protocol and DHT prefix /ahto/acme
      ca: ed25519:BASE64...      # the organization's CA public key; empty for a list-only network
      admission: members         # list: only the peers below; members: also CA members
      key_file: acme.key         # this node's key in dir; made by `ahto p2p init --network acme`
      bootstrap:                 # two or three, each with its peer ID
        - /dns4/boot1.acme.example/udp/4100/quic-v1/p2p/12D3KooW...
        - /dns4/boot2.acme.example/tcp/4100/p2p/12D3KooW...
      peers:                     # this node's own list; reloaded on SIGHUP
        - id: 12D3KooW...
          name: laptop-1
          enabled: true          # false: refused and disconnected, even if the CA admitted it
      rpcs:                      # what members may call on this node; nothing by default
        allow: []
      psk_file: ""               # optional pnet key; the network is then TCP only
```

- Validation refuses to start, with a message naming the field, when:
  - a bootstrap address has no `/p2p/` part;
  - `ca` is not an ed25519 key;
  - `psk_file` is set alongside a QUIC listen address;
  - `mode: client` is set alongside `relay_service: true`;
  - two networks share an id;
  - `admission` is not `list` or `members`, or is `members` with no `ca`;
  - a peer id does not parse, or is listed twice.
- The first build allows one network. The list shape is there so a second network needs no
  config change.
- Scalars work as `AHTO_P2P_*` variables (`AHTO_P2P_ENABLED`, `AHTO_P2P_MODE`). Lists
  (`listen`, `networks`) come from YAML, as with other lists in ahto today.

Example files for each node kind, checked by a test that loads and validates them:

- `docs/p2p/bootstrap.yaml`
- `docs/p2p/member.yaml`
- `docs/p2p/client.yaml`

## Docs

- `docs/p2p.md`:
  - what a network, member, bootstrap node and client are;
  - a step-by-step guide to setting up an organization: make the CA, start two bootstrap
    nodes, admit a member, join from a laptop;
  - the config reference;
  - operations:
    - revoke a node;
    - rotate a node key;
    - move the CA key offline;
    - ports and firewall;
    - what to watch.
  - the security model: what membership protects, what it does not, what a compromised member
    can do.
- `README.md`: a line in Configuration, a bullet in Security, a link in More.
- `docs/gateway.md`: the new P2P service.
- This RFC gets a "built" section after each chunk, as RFC 0005 does.

## Chunks, each with its grouped tests

1. **Node and identity.**
   - Build:
     - `src/p2p` host (QUIC and TCP, Noise and TLS, yamux, resource manager);
     - key files;
     - `ahto p2p init` and `ahto p2p id`;
     - config and validation;
     - start and stop from `serve`;
     - the peer-list gate (`peers` with `enabled`), reloaded on SIGHUP.
   - Tests: two in-process nodes connect over QUIC and over TCP; a bad config fails with the
     field named; the key file is 0600 and stays the same across restarts; a stranger and a
     disabled peer are refused; a reload that disables a peer cuts it off. Built 2026-11-24,
     see below.
2. **Membership.**
   - Build:
     - the log;
     - `ahto p2p ca init`, `admit`, `revoke`, `publish`, `network`;
     - the gater;
     - the sync protocol.
   - Tests:
     - a member joins;
     - a stranger with a valid libp2p key is refused at `InterceptSecured`;
     - a revoked member is disconnected;
     - an expired member is refused;
     - a forged signature, a wrong previous hash and a fork are each refused;
     - a node that has only its bootstrap pins fetches the log and then admits others.
   - Built 2026-11-24, see below.
3. **Discovery and self-awareness.**
   - Build:
     - the private DHT with filters and a saved routing table;
     - multi-bootstrap dial;
     - identify;
     - AutoNAT v2;
     - relay and hole punching;
     - `ahto.p2p.v1` through the gateway;
     - `ahto p2p status`.
   - Tests:
     - six in-process nodes with three bootstraps, one bootstrap down: every node still finds
       every other;
     - after a restart a node finds peers with all bootstraps down;
     - `GetSelf` over REST lists observed addresses and reachability.
     Then across two machines: a bootstrap on a remote Linux server, a member on the Mac behind NAT, a
     direct or relayed connection, and `GetSelf` reporting it.
4. **Docs.** `docs/p2p.md`, the example configs and their test, README, this RFC's built
   section.
5. **Lake over P2P.** Later, after the owner picks the first use: snapshot announcements,
   file fetch by hash, forwarded read-only rpcs under `rpcs.allow`.
6. **Federation grants.** Later.

Chunks 1 to 4 are the first delivery: closed organization networks that find each other and
know themselves.

## Built: chunk 1 (2026-11-24)

Asked: the owner approved this RFC on 2026-11-24 ("ok for P2P") with one addition: a way to
whitelist, disable or enable a specific peer, so a private network admits nobody the config
does not allow. That is the peer list above, built in this chunk ahead of the membership log.

What was built:

- `src/p2p`:
  - `settings.go`: the `p2p` config section, its defaults and a `Validate` that names each
    field (`p2p.networks[0].peers[1].id: ...`).
  - `key.go`: the node key, one per network, ed25519, written 0600 in a 0700 folder with
    `O_EXCL`; a key others can read is refused.
  - `gater.go`: the policy. A peer may connect when the list does not disable it and either
    the list enables it or it is a pinned bootstrap peer. The policy sits behind an atomic
    pointer and is swapped whole on reload.
  - `node.go`: the libp2p host (go-libp2p v0.52.0: QUIC v1 and TCP, Noise and TLS, yamux,
    the resource manager with a per-IP connection limit, the connection manager), parallel
    bootstrap dials, `Self` and `Peers` for the status rpc of chunk 3, and `SetPeers` that
    applies a new list and closes every connection it no longer allows.
- `cli`:
  - `ahto serve` starts the node when `p2p.enabled` is set. Bootstrap dials run in the
    background and only log when none answers, so a bootstrap that is down does not keep the
    gateway down.
  - SIGHUP reads the config again and applies the new peer list. A config that does not load
    leaves the old list in place. `Before` now keeps a `Reload[T]` in the context for this.
  - `ahto p2p init [--network]` makes the key and prints the peer ID and a ready peer-list
    entry; `ahto p2p id` prints the ID. A network not in the config yet may be named, so a
    node can share its ID before its config is written.

Found while building:

- A refusal at `InterceptSecured` on the listening side is not seen by the dialer through
  `host.Connect`: the handshake has finished on the dialer's side, so `Connect` returns nil
  and the connection is closed a moment later. The node now waits for identify on each new
  connection and then checks it is still connected, and reports "the peer closed the
  connection; this node is not on its list". Seen in the tests of 2026-11-24.
- `config.Load` runs `SetDefaults` before the files are read, so defaults that depend on list
  entries (a network's admission and key file) are applied where they are used
  (`Network.Admit`, `Settings.KeyPath`), not in `SetDefaults`. Found by the CLI test.

Decided:

- `admission: members` is refused by `Validate` until the membership log exists, so no
  network quietly runs open or list-only when it was meant to check members. Chunk 2 built
  the log; see below.
- One network per node for now, as the design says.
- The gateway still has no authentication; the P2P port is gated by peer ID only.

Proof: `go test -race ./src/p2p/ ./cli/` on 2026-11-24. `TestPeerList` covers QUIC and TCP,
server and client, a stranger, a disabled peer, a disabled bootstrap and a reload that cuts a
peer; `TestP2PServeReloadsPeers` runs the same reload through `serve`'s wiring with a real
SIGHUP; `TestP2PKeyCommands` covers `init` and `id`; `TestKey` and `TestSettings` cover keys
and every validation error. The binary from `scripts/build.sh` ran `ahto p2p init` and `id`.

Not built yet: the membership log and CA commands (chunk 2), the DHT, AutoNAT reporting,
relay use and the gateway service (chunk 3), the user docs (chunk 4). `ahto p2p status`
was built on 2026-12-02, see "Built: `ahto p2p status`" below.

Superseded for the DHT (2026-11-30): the private DHT is built, see
"Built: chunk 3, the private DHT" below.

## Built: chunk 2 (2026-11-24)

Asked: the owner, 2026-11-24, "ok now lets continue with P2P locally you build, scp files on
the server and rebuild/restart that's the process for now". Chunk 2 is the membership log
of the design above, its commands, the gate that reads it and the protocol that spreads it.

What was built:

- `src/p2p/members.go`: the log.
  - An append-only file of JSON lines, `<id>.members` in `p2p.dir`, one entry per line.
  - Each entry holds its index, the sha256 of the entry before (`prev`), a time, an action
    (`genesis`, `admit`, `revoke`, `delegate`, `undelegate`), the peer, a name, roles
    (`member`, `bootstrap`, `relay`, `client`) and an expiry.
  - Each entry is signed with ed25519 over `ahto/members/v1\n` and the entry's JSON without
    the signature, by the CA or a key the CA delegated.
  - The network's fingerprint is the hash of the genesis entry, so two logs with the same CA
    but another history do not mix.
  - `Append` takes only the next entry and says why it refuses one: `ErrFork` (another
    entry at that index), `ErrGap` (an index ahead), `ErrBadEntry` (a bad signature, a
    wrong `prev`, an unknown role or action, a stranger's key).
- `src/p2p/gater.go`: the policy reads the log. In order: a peer the list disables, no; one
  the list enables, yes; a member in the log, yes while it is live (a revoked or expired
  member is out even when it is a pinned bootstrap peer); a pinned bootstrap peer, yes.
- `src/p2p/sync.go`: the protocol `/ahto/<id>/members/1.0.0`.
  - Both sides send their length and head hash, then the entries the other lacks, then an
    end mark.
  - Each side appends what it got, writes the log file, and only then sends a result (how
    many entries it took, or why it refused them).
  - So `publish` reports ok only when the entries are on the peer's disk, and a refusal comes
    back as "the peer refused our entries: ...".
- `src/p2p/node.go`:
  - A node syncs with each peer that connects.
  - New entries are written, applied (connections the log no longer allows are closed) and
    passed on to the other peers.
  - SIGHUP takes in what an admin tool appended to the file.
  - A timer closes members whose expiry passed.
- `cli/p2p_members.go`:
  - `ahto p2p ca init`: makes the CA key (`<id>.ca.key`) and the genesis entry, once, and
    prints the `ca:` line for every node's config.
  - `ahto p2p admit <peer id> [--name] [--role ...] [--expires 30d|720h|2027-01-31|RFC 3339]`
    and `ahto p2p revoke <peer id>`: sign an entry into the local log.
  - `ahto p2p network`: prints the CA, the fingerprint and the members with their state.
  - `ahto p2p publish [--to <multiaddress> ...]`: starts a short-lived client node and
    hands the log to the bootstrap peers, or to `--to`.
  - `ahto p2p psk [--out]`: writes a libp2p pre-shared key file once and never replaces
    one.
- `psk_file` on a network: only nodes that hold the key can start a handshake. libp2p's
  private networks work over TCP only, so a network with a psk listens on TCP alone by
  default, and `Validate` refuses a QUIC listen or bootstrap address next to it.
- `scripts/deploy.sh <user@host>`: sends this checkout to the demo server, builds there and
  restarts the service (atlas/studies/0007-demo-server.md). The host is an argument and is
  never written in the repository.

Found while building:

- `publish` returned before the receiver had taken the entries: the receiver's half-close
  arrived before its append. Fixed with the end mark and the result message above.
- Two exchanges with the same peer can run at once (the sync on connect and the one
  `publish` starts). One takes the entry in memory; the other sees it as a duplicate. The
  second could confirm before the first had written the file. Fixed: every exchange waits
  for the file write, and a write is skipped when the file already holds every entry. Seen
  as 1 failure in 4 runs of `TestMembers` on 2026-11-24, then 0 in 6.

Decided:

- The CA key stays where `ca init` ran. Nodes hold only the `ca:` public key in their config.
- The first time, the bootstrap node must already let the publisher in: copy the log file
  to it, or pin the admin node as its bootstrap peer (a `peers` entry no longer lets it in
  on a members network, 2026-11-26). After that, any live member can publish.
- A node that has only the CA and its bootstrap pins fetches the log from them and writes it
  to its own `p2p.dir`, so it can admit others after a restart without the bootstrap.
- `admission: members` with a `ca` now validates; without a `ca` it is refused with the hint
  to run `ahto p2p ca init`.

Proof: `go test -race ./src/p2p/ ./cli/` on 2026-11-24, and `go test -race -count=6
./src/p2p/` with no failure.

- `TestLog`: a duplicate, a changed entry, a fork, a gap, an entry from another chain, a
  wrong `prev`, a stranger's key, an unknown role, a revoke, an expiry, a save and load, and
  a load with another CA.
- `TestMembers`: B fetches the log from A, saves it, and lets in C, which knows only B; a
  stranger and an expired member are refused; an entry added on A reaches C through B; a
  revoke cuts B off A; an admin node publishes to A, and the entry is in A's memory and file
  when `Publish` returns.
- `TestPSK`: the same psk connects over TCP; a node without it cannot, even when the peer
  list names it.
- `TestP2PMembersCommands`: `ca init` twice, `admit` with roles and expiry, bad ids, roles
  and expiries refused, `revoke`, `network` output, `publish` to a live node that started
  from a copy of the log, `psk` once and refused the second time.
- `TestParseExpires` and `TestSettings` for the psk and CA validation.

Not built yet: the DHT, AutoNAT reporting, relay use and the gateway
service (chunk 3), the user docs (chunk 4). `ahto p2p status` was built on 2026-12-02, see below.

Superseded for the DHT (2026-11-30): see "Built: chunk 3, the private DHT" below.

## Built: chunk 3, the private DHT (2026-11-30)

Source read first: go-libp2p-kad-dht v0.43.1 (`dht_options.go`, `dht.go`, `rt_persistence.go`)
against go-libp2p v0.52.0; the module builds with it and did not move libp2p.

What was built, in `src/p2p/dht.go` and `node.go`:

- `Settings.DHT` (`dht:`, default on, `*bool` like the NAT keys). Off starts no DHT: no
  DHT protocol is served and `FindPeer` returns an error. `Status.Routing` is the routing
  table size; `ahto p2p status` (2026-12-02) does not print it yet.
- The DHT is private by construction: protocol prefix `/ahto/<network id>` (never `/ipfs`,
  so Amino is never contacted and its validators are never installed), no default
  bootstrap peers, and `BootstrapPeersFunc` reads the network's own Bootstrap list. Mode
  follows the settings: server node, DHT server; client node, DHT client.
- `RoutingTableFilter` and `QueryFilter` both call the gater's policy
  (`Policy.Allowed`), so no second peer list exists. The table filter only runs when a
  peer joins and kad-dht does not drop peers on disconnect, so `enforce()` (run by
  `SetPeers` and `ReloadLog`) also removes every disallowed peer from the table. This is
  the revocation hook; it was chosen over filtering on refresh because it acts at once.
- `libp2p.Routing` wires the DHT as the host's peer routing, and `Node.FindPeer(ctx, id)`
  is the explicit lookup. `connect` fills an address-less peer from the DHT first, and
  `Start` looks up (at most 16) live log members it is not connected to, in the
  background.

Not built: persisting the routing table. kad-dht only persists to a `Datastore`
(`ds.Batching`), and the repo has no file-backed one; `internal/atomicfile` writes whole
files, so persisting would need a datastore adapter, more than a few lines. The table
refills from the bootstrap peers on every start.

Found, not changed: the node's policy reads the v1 `Log`; `LogV2` is used only by the
identity code. The revoke test therefore uses v1.

Tests (`src/p2p/dht_test.go`, loopback): `TestDHTFindsMembers` (C knows only A, finds B
through the DHT and connects to it), `TestDHTAdmission` (a stranger is never in A's
table; a node of another network id with valid keys gets no DHT answer and enters no
table; a revoked B leaves A's table), `TestDHTOff`. Mutation: with the removal in
`pruneRouting` disabled, `TestDHTAdmission` fails with "b leaves a's routing table"; it
passes again with the line restored.

Later the same day, member dialing and the live run:

- The DHT routes peers only: `DisableProviders` and `DisableValues`, so no member can
  fill another's provider or value store. FindPeer needs neither.
- Member dialing runs from `goDialMembers`: after `Start`, each time the log gains
  entries (a node that joins with no log learns its members only from the fetched log),
  and on every `expire` tick (30 s), so a member not reached is tried again. Runs never
  overlap, and a change during a run makes it run once more. Members already connected
  are skipped.
- Live run on one machine, three processes on loopback, each with its own home and data
  directory: A the bootstrap node and CA, B a server knowing only A, C a client knowing
  only A. The first run failed: C logged "member not reached ... routing=0". `Start`
  dials the bootstrap peers and looks members up at once, but kad-dht adds a peer to its
  routing table only after identify, so the lookup had nobody to ask, and nothing
  retried until the log changed. Fix: `awaitRouting` waits (up to `DialTimeout`) for the
  table to hold a peer before the first lookup, and the expire tick retries. A second
  bug: `dialMembers` treated "the peerstore knows this peer" as "no address"; it now
  hands the member to `connect`, which fills the address itself. After both fixes C
  logs "member found through the DHT name=server-b routing=2" within a second of
  starting, and A and B log "member not reached ... routing: not found" for C, which is
  right: C is a client with no listen address.
- Tests: `TestDHTFindsMembers` also checks that `awaitRouting` refuses an empty table
  and passes once B is in A's table, and that C, cut off from B and then given a new
  log entry, dials B again (it fails without the rerun in `goDialMembers`).
- Next: the same run across two machines (a laptop and a separate test node on the
  demo host, on its own port and never the public demo service).

### Chunk 3 review follow-up (2026-11-30)

The review of the DHT pull request found six things. Each is fixed or answered here.

1. **Starvation.** `dialMembers` walked the log in order and stopped after 16 tries, so with
   more than 16 unreachable members the ones further down were never tried. Now
   `pickMembers` chooses: members never tried first, then those whose wait has passed,
   least recently tried first. Every member is tried within a bounded number of runs.
   `TestPickMembers`: 40 failing members are all tried within 3 runs. Mutation: with the
   ordering comparator returning 0, the test fails; it passes with the line restored.
2. **Misleading log line.** Every success logged "member found through the DHT", also for
   a member whose address the peerstore already held. `reachedMsg` now says "member
   reached" for a known address and "member found through the DHT" only after a lookup.
   It is unit-tested (`TestReachedMsg`), not asserted from the integration test's logs:
   which side opens the connection is a race there, so a log assertion would be flaky.
3. **Noise and load.** A server retried a client member, which has no address to dial, on
   every 30 s tick and logged each failure. A member not reached now waits 30 s, doubling
   after each further failure, up to 10 minutes (`dialTry`, `memberRetryMin`,
   `memberRetryMax`). The first failure logs at Info with the next retry; repeats log at
   Debug. A reached, revoked or expired member leaves `tried`, so it never outgrows the log.
4. **Binary weight.** Measured on darwin/arm64 with the release flags of `scripts/build.sh`
   (without the web UI): 148,037,170 bytes before the DHT, 150,701,698 after, +2,664,528
   bytes (2.54 MiB, +1.8%). The module graph grew from 156 to 175 modules (+19): kad-dht,
   kbucket, record, routing-helpers, go-cidranger, boxo, go-datastore, go-log/v2,
   go-ipld-prime, refmt, go-keyspace, sha256-simd, gopacket, logr, stdr, gonum and three
   OpenTelemetry modules (auto/sdk, log, metric). Accepted: discovery inside a network is
   chunk 3 of this plan, and `dht: false` keeps the code path off.
5. **Default on.** Kept on, because a member that knows only the bootstrap nodes otherwise
   reaches nobody else. Now documented in `docs/configuration.md` and the setting's doc
   comment: `dht: false` starts no DHT.
6. **Lookup wait on every run.** `awaitRouting` ran before the first try even when every
   member's address was known. It now runs only before the first member that needs a
   lookup, at most once a run.

The run took its candidates before waiting for the routing table, so it still dialed a
member that had connected to it during the wait. Each member's connectedness is now
checked again just before its try.

**Flaky tests on main (2026-11-30).** Repeated runs under `-race` fail now and then, on main
as with this change, so they are not caused by it. `TestMembers` 58 times: main failed 7,
this change 5; `TestDHTFindsMembers` timed out on "c fetches the log" on main as well. Two
causes, both older than the DHT dial loop:

- *"b fetches the log"* (also "c fetches the log" in `TestDHTFindsMembers`). A node that
  joins without a log asks for it only from the connectedness event of a connection it
  dialed. In the failing runs that sync never ran and nothing was logged, and nothing
  retries it, so the node stays without a log until its next new connection.
- *"got in"*. A peer the gater refuses sees the close only after the QUIC handshake.
  `connect` checks connectedness after identify, and sometimes checks before the close
  arrives, so `Start` returns nil for a refused node (`TestMembers` "got in",
  `TestPeerList` "a disabled peer got in").

The connectedness re-check above does not fix the first. Both are left for their own change: `Start` syncing the log
with each bootstrap peer it reached would give the joining node its log without the event
and turn a refusal into an error.

**Two-machine run (2026-11-30).** A bootstrap node on a separate host (its own process,
ports and data directory, never the public demo service, removed after the run), reached
from the laptop through a tunnel, and two nodes on the laptop, each with its own home and
data directory: B a server listening on TCP, C a client with no listen address. C's only
configured peer is the bootstrap node.

- **Log sync.** C logged "membership log updated entries=4" with the bootstrap node's head
  within a second of starting.
- **Discovery.** C logged "member reached name=mac-b routing=1" within a second. C was never
  given B's address: kad-dht's bootstrap walk asked the bootstrap node and filled C's
  peerstore with B's address, so the dial loop found it known and made no lookup of its
  own. The log line says so ("member reached", not "found through the DHT"), which is the
  distinction finding 2 asked for. The explicit lookup path is covered by
  `TestDHTFindsMembers`.
- **Client.** B logged "member not reached name=mac-c error=routing: not found fails=1
  retry=30s" once and was quiet after, as finding 3 intends: C has no address to dial.
- **Backoff on a real network.** Started C first and B 10 s later. C's walk brought a stale
  address for B, so the first try failed ("dial backoff", fails=1, retry 30 s). The next
  due run reached B ("member reached", 59 s after the failure, inside one 30 s expire tick
  of the wait).
- **Control.** C with `dht: false` logged "node up dht=false" and reached no member in 25 s.
## Built: Start trades the log and reports a refusal (2026-11-30)

Asked: fix the intermittent `src/p2p` test failures found while reviewing the private DHT.
Under `-race` they show on main as "b fetches the log", "c fetches the log" and "a disabled
peer got in" (`TestMembers`, `TestDHTFindsMembers`, `TestPeerList`).

Found, two causes, both older than the DHT:

- **The log trade was not tied to `Start`.** A node that joins with no log asked for it
  only from `watch()`, on the connectedness event of a connection it dialed, and nothing
  retried when that sync did not run or failed. `Start` returned before the log arrived,
  so a test (or a caller) that read the log next saw nothing, sometimes for good.
- **`connect` could report a refused dial as a success.** The gater refuses a peer that
  is not on the list after the security handshake, so `h.Connect` returns nil. The old
  check read `Connectedness` after identify, but the swarm removes a closed connection
  asynchronously, so under load the closing connection still counted as connected and
  `Start` returned nil for a refused node.

Built, in `src/p2p/node.go`:

- `connect` subscribes to `EvtPeerIdentificationCompleted` before the dial, remembers
  the connections it already had, and after the dial waits for identify on each
  connection to the peer. A connection counts only when it is still open and identify
  succeeded on it (or it predates the dial). Otherwise `connect` returns `errRefused`,
  which `Start` wraps with `%w`, so `errors.Is(err, errRefused)` holds through `Start`.
- `startSync` runs `Sync` with each bootstrap peer `Start` reached, bounded by
  `SyncTimeout`, before `Start` returns; a failure goes to `syncFailed` as before. With
  a membership log, `Start` therefore returns once each reached peer has traded entries.

Tests: the "fetches the log" checks in `members_test.go` and `dht_test.go` now assert
right after `Start` instead of polling. `TestStartRefused` starts a stranger 15 times on
each of quic-v1 and tcp against a node that allows only `b`; each `Start` must fail with
`errRefused`, and `b` must start cleanly.

Proof (darwin/arm64, Go 1.27.4, `-race -count=30` of `TestMembers`,
`TestDHTFindsMembers`, `TestPeerList`):

| Tree | Failures in 30 runs |
|---|---|
| main 4f685dc | 10: "b fetches the log" 3, "c fetches the log" 3, "got in" 3, "c connects to b directly" 1 |
| this change | 0 |

Mutation: with the new check replaced by the old `Connectedness` check, `TestStartRefused`
alone passed 3 runs of 15 tries on both transports, but the same 30-run comparison (with
`TestStartRefused` added) failed 9 times, 3 of them "a stranger's Start returned <nil>,
want a refusal" on quic-v1. The refusal race needs the parallel load of the other tests
to show; the restored check passes all 30 runs.

## Built: dial budget and the stale-address retry (2026-11-30)

Asked: two review notes left open by the private DHT follow-up. A member skipped because
nobody could be asked for its address used one of the 16 member dials of a run, and a dial
to a stale peerstore address should get one DHT lookup before the member counts as not
reached.

Found:

- **The budget counted skips.** `pickMembers` cut its list at `maxMemberDials` before the
  loop knew which members it would dial. With more than 16 members whose address is unknown
  and an empty routing table (a node that reaches no peer yet), those members filled the run
  and a member listed after them with a known address was not dialed.
- **The routing wait ran with no connection.** `awaitRouting` waited up to `DialTimeout`
  for a routing table that fills only from connections, also when the host had none.
- **The stale-address retry already exists.** The node's host is a routed host
  (`libp2p.Routing` wraps it with `routed.Wrap`). `RoutedHost.Connect` in go-libp2p v0.52.0
  (`p2p/host/routed/routed.go`, lines 111-140) dials the peerstore's addresses, and when
  that dial fails it calls `FindPeer` and redials once if the lookup returns an address it
  did not try. A second retry in our dial loop would duplicate it, so none was added.
  (Corrected on 2026-12-01: that lookup fails while the member is still in the routing
  table, so the node now makes the second dial itself. See "Built: the stale-address retry,
  second dial on what the lookup learned".)

Built, in `src/p2p/dht.go`:

- `pickMembers` returns every due member in its fair order; `dialMembers` counts a dial only
  when it starts one, and stops at `maxMemberDials` dials. A member skipped because the
  routing table stayed empty, or already connected, does not count.
- `awaitRouting` returns false at once when the host has no connection.
- `reachedMsg` says that the "member reached" line also covers a member found by the routed
  host's lookup after its known addresses failed.

Tests:

- `TestDialBudgetSkipsUnroutable`: 20 members with no address and no peer to ask, sorted
  before a reachable server; one run must reach the server.
- `TestDHTFindsMembers` gains a stale-address case: B is dropped, its addresses cleared and
  replaced with a dead one, and C must reach B again through the DHT. This guards the routed
  host's retry; it is go-libp2p behaviour, so there is no mutation of our code for it. The
  first version waited to see C drop B and then reloaded the log; in 10 runs under `-race`
  one timed out on the drop, because B's own dial loop still held C's address and
  reconnected first. The case now clears the address on both sides, calls `connect` itself,
  and starts over if anything reconnects the two before it dials. `go test -race -count=10
  ./src/p2p/` then passed with no failure (darwin/arm64, Go 1.27.4).

Mutations, each caught by `TestDialBudgetSkipsUnroutable`:

| Mutation | Result |
|---|---|
| `dials++` before the known-address check (skips count again) | times out, 2 of 2 runs |
| no-connection return removed from `awaitRouting` | times out, 1 of 1 run (the wait is 15 s, the check 10 s) |

## Built: members' last-known addresses across restarts (2026-11-30)

Asked: keep what the private DHT learned across a restart, so a node whose bootstrap peers
are all down can still reach the members it knew. The first plan was to persist kad-dht's
routing table through a file-backed datastore.

Found:

- **kad-dht persists no routing table.** In kad-dht v0.43.1 the datastore holds values and
  provider records only (`dht.go`, line 83: `datastore ds.Datastore // Local data`). The
  routing table is rebuilt from connections on every start, so a datastore would not have
  helped; it would also have brought a `ds.Batching` implementation the repo does not have.
- **The peerstore is in memory too.** A restarted node knows only its bootstrap addresses
  and the members' peer IDs from the log. With the bootstrap peers down it has no address to
  dial and nobody to ask.
- **What the node needs is small.** It needs one address list per live member, and the
  membership log already says who is a member.

Decided: a plain JSON file, `<id>.addrs` in `p2p.dir` next to the log and the key. No
database and no new dependency. Only live members are read or written, so the file cannot
admit anyone; admission still checks the log on every connection.

Built, in `src/p2p/addrs.go`:

- `Settings.AddrsPath(n)` is the file's path.
- `loadAddrs` runs first in `Start`. It adds each live member's saved addresses to the
  peerstore with a 24-hour TTL. It skips the node itself, members that are revoked or
  expired, peers not in the log, bad peer IDs and bad addresses. A missing file is a first
  start; an unreadable one is logged and ignored.
- `saveAddrs` runs after each dial run and on `Close`, before the host closes its peerstore.
  It writes each live member's peerstore addresses, sorted, or the last ones known when the
  peerstore holds none, so a member offline longer than the peerstore keeps an address stays
  in the file. A member revoked later leaves the file at the next save. The file is written
  atomically (`writeFile`, mode 0600 in a 0700 directory) and only when its content changed.
- `Start` now runs the member dial loop also when no bootstrap peer answered, so the saved
  addresses are dialed; it still returns the bootstrap error.

Tests, in `src/p2p/addrs_test.go`:

- `TestSavedAddrsReachMember`: A bootstraps B and client C; C saves B's addresses on
  `Close`, A stops, C restarts with A as its only bootstrap peer. `Start` returns the
  bootstrap error and C still reaches B from the file.
- `TestSavedAddrsLiveOnly`: a file with a live member, a revoked one, a stranger, the node
  itself, a bad peer ID and a bad address. Only the live member is loaded and saved; its
  address is kept after the peerstore forgets it; it leaves the file once revoked; an
  unreadable file is ignored and then replaced with valid JSON.

Mutations, each caught and passing again once restored:

| Mutation | Caught by | Result |
|---|---|---|
| no `loadAddrs` in `Start` | `TestSavedAddrsReachMember` | times out: C never reaches B |
| dial loop only when a bootstrap peer answered | `TestSavedAddrsReachMember` | times out the same way |
| non-live members loaded | `TestSavedAddrsLiveOnly` | the revoked member gets an address |
| no last-known fallback | `TestSavedAddrsLiveOnly` | the file empties once the peerstore forgets |
| no save on `Close` | `TestSavedAddrsReachMember` | an address learned after the last run is missing |
| non-live members saved | `TestSavedAddrsLiveOnly` | the revoked member stays in the file |

Left as is: when the file is deleted while the node runs and the addresses do not change, it
is written again only at the next change. The next restart then starts from the bootstrap
peers, as before this change.

## Built: the stale-address retry, second dial on what the lookup learned (2026-12-01)

Asked: `TestDHTFindsMembers` failed now and then in full runs of `./src/p2p/` on one core
under load. Make it pass every time.

Found, with the lookup instrumented (go-libp2p v0.52.0, go-libp2p-kad-dht v0.43.1):

- **The routed host's retry misses the case the test covers.** In 129 failed attempts, C
  still had B in its routing table (two peers in it), and the lookup returned
  `routing: not found`. Every attempt that passed had B already gone from the table.
- **Why the lookup says not found.** C's lookup for B asks the peers closest to B, and B is
  one of them, so the lookup dials B at its stale address. That dial fails, the query marks B
  unreachable, and `peerStoppedDHT` takes B out of the routing table (`query.go`, lines 431
  and 442). `constructLookupResult` (`query.go`, line 256) returns only peers that were heard
  from, waited on or queried, never unreachable ones, so `FindPeer`'s check for B in the
  result (`routing.go`, line 703) cannot match, and it returns `routing.ErrNotFound`.
- **The address was already there.** A's answer to the same lookup named B with its real
  address, and the query added it to C's peerstore (`maybeAddAddrs`, `query.go`, line 490,
  `TempAddrTTL`). `RoutedHost.Connect` only redials when `FindPeer` succeeds, so it returned
  its first error with the right address sitting in the peerstore.
- **Why the test passed most of the time.** A failed attempt takes B out of the table, and
  the next attempt's lookup then reaches A first. The test's 10 s retry window usually
  covered a second attempt; under load it did not.

Built, in `src/p2p/node.go`: `dial` wraps the routed host's `Connect`. It notes the
addresses the peerstore held before the dial and, when `Connect` fails and the node runs a
DHT, dials once more on the addresses the peerstore gained in the meantime. With none, it
returns the first error unchanged. `connect` uses `dial` on both of its paths.

Tests: the stale-address case of `TestDHTFindsMembers` now puts B back in C's routing table
before each attempt (a failed query takes it out) and requires the first attempt to reach B,
instead of retrying until one does.

Proof (darwin/arm64, Go 1.27.4, `GOMAXPROCS=1`, `-cpu 1`, `-p 1`, `nice -n 10`):

| Run | Result |
|---|---|
| `-count 30 -run 'TestDHTFindsMembers$'` | 30 of 30 pass, 6.4 s in all (about 0.2 s each; 0.3 to 1.4 s before, with an occasional timeout) |
| the same with `-race -count 10` | 10 of 10 pass, 5.0 s |
| `-count 2 ./src/p2p/...` | `p2p` ok in 28.4 s, `authority` ok in 129.5 s |
| mutation: `dial` returns the first error | 10 of 10 fail at once: "c does not reach b after a stale address: failed to dial" |

## Built: a refused node's Start fails every time (2026-12-01)

Asked: CI failed once on `TestMembers` with "<peer> got in" on the check that the bootstrap
node refuses a non-member and a member whose admit expired. Is it a hole (a refused node
gets a connection, the log or a call) or a test race? The same run logged "saving the log:
renameat ... no such file or directory".

Found (go-libp2p v0.52.0, quic-go v0.64.1, go-libp2p-kad-dht v0.43.1, read 2026-12-01):

- **Not a hole.** The bootstrap node's gater refuses at `InterceptSecured`. On QUIC the
  listener closes the refused connection ("connection gated") before the swarm adds it, so
  the refusing node never runs a stream handler for it: no identify, no log trade, no call.
  `connected(a, d)` stayed false in the failing run, and the refused nodes' logs are empty.
  The wrong answer is only the refused node's own `Start` result.
- **The race.** `New` starts kad-dht, whose routing table seeding dials the bootstrap peers
  at once (`seedRoutingTable` through `BootstrapPeersFunc`), concurrently with `Start`.
  When `connect` runs, that connection is already in the swarm, so `connect` counts it as
  "open before this call". quic-go fails the connection's streams first and cancels its
  context, which is what `IsClosed` reads, only when its run loop ends. In between, identify
  has failed and `IdentifyWait` has returned while `IsClosed` still says false, so the old
  rule "an old connection counts while it is open" returned nil.
- **Save after Close.** `handleSync`, the members stream handler, was not tracked by the
  node's wait group, so a sync that arrived during `Close` could save the log after `Close`
  returned. In a test that is after the temporary directory is gone, hence the renameat
  error. A real lifecycle bug: `Close` must mean no further writes.

Decided and built, in `src/p2p/node.go` and `src/p2p/dht.go`:

- `connect` counts a connection that predates the call only once the peer answers a ping
  on it (`answers`, a libp2p ping with `network.WithNoDial`, so it never dials). A peer that
  refused this node closed its side, so the round trip fails and `connect` returns
  `errRefused`. A connection identify completed on during the call still counts at once.
- `hold` counts a task in the node's wait group unless the node is closed, under the same
  lock `Close` sets `closed` with. `handleSync` runs under it and resets the stream once the
  node is closed. `goHeld` folds the three copies of "lock, check closed, start in the wait
  group" in `goSync` and `goDialMembers` into one; `goExpire` keeps its own lock for its
  run-once flag.

Tests:

- `TestConnectOldConnection` is deterministic: a host wrapper shows a connection the
  bootstrap node already closed as still open and identify as done, which is the CI state.
  `connect` must refuse it; on an admitted peer's real open connection it must succeed
  through the ping. Before the fix it fails every run ("returned <nil>, want a refusal").
- `TestNoSyncAfterClose`: a sync that reaches a closed node is reset, not answered. Before
  the fix it panics in the handler.
- `TestMembers` also checks that the refused nodes hold no log entry.

Proof (darwin/arm64, `-race -run 'TestMembers$' -count=200 -cpu 1,4`, 400 runs each):

| Tree | Failures |
|---|---|
| main 0737ff3 | 0 of 400 (176 s) |
| this change | 0 of 400 (314 s); `go test -race ./src/p2p/` ok in 27 s |

The flake is rare on a laptop (CI saw it once); the deterministic test is the proof that
the misreport is gone.

## Built: `ahto p2p status` (2026-12-02)

Asked in issue 283: the command that chunk 3 listed and docs/p2p.md still named as not
built. It is a client of the running gateway, with no new RPC: `ListNetworks` for the
networks, their peer IDs, shares and counts, then `GetSelf` and `ListPeers` for each. It
reuses `withGateway` (the same dial and local sign-in as `ahto agent` and `ahto decide`),
`newTable` and `printRecords`. Text prints the networks table and the peers table; csv the
networks table; json and jsonl each network with its `self` and `peers`. `--network` picks one
network. `GetSelf` is read only for json and jsonl. A network whose calls fail is shown with
its error (an ERROR column, or an `error` field), the others still print, and the command
exits non-zero. With p2p off the list is empty and the command prints that p2p is off and exits 0.
Nothing secret is in the three replies, so none prints. Test: `TestP2PStatus` in
cli/p2p_test.go over two networks. Live check on 2026-12-02: two networks on one gateway and
a second node dialing into acme, shown in the PR.

## Built: WatchPeers and ListMembers (2026-12-02)

Issue 280. RFC 0008 planned `WatchPeers` (a stream) and `ListMembers` on `P2PService`; PR 203
built `GetSelf`, `ListNetworks` and `ListPeers` and left these two. Neither name was in
`proto/` or `src/` on 2026-12-02. Both are in now, in `proto/ahto/p2p/v1/p2p.proto` and
`src/p2p/service.go`, with the same access as the other calls: the service is admin only in
`src/identity/authorize.go`, so no new rule was needed. REST, MCP and gRPC come from the one
proto; the SDK, the descriptor and the API catalog were regenerated with `mise run proto`.

- `ListMembers(network)` reads the membership log (`Log.Members()` in `src/p2p/members.go`),
  not `Peers()`, so a member that is offline, revoked or expired is listed. Each member has
  `live` (admitted, not revoked, not expired) and `connected` (in `Peers()` now). A network
  that does not admit by log answers with an empty list.
- `WatchPeers(network)` sends the connected peers, then the whole list again whenever it
  changes. The node compares once a second, the same way `base.WatchStatus` does, and ends
  when the caller goes away. Latency is left out of the comparison: it moves on every
  measurement and would send a message each tick. A poll was chosen over a hook into the
  libp2p event loop because the loop in `Node.watch` has one consumer and a second view of
  the connection set would be a parallel copy of `Peers()`.
- Both answer INVALID_ARGUMENT for an empty network and NOT_FOUND for one this node does not
  run.
- Tests: `TestServerWatchPeers` (a member that joins appears, one that leaves is gone, the
  stream ends on cancel), `TestServerListMembers` (an offline, a revoked and an expired
  member are listed; the connected one is marked) in `src/p2p/service_test.go`, and a member
  refused with 403 on both routes in `TestServeSignIn` (`cli/identity_test.go`).

## Built: invites for a psk network (2026-12-02)

Asked: issue 282 ("p2p: invites for a psk network"). `ahto p2p invite` refused a network with
a `psk_file`. Two answers were possible: wrap the key inside the invite, or say psk networks
never take invites.

Found (code at 12b2c4b2, read 2026-12-02): invites are one signed JSON line in
`cli/p2p_invite.go`, offline and stateless, valid until `expires`; nothing records that one
was used, so no invite kind is single use. The CA's signature covers the whole invite. The
fingerprint is derived from the genesis entry that the invite carries, so it is not a secret.
`cutIfDenied` in `src/p2p/node.go` is the only allow check and is not touched: the psk is a
transport layer below it, and an admitted peer must still be in the membership log.

Superseded 2026-12-03 (issue 374): the sealed invite below was removed; the psk now travels as a grant sealed to the joiner's node key (see "Design: the psk wrapped to the joiner's node key"). The text stays as the record of what was built then.

Decided: wrap the key, in the same invite type. A new `psk` field holds the key sealed under a
one-time code (HKDF-SHA256 of the code, bound to the network id, then AES-256-GCM). The code
is 128 random bits printed as `code:` and sent apart from the invite, so the invite alone, a
log of it or a chat history of it does not give the key. The `psk` field is inside what the CA
signs. Expiry is the only limit on reuse, as for every invite; a psk invite defaults to 1h
instead of 24h. A single-use token would need a node that remembers spent invites, which the
offline design has no place for, so it is not added. Why not the key in the clear: the invite
is long lived text that gets pasted and stored; one more secret sent apart costs the admin one
line.

Limits of the seal, stated plainly. The code is not bound to the joiner: the joiner has no key
when the invite is made, and it needs the psk before it can connect. A holder of the invite
and its code before expiry gets the psk, reaches the pnet layer even before admission, and the
psk cannot be revoked per node, so rotate the psk if an invite and its code leak. A design that
wraps the psk to the joiner's node key after admit is a follow-up, as are single-use invites.

Review changes (2026-12-02): the code is no longer only a `--code` flag, which shows in `ps`
and shell history. `join` also reads `--code-file <path|->` (`-` is stdin) and the
`AHTO_JOIN_CODE` environment variable, and the hint printed by `invite` names the file. A
psk network's `invite` now refuses a quic `--bootstrap` address with the same check as the
settings validation (`p2p.CheckTCPBootstrap`).

Built: `nodeInvite.PSK`, `sealPSK` and `openPSK`, `--code` on `join`, and `writePSKFile`
shared with `ahto p2p psk` (it was inline there). `join` opens the key before it saves
anything, writes the key file, then the settings, and removes the file if the save fails.
Tests in cli/p2p_invite_test.go: `TestP2PPSKInvite` (valid join, no code, wrong code, a second
join, expiry, the key absent from every output, the saved settings and the invite body, and a
seal that does not open under another network id). Before the change the test does not build
(no `PSK` field, no `openPSK`) and the old `TestP2PInviteRefuses` asserted the refusal. Run
against the old code, the invite step fails with: `p2p: network acme uses a pre-shared key; an
invite cannot carry it, so copy the psk file and the config by hand`. New tests:
`TestP2PJoinCodeSources` (file, stdin, env, flag, file over flag, missing file) and
`TestP2PPSKInviteRefusesQUICBootstrap`.

Live check, 2026-12-02: two gateways on ports 18329 and 18330, all data in a worktree folder.
The admin made the psk and the invite; a wrong code was refused and wrote nothing; the right
code wrote the same key file (0600) and `psk_file: acme.psk`; a second join was refused; after
`admit` both gateways showed one member and one connected peer over the psk; the key appeared
in no log, output or settings file.

## Built: an invite admits one node (2026-12-03)

Asked: issue 361 (an invite can be used more than once, with 375 folded in): a second use must
be refused, also after a restart and with more than one admin.

Found (code at 8351cf15, read 2026-12-03): an invite is offline and stateless, and `join`
runs on the joiner's machine without contact with any admin, so no join can be refused at the
moment it happens. The only place an admin signs something per node is `admit`, and the
membership log is already the state every admin shares: it is a file, hash-chained, merged by
`Log.Merge`, replayed on every load, and checked by `Log.check` on each entry.

Decided: the spent state is the log. Each invite carries a random 128-bit `id` (inside what
the CA signs). `ahto p2p join` prints it in its admit hint. `ahto p2p admit --invite <id>`
puts it in the admit entry (`Entry.Invite`, signed), and `Log.check` refuses an admit that
names an id another peer was admitted under (`ErrInviteSpent`). The same peer under its own
invite may be admitted again (rename, roles). Because the check is in `Log.check`, it holds
for a log loaded after a restart and for a second admin that merges the log. Why not a new
store: a separate spent-list would need its own replication and its own signature; the log has
both. Why not refuse at join: it has nobody to ask offline; an online check would need a
bootstrap peer to keep the state, which is the same log.

Limits, stated plainly. `--invite` is optional on `admit`, so an admin who omits it spends
nothing (an admit with no invite stays valid, for admins who add a node by hand). Two admins
who admit two nodes under one invite at the same moment fork the log at one index; fork
detection (`ErrFork`) already turns that into an incident, and the later merge is refused.
Invites made before this change have no id and cannot be spent. The join itself still writes
the node's settings and, for a psk invite, opens the psk: a leaked psk invite and its code
still gave the psk to the holder. Issue 374 closed that: the invite no longer carries the
psk (see "Design: the psk wrapped to the joiner's node key", below).

Built: `nodeInvite.ID`, `--invite` on `admit`, `Entry.Invite`, `Log.spent`, `ErrInviteSpent`
in `src/p2p/members.go`. Spec: `InviteUsedOnce` moved from the window `InviteJoin.twice.cfg`
into `InviteJoin.cfg` as a kept invariant (the admit action refuses a second node under an
invite); `mise run spec:check InviteJoin` passes. Tests: `TestLogSpendsAnInvite`
(src/p2p/members_test.go: second peer refused, same peer allowed, fresh invite allowed,
refused again after the log is saved and loaded) and `TestP2PInviteAdmitsOnce`
(cli/p2p_invite_test.go: two nodes join with one invite, the first admit lands, the second is
refused and absent from the log; each command reads the log file again, as a restart does).

## Design: the psk wrapped to the joiner's node key (issue 374, 2026-12-03)

Asked: after the admin admits a node, wrap the psk to that node's key so only it can open it,
and the invite carries no psk. Open: a node with no psk cannot connect to anyone, because the
pnet layer needs the psk before the first byte, so how does it reach an admin?

Found (2026-12-03): pnet (`src/p2p/node.go`) wraps every TCP
connection; a peer with no psk fails the handshake, so no libp2p protocol can carry the key.
Node keys are ed25519. The log already carries the node's peer id from `admit`, so the admin
knows the key the psk would be wrapped to. Wrapping needs an ed25519 to X25519 conversion (or
the node making a separate X25519 key at join), which the standard library does not do.

Options.
1. A side door outside pnet: a small plain-TCP or HTTPS endpoint on the bootstrap node where a
   joiner posts its node key and polls for its wrapped psk. Adds a port that answers anyone,
   which is what a psk network is meant to avoid, plus a store for pending requests on the
   admin, and a rate limit. Most automatic; weakens the reason for the psk.
2. Put the wrapped psk in the membership log (an admit field). The log reaches a node only
   over connections, and the node cannot connect without the psk. Does not work alone; it only
   helps with a second channel, so it reduces to option 3 or 1.
3. Hand it back through the channel the invite used, no network. `join` makes the node key and
   prints the peer id and the node's public key; the admin runs `admit <peer id> --grant`,
   which prints a short text with the psk sealed to that key (X25519 ECDH, HKDF, AES-GCM, the
   same primitives as `sealPSK`); the node runs `ahto p2p join --grant <text>` (or a
   `grant` command) and writes the psk. The invite carries no psk and no code. A leaked invite
   gives nothing; a leaked grant opens only on the node it was sealed to. One more round trip
   by hand, the same cost as today's code.
4. Keep the sealed invite and rely on single use (issue 361) and the 1h default. Cheapest. A
   leaked invite and code still give the psk once before the admin sees it, and nothing
   notices.

Recommendation: option 3. It needs no open port and no new store, reuses `sealPSK`'s
primitives and the admit flow, and removes the psk from the invite. Option 1 is for later if
the hand round trip proves too slow for fleets.

Limit, stated plainly: the psk is one key for the whole network, so wrapping it to a node does
not make it revocable per node. A revoked node that still holds the psk keeps the pnet layer
until the psk is rotated. Wrapping fixes who can obtain it, not who can keep it.

Built (2026-12-03, issue 374). Option 3, as recommended.

Flow. `ahto p2p join <invite>` on a psk network makes the node key and, beside it, a node-held
X25519 key (`<node key>.x25519`, 0600, stdlib `crypto/ecdh`, no new dependency), and prints
the peer id and the X25519 public key (the grant key). The admin runs
`ahto p2p admit <peer id> --grant <grant key>`, which prints a grant. The node runs
`ahto p2p join --grant <grant>` and the psk is written. The invite carries no psk and no code.

The grant (`cli/p2p_grant.go`). The psk is sealed to the grant key: X25519 ECDH with an
ephemeral admin key, HKDF-SHA256 (salt = ephemeral public key plus node public key, info =
`ahto/p2p-grant-psk/v2`, network, peer id, admit index, admit hash, expiry), AES-256-GCM with
the same fields as additional data. The CA signs the whole grant under its own domain string
`ahto/p2p-grant/v2`. Binding and freshness (2026-12-03): the first version bound only network and peer,
so a revoked node could still open an old unopened grant. The grant now carries the index and
hash of the admit entry it follows and an expiry (default the invite TTL, 24h, `--grant-ttl`,
at most 168h), signed and in the seal. `join --grant` refuses an expired grant. When the
node's log has reached that index, the entry must be an admit of this peer with that hash and
the peer must be live in the log (not revoked or expired); a log that has only the genesis
cannot check, so a revoke the node has not yet seen does not stop it. The check is as fresh as
the node's log, and the expiry is the bound on the rest. The grant version is 2 (the format
was never released). The node checks the signature against the CA in its own settings, never
one carried by the grant, then the network, then that the grant names its own peer id, then
opens it. There is one AES-GCM path (`gcmSeal`, `gcmOpen`); the old `sealPSK` and `openPSK`
were folded into it, and no second sealing path exists.

Decided: the old sealed-psk invite (the `psk` field and the one-time `code`) is removed,
because nothing else used it. An old invite gets a clear error that names the new flow
(`admit --grant`, `join --grant`). Keeping it would leave the leaked-invite-plus-code hole
this issue is about.

Remaining limit, stated plainly: the psk is still one key for the whole network. Wrapping it
to a node fixes who can obtain it, not who can keep it; a revoked node that holds the psk
keeps the pnet layer until the psk is rotated.

Core functions for the gateway (no printing, no exit): `cli.AdmitGrant` (seal and sign for an
added admit entry) and `cli.JoinGrant` (open, check and write the psk file).

Tests (`cli/p2p_invite_test.go`; each fails on the old tree, where `makeGrant`, `openGrant`
and `grantDomain` do not exist and the invite still has `PSK []byte`):
`TestGrantOpensOnlyOnItsNode`, `TestGrantRefusesBadSignatureAndTampering`,
`TestP2PPSKInviteCarriesNoKey`, `TestP2PGrantFlow` (a grant for B used on C is refused and
writes nothing), `TestP2PJoinRefusesTheOldPSKInvite`, and the domain-prefix test extended
with the two new domains. Mutation proof: with the signature check removed
`TestGrantRefusesBadSignatureAndTampering` fails; with the peer check removed
`TestP2PGrantFlow` and `TestGrantOpensOnlyOnItsNode` fail. Hold-2 tests: `TestGrantExpires`,
`TestCheckGrantLog` (genesis-only log passes, wrong index, wrong hash, after revoke refused),
`TestP2PGrantAfterRevokeAndExpiry` (admit, revoke, log copied to the node, `join --grant`
refused, no psk file; a ttl over 168h refused), and "index", "hash", "expires" added to the
tamper table. With the expiry check, the log check and the AAD binding removed, the first
three fail.

Spec. `atlas/specs/InviteJoin.tla` gains `Grant` and `OpenGrant` and the invariant
`PskOnlyToAdmittedNode`; `InviteJoin.cfg` keeps it (`Bound = TRUE`). The window
`InviteJoin.unbound.cfg` (`Bound = FALSE`, a grant that opens on any node) expects it
violated, so a change that drops the binding check fails the spec. Hold 2 adds the constant
`Checks`, grants as records (node, admit index, deadline), the invariant `GrantOpenedFresh`
(every grant opened was unexpired and the node's own log showed no revoke) and the window
`InviteJoin.nocheck.cfg` (`Checks = FALSE`), which expects it violated. It replaces the old
`InviteJoin.psk.cfg` window and the stale `NoInviteForPsk`. `mise run spec:check InviteJoin`
passes. Bounds (2026-12-03): two nodes, `MaxTTL = 1`, `MaxTime = 1`, `MaxLen = 3`, in all three
configs. The main run is 214,703 distinct states in 14 s; `nocheck` 4,340 distinct (violated) and
`unbound` 1,884 distinct (violated), each about 1 s. With the bounds at 2 the main run was
5.1M distinct states and 362 s, over the CI limit of 120 s.

Stale log (2026-12-03, review hold 2). `checkGrantLog` passes when the joiner's log is shorter
than the grant's admit index (`cli/p2p_grant.go`), so a node that has not seen a revoke still
opens its grant. Decision: this is not a hole, because the psk is not the revocation boundary.
The connection gater refuses a revoked peer on every dial and every secured connection
(`Policy.Allowed`, `src/p2p/gater.go`, called from `InterceptPeerDial`, `InterceptAddrDial` and
`InterceptSecured`), a v1 or v2 log that names the peer deciding even for a pinned bootstrap
peer; a sync stream is checked again per stream (`TestSyncChecksAccessPerStream`). Revoke does
not rotate the psk, and one psk serves the whole network, so the psk never kept a revoked node
out; the log does. A revoked node that obtains the psk through a stale grant therefore gains
only the pnet handshake, which the gater then refuses. Proof: `TestRevokedNodeWithPSKIsRefused`
(`src/p2p/members_test.go`): two nodes with the same psk, the log revoking the joiner, and the
joiner's `Start` fails and the admin holds no connection to it. With the gater's log check
changed to let a named peer through (`return live || named`) the test fails on both
assertions. The grant's own log check stays as an early, kinder refusal for a node that does
have the log.

Live check (2026-12-03, loopback, three data dirs, ports 18323 to 18325): `p2p invite`,
`join` on B and C (each printed a peer id and a grant key), `admit --grant` for each, then
`join --grant`. B's grant used on C was refused ("sealed to peer B ... opens on that node
only") and wrote no psk; B's grant on B and C's on C wrote identical 0600 psk files. The
admin and B ran `ahto serve`; B connected over the psk transport and took in the admin's
4-entry membership log. A psk in settings before the file exists does not stop `serve`.

## Built: a revoke taken in by a save cuts at once (2026-12-03, issue 408)

Asked: `TestMembers` timed out in CI at "a cuts b off" (10s), twice on one run, never on a
quiet machine.

Found: `saveLog`, which every sync runs, first merges what an admin tool appended to the
log file. It merged silently. If that save ran between the admin's file write and
`ReloadLog`, `ReloadLog` saw zero new entries and skipped `changed`, so nothing enforced
the revoke until the 30 second `expire` tick. A real product race, not a test wait: an
admin who appends a revoke and sends SIGHUP could leave the peer connected for up to 30s.
Reproduced on demand by calling `saveLog` between the file write and `ReloadLog`
(`TestMembersRevokeTakenInBySave`, failed 3 of 3 before the fix).

Decided: the save reports how many entries it took from the file and, when any, runs
`changed` (enforce, dial members, sync peers), the same path as a sync or a reload. No
timeout was raised.

## Risks

- The membership layer is our own security code.
  - Keep it small: ed25519 from the standard library, a fixed binary encoding, no parser
    beyond it.
  - Fuzz the entry decoder.
  - Run a security review before any outside organization uses it.
- The CA key is the whole trust of a network. It is kept offline, and delegated admin keys
  can be revoked. Threshold signing is the later answer.
- A member is trusted with what its roles allow. A compromised member can:
  - see other members' addresses;
  - read whatever `rpcs.allow` exposes;
  - spam the DHT within the resource limits.
  Revocation is the remedy, and it spreads as fast as the log does.
- quic-go ships DoS fixes several times a year. The module check before each commit covers
  it.
- Corporate firewalls often block UDP. TCP on the same port is always listened on, and the
  relay works over TCP.

## Not in this plan

- A public network open to anyone.
- Consensus, a ledger or tokens. The log has one signer, the CA, so it needs no consensus.
- Browser peers (WebTransport, WebRTC).
- User accounts or authentication on the gateway.
- Sharing the lake or rpcs between nodes (chunk 5) and links between organizations (chunk 6),
  beyond the design above.

## Next: several networks per node (2026-12-01)

RFC 0034 lifts "one network for now": a node may be in several organizations at once, each
with its own host, key and listen addresses, and says per network what it shares (`share`,
default nothing).

## Windows test build (2026-12-04, issue #798)

Asked: `go test ./cli` on Windows failed on `TestP2PServeReloadsPeers`. Found: the issue
names a `sendReload` stub, but no such name exists. The real cause was
`syscall.Kill(os.Getpid(), syscall.SIGHUP)` in `cli/p2p_test.go`; `syscall.Kill` does not exist
on Windows, so the test package did not compile there. Decided: follow the package's own
split (`serve_background_unix.go` with `//go:build unix` and a Windows twin). While this
branch was open, main landed the same split as `sendReload` (`cli/reload_unix_test.go` and
`cli/reload_windows_test.go`), so the merge of main (2026-12-04) dropped this branch's own
`sendHUP` pair and uses `sendReload`. What stays here: the test skips on
`runtime.GOOS == "windows"` with a reason, as `TestRunUpgrade` does, because the Windows
`sendReload` stub only returns an error. No other `cli` test uses `syscall.Kill`. Not changed: the server's
SIGHUP reload, and `.github/workflows/windows.yml` (#786).

## One lock for the members log file (2026-12-07, issue 1081)

Found: a node's `saveLocked` read the log file, merged, and renamed its own copy over it. An
admin command that wrote the file between the read and the rename lost its entry (seen as a flaky
`TestMembers` "a cuts b off", 7 of 200 runs under load). The admin writers had the same shape:
`signEntry` (admit, revoke, the gateway's AdmitMember), `ca init` (genesis) and `join` (the
genesis of a joined network) each read the file, then wrote it back with no lock.

Decided: every writer of `<id>.members` takes one exclusive lock around its read, merge and write
(`p2p.WithLogLock`), and the node's save is `Log.SaveMerged`, the one read, merge and write.
The lock is on a sidecar file, `<id>.members.lock`, because the rename that replaces the log
would drop a lock held on it. The lock is the lake's flock (unix) and LockFileEx (Windows)
code, moved from `src/lake` to `src/filelock` so `p2p` does not import the lake and its
database; the lake, the bundle fetch and the agent key lock use that one package. Admin writers
read the file under the lock and add to what they read, so they merge and never overwrite.
flock queues no waiter, so a writer that locked again at once could starve one that waited (the
race test timed out after the 30 second wait, 3 runs in 30 under load). `filelock.Lock` now polls
after 1 ms, doubling to a 20 ms cap with random spread (it was a fixed 100 ms), and a log writer
pauses 5 ms after it released the lock so a waiter takes it first. The lake, the bundle fetch and
the agent key get the shorter poll too. `TestLogFileWritersLoseNothing` races the node's save
(with a pause between saves, as a node has) against admin writes and fails without the lock. Not changed: readers (`ReloadLog`, `LoadLog`) take no lock, because the file is replaced
by rename and a reader sees a whole old or a whole new file.
## Test note: the admin's file write can be lost to a node save (2026-12-07)

Main CI on 714db9f7 failed `TestMembers` at "a cuts b off" once in 40 runs. With GOMAXPROCS=2 and
six test processes at once it failed 7 of 200 runs. In every failing run `ReloadLog` added 0
entries: the test (playing the admin tool) wrote the revoke over the log file, and a sync-driven
`saveLog` of the node, which had read the file just before, renamed its older copy over it. So the
revoke was never in the node and nothing was there to cut. The node already takes in an entry a
save finds (issue 408, `TestMembersRevokeTakenInBySave`); the lost write is the window between that
save's read and its rename. Decided: the test writes and reloads again until the node holds the
entries (`adminSave`, on `testwait.Eventually`), as an admin re-running a command would. After the
change: 0 of 200 fail. The cross-process window itself is a product gap (an admin append can be
lost to a node save); the section above closes it with a file lock.

## Test note: TestRenewalKeepsLeases under CPU starvation (2026-12-07, issue #1086)

Asked: `TestRenewalKeepsLeases` (`src/p2p/authority/guardian_test.go`) failed with "lost its
lease during the renewal" on an unmodified main when the machine was starved. It must prove that
renewal keeps a lease while the cluster is healthy, and must not fail on the scheduler. The lease
semantics in `lease.go` stay as they are.

Found: the test used the fast test cluster (150 ms Raft timeouts, 2 s lease term). On a starved
scheduler the leader flaps, renewals miss L/2 and the lease lapses by design. Recipe: GOMAXPROCS=2,
6 processes at once, 15 runs each, `-race`, load average 25 to 35, 2026-12-07. Main: 47 of 90 runs
failed (22 "lost its lease", 17 "a leader" timeouts, 3 "a lease under epoch 1", 3 "a lease under
epoch 2", 1 enqueue timeout, 1 wrong epoch). Debug prints on the remaining failures after the
cluster change showed a follower whose view of the leader turned empty with no change of Raft
term, and in one run a renewal stream that hung to its L/4 deadline while the process itself was
not stalled. Neither is a renewal that should have succeeded, so no product bug was found.

Decided and built, test only:

- The test runs on the existing real cluster (`clusterOf(..., true)`: Raft defaults, `LeaseTerm`),
  so one flap of 150 ms timeouts no longer costs a lease. The watch window and setup waits use
  `LeaseTerm`; the epoch-2 wait is `testwait.Eventually`.
- A lapse counts as a failure only under a steady leader. The watcher notes any member whose view
  of the leader is not the proposing leader, and the test notes a Raft term change. Either one
  turns the lapse into a skip that names the cause. A lapse under a steady leader still fails, and
  says how far into the window it happened and the longest stall of the process.

After the change, same recipe: 4 of 90 failed and 4 more skipped (a lapse with no steady leader).
Other load levels gave 0 and 9 of 90 on the way, so the figure follows the machine load. The
remaining failures lapse under a steady leader view at a tiny process stall; they are not
explained and are filed as a follow-up. The test now takes about 18 s.

## Test note: lapses under a steady leader come from slow log fsyncs (2026-12-07, issues #1094, #1095)

Asked: find out whether the remaining `TestRenewalKeepsLeases` lapses (about 4 in 90 under load,
leader view steady, a renewal stream hung to its L/4 deadline) and the `TestLeasePartition`
failure ("the majority lost its lease") are a product bug in `Lease.run`, `Layer.cut` or
`Layer.redial`, or starvation.

Found (timing logs, not committed; GOMAXPROCS=2, 6 processes at once, `-race`, load average 20 to
45, a macOS development machine):

- `cut` takes microseconds and `redial` clears a map entry; no lock is held across network I/O in
  `Lease`. `run` retries after L/16, `ask` and `applied` each wait at most L/4, so one hung round
  plus its retry fits inside the L/2 left, as designed.
- In the lapsing runs the leader's `Barrier` took 2.3 to 3.4 s, while the process stall was under
  120 ms. The `Barrier` timeout bounds only the enqueue, not the commit. The commit waits for two
  `Store.StoreLogs` batches (leader, then follower), each ending in `f.Sync()`, and the logged sync
  times in the same runs were 0.5 to 1.6 s (15 of 17 over 50 ms in one batch). Three stores share
  one disk in the test process. The follower's stream then hit L/4 (2.5 s), the retry started late,
  and the lease ran out at L.
- With the log sync turned off in a scratch build, the same recipe lost 0 leases in 60 runs; with
  it, 3 in 78 lost one (4 of 90 reported in #1094).
- `TestLeasePartition` on the fast cluster (150 ms timeouts, L = 2 s, so a round gets 500 ms) cannot
  hold a round across one 0.9 s fsync, and under this load it mostly fails to elect at all
  (76 of 90 runs before the change, "a leader" timeout at the first election).

Decided: no product bug. A lease is signed only after a committed `Barrier`, so a commit that
takes longer than L/4 costs the round; that is the lease rule, not a defect, and a slow disk or
scheduler is outside what the lease can fix. Changing the L/4 or L/16 constants was not proven
useful and is left alone.

Built, test only: `syncLog` is the one call that syncs an appended log batch; the package's
`TestMain` swaps it for a no-op so the disk is out of the commit path of the lease and Raft tests,
and `TestStoreSyncsEachBatch` proves the Store still syncs every batch through it. `TestLeasePartition`
runs on the real cluster (`clusterOf(..., true)`, Raft defaults, `LeaseTerm`), as `TestRenewalKeepsLeases`
does since #1096. `TestLeasePartition` also skips, naming the cause, when the majority's lapse follows a Raft term
change or a member that lost sight of the new leader; a lapse under a steady leader still fails.
A lapse under a steady, unstarved cluster still fails both tests.

After the change, same recipe (3 loops on the old binary and 3 on the new at once, so the load is
the same): `TestLeasePartition` lost the majority lease in 4 of 45 runs before and 1 of 38 after
(that run, before the steady-leader skip was added). The fast cluster failed 76 of 90 runs of an
earlier batch at a load average of 45, at the first election. For `TestRenewalKeepsLeases` the
counts are small: 0 of 15 before and 0 of 17 after at that load, against 3 of 78 earlier with the
sync and 0 of 60 with it off; they show the direction, not a rate. `go test -race -count=3
./src/p2p/authority/` passes at a load average of about 20. One earlier package run failed
`TestLeaseFailover` (a leader after 1.02 s, limit 1 s) under the same load; that fixed limit is a
separate flake, filed as a follow-up.

Hand-rolled poll loops left as they are (none sits in a test touched here): `lease_test.go:377`
and the `measureFailover` loop; `transport_test.go:215` (`converge`), `:299`, `:403`, `:506` and
`:511`. Each is a candidate for `testwait.Eventually` when its test is next changed.

## Continued in RFC 0049 (2026-12-11)

Chunk 5 is split in RFC 0049: state people create moves as signed operations (phase 2), lake files move by SHA-256 under a signed manifest from publishers only (phase 3, its own RFC).

## Only a member node gets repositories (2026-12-17)

Asked (issue 1752): a node admitted only as relay or bootstrap is a live member, and a path that checks liveness and the share list would give it repositories. Found: `Shares.Allows` knows no peer, and the roles of a node are read only by the relay ACL; no peer path serves repositories yet, so the gap is latent (Study 0122). Decided: the role check sits in the one share rule, `Shares.AllowsNode`, which needs the member role in the membership log (v1 and v2) as well as the share; chunk 5 paths, and every later path that hands out repository data, call it (ADR 0084). Built: `Policy.memberNode`, `Shares.AllowsNode` and its tests.

Added the same day on review. The network comes from the policy (`Policy.network`, set by `NewPolicy`), not from a second argument, so one network's policy cannot be asked for another's share. Decision (lead): a node with the `client` bit never gets repository data over peer paths; a phone is admitted as `member` plus `client` (`withClientRole`) and reads through the phone link under its own credential, so `AllowsNode` refuses the client bit. The v2 log decides first, so a node v2 names relay-only is refused even when v1 says member. Every stream protocol a node serves is listed in `StreamProtos` with whether it carries repository data; a handler is registered only through `ServeStream` (protocols that carry none) or `serveRepos` (those that do, whose handler is given `AllowsNode` and no other way to ask the share list), and a test fails for a name that is not listed. No listed protocol carries repository data today. The key of a relay and bootstrap node is no credential: it cannot sign in, get a session or pass Authorize (test in src/identity).

## Bootstrap peers are tried again after Start (2026-12-20, issue 1904)

Asked: a node that started while its bootstrap peer was down stayed without it until a restart (Study 0134). Decided: the dial loop that already re-dials log members on each expire tick (`goDialMembers`) first runs `dialBootstrap`, which dials every bootstrap peer not connected, each after a wait that doubles from `EnforceEvery` (30 s) to 2 minutes (`bootRetryMax`), reusing `dialTry` and the `nd.dialing`/`nd.redial` guard. A connected peer costs one connectedness check; a dropped bootstrap connection is dialed again the same way. A reached peer trades entries (`startSync`) as in Start. The relay reservation needed no change: AutoRelay (`relayClientOption`) keeps its own candidates, backoff and re-reservation, and reads the same bootstrap addresses through `relayEntries`.

Added later the same day (second half of issue 1904): a lab test (`TestRelayReservationRenewedAfterLinkDrops`) closes a running node's connections to its relay and sees a new reservation and a working circuit without a restart; it passes on main, so the code is unchanged (Study 0134).


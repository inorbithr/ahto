---
kind: adr
number: 95
title: A relay client looks for a relay until AutoNAT says the node is public
status: accepted
date: 2026-12-21
public: true
summary: "With nat.relay_client on and reachability left to AutoNAT, a node starts looking for a relay at once, as if its reachability were unknown, instead of waiting for AutoNAT to say private. AutoNAT's own answer replaces that start; public stops the search. A node behind NAT with one or two peers never gets an answer from AutoNAT, so before this it never reserved a relay slot and could not be reached from outside its network."
---

Diagram: art-ea0c47afa4910a11fec4

## Context

go-libp2p's autorelay starts looking for relays only on a reachability event. AutoNAT sends that event once enough
peers have dialled the node back. A node in a container behind a home router, in a network of one or two other nodes,
never collects enough answers, so its reachability stays unknown and autorelay never starts. The operator turned the
relay client on precisely because the node is not reachable, yet it held no reservation and a phone on mobile data could
not reach it (RFC 0051, section "Relay reservation visible on the node", 2026-12-21).

## Decision

When `nat.relay_client` is on and `nat.reachability` is `auto`, the node emits one stateful `Unknown` reachability
event at start (`startRelayFinder`, `src/p2p/relay.go`). autorelay then looks for the network's relays (the relay-role
members of the membership log) while AutoNAT has no answer. AutoNAT's own answer replaces the start: `private` keeps the
search, `public` stops it. A relay-role member added to the log later is taken up by the next peer-source call, with no
restart. Each change of the held relays is logged once at INF (held, lost, refused).

## Alternatives

- `libp2p.ForceReachabilityPrivate()` when the relay client is on: simpler, but it keeps a node that is in fact public
  on relays for good, and spends relay capacity it does not need.
- Ask the operator to set `nat.reachability: private`: correct for this case, but the failure is silent, and the
  default would still never reserve.

## Consequences

- A relay client behind NAT reserves within seconds of start, and logs it.
- A public node with the relay client on may hold a reservation briefly, until AutoNAT answers public.
- The relay sees one more reservation request per relay-client node at start; it is bounded by its own limits and ACL.

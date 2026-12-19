---
kind: adr
number: 93
title: Node stats name the network by the invite and membership fingerprint
status: accepted
date: 2026-12-19
public: true
summary: "A node that holds a v1 membership log and a v2 identity log has two fingerprints. The signed stats document, `ahto node stats verify --fingerprint` and the ListNetworks match all use the first: the v1 genesis hash, else the v2 one on a node with no v1 log (Node.fingerprint). The sign-in fingerprint stays in sign-in challenges and is printed under that name."
---

## Context

PRD: 0005
Implements: RFC 0037
ADR: 0092

Issue 1851. The stats document of RFC 0037 carries "the bare hex that `p2p` already answers for a network". On an identity node (`authority.member`) the collector took `identity.Service.Fingerprint`, the v2 genesis hash that sign-in challenges name, while `ListNetworks` (which `node stats verify` matches by) and `--fingerprint` use `Node.fingerprint`, the v1 hash first. On a node with both logs the three disagreed, so `verify` could not find the network from the document's own fingerprint.

## Decision

1. One fingerprint names a network in stats: `Node.fingerprint` (v1 genesis hash, else the v2 genesis hash when the node holds no v1 log). It is what `ahto p2p network` prints as `fingerprint`, what invites carry and what ListNetworks answers.
2. The stats collector asks the p2p server for it (`Server.Fingerprint`, the same call), and falls back to the identity service's only where there is no p2p server.
3. The sign-in fingerprint is a different value used for sign-in challenges; where output prints it, it is named `sign-in fingerprint`.
4. No wire format changes: the document's `fingerprint` field keeps its meaning, "the network's public check value". On a node with only one log its value does not change. On a node with both, new documents carry the v1 hash where older ones carried the v2 hash.

## Alternatives

- The v2 fingerprint for stats: it would make ListNetworks and `--fingerprint` change too, and invites and the phone push already use the v1 one.

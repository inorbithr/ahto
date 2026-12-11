---
kind: adr
number: 16
title: kad-dht advisory GO-2024-3218 is accepted for the private DHT
status: accepted
date: 2026-11-30
public: false
summary: "govulncheck reports GO-2024-3218 (CVE-2023-26248, content censorship by Sybil peers in a public Kademlia DHT) for every version of github.com/libp2p/go-libp2p-kad-dht, with no fixed version. ahto's DHT is private to one network and gated by membership, and stores no provider records or values, so the attack does not apply. `mise run vuln` accepts this one ID through scripts/vuln.sh and still fails on any other finding."
---

## Context

RFC 0008 chunk 3 adds a DHT so the members of one ahto network find each other
(`github.com/libp2p/go-libp2p-kad-dht` v0.43.1, the latest on the Go proxy on 2026-11-30).
CI's `check` depends on `mise run vuln`, which ran `govulncheck ./...`. On PR #93 it failed:

- govulncheck v1.10.0 reports `GO-2024-3218`, found in v0.43.1, fixed in N/A.
- The record (vuln.go.dev, published 2024-12-12, aliases CVE-2023-26248 and
  GHSA-mqr9-hjr8-2m9w) covers every version from 0, lists no symbols and no fix. It cites
  the paper arXiv 2307.12212: Sybil peers placed next to a content ID in the public IPFS
  DHT answer provider lookups for that ID and so hide the content.
- govulncheck has no flag to ignore an advisory, and exits 3 on any finding.

Why the attack does not reach ahto's DHT (`src/p2p`, RFC 0008 chunk 3):

- The protocol prefix is `/ahto/<network id>`, so it never joins the public IPFS DHT, and
  there are no default bootstrap peers.
- `DisableProviders` and `DisableValues` are set: the DHT stores and answers no provider
  records and no values, which is the lookup the attack censors. It is used only to find a
  member's addresses.
- `RoutingTableFilter` and `QueryFilter` admit only peers the connection gater's
  `Policy.Allowed` admits, that is members of the network's signed membership log
  (RFC 0014). A Sybil peer needs a member key to enter the routing table, and `enforce()`
  prunes a revoked peer.

## Decision

- `mise run vuln` runs `scripts/vuln.sh`. It runs `govulncheck ./...`, passes when the
  result is clean, and when govulncheck exits 3 it passes only if every advisory ID in the
  output is in the script's accepted list. Any other ID, or an exit code other than 0 and
  3, fails the check as before.
- The accepted list holds one ID, `GO-2024-3218`, with a comment that names this ADR.
- Adding an ID to the list needs its own ADR that says why the finding does not apply.

## Consequences

- CI stays strict for every other advisory, also new ones in kad-dht itself.
- If ahto ever turns on provider records or values, or admits peers that are not members,
  this ADR no longer holds: remove the ID from the list and handle the advisory.
- The accepted list is checked on every run, so a fix release that clears the advisory
  makes the ID unused; remove it then.

## Status log

- 2026-11-30: accepted with RFC 0008 chunk 3 (PR #93).
- 2026-12-09: issue #1390. The security page found GHSA-mqr9-hjr8-2m9w (ends at 0.20.0)
  and GO-2024-3218 (no end) disagreeing for v0.43.1; the match is right, through
  GO-2024-3218. A finding now carries each record's range and which one matched. The VEX
  note names both ids. `TestDHTKeepsNoProviderOrValueRecords` (src/p2p/dht_test.go) fails
  when the DHT is built without `DisableProviders` or `DisableValues`.
- 2026-12-11: `vuln.sh` failed on GO-2026-7052 (excess CPU in ReverseProxy with many
  trailers), found in golang.org/x/net v0.63.0 (fixed v0.64.0) and in the standard library
  of go1.27.4 (fixed in go1.27.5). Not accepted: fixed instead. x/net is v0.65.0 (the
  proxy's latest on 2026-12-09), Go is 1.27.5 in mise.toml, mise.lock, the build image
  in deploy/docker/Dockerfile and the release build image in .github/workflows/release.yml.
  `vuln.sh` ends clean with go1.27.5, with only GO-2024-3218 accepted. The accepted list is
  unchanged.

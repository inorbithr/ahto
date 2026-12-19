---
kind: study
number: 127
title: node stats named a network by a fingerprint that verify could not match
status: done
date: 2026-12-19
public: true
summary: "On a node with a v1 membership log and a v2 identity log, the stats document carried the sign-in (v2) fingerprint while ListNetworks and `node stats verify --fingerprint` used the v1 one, so the check could not find the network. Stats now ask the p2p server for the one fingerprint ListNetworks answers. Parts 2 (phone push naming) and 3 (a member node keeps no v2 genesis) of issue 1851 are not in this change."
---

## What was asked

Issue 1851, part 1: pick one fingerprint for node stats and make stats, `ahto node stats verify --fingerprint` and the ListNetworks match agree.

## What was found (2026-12-19, main at b3556899)

- `cli/settings.go` nodeStats set the collector's fingerprint to `m.svc.Fingerprint` (the v2 genesis hash) whenever the node had an identity, else `net.Fingerprint(id)`.
- `net.Fingerprint` and `ListNetworks` read `Node.Self().Fingerprint`, which is `Node.fingerprint`: the v1 genesis hash, else the v2 one (RFC 0037, built 2026-12-02).
- `cli/node.go` `verify` compares `d.Fingerprint` to `--fingerprint` and to each `ListNetworks` fingerprint. With both logs the document held the v2 hash, the list the v1 hash: no match.
- Other places that pick a fingerprint on their own: `src/p2p/phonepush.go:105` (Node.fingerprint, part 2), `cli/settings.go` memberDispatch sign-in (v2, correct: it is a sign-in), `cli/identity_addkey.go` (the challenge's own), `cli/p2p_members.go` (prints both, named).

## What was decided

The invite and membership fingerprint names the network in stats, see ADR 0093. Wire format unchanged.

## What was built

nodeStats uses `net.Fingerprint` whenever there is a p2p server, the identity fingerprint only without one. The `--fingerprint` flag text names which one. Test `TestNodeStatsNameTheNetworkByTheListNetworksFingerprint` runs a founding node holding both logs and checks stats equals ListNetworks and differs from the sign-in fingerprint; it fails before the change.

## What stays unproven

Not run against a live gateway. Phone push naming and the member node's missing v2 genesis are open (issue 1851 parts 2 and 3).

---
kind: study
number: 132
title: a member network without a ca started without saying it trusts the first founding record
status: done
date: 2026-12-20
public: true
summary: "A network entry with authority.member: true and no ca started silently; its log had no CA, so the node would trust the first founding record it saw. Start now logs one warning per network that names the cause and the fix. Validate is unchanged."
---

## What was asked

Issue 1878 item 3: a member entry without a `ca` should not be silent. `Validate` must keep accepting it, because `ahto p2p ca init` runs against such an entry before the ca exists.

## What was found (2026-12-20, main at 4d0af163)

- `cli/identity.go` `authorityMember`: `ca` stays nil when `n.CA` is empty and no CA key is held (`caHolder` returns nil), and `p2p.NewLogV2(n.ID, nil)` is built without a CA. Nothing was logged.
- `ahto p2p network` prints per-network facts, not a warnings list, so there is no existing status surface for this line.

## What was decided

Warn in `authorityMember` at start, once per network, only when the CA it ends up with is empty (a node holding the CA key derives it and does not warn). No refusal, no `Validate` change, no new surface. RFC 0037.

## What was built

`warnMemberWithoutCA` in `cli/identity.go`; `TestAuthorityMemberWithoutCAWarns` starts a member entry with no ca (starts, one warning naming the network and `ahto p2p ca init`) and with a ca (no warning). One docs line in `docs/identity.md`.

## What stays unproven

Not run against a live gateway; the test calls `authorityMember` on a real p2p node.

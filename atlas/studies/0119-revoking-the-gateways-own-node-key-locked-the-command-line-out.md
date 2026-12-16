---
kind: study
number: 119
title: Revoking the gateway's own node key locked the command line out of its owner sign-in
status: done
date: 2026-12-16
public: true
summary: "An admin call revoked the credential that is the gateway's own node key. Another admin key was live, so the last-admin guard did not fire, and every command line sign-in was refused with one generic text. A revoked key cannot be bound again. The fix refuses that revoke, lets the command line sign in with another bound key, and says the cause where the log is local."
---

## What happened

On a real gateway an admin client called `IdentityService.Revoke` with a `credential_id`
equal to the gateway's own node key (the Ed25519 key of the p2p node, `cli/identity.go`).
The person held another live admin credential (a P-256 device key), so `ErrLastAdmin`
(`src/p2p/snapshot.go`, revoke case of the apply) did not fire and the entry was committed.
From then on `ahto ui`, `ahto p2p status`, `ahto identity add-key` and the agent and MCP
header commands were all refused with "the signature does not sign this challenge with a
live credential". Reported 2026-12-16.

## Cause

- The command line signs in as the owner with one key, the node key (`ownerSignIn`,
  `cli/agent.go`; `nodeKey`, `cli/ui.go`). There is no other path, so nothing else can sign in.
- `Revoke` (`src/identity/revoke.go`) took any credential id. The only guard is the
  last-admin rule, which counts credentials network-wide, not which key the machine needs.
- The log refuses to bind a key it has seen, revoked or not (`state.bind`,
  `src/p2p/snapshot.go`, WebAuthn L3 section 7.1), so the node key could not be added again.
- The refusal is one text for every cause on purpose (RFC 0047, #1715), so it did not say
  the key was revoked.

## Fix

- `Revoke` refuses the credential equal to `Service.Owner` with FAILED_PRECONDITION, reason
  `own_node_key`; `GetInfo.node_credential_id` lets clients mark that key.
- `identity.owner_key_file` names another bound Ed25519 key for the command line;
  `ahto identity add-key --new-key` makes it and prints the proof an admin client binds with
  `AddCredential`. ADR 0087.
- The command line reads the node's entries file and says "this node's key was revoked at
  entry N on <time>; set identity.owner_key_file ...". The gateway's text is unchanged.
- `docs/identity.md#locked-out-of-the-cli` has the steps.

## Evidence

- `TestRevokeOwnNodeKey` (`src/identity/revoke_test.go`) fails on main (the revoke succeeds)
  and passes with the guard.
- `TestOwnerKeyFile` (`cli/ownerkey_test.go`) runs the whole recovery against a real
  authority member: make the key, bind its block, GetInfo names the node key, Revoke refuses
  it, a revoked key's sign-in names the entry, and the file signs in as the bound key.

## Not proven

A node whose key was already revoked on a running deployment was not recovered live here;
the recovery was proven on a throwaway authority member in the test. The entries file is a
cache a gateway empties on start, so the cause line is only given while the file holds the
revoke.

## After the merge: one identity section (2026-12-16)

The fix merged right after RFC 0059's first step (#1739), which had added its own `identity`
section to the node's settings (`identity.Settings`, the providers' secret files). Each PR
passed on its own; together the command line's settings declared `Identity` twice and main
did not build. `identity.owner_key_file` now lives in `identity.Settings` next to
`identity.sso`, so there is one `identity` section with one type. The setting's name,
its environment variable (`AHTO_IDENTITY_OWNER_KEY_FILE`) and its behaviour are unchanged.

Lesson: two PRs that each add a settings section under the same YAML key do not conflict
in git; only a build of the merged tree shows it. Stacked merges are followed by main's run,
which caught it within minutes.

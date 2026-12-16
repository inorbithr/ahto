---
kind: adr
number: 87
title: The command line signs in with identity.owner_key_file when set, and the gateway's own node key cannot be revoked
status: accepted
date: 2026-12-16
public: true
summary: "ownerSignIn uses the Ed25519 key named by identity.owner_key_file (a credential the owner bound) and falls back to the node key; Revoke refuses the gateway's own node key (FAILED_PRECONDITION, reason own_node_key); GetInfo names that key in node_credential_id; add-key --new-key makes the key and prints the block an admin client binds."
---

## Context

Every `ahto` command on the gateway's machine signs in as the owner with the node key
(RFC 0014; ADR 0062 gives agents a signed-in connection the same way). `Revoke` took any credential id, the node
key included. With another admin live the last-admin guard (`ErrLastAdmin`) did not fire, the
node key was revoked, and a revoked key can never be bound again (`bind` refuses a key the log
has seen). From then on every command line sign-in was refused and the command line had no
other key. See study 0119.

## Decision

1. `identity.Service.Owner` (the node key, tagged) is set whenever identity is on; a new
   `Remote` field carries allow_remote, which alone turns the one-time codes off. `Revoke`
   of a credential equal to `Owner` is FAILED_PRECONDITION with reason `own_node_key`; the
   message says to revoke the person or rotate the node. Nothing else about Revoke changes.
2. `GetInfoResponse.node_credential_id` (field 31) is that key in hex, so a client marks it
   and does not offer to remove it. It is a public key; it is empty without identity.
3. A setting `identity.owner_key_file` (`AHTO_IDENTITY_OWNER_KEY_FILE`) names an Ed25519 key
   file in the node key's format. `ownerSignIn`, the one place the command line signs in as the
   owner, uses it when set and the node key otherwise; the audience of the challenge stays
   the node's own peer id. A file that does not load is its own error.
4. `ahto identity add-key --new-key <file>` makes that file (0600) if missing and prints
   `credential_id`, `nonce`, `signature` (`identity.SignPossession`, the same code as
   `JoinWithKey`), never the private key, for an admin client to pass to `AddCredential`.
5. The command line, not the gateway, names the cause of a refusal: when this machine holds
   the node's entries file it reads the revoke of the signing key from it. The gateway keeps
   its single refusal text (RFC 0047).

## Alternatives

- Several keys tried in turn: more sign-ins and challenges, and a guess about which key is
  meant. One named key is explicit.
- A new reason in the sign-in refusal: lets a caller probe which keys are enrolled (RFC 0047).
- Allowing a revoked key to be bound again: breaks the rule that stops a takeover of another
  person's key (`bind`, WebAuthn L3 section 7.1).

## Consequences

A node key can still be removed by revoking its person or by the guardians' recovery; those
are deliberate. A gateway from before this change can still revoke its key; the study and
`docs/identity.md#locked-out-of-the-cli` give the way back.

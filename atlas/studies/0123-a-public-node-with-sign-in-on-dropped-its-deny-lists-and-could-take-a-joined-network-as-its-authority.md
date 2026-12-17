# Study 0123: a public node with sign-in on dropped its deny lists and could take a joined network as its authority

Date: 2026-12-17. Refs: RFC 0059 section 14, issue #1811, ADR 0071.

## What broke

Found while preparing sign-in for the public demo, by reading the code at origin/main (2026-12-17):

- `cli/settings.go` (gateway): the P2P, phone-link and picture denies were added only when `m == nil` (sign-in off). With sign-in on, a public node listed peer IDs, addresses and members to any role holding a read.
- `cli/settings.go` (Validate): nothing refused `authority.member` on a network the node had only joined. Sign-in then follows that network's log, so its admins admin the node.
- `src/protocol/principal.go` (`setSession`): the cookie was Secure only when the hop to the node was TLS (`c.TLS`), so behind a TLS-ending proxy it was not Secure.
- `src/identity/service.go`: the key sign-in start, finish and the invite redemption had no bucket of their own.

## Why

Each rule was written for a node with sign-in off or on loopback; turning sign-in on at a public node was not a case anyone had run.

## Fix

`publicAuthority` in `Validate`, `denyP2P`, `Caller.remotePublic`, `Service.throttled`; tests per property (cli/publicidentity_test.go, src/identity/publicsafety_test.go, src/protocol/publicsession_test.go).

## Unproven

A real browser sign-in behind the demo's proxy; "joined" is read as "lists bootstrap peers" because relay is a node-wide setting.

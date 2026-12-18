---
kind: adr
number: 92
title: A tester invite is a single-use 72h link with the token in the fragment and 90 days of access
status: accepted
date: 2026-12-18
public: true
summary: "An invite is shared as /invite#TOKEN so the token never reaches a log; a read-only invite lives 72 hours and gives 90 days from the join when it names neither; an optional 6-digit code (salted hash on this node, five wrong tries burn the invite) is a second factor; the sender's name, the invitee, the code and the device sit beside the log, not in it; PeekInvite checks a token without spending it."
---

## Context

PRD: 0017
Implements: RFC 0059
ADR: 0090

A tester is invited to the public demo (ADR 0090). The invite was a bare token an admin pasted, with a seven day life and, unless the request named `access_ttl`, access with no end. The owner wants sharing that is professional and safe: a link the owner sends, one page that says what the person gets, and an admin screen (the Share sheet in the terminal app) that makes, lists and revokes it over the API.

## Decision

1. The link is `<origin>/invite#<token>`, the one form. The token is in the fragment, which a browser never sends, so no access log, proxy or referrer holds it. The older `/#invite=<token>` is moved to it in the browser with the fragment kept. The page is the existing `InvitePage` of the web app, extended; there is no second page.
2. A read-only invite (a tester: `read` and at most `network.read`) lives 72 hours (`ttl`) and gives 90 days from the join (`access_ttl`) when the request names neither; any other invite keeps seven days and no end. The maximums stay: 30 days to use it, a year of access. It works once. An explicit `access_ttl` of 0 still means no end.
3. `PeekInvite` (`POST /v1/identity/invites/peek`, no session) checks a token without spending it: a state (valid, needs_code, used, expired, revoked) and the public facts. The token is in the body, so no URL holds it; it is hashed on the node and looked up by the hash. It shows no token, code, person, address or email; a used link gives the kind of device only. It is limited per client address like a redemption (on a public node by the sign-in bucket, on any other node by a bucket of its own, 2 a second with a burst of 40; the same for a redemption), and an unknown or malformed token is one NOT_FOUND, so it neither enumerates invites nor confirms a guess more cheaply than a join does.
4. An optional second factor: `require_code` makes a 6-digit code from `crypto/rand`, returned once to the creator. The node that made the invite keeps a salted PBKDF2-SHA256 hash. The invite's log entry carries one flag, needs-a-code (the top bit of the entry's arg; no code, no hash, no personal data), and the log is fenced to reader 7 first, as for a timed grant. A node whose log says an invite needs a code but that holds no hash (another gateway, or this one after its record was lost) refuses to peek or redeem it (FAILED_PRECONDITION, "use the gateway that made this invite"): it fails closed. A join must give the code; a missing code counts for nothing. Every other try takes one of five tries under a lock before the code is compared, so parallel tries cannot all be compared; a wrong try with none left, or the fifth wrong one, burns the invite. A right code is admitted only if the invite is not burned when it is checked again under the lock. The burn is written to the log (revoked, so every node refuses it); if that write fails the caller gets its error, the invite stays closed on this node, and the next try writes it again. It is off unless the creator asks.
5. What the log must not hold stays beside it, in `invites.json` of the identity folder (as the sessions are): the sender's name shown on the page, the invitee's name and email (shown to admins in `ListInvites` only), the code hash and tries left, the device that used the link. A record is dropped seven days after its invite ends (used, expired, revoked or burned; the sender sees the outcome meanwhile), when the person who used the invite is removed, and, if the log never got its invite, ten minutes after it was made; a log write that fails in `CreateInvite` takes its record back. The sweep runs at start, on `ListInvites` and on `CreateInvite`. Records are never replicated (atlas/studies/0092).
6. Events use the node's audit journal (`ListAuditEvents`), not a new bus: `invite.used`, `invite.refused` (a try on a used, expired, revoked or burned link: the page's first look and the first join, once each per invite, so a loop on a dead link cannot flood the journal), `invite.code_wrong`, `invite.burned`. The target is the invite's id and the reason names its creator; never a token, code or session secret.
7. `Revoke` of a person answers how many sessions and open connections (streams and MCP connections) it closed (`closed_sessions`, `closed_connections`), read from the removal's receipt.

## Alternatives

- A token in the query string: it lands in logs and referrers. Rejected.
- The sender's name or the code in the log: permanent and replicated, so never erasable. Rejected (study 0092).
- A new notification bus for the sender: the audit journal already carries node events that the terminal app reads. Rejected.
- A bare hash for the code: six digits fall to a guess in a moment if the file leaks, so it is salted and slow, and online tries are capped at five.

## Consequences

- The record file is per node: used-at is read from the log (a replicated person row), but the sender's name, the device and the code live on the node that made the invite, so the Share sheet talks to that node.
- Nodes older than the code flag read it as a very long access in the entry's arg; the reader 7 fence keeps older nodes from applying the entry at all, and an invite with a code cannot be checked by a node that holds no hash, so it fails closed there.
- The terminal join (`ahto identity join --invite`) needs a `--code` flag for an invite with a code; until it lands the passkey path takes the code.

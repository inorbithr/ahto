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

## 2026-12-24: an invite counts while its maker is an admin

Diagram: art-b206a19849e3852e4360 (artifacts/diagrams/an-invite-counts-while-its-maker-is-an-admin.json)

An open invite now ends with the admin role of the person who made it.

1. Accepting an invite, looking at it and the admin's list ask one rule, `Service.phase`: an open invite whose maker holds no live admin credential is revoked. It is computed from the membership log each time, so it needs no new log entry and no new reader version.
2. `Revoke` of a person, `Revoke` of the last key of an admin and `RevokeRole` also close that person's open invites in the log (`closeInvites`, the entry an admin's own revoke of an invite writes), so an older node refuses them too. An entry that could not be written leaves an invite rule 1 refuses.
3. `GrantRole` closes what is left open before it gives anyone `network.admin`, and refuses the grant when it cannot. The invites of an earlier time as admin never come back with the role.
4. A suspension is not a decision against the person, so it closes nothing: the invites rest, and work again when it is lifted. A role taken from the person while they are suspended does close them, whichever role it is. Their records (the code's hash) are kept until the invite itself ends.
5. When one key of a person is revoked and the person is still an admin through another, their invites stay open. `ListInvites` names them with their maker.
6. Accepted: a person removed by a node that closes nothing and then admitted again by hand under the same person id would have their old invites back. No call of ahto does that: an invite and a newcomer's provider sign-in give a new person id. The same when the closing entry after the revoke of a last key could not be written and the person is given a new key by hand.

Hot path: none. `PeekInvite` and `AcceptInvite` walk the live credentials once, behind their own limits per address. `ListInvites` walks them once for each open invite.

Tests: `TestInviteEndsWithItsMaker`, `TestInviteRestsWhileItsMakerIsSuspended`, `TestGrantRoleClosesOldInvites` in `src/identity/invites_maker_test.go`.

## 2026-12-24: the answer of Revoke names what stays

Diagram: art-0a04169dd75f2c50571f (artifacts/diagrams/the-answer-of-revoke-names-what-stays.json)

An admin who removes a person has to see what is still admitted, because the log names who admitted a phone and not who carries it.

1. `Revoke` answers `staying_workloads` (at most 50, with `staying_workloads_total`) after a removal, a suspension, and the revoke of a person's last credential. That last one signs the person out and does not end their access: with a linked provider account they sign in again and get a new credential with the same roles. Only the removal ends it. Phones come first, then what that person admitted. Each row says who admitted it; none says whose it is.
2. A suspension also answers `resting_invites`, the person's open invites, which count again when it is lifted.
3. `ListInvites` calls such an invite `PHASE_RESTING`; its state stays revoked, so an older client reads it as before. The public invite page and a refused join say withdrawn, and do not tell that somebody is suspended.
4. Other revokes, and an answer that wrote nothing (wait, needs approvals), list nothing.

Not decided here: an admission that names the person a phone is for, so that it ends with them. That needs its own design.

Hot path: none. The list is read once per removal, from the index `ListWorkloads` uses.

5. A linked person whose last key was revoked gets a new one at the next provider sign-in. `bindPerson` closes that person's old invites before it writes the key and refuses when it cannot, as `GrantRole` does.

Tests: `TestRevokeNamesWhatStays`, `TestInviteRestsWhileItsMakerIsSuspended`, `TestInviteEndsBeforeAProviderKey`.

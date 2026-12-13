---
kind: rfc
number: 48
title: "Phone wake push through the Ahto bootstrap"
status: proposed
date: 2026-12-13
public: false
summary: "A phone in an ahto network registers its APNs token with the Ahto-run bootstrap over /ahto/<network>/push/1.0.0, signed by its Secure Enclave key, for the person it belongs to. A gateway wakes a person (all of that person's phones) or the account's owners for three kinds of thing: an item waiting on them, an entry of Term's notification centre, or anything on the network addressed to them. The bootstrap holds the only APNs key (ADR 0076) and sends a fixed text; the card is sealed to each phone's notification key, so Apple and the bootstrap read nothing."
---

# Phone wake push through the Ahto bootstrap

ADR 0076 (only the Ahto bootstrap holds the APNs key) comes with it. Builds on RFC 0052 (the phone
link) and is the push Term's RFC 0008 (a remote surface for the phone) already names. Drafted by the
mobile session on 2026-12-11 in the ahto-mobile atlas, revised 2026-12-13; the mobile app's PRD
moves here with a free number when it is proposed. No code before this RFC is accepted.

## Asked

- 2026-12-11: the ahto bootstrap nodes send the wake push, with the registrations in their DuckDB.
- Review, 2026-12-11: only the Ahto-run bootstrap holds the APNs key; a user-run bootstrap
  forwards only as an explicit opt-in, off by default, and otherwise the phone syncs when opened;
  the protocol lives in `src/p2p` beside `sync.go`; this RFC must answer nine points (below); docs
  first, security review, then the owner's ask; no code before the RFC merges.

- 2026-12-13, after a paired phone dropped off its Mac whenever it locked (the app reconnects only
  when opened, because iOS suspends it): push is needed for asks, for the notification centre on
  the Mac, and for anything on the network addressed to a teammate or to the account itself. This
  widens the scope from items waiting on the owner to three sources, addressed to a person; see
  "What wakes a phone, and whom".

## What exists (ahto main 4944868, 2026-12-13)

- The phone link (RFC 0052): `PhoneLinkService` with `PublishItems` (and its `paired_peers` list),
  `WatchLink`, `PublishDetail`, `ResolveAnswer`, `ListPhones`, under `NEED_PHONE_LINK`, REST under
  `/v1/phone/networks/{network}/`; the `/ahto/<network-id>/phone/1.0.0` stream; `PhonePeerChanged`
  with `PHONE_STATE_REVOKED`; the signed revoke notice to a cut phone (#1613). Its amendment for
  agents and shared terminals is #1640.
- Protocol naming `/ahto/<network>/<name>/1.0.0` (`src/p2p/sync.go`); bootstrap peers in settings
  and the connection gater; the membership log with P-256 credentials and `SignDomain`.
- The DuckDB adapter `src/adapters/duckdb/`, migrations in `migrations/duckdb/`.
- Term's notification centre (Term ADR 0016) with its card limits; Term's RFC 0008 plans the phone
  surface on this push.
- No push code, no device registry and no APNs client anywhere in ahto (checked on 4944868).
- The mobile app (1.2.4, TestFlight) reconnects when it comes to the foreground; while the phone is
  locked it is suspended and nothing reaches it.

## Design

### Parties and keys

- **Phone**: a peer id (libp2p key), a signing key in the Secure Enclave (P-256, Face ID, used for
  answers and for registration), and a notification key (X25519 for HPKE, in a Keychain group the
  notification service extension can read while locked). The notification key never signs.
- **Gateway** (the Mac or server that holds an item): knows the phone's notification public key from
  pairing.
- **Ahto bootstrap**: holds the APNs token-auth key (ADR 0076); runs the push protocol and the
  device registry.

### What wakes a phone, and whom

A wake is addressed to a **person**, never to a device: the bootstrap sends it to every phone that
person registered. Three kinds of thing wake a person:

1. **Waiting on you**: an item of the phone link (a held call, a model request, an agent's question
   or ask) that needs this person's answer.
2. **Notification centre**: an entry of Term's notification centre for this person that Term marks
   as one to reach the phone (Term decides which; the card follows Term's limits, point 5).
3. **Addressed to you**: anything on the network addressed to this person (a task assigned, a
   mention, a message from a teammate), or to the account (`to = account`: its owners and admins).

A teammate's phones get only what is addressed to that teammate. Whether a gateway may address a
person is the gateway's rule for that thing (who may assign a task, who may message whom), checked
before it asks for a wake; the bootstrap checks only that the waker is a live non-client member of
the network and within its rate.

The phone chooses per kind: in its Settings, each of the three can be on, quiet (delivered without
sound) or off. The choice is sent to the person's gateways over the phone link (`PushPrefs`, a new
`PhoneFrame`), so a gateway does not ask for a wake that is off; the notification service extension
drops a card whose kind is off, as a second check. The kind travels inside the sealed card only, so
neither Apple nor the bootstrap learns it.

### Protocol `/ahto/<network>/push/1.0.0`

Four messages, protobuf, each signed with `SignDomain`:

1. `Register{peer_id, apns_token, app_id, environment, notif_pubkey_hash, allowed_wakers[], nonce,
   expires_at, person}` from the phone, signed by its Secure Enclave key. `person` is the subject
   the phone was paired for (the caller its gateway verified at pairing). `allowed_wakers` is either
   a list of gateway peer ids or `network`, meaning any live non-client member (the default once a
   phone has more than its own Mac; point 1).
2. `Resolve{to, nonce}` from a gateway: `to` is a person or `account`. The bootstrap answers the
   phones registered for it that allow this waker: `(peer_id, notif_pubkey)` each. Peer ids are in
   the membership log already; tokens never leave the bootstrap.
3. `Wake{to, cards[] (peer_id, sealed_card at most 3 KB), collapse_id, nonce, expires_at}` from a
   gateway, signed by the gateway's node key, one card sealed to each phone from `Resolve`.
4. `Unregister{peer_id, nonce}` from the phone, or implied by a `KindRevokeNode` for the phone in
   the membership log.

The bootstrap answers `Wake` with `accepted`, `refused{reason}` or `apns_failed{status}`; it never
blocks on APNs (point 6).

### The nine points

1. **Abuse.** Only gateways in the phone-signed `allowed_wakers` may wake it. Per target: at most
   6 wakes a minute and 60 an hour, extra wakes are folded into one (the phone fetches everything on
   open). Per waker: 120 an hour across all targets. `sealed_card` at most 3 KB, the whole APNs body
   under 4 KB. Refusals are counted per reason.
2. **Privacy and retention.** The registry keeps peer id, token, app id, environment, notification
   key hash, allowed wakers, created and last-seen times. The send log keeps target, waker, time,
   size and APNs status, never the sealed bytes, and is deleted after 14 days. A registration is
   deleted on `Unregister`, on the phone's revocation in the log, and when APNs answers 410
   (unregistered) or 400 BadDeviceToken.
3. **Registration bound to the network.** `Register` is accepted only over a connection the gater
   admitted as a `client` of this network, from a peer id that is a live admission in the membership
   log, with a signing key that is a live `KindCredential`. First registration happens right after an
   invite is redeemed.
4. **Replay.** Every message carries a 16-byte nonce and `expires_at` at most 120 s ahead; the
   bootstrap keeps nonces until expiry and refuses repeats. `collapse_id` is random per item so a
   later wake replaces an earlier banner.
5. **Payload.** `aps.alert` is the fixed text "Something needs you", `mutable-content: 1`, the sealed
   card in a custom key. The notification service extension opens it with CryptoKit; if it cannot
   (phone not unlocked since boot, time out), the fixed text stays. Card fields are limited as Term's
   notification centre limits them (ADR 0016: title 70 characters, sentence 160, names 40, no
   terminal content, prompt or secret) plus the risk level.
6. **APNs failure never blocks the Mac.** `Wake` returns after it is queued; APNs sends run on a
   bounded queue (1,000 items) with a 10 s timeout and one retry with backoff; a full queue answers
   `refused{busy}`. The hold itself is governed by the person's schedule on the gateway (the mobile PRD), not
   by delivery.
7. **Storage.** New tables `push_devices` and `push_wakes` through `migrations/duckdb/`, in the
   bootstrap's local DuckDB only. They are excluded from the replicated Parquet lake, so device tokens
   never reach other members. A test fails if either table appears in the lake export.
8. **Credential.** The APNs key, key id and team id come from `AHTO_APNS_KEY_FILE`,
   `AHTO_APNS_KEY_ID` and `AHTO_APNS_TEAM_ID`, placed on the bootstrap by the owner only. No agent
   reads, writes, rotates or copies them. Without them the protocol answers
   `refused{push_disabled}` and phones sync on open.
9. **Monitors and memory.** Gauges: registered devices, wakes accepted, refused by reason, APNs
   status counts, queue depth, p95 time from `Wake` to APNs 200. A monitor alerts when APNs failures
   pass 5% over 15 min or the queue stays above 80% for 5 min. Memory budget for the push service:
   64 MiB, bounded by the queue size and the nonce cache (expiring entries only).

### User-run bootstraps

A user-run bootstrap does not hold an APNs key. With the setting `push.forward_to_ahto: true`
(default false) it relays `Wake` to the Ahto bootstrap unchanged (still sealed, still signed by the
gateway). Off: the phone learns of items when opened.

## Alternatives rejected

- APNs key in each gateway: every member's machine would hold a key that can push to every install.
- A content-carrying push: Apple would see titles, repositories and commands.
- Token in the membership log: every member would learn every phone's token.

## Tests (when built)

Registration refused for a non-member, a revoked credential, an expired or repeated nonce; wake
refused from a waker not on the list and over the rate; tables absent from the lake export; APNs
410 deletes the registration; a full queue answers busy while the gateway carries on.

## Process

Docs first (this RFC, ADR 0076, the mobile PRD), security review, then the owner's ask. No code before
acceptance. Tests for the wider scope: a wake to a person reaches each of their registered phones and no other; a wake addressed to a teammate never reaches the sender's phones; a kind turned off is not asked for and is dropped by the extension; `Resolve` never returns a token; a waker outside the network is refused.

## Open questions, each with a recommendation

1. **Which notification centre.** Recommended: Term's (ADR 0016 in Term), which this RFC names. A
   second centre outside ahto and Term would join only through Term or a gateway calling `Wake`,
   never with its own APNs key.
2. **`allowed_wakers` default.** Recommended: the phone's own Mac only until the person turns on
   "Teammates can reach me", then `network`.
3. **Per-kind defaults.** Recommended: waiting on you on; notification centre quiet; addressed to
   you on; addressed to the account on for owners only.


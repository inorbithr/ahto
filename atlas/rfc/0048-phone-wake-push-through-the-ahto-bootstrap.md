---
kind: rfc
number: 48
title: "Phone wake push through the Ahto bootstrap"
status: proposed
date: 2026-12-13
public: false
summary: "A phone registers its APNs token with the Ahto-run push service, proven by a per-install secret and App Attest and signed by its Secure Enclave key, together with the list of gateway keys it lets wake it. A gateway wakes a person: it finds that person's phones and notification keys in the membership log, which an admin signed at pairing, never in an answer from the service. Each card is sealed to the phone and signed by the waking gateway; the phone shows it only from a gateway on its own list. The service holds the only APNs key (ADR 0076), sends a fixed text, and learns who wakes whom and when, which this RFC lists.""
---

# Phone wake push through the Ahto bootstrap

ADR 0076 (only the Ahto bootstrap holds the APNs key) comes with it. Builds on RFC 0052 (the phone
link) and is the push Term's RFC 0008 (a remote surface for the phone) already names. Drafted by the
mobile session on 2026-12-11 in the ahto-mobile atlas, revised 2026-12-13, and revised again the
same day for the security review of #1643 (v2: who may claim a person, who may wake a phone, what
the service can check, limits, what the service learns). The mobile app's PRD moves here with a
free number when it is proposed; there is no push PRD. No code before this RFC is accepted.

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
- 2026-12-13, security review of #1643 (head 3b76ce90): six must-fix and six notes. A phone could
  claim another person; any member could wake any phone and forge its text; the project-run service
  cannot check membership of a closed network; limits could be escaped across networks; ADR 0076
  understated a compromise; what the service learns was not stated. v2 answers each, in place.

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
- **Gateway** (the Mac or server that holds an item): signs wakes and cards with its node key. It
  learns a phone's person and notification public key from the membership log only (below).
- **Admin**: the key that admits the phone (the CA or a delegated admin key, RFC 0008). At pairing
  it writes the phone's `KindAdmit` (F2 the person, as today) and a new non-critical entry
  `KindPushKey` (F0 the phone's peer id, F1 its notification public key, F2 the peer id of the
  gateway that paired it). These two entries are the phone's pairing certificate: signed by an
  admin, in every member's copy of the log, and impossible for the phone to write itself.
- **Ahto push service**: holds the APNs token-auth key (ADR 0076) and the device registry. It runs
  on the Ahto-run bootstrap host but is **not a member of any network**: networks are closed, each
  with its own CA and log (RFC 0008), and the service is never admitted to them. It therefore
  checks nothing about membership; what it checks is in "Trust model".

### Trust model

- The service cannot tell whether a phone is a client of a network, and does not try. It checks:
  1. **The install.** On first `Register` the service issues a per-install registration secret
     (32 random bytes, kept by the app in its Keychain). Every later `Register` and `Unregister`
     carries an HMAC with it. First registration also carries an App Attest attestation (Apple
     DeviceCheck) for the app's key, and each later one an assertion with a counter that only goes
     up; the service refuses an attestation for another app id or team, a counter that did not go
     up, and the development environment unless the registry was started for it.
  2. **The app.** `app_id` and `environment` must be on the service's list (the ahto mobile
     bundle id, production; development only on a test instance).
  3. **The waker.** A `Wake` is accepted only when signed by a key the phone itself listed in its
     signed registration (`wakers`, below). Knowing a token or a peer id is not enough to wake.
- **One token, one registration.** A token belongs to the install that registered it. A `Register`
  for the same token from another install is refused; the same install's newer valid proof
  replaces the older. A reinstall gets a new token from Apple, so nothing has to move.
- **What remains.** Someone holding a genuine install and a token taken from another phone still
  cannot register it (the token is owned by its install). Someone who takes over the service host
  can send any visible text to every registered install; see ADR 0076, "Blast radius".
- **Senders never trust the service about people.** A gateway reads a person's phones and their
  notification keys from its own verified copy of the log (`KindAdmit` F2 and `KindPushKey`). The
  service answers only `accepted`, `refused{reason}` or `apns_failed{status}`; there is no
  `Resolve`.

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
before it asks for a wake. It is enforced twice more, by parties the sender does not control: the
service accepts a wake only from a key on the phone's own `wakers` list, and the phone shows a
card only when its inner signature is from a live member on that list allowed the card's kind.

**Who may wake a phone** is the phone's per-waker list, signed in its registration:
`wakers[] = {network, waker peer id, waker node public key, kinds}`. There is no `network`-wide
value. A newly paired phone lists only the gateway that paired it (`KindPushKey` F2). Each further
gateway (a teammate's Mac, a server) is added by the person's own tap in Settings, from the live
members of the log, with the kinds it may send; removing it re-registers at once.

**Persons, the account and the log.** With sign-in on, a person is the subject the pairing gateway
verified (`KindAdmit` F2, a `KindPerson` id); the account's owners and admins are the persons
holding those grants in the log (`KindGrant`). `to = account` means the phones of those persons.
With sign-in off (ADR 0071) there are no persons: `KindAdmit` F2 is empty, the phone is reached
only by the gateway that paired it, and only the first two kinds apply (nothing can be addressed to
a person who does not exist). An admin of the network can see the service's send log for the
network's phones (target, waker, time, size, status), never a card: cards are sealed to the phone.

The phone chooses per kind: in its Settings, each of the three can be on, quiet (delivered without
sound) or off. The choice is sent to the person's gateways over the phone link (`PushPrefs`, a new
`PhoneFrame`, signed by the phone), and the gateway does not ask for a wake whose kind is off: that
is where the choice is enforced. On iOS a notification service extension can rewrite a
notification but cannot drop one without the filtering entitlement
(`com.apple.developer.usernotifications.filtering`), which Apple grants on request; without it the
extension can only replace the text with the fixed one. The kind travels inside the sealed card
only, so neither Apple nor the service learns it.

### Protocol `/ahto/push/1.0.0`

The service is outside every network, so the protocol id carries no network; the network is a
field inside every signed message. Code beside `src/p2p/sync.go` (`src/p2p/push`). Three messages,
protobuf, each signed with `SignDomain` over bytes that include the network id, the target, the
service's own peer id, a 16-byte nonce, `issued_at` and `expires_at`:

1. `Register{network, peer_id, apns_token, app_id, environment, notif_pubkey, wakers[], install_hmac,
   attestation | assertion, nonce, issued_at, expires_at}` from the phone, signed by its Secure
   Enclave key, sent straight to the service (the phone has its own internet path; no bootstrap in
   between). The phone registers once per network it is in, after pairing, on every open when its
   list changed, and at least every 7 days. Registrations not refreshed for 30 days are deleted.
2. `Wake{network, waker, collapse_id, cards[] (peer_id, sealed_card at most 3 KB), nonce, issued_at,
   expires_at}` from a gateway, signed by its node key. The service checks, per card, that a live
   registration exists for `(network, peer_id)` and that `waker` and its key are on that
   registration's `wakers`; each card failing this is refused alone.
3. `Unregister{network, peer_id, install_hmac, nonce, issued_at, expires_at}` from the phone. A
   phone's gateway cannot unregister it; the service does not read logs, so a revoked phone's
   registration ends when its gateways stop waking it and it is not refreshed (30 days), or at once
   when the person forgets the network on the phone.

**The card.** Inside the HPKE seal (base mode, to the phone's notification key from `KindPushKey`):
`{network, waker peer id, target peer id, item id, kind, issued_at, title, sentence, names, risk}`
and a signature by the waker's node key over all of it. The extension verifies the signature against
the phone's last synced copy of the log (the app keeps the live members' node keys and its own
`wakers` list where the extension can read them), checks the waker is on the list for that kind
and the target is this phone, and only then shows the title and sentence; otherwise the fixed text
stays. The phone never acts on a card: opening it opens the app, which fetches the item from the
Mac over the phone link.

A gateway reaches the service on a connection of its own, outside its network's connection gater
(the network stays closed to the service), or through its network's bootstrap with
`push.forward_to_ahto` (below). The service answers `Wake` with `accepted`, `refused{reason}` or
`apns_failed{status}`; it never blocks on APNs (point 6).

### The nine points

1. **Abuse.** Only gateways on the phone-signed `wakers` may wake it. Limits, each counted on its
   own so none is escaped by spreading over networks or persons:
   - per APNs token (whatever network or person it is registered under): 6 wakes a minute, 60 an
     hour; extra wakes are folded into one (the phone fetches everything on open);
   - per waker key: 120 an hour across all targets;
   - per network: 600 wakes an hour;
   - per source address: 300 messages an hour, of which at most 10 `Register`;
   - per install: 3 `Register` an hour;
   - registry: at most 50 registrations per network and 100,000 in all; past it `Register` answers
     `refused{full}` and the monitor alerts.
   `sealed_card` at most 3 KB, the whole APNs body under 4 KB. Refusals are counted per reason. A
   visible alert push is not throttled by Apple the way a silent one is, so these limits are the
   only ones.
2. **Privacy and retention.** The registry keeps network, peer id, token, app id, environment,
   notification key, the `wakers` list, the install secret's hash, the App Attest key and counter,
   created and last-seen times. The send log keeps target, waker, time,
   size and APNs status, never the sealed bytes, and is deleted after 14 days. A registration is
   deleted on `Unregister`, after 30 days without a refresh, and when APNs answers 410
   (unregistered) or 400 BadDeviceToken. What all this tells the service is listed under "What the
   project-run service learns".
3. **Registration bound to the install, not to the network.** The service is in no network and
   cannot check membership (RFC 0008: each network is closed under its own CA). A registration is
   bound to a genuine install (install secret, App Attest, app id and environment list) and lets
   only the gateways the phone listed wake it; membership is checked by those gateways and by the
   phone, both of which hold the log. See "Trust model".
4. **Replay.** Every message carries a 16-byte nonce, `issued_at` and `expires_at` at most 120 s
   after `issued_at`, inside the signed bytes together with the network id, the target and the
   service's peer id, so a message cannot be replayed to another network, another phone or another
   service. The service allows 30 s of clock skew each way and keeps each nonce until its
   `expires_at` plus 30 s, refusing repeats. The phone's extension refuses a card whose `issued_at`
   is more than 10 minutes old or whose item id it has already shown. `collapse_id` is the first 16
   bytes of `sha256(network, item id)` in hex, so a later wake for the same item replaces its banner
   and Apple does not see the item id.
5. **Payload.** `aps.alert` is the fixed text "Something needs you", `mutable-content: 1`, the sealed
   card in a custom key. The notification service extension opens it with CryptoKit and checks its
   signature (above); if it cannot (phone not unlocked since boot, time out, a signer not on the
   list), the fixed text stays. Card fields are limited as Term's
   notification centre limits them (ADR 0016: title 70 characters, sentence 160, names 40, no
   terminal content, prompt or secret) plus the risk level.
6. **APNs failure never blocks the Mac.** `Wake` returns after it is queued; APNs sends run on a
   bounded queue (1,000 items) with a 10 s timeout and one retry with backoff; a full queue answers
   `refused{busy}`. The hold itself is governed by the person's schedule on the gateway (the mobile PRD), not
   by delivery.
7. **Storage.** New tables `push_devices` and `push_wakes` through `migrations/duckdb/`, in the
   push service's local DuckDB only. They are excluded from the replicated Parquet lake, so device tokens
   never reach other members. A test fails if either table appears in the lake export.
8. **Credential.** The APNs key, key id and team id come from `AHTO_APNS_KEY_FILE`,
   `AHTO_APNS_KEY_ID` and `AHTO_APNS_TEAM_ID`, placed on the service host by the owner only: the key
   file reaches the host by the owner's own hand, never through CI, an image, a deploy tool or a
   secrets store an agent can read. No agent reads, writes, rotates or copies them. Without them the
   protocol answers `refused{push_disabled}` and phones sync on open. Blast radius and revocation
   are in ADR 0076.
9. **Monitors and memory.** Gauges: registered devices, wakes accepted, refused by reason (and by
   limit), APNs status counts, queue depth, p95 time from `Wake` to APNs 200. A monitor alerts when APNs failures
   pass 5% over 15 min or the queue stays above 80% for 5 min. Memory budget for the push service:
   64 MiB, bounded by the queue size and the nonce cache (expiring entries only).

### User-run bootstraps

A user-run bootstrap does not hold an APNs key. With the setting `push.forward_to_ahto: true`
(default false) it relays `Wake` to the Ahto push service unchanged (still sealed, still signed by
the gateway), so gateways that may not reach the internet need no path of their own. There is no
`Register` on a user-run bootstrap: the phone always registers straight with the Ahto push service,
whose peer id and address ship in the app. Off: the phone learns of items when opened.

A team that wants no project-run service at all builds the app under its own Apple team and bundle
id, runs its own push service with its own key (the same code, `push.service: self`), and ships
that service's peer id in its build. Nothing in the protocol is specific to the Ahto-run instance
except the app's built-in address.

### What the project-run service learns

- Every registered phone's APNs token, app id, environment, peer id, network id and notification
  public key, and the install's App Attest key.
- The `wakers` lists, so which gateways may wake which phones, per network.
- For each wake (send log, 14 days): network, waker, target phone, time, size and APNs status. So
  who wakes whom and when, and how often a person is woken. Never a card's text or kind.
- The source addresses of phones and gateways that talk to it (not logged beyond the rate counters,
  which keep a count per address for one hour).
- Person ids: none. The service never sees `KindAdmit` F2 or a person; a gateway's `to` is resolved
  to phone peer ids on the gateway.

**Availability.** One service, run by the project, best effort, no service level. When it is down,
gateways get no answer or `refused{busy}` and carry on; phones learn of items when opened.
**Jurisdiction.** It runs where the Ahto-run bootstrap runs; the host, its country and who operates
it are owner questions below. Apple's APNs servers are in the path for every push in any case.

## Alternatives rejected

- APNs key in each gateway: every member's machine would hold a key that can push to every install.
- A content-carrying push: Apple would see titles, repositories and commands.
- Token in the membership log: every member would learn every phone's token.

## Tests (when built)

- A phone claiming another person gets nothing: a phone whose `Register` or `PushPrefs` names a
  person other than its `KindAdmit` F2 is ignored by every gateway, and a wake to that person never
  carries a card for it.
- A forged card from a non-allowed member is not shown: a card signed by a live member that is not
  on the phone's list for that kind, or by no member, leaves the fixed text; a card replayed to
  another phone or network fails its signature.
- Registration refused for another app id, the development environment on the production
  instance, a missing or reused App Attest counter, a wrong install HMAC, a token owned by another
  install, an expired or repeated nonce, more than 3 an hour from one install.
- Wake refused from a waker not on the list, over each limit (token, waker, network, source,
  registry), for a phone with no registration; one refused card does not refuse the others.
- Tables absent from the lake export; APNs 410 deletes the registration; a full queue answers busy
  while the gateway carries on; `Wake` never blocks on APNs.

## Process

Docs first (this RFC, ADR 0076, the mobile PRD), security review, then the owner's ask. No code before
acceptance. Tests for the wider scope: a wake to a person reaches each of their registered phones and
no other; a wake addressed to a teammate never reaches the sender's phones; a kind turned off is not
asked for; no message of the service returns a token or names a person; a waker not on a phone's
list is refused.

### Landing steps

Each step lands with its tests and is merged only when they pass.

1. **Log.** `KindPushKey` (non-critical), written with the phone's admission; readers that do not
   know it skip it. Tests: written once per pairing, signed by the admitting key, revoked with the
   phone, old readers load the log.
2. **Service registry.** `Register` and `Unregister` with the install secret, App Attest, the app
   and environment list, one token one registration, the registry caps; DuckDB tables through
   `migrations/duckdb/`. Tests: every refusal in "Tests" for registration.
3. **Wake path.** Signature and `wakers` check per card, the limits, the bounded queue, an APNs
   client against a fake APNs (200, 410, 429, 500, time out). Hot path: verify one signature, four
   counter lookups, one enqueue. Benchmark on the reference Mac (M4 Pro): under 1 ms per card at
   p99 and at least 2,000 cards a second on one core. Flood: one waker sending 10,000 wakes a
   second for 60 s is refused past its limits, other wakers keep p99 under 5 ms, memory stays under
   64 MiB. Soak: 24 h at 50 wakes a second with 1% 410s and 1% time outs, no growth in memory, nonce
   cache or queue.
4. **Gateway.** Sender side: `to` resolved from the log, `PushPrefs`, sealing and signing the card,
   the three kinds. Tests: the person tests above, a gateway with sign-in off wakes only its own
   phones.
5. **Phone.** Registration, the extension's checks, Settings for kinds and wakers. Tests: forged and
   replayed cards keep the fixed text; a removed waker is refused at the service within one
   registration.
6. **Monitors.** The gauges and alerts of point 9, on the Ahto-run instance.

## Open questions, each with a recommendation

1. **Which notification centre.** Recommended: Term's (ADR 0016 in Term), which this RFC names. A
   second centre outside ahto and Term would join only through Term or a gateway calling `Wake`,
   never with its own APNs key.
2. **Who may wake a phone by default.** Recommended: only the gateway that paired it; every other
   gateway is added per waker and per kind by the person's tap. No network-wide value.
3. **Per-kind defaults.** Recommended: waiting on you on; notification centre quiet; addressed to
   you on; addressed to the account on for owners only.
4. **Key custody.** Who keeps the APNs key file and its one backup, and where. Recommended: the
   owner only, the backup offline, never in a password manager shared with anyone else.
5. **Host operator access.** Who has a shell on the service host, since that access equals the
   power to push any text to every install (ADR 0076). Recommended: the owner only; agents operate
   it through the gateway's own APIs, never a shell.
6. **Depending on a project-run service.** Recommended: the Ahto-run service is the default, and
   the supported alternative for a team that wants none is its own build and own service ("User-run
   bootstraps"); a self-run relay without its own Apple team is not supported, since only the key's
   team can push to the app.
7. **Where it runs.** The host and its country. Recommended: in the EU, beside the Ahto-run
   bootstrap.
8. **The filtering entitlement.** Whether to ask Apple for it, so the phone can drop a card whose
   checks fail instead of showing the fixed text. Recommended: ask; until it is granted the
   fixed text is shown.

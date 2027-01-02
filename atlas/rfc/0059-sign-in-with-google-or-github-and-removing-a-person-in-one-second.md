---
kind: rfc
number: 59
title: Sign in with Google or GitHub, and removing a person in one second
status: accepted
date: 2026-12-16
public: true
summary: "A person proves who they are once with Google or GitHub, in a browser. The gateway on their own machine makes the PKCE verifier and serves the browser's return address; the network's authority checks the provider's answer itself, never hands a provider token to a client, and binds the person's device key (made in the Secure Enclave) to that person with one new log entry, KindLink. Network rules (allowed Google Workspace domains, a GitHub organisation or team to a role, admit by hand, re-sign-in every N days) are one signed log entry, KindSsoRules, and may never grant a gated role such as admin. Removing a person is the entry that already exists, KindRevokePerson, with one change: removing an ordinary member or one device needs one admin and takes about a second, while removing an admin or a holder, when the network has a holder set, first suspends the person at once and becomes final only after k holders approve (a suspension never turns into a removal by waiting). The rest of this RFC makes a removal end sessions and streams at once, gives the admin a receipt of which peers confirmed and which did not, and measures the one-second target for connected peers, naming every place it does not hold. Nothing is built by this document."
---

# Sign in with Google or GitHub, and removing a person in one second

PRD 0017 (roles and permissions; the line that links this RFC is added there in the same PR).
Extends RFC 0014 (identity and the membership log v2; its "Not in this plan" kept company
sign-in out of scope, this RFC takes the OIDC half of that and leaves SCIM out), RFC 0047
(grants), RFC 0058 (roles, one access check), RFC 0034 (organizations on a node) and RFC 0050
(co-signed destructive actions, one point of contact in D6). ADR: none yet, see "Decisions".
Status: accepted on 2026-12-16 by the owner; nothing is built. The terminal app's side (the sheets, the receipt page) is
drawn in its own repository; this RFC owns the authority and gateway side and the calls the
terminal app makes.

**In plain words.** Today a person joins a network with an invite token and signs in with a key
on their device. Nobody can say "everyone with a company Google account may join", and when an
engineer leaves, an admin removes the person, their devices and their grants by hand, one
screen at a time. This RFC lets a person sign in once with Google or GitHub, ties that account
to the device key, and gives the admin one button, "remove from the company", that ends the
person, their keys, their grants and their sessions on every connected node within about one
second and shows a receipt of who confirmed and when. For an ordinary member that is final. For
an admin or a key holder on a network with a holder set, the button first suspends (same speed)
and the removal becomes final only when k holders approve, so one stolen admin key cannot lock
the others out. When Google
or GitHub says an account is gone, the person is suspended the same way and a human or a second
check finishes it.

## 1. Asked (2026-12-16)

The owner asked for four things, and approved the terminal app's design page for the client
side:

1. Sign in with Google, GitHub and similar providers, so a person does not need an invite
   token typed in.
2. Tie the device's peer key to that user, so the key is "this person's".
3. Fast revoking of the grants and access through the roles: disable an engineer's phone, Mac
   and access to the system in one click and about one second.
4. The defaults agreed with the terminal app's design: Google and GitHub first (Microsoft and an
   email code later); a newcomer from an allowed account is still admitted by hand; a person the
   provider suspends is removed at the next re-sign-in and by an hourly check; only admins press
   Remove.

## 2. What exists, and what is reused

Read on origin/main at `ad61fed3` on 2026-12-16. Nothing here is a guess about code that was
not read.

| Need | Exists | Where | Used here as |
| --- | --- | --- | --- |
| A person, a credential bound to a person, a device that is a person's peer | `KindPerson` (3), `KindCredential` (4), `KindAdmit` (2) with the person in `F2` | `src/p2p/logv2.go:41-69` | unchanged |
| A join that admits a person and binds a first key in one entry, spending an invite | `KindInvite` (16), `KindJoin` (17); `identity.AcceptInvite`; `joinID(nonce)` | `src/identity/invites.go`, `snapshot.go` (`case KindJoin`) | the provider join reuses it by minting a one-shot invite, see 4.4 |
| Proof that a new key is held by the caller | `NewCredential`, `DeviceKey` (Ed25519, P-256, ML-DSA-65), `PossessionText` over a `CreateSignInChallenge` nonce | `proto/ahto/identity/v1/identity.proto:736`, `invites.go:62` | the device-key bind sends exactly this, no second proof format |
| Key sign-in, sessions, renewal | `CreateSignInChallenge`, `VerifySignIn`, `session`, profiles personal and enterprise | `src/identity/service.go`, `sessions.go`, `policy.go` | returning sign-in is unchanged (Touch ID) |
| Removing a person | `Revoke` with `person_id` builds `KindRevokePerson` (`F0` person, `F1` hash of the admission it ends, then actor and note) | `src/identity/revoke.go:19,48` | the one removal entry. Not replaced |
| What `KindRevokePerson` already ends | `apply` sets the person not live. Every credential of the person stops counting (`binding.usable` needs the person live), so does every grant, and every device peer admitted with the person in `F2`. A later `KindPerson` for the same id starts a new generation, so no old key or grant returns | `src/p2p/snapshot.go:872-886`, `:235`, `:522-526`, `:808-815` | the cascade of "keys, role and grants" is already there; D2 |
| Last admin cannot be removed | `ErrLastAdmin` | `snapshot.go:36-39`, `:875` | stays; see 9 |
| A revoked peer's connections close at once, and it is told with the signed entry | `LogV2.OnChange` kicks `Node.enforce`; `cutIfDenied` calls `tellRevoked` | `src/p2p/node.go:622-720`, `revoked.go:69`; RFC 0014 "A revoke closes open connections at once" | the peer side of the removal. Study 0049 added the per-stream check |
| Open streams end when a grant goes | `Service.Reauthorize` on every message and a recheck at most every `DefaultRecheckEvery` (30 s) | `src/protocol/invoke.go:282`, `src/identity/authorize.go:494` | the gap this RFC closes for removal (D5) |
| Network-wide rules in the log | `KindPolicy` (session profile, outage minutes), `KindAuthenticators`, `KindAttestation` | `logv2.go:52,63,64`, `src/identity/policy.go` | the pattern for `KindSsoRules` (policy is one narrow entry per rule family) |
| Admin approves a newcomer by hand | `P2PService` join requests: `ListJoinRequests`, `WatchJoinRequests`, `AdmitMember`, `DeclineJoinRequest` (keyed by peer id, in memory); `RevokeMember` removes a member (RFC 0051) | `proto/ahto/p2p/v1/p2p.proto:227-264`, `docs/p2p.md` | a duplicate risk; see 11 |
| Audit trail and who did what | `journal`, `ListAuditEvents`, `ExportAuditEvents`, `note("person.revoke", ...)` | `src/identity/journal.go`, `audit.go` | stores the receipt's summary; no new store |
| Hide secrets in text | `src/internal/redact` | | every provider error and log line |
| An outbound HTTP client with a token that never prints | `forge.secret`, `forge.GetJSON`, `internal/redirect` (a client that refuses a redirect off the host) | `src/forge/forge.go:41,119,149` | the GitHub REST calls reuse `forge.GetJSON` and the redirect policy |
| The gateway's own HTTP listener and its routes | `Gateway.Router` builds one `ServeMux` (`/healthz`, `/readyz`, the google.api.http routes) behind `guard`, which refuses a request that did not start on this machine unless `allow_remote` is set | `src/protocol/http.go:55-80` | the sign-in callback is one more route on this mux, `GET /signin/callback`; no second HTTP server |
| The key the authority already holds | the node's Ed25519 key (`LoadEd25519`), the delegated key that signs log entries | `src/p2p/key.go:75-91` | the only secret the authority already has on disk; the source of the sealing and HMAC keys, see D12 |
| Phone link, admit TTL, relay reservations | RFC 0052 phone admit held until a TTL (`TestPhoneAdmitRevokeWithinTTL`); `relayACL.revoked` closes reservations that no longer pass `allowReserve` | RFC 0052 status log; `src/p2p/relay.go:149-167` | the cuts of section 7 |
| Class D and class W gate | RFC 0050: `Revoke`, `RevokeRole` class D, `GrantRole` and invites class W; "also in `apply`" for CA-signed entries | RFC 0050 "The rpcs" and "Not through the gateway" | D6 splits `Revoke`; `SetSignInRules` joins class D |
| A reserved credential kind for OIDC | `reserved 3; reserved "KIND_OIDC"` | `identity.proto:686` | left reserved. A provider is a link of a person, not a credential (D1) |

**Not found (searched 2026-12-16 for oidc, oauth, openid, pkce, jwks, jwt, provider, sso in `src`, `proto`, `cli`, `docs`).** No OAuth or OIDC client, no ID-token verifier, no provider
abstraction, no stored provider token. `golang.org/x/oauth2` is an indirect dependency (go.mod).
RFC 0014 says company sign-in is out of scope; RFC 0055 names "an OAuth redirect" only as a
reason a hostname must stay stable. So the provider code is new; everything around it is reused.

## 3. Design in one picture

```mermaid
flowchart LR
  subgraph client [Terminal app on a Mac]
    B[system browser]
    K[(device key in Secure Enclave)]
    G[local ahto gateway: PKCE verifier, GET /signin/callback]
  end
  PH[Phone app: opens the browser, relays code and state to its paired Mac gateway]
  subgraph authority [Authority node, holds the CA's delegated key]
    S[sign-in service]
    T[(sealed provider tokens, local)]
    R[hourly checker]
    L[(membership log)]
  end
  P[Google or GitHub]
  B <-->|authorize, consent| P
  client -->|StartProviderSignIn, WatchSignIn, BindDeviceKey| G
  PH -->|code and state over the phone link| G
  G -->|FinishProviderSignIn: code + verifier| S
  S <-->|code for token, userinfo, org, teams| P
  S --> T
  R <-->|is the account still good| P
  R --> L
  S -->|KindInvite + KindJoin + KindLink| L
  L -->|sync, OnChange, signed revoke notice| N[other peers]
  N -->|removal ack| S
```

Three rules hold everywhere:

1. **The provider's token never leaves the authority, and the app never holds the PKCE
   verifier or the code.** The local gateway makes the verifier, receives the code on its own
   loopback route and sends both to the authority; the authority exchanges them and keeps the
   token sealed on its own disk. The app only opens a URL and watches a result. No answer, event, log entry, audit line or error carries it.
2. **The log carries the fact, not the profile.** The log learns "person X is linked to a
   provider subject whose keyed hash is H" and the network's rules. It never learns an email,
   a login or a name from the provider. The authority keeps those locally for the admin screen.
3. **Removal is one existing entry.** The new work is making that entry take effect on
   sessions as fast as it takes effect on keys, proving it, and putting a suspend in front of
   it for the people whose removal could lock the network (D6).

## 4. The flows

### 4.1 First sign-in and binding the device key

The app talks to the ahto gateway on its own machine (Ahto Term and the CLI both have one).
That gateway owns the PKCE verifier and the browser's return address, so the code that makes
the PKCE and the redirect exists once, in the gateway, and every app on it (the terminal app,
the CLI, the phone through its paired Mac) uses it. The app never sees the code or the verifier.

```mermaid
sequenceDiagram
  autonumber
  participant D as App (Secure Enclave key)
  participant G as Local gateway
  participant B as System browser
  participant A as Authority (IdentityService)
  participant P as Google or GitHub
  participant L as Membership log
  D->>G: StartProviderSignIn(provider, device_label, device_key_hash, callback_port if the app is not on the gateway's own loopback)
  G-->>D: completion_key (256 bits, to this caller only)
  G->>G: make code_verifier and challenge, redirect_uri = http://127.0.0.1:port/signin/callback
  G->>A: StartProviderSignIn(provider, device_label, device_key_hash, redirect_uri, code_challenge)
  A->>A: check redirect_uri against the allow list, make state and nonce, remember device_key_hash, keep them 10 min
  A-->>G: authorization_url, state
  G-->>D: sign_in_id and completion_key (never in any URL), authorization_url
  D->>G: WatchSignIn(sign_in_id)
  D->>B: open http://127.0.0.1:port/signin/begin/begin_nonce (not the provider URL)
  B->>G: GET /signin/begin/begin_nonce
  G-->>B: spend the nonce, Set-Cookie HttpOnly SameSite=Lax bound to this sign-in, 302 to authorization_url
  B->>P: sign in, consent
  P-->>B: redirect to the gateway's /signin/callback with code and state
  B->>G: GET /signin/callback?code&state with the cookie (loopback only; the same function as CompleteSignIn)
  G-->>B: a page: you can close this tab
  G->>A: FinishProviderSignIn(state, code, code_verifier)
  A->>P: code + client secret + code_verifier -> tokens (Google: ID token; GitHub: access token)
  A->>P: Google: verify ID token. GitHub: GET /user, /user/emails, org and team
  A->>A: apply the network's rules (hd, org or team), find the linked person
  alt rules refuse
    A-->>G: REFUSED + reason
  else person already linked (a new device of a known person)
    A-->>G: BIND_DEVICE + binding_token
  else new person and admit by hand
    A-->>G: PENDING_APPROVAL + request id
    Note over A: an admin sees it, DecideSignInRequest(approve)
    G->>A: FinishProviderSignIn again for the same state -> BIND_DEVICE + binding_token
  else new person and admit by hand off
    A-->>G: BIND_DEVICE + binding_token
  end
  G-->>D: WatchSignInResponse(BIND_DEVICE, binding_token) or PENDING_APPROVAL or REFUSED on the watch
  D->>D: show account_label and the person; the user confirms with Touch ID
  D->>A: CreateSignInChallenge
  A-->>D: nonce (this, not the binding_token, is what the key signs)
  D->>A: BindDeviceKey(binding_token, nonce, NewCredential(DeviceKey + proof of possession)); refused unless the key's hash is device_key_hash
  A->>L: new person: KindInvite, KindJoin, KindLink. Known person: KindCredential (+ KindAdmit for the peer), KindLink refresh
  A-->>D: Person + Session (cookie, as VerifySignIn)
```

Notes.

- **One rpc, two callers, no copy.** `StartProviderSignIn` is one message. `redirect_uri` and
  `code_challenge` are set only by a gateway speaking for a client; an app calling its own
  gateway leaves both empty and the gateway fills them before it forwards the same request. A
  request from an app that carries its own challenge is `INVALID_ARGUMENT`. If the local
  gateway is also the authority, it does the same steps in one process.
- **Three bindings that keep a stolen token useless.** (1) `sign_in_id` is 256 random bits made by
  the gateway, different from `state`, returned only in the body of the response to the app and
  never placed in the authorization URL, a redirect, a log line or a command line: the URL goes
  through browser history and `open <url>` argv that other local processes can read, and it
  carries `state` but nothing that `WatchSignIn` accepts. The watch is also tied to the
  connection that made the start. (2) `StartProviderSignIn` carries `device_key_hash`
  (SHA-256 of the public key the app will bind); the authority remembers it with the state and
  with the `binding_token`'s record, and `BindDeviceKey` refuses any other key. A local process
  or a prompt-injected agent that steals the `binding_token` cannot bind a key of its own.
  (3) The nonce that the key signs comes from `CreateSignInChallenge`, never from the
  `binding_token`.
- **Login CSRF through `CompleteSignIn`, and the completion key.** `state` is in the
  authorization URL, so anyone who sees that URL (browser history, a process list, a shared
  screen) could sign in with their own provider account and call `CompleteSignIn` with their own
  code and the victim's `state` first; the victim's committed device key would then be bound
  to the attacker's account. So `StartProviderSignIn` returns a 256-bit `completion_key` to the
  starting caller only (in the response body, never in a URL, a redirect, a log line or argv),
  and `CompleteSignIn` and the phone's relayed frame must carry it; a call with none or a wrong one is
  `state_unknown` and does not spend the state. Only the gateway's own loopback
  `GET /signin/callback` is exempt, because the browser that holds the redirect is on the
  machine and the route is behind `guard`. Belt and braces: before `BindDeviceKey` the app shows
  the `account_label` (the provider account) and the person, and the user confirms with the
  Touch ID they already use for the key; a bind to an account the user does not recognise is
  stopped there. Tests (PR 3): `TestCompleteSignInNeedsCompletionKey` (none, wrong, right, and a
  wrong one leaves the state usable), `TestCompleteSignInPhoneFrameNeedsKey`,
  `TestLoopbackCallbackExemptFromKey`, `TestCompletionKeyNotInAuthorizationURL`,
  `TestBindRefusesOtherKeyHash`, `TestLoopbackCallbackNeedsBeginCookie` (gateway route and host listener, with and without the cookie), `TestBeginNonceSingleUse` (a second visit and a replay after expiry get nothing and set no cookie), and an app test that the confirmation sheet shows
  `account_label` before binding.
- **The browser is tied to the callback: the begin route and its cookie.** The app does not
  open the provider URL. It opens `http://127.0.0.1:<port>/signin/begin/<begin_nonce>`, a route
  on the same loopback listener as the callback (the gateway's, or the host's one-shot
  listener in the Docker case). `begin_nonce` is 128 random bits made with the sign-in, single
  use. The route spends it, sets an `HttpOnly`, `SameSite=Lax` cookie bound to this sign-in
  (path `/signin/`, no domain, 10 minutes), and answers 302 to the provider's
  `authorization_url`. Both loopback callbacks, the gateway's `GET /signin/callback` and the
  host's one-shot listener, then require that cookie, and refuse a request without it with the same page as
  an unknown state. A person or process that has only the provider URL has no cookie, and the
  begin nonce is already spent by the time the URL reaches the browser, so it cannot make its
  own browser the one that completes the callback. This also covers a local process and a
  container that reaches the host's loopback (for example through `host.docker.internal`): it
  can send a request but holds no cookie. The cookie is the browser's, never the app's, so
  the loopback callback stays exempt from the `completion_key` and the two checks hold
  independently.
- **Docker, and never trusting the bridge.** A gateway in a container is reached on the host's
  127.0.0.1:8088, but the browser's request then reaches the container from the bridge address,
  so `guard` refuses it (the shape of #1719). The bridge address is not added to the allowed
  list: every container on it, and every process that can reach it, would then count as "local".
  Chosen instead: the `ahto` process on the host (the CLI or the terminal app) owns the host's
  loopback. It opens a one-shot listener on `127.0.0.1:<callback_port>/signin/callback`, gives
  the port in `StartProviderSignIn`, and forwards the `code` and `state` it receives to the
  gateway with `CompleteSignIn{state, code}` over the authenticated channel it already uses for
  every call. The verifier stays in the gateway. Safety rests on what always held: `state` is
  unguessable, single use and good for 10 minutes, and the code is useless without the verifier
  that only the gateway has. The gateway's own loopback route, `CompleteSignIn` and the phone's
  relayed frame all run one function (`completeSignIn(state, code)`): one handler to read and to test.
- **The callback is a route, not an rpc.** `GET /signin/callback` is one more `HandleFunc` on the
  gateway's existing mux (`Router`), behind `guard`: loopback only, `allow_remote` does not open
  it. It answers only for a `state` an open sign-in of this gateway made, once, in 10 minutes,
  and shows a fixed page that echoes nothing from the query. The redirect URI the provider is
  given is `http://127.0.0.1:<gateway port>/signin/callback`; Google's desktop client type and
  GitHub both accept a loopback address with any port. PR 3 checks this against each
  provider's current rules.
- **The phone has no loopback gateway.** Chosen: the phone app opens the authorization URL in the
  system browser, with a redirect to an app link the phone app owns (a reversed-client-id or
  universal link registered as a mobile client in `ProviderConfig`). The app link brings the
  phone app back with `code` and `state`; it relays them to its paired Mac's gateway over the
  existing phone link (RFC 0052, one signed answer frame, no new transport), and the Mac's gateway
  runs the same callback handler and the same `FinishProviderSignIn`. The verifier never leaves
  the Mac, so a code lifted from the phone is useless. Reasons: it needs no public host or
  certificate on the authority (a home or LAN network has none; RFC 0055 only keeps a hostname
  stable when there is one), it opens no new public HTTP route on the authority, and the
  phone is by design a device of a person who already has a Mac (RFC 0052). The cost, named: a
  person with only a phone cannot make their first sign-in; they sign in on a Mac or the CLI
  first, and add the phone by pairing as today. The other candidate, a public callback on the
  authority, stays open for a network that has a public hostname; it would be a second callback
  to secure, so it is not built now.
- `binding_token` is not the provider's. It is 256 random bits made by the authority, kept in
  memory with the person, the provider subject hash and the roles the rules gave, good for five
  minutes, spent by one `BindDeviceKey`, and useless without a possession proof of a new key made over a nonce.
- The device key is never sent to the provider and the provider never sees it. The bind is
  accepted only from a caller that holds the key (`PossessionText`), exactly as `AddCredential`
  and `AcceptInvite` already require.
- For a newcomer the authority writes `KindInvite` (a token hash it made itself, 60 seconds,
  the roles the rules gave, made by the approving admin or by the authority's own admin key when
  there is no hand approval), then `KindJoin` (spends it, makes the person and binds the key,
  as today), then `KindLink`. That is three entries with no new join rule, so every
  rule about roles-from-an-invite, ungranting a join and reader versions stays one code path.
  If the process stops between the first and second, an unspent invite whose token no one holds
  expires in 60 seconds. The roles the rules give may never include a gated role (section 5).
- Returning on a new device is `BindDeviceKey` for a linked person: it adds a credential and, for a
  device that is a peer, `KindAdmit` with the person in `F2` (what `AddCredential` writes today).
- The device key is a P-256 key. `DeviceKey` already takes `KEY_TYPE_P256`. A key made in the
  Secure Enclave cannot be exported, which is the point; ahto cannot prove from the key alone
  that it was made there (see 8, "A stolen device key").

### 4.2 A later sign-in, and the re-sign-in every N days

Day to day nothing changes: `CreateSignInChallenge` and `VerifySignIn` with the device key
(Touch ID), the network's session profile decides the idle and absolute limits.

The new rule, and who it never touches. The person's link carries the time of the last provider
check (`KindLink.arg`, 4.5). `VerifySignIn` refuses a person with the typed reason
`provider_resign_required` only when all of these hold:

1. the network's rules name at least one provider (empty `providers` is no change at all);
2. the person **has a `KindLink`** (a person who signed in with a provider);
3. that link is older than `resign_days`, counted as the next paragraph says.

Everything else signs in exactly as today and is never refused by this rule: a person with
keys only (no link), the entries `ahto p2p admit` wrote with the CA key, agents and run
credentials, and the Docker-gateway service credentials. The rule keys on the link's presence
and never on a person's lack of one. `resign_days` is not retroactive: turning the rules on, or
changing `resign_days`, gives every existing linked person `resign_days` counted from the
moment the rules entry is applied (the entry's log time), and a phone's session is capped by
the same date, so a phone does not lock out on the day the rule is set. A session never lasts
past the date (capped once when it is made, not on every call). The client then runs 4.1 again
with the same device key; `BindDeviceKey` sees the key is bound already, writes a fresh
`KindLink` (time updated) and starts the session. One browser round trip every N days.

Plan of the test (PR 4, table-driven in `identity/signin_test.go`): a person with a link past
the date is refused; the same person with no link, a CA-admitted entry, an agent credential and a
service credential are all signed in; empty `providers` changes nothing for anyone; the day the
rules are applied nobody is refused; a phone session made before the rule is not cut before
`resign_days`.

### 4.3 The provider says the person is gone

The checker never removes on one signal. GONE suspends, as LOST does; the removal is a second,
later decision.

```mermaid
sequenceDiagram
  autonumber
  participant R as Hourly checker (authority)
  participant P as Google or GitHub
  participant A as IdentityService
  participant L as Membership log
  participant N as Every other peer
  loop every hour (and at each re-sign-in)
    R->>P: is this link's account still good (4.6)
    alt GONE (suspended, deleted, left the required org or team)
      R->>A: suspend person, reason "sso: provider says gone", gone_count + 1
      A->>L: KindSuspend (sessions and keys refused at once on every node)
      A->>A: end sessions, keep sealed tokens for the second look
      L-->>N: sync + OnChange kick
      N-->>A: removal ack with timings
      Note over R: a second GONE at least gone_min_gap (default 6 h) after the first, for a person who is not an admin or holder, writes KindRevokePerson. An admin or holder is never removed by the checker and no timeout removes one: an admin is told, and only k approvals remove (D6)
    else LOST (the token no longer works, the account may still exist)
      R->>A: end this person's sessions now; keys stay
      Note over R: the person has resign_grace to sign in again, else suspended as GONE once
    else OK
      R->>R: set last_checked, reset gone_count, write nothing
    else UNKNOWN (provider unreachable, 5xx, timeout, 403, 429, a rate limit)
      R->>R: change nothing, count it, show it (8); UNKNOWN never counts toward GONE
    end
  end
```

A sign-in that succeeds, or an admin's `LiftSuspension`, ends a suspension the checker made, and
a suspension made by a signal is never final by itself: GitHub answers 404 for accounts that are
flagged or shadow-banned, which other people can bring about by reporting an account, and an
unauthenticated check is limited to 60 requests an hour per address (a 403 or 429 is UNKNOWN,
never GONE).

### 4.4 One-click removal by an admin, with a receipt

The rpc is `Revoke`. What the log gets depends on who is being removed (D6, Q1):

- a credential or a device, or a person who holds neither `network.admin` nor a holder key:
  `KindRevokeCredential` or `KindRevokePerson`, no approvals, one admin;
- an admin or a holder, when a holder set exists: `KindSuspend` now (same speed, same receipt),
  and `KindRevokePerson` only after k approvals (4.4a). With no holder set the admin's removal is
  ungated as today, with `ErrLastAdmin`;
- `RevokeRole` of `network.admin` is not a suspension. It stays a role-only ungrant: the person
  stays, loses the role, is class D when a holder set exists, and `ErrLastAdmin` still applies.

```mermaid
sequenceDiagram
  autonumber
  participant T as Admin's terminal app
  participant A as Authority (IdentityService)
  participant L as Membership log
  participant N as Peers (Mac, phone, others)
  T->>A: Revoke(person_id, reason)  [admin, Touch ID confirm in the client]
  A->>A: s.revoke builds KindRevokePerson, or KindSuspend for an admin or holder (existing code path, one more branch)
  A->>L: s.write, committed (t1)
  A-->>T: seq, removal_id (= hash of the entry), committed_at, outcome REMOVED or SUSPENDED
  T->>A: WatchRemoval(removal_id)
  par on the authority, at the publish of the snapshot
    A->>A: end every session of the person, kick their open streams (D5)
    A->>A: drop sealed provider tokens, revoke the grant at the provider (REMOVED only)
    A-->>T: WatchRemovalResponse(SESSIONS_ENDED, n, ms)
  and on every peer
    L-->>N: entry arrives (sync, passed on), OnChange kick, enforce
    N->>N: cutIfDenied: tell the removed device with the signed entry, close it
    N->>N: end the person's sessions on this node (Kick on every node), drop its run_as grants
    N-->>A: RemovalAck(peer, applied_ms, cut_ms) signed with the peer key
    A-->>T: WatchRemovalResponse(PEER_CUT, peer, ms)
  end
  T->>T: close shared sessions of the person; ConfirmRemovalStep(SHARED_SESSIONS_CLOSED)
  A-->>T: WatchRemovalResponse(DONE) when every live peer confirmed; at the 10 s cap DONE_PARTIAL, listing the peers that did not
```

The receipt never says DONE while a peer has not confirmed. At 10 seconds it says
`DONE_PARTIAL` and lists each unconfirmed peer in red; the entry stays in the log either way and
a peer that returns applies it first. Section 7 says what is cut when and what is not.

#### 4.4a Removing an admin or a holder: suspend, then final

```mermaid
stateDiagram-v2
  [*] --> Active
  Active --> Suspended: Revoke of an admin or holder (one admin, ungated, limited in apply)
  Suspended --> Active: KindLift by any other live, non-suspended holder, no admin needed
  Active --> Suspended: the holders' quorum path (a holder asks, k approve), no admin needed
  Suspended --> Removed: k approvals of the removal (co-signed KindRevokePerson)
  Removed --> [*]
```

There is no arrow from Suspended to Removed by time. A suspension nobody acts on stays, and shows
its age to the admins.

A suspended person's sessions end and every credential of theirs is refused on every node, in
the time of any other removal. It is the same cut as a removal; only the way back differs. The
suspension is a fact in the log (`KindSuspend`, section 5), so a node that was offline applies it
first.

### 4.5 What a returning bound person looks like in the log

`KindLink` is the only place the provider's subject is bound to a person (section 5). Nothing
else in the log changes for a provider-signed-in person: roles are `KindGrant` entries as
today, a device is `KindCredential` and `KindAdmit` as today.

### 4.6 The checks, per provider

| | Google | GitHub |
| --- | --- | --- |
| What it is | OpenID Connect, authorization code with PKCE | OAuth 2.0 authorization code (with PKCE where the app supports it). Not OIDC: there is no ID token and no signed assertion |
| How identity is proven | The ID token from Google's token endpoint is verified: signature against Google's published keys (JWKS), `iss`, `aud` = our client id, `exp`, the `nonce` we made, `email_verified` true. The subject is `sub`. The hosted domain is the `hd` claim (a Workspace account). **A domain rule matches only when `hd` is present, equals an allowed domain, and `email_verified` is true.** A Google account with no `hd` (a personal @gmail.com or a consumer account on a company address) never matches a domain rule, whatever its email says. The text after `@` is never read, and the email is never a key: Workspace reassigns addresses, so the subject (`sub`) is the only identity | There is no token to verify, so the proof is the exchange: the authority sends the code, its client secret and the PKCE verifier to GitHub's token endpoint over TLS, and only then calls `GET /user` with the returned access token. The subject is the numeric `id` (a login can be renamed). Primary verified email from `GET /user/emails` (only a `verified` primary counts). A token or code given by a client is never accepted |
| Scopes | `openid email profile` (+ `offline_access` style: `access_type=offline`, `prompt=consent` once, for the check) | `read:user user:email read:org` |
| Role from | `hd` and allowed domains | organisation and team: `GET /orgs/{org}/memberships/{login}` (state `active`), `GET /orgs/{org}/teams/{slug}/memberships/{login}` |
| The hourly check | refresh the token. `invalid_grant` is LOST (a person who revoked the app looks the same as a suspended account). For Workspace networks the optional Directory API check (a service account with domain-wide delegation, one extra setting, scoped to `admin.directory.user.readonly` and nothing else) reads `suspended` and the check becomes exact: suspended is GONE. 403 and 429 are UNKNOWN | `GET /user` with the stored token. 401 is LOST. Then `GET /user/{id}` (public, called with the token so the 60 an hour per address limit does not apply): **one 404 is never enough**. The first 404 is GONE for the checker, which suspends (4.3); a second 404 at least `gone_min_gap` later, or a positive negative answer from the organisation check (`GET /orgs/{org}/memberships/{login}` says not a member, with a token that can see the org), is what finishes it. 403, 429 and 5xx are UNKNOWN. Org or team membership gone, when a rule requires it, is GONE for that rule, with the same two looks |
| Revoke at the provider on removal | the token revocation endpoint | `DELETE /applications/{client_id}/grant` |

Two states, not one, because the provider cannot always tell a suspended account from a person
who revoked the app: GONE suspends at once and removes on a second look; LOST ends sessions at
once, keeps the keys, and suspends after `resign_grace` (default 24 hours) if the person has not
signed in again. That
keeps a person who tidied their Google permissions from losing their account, and still
suspends a suspended-at-Google person within a day even where only the weaker check exists.

## 5. The log entries

Four new kinds. Everything else is an existing kind. Field layout in the style of `logv2.go`:

```go
KindLink     = 30 // F0 person id, F1 provider ("google", "github"; 1 to 16 bytes of a-z), F2 the 32-byte subject hash; arg the unix seconds of the provider check that made it; needs ssoReader; never non-critical
KindSsoRules = 31 // F0 the rules, a deterministic proto of ahto.identity.v1.SignInRules, at most 4096 bytes; arg its schema version (1); needs ssoReader; never non-critical; class D (below)
KindSuspend  = 32 // F0 person id, F1 hash of the admission it suspends; needs ssoReader; never non-critical. No time in it: a suspension ends only by KindLift or by a final KindRevokePerson
KindLift     = 33 // F0 person id, F1 hash of the admission, F2 the lifting holder's tagged credential key, F3 its signature (domain ahto-lift-v1) of the network, person, admission and the hash of the suspend entry; ends a suspension; needs ssoReader; never non-critical
```

(`KindApprove` is 29, the newest kind. `fieldCount` gets `KindLink: 3, KindSsoRules: 1, KindSuspend: 2, KindLift: 4` (changed in PR 2: the lift carries the holder's key and signature, as an approval does, because the entry is written by an admin node and nothing else in it proves which holder asked). The
actor and note fields after them are as for every kind.)

**Subject hash.** `F2 = version byte || HMAC-SHA-256(subjectKey[version], "ahto/sso/subject/v1\n" || network id || "\n" || provider || "\n" || subject)`
(33 bytes), where `subjectKey` is a random 32-byte key made once, versioned, kept sealed beside
the token store, and held only by the authority (D12). A plain hash would be enumerable: a
GitHub numeric id is public and small, so any member who can read the log could hash every id
and learn which GitHub account a person is. With the key only the authority can compute or
check the hash; uniqueness (one account, one live person) still holds because the authority is
the only writer of the entry and every node only compares the stored values. The network id
makes it useless for linking one person across networks; the provider's raw subject (a Google
`sub`, a GitHub numeric id) is never written. The authority recomputes it from the provider's
answer to find the person. The key is random and stable, not derived from a key that
can change: a derived one would change at `RekeyCA`, no old hash would match, and the same Google
account would link to a second person. It is carried across a rekey unchanged (D12), and a new
version is only made by a deliberate rotation that rewrites every link in the same step. If the key
is missing while links exist in the log, new sign-ins are refused with `secret_missing` rather
than creating duplicates, and nothing is removed (D7). The `provider` field is `F1`, so one person may hold one link per provider.

**Apply rules** (in `snapshot.go`, with the rest of the kinds):

1. The person in `F0` must exist and be live; otherwise the entry is refused.
2. A subject hash is linked to at most one live person. A second live link to the same hash is
   refused (`ErrBadEntry`): one Google account cannot become two persons. A link to a revoked person
   does not count, so a person removed and later admitted again, as a new person, can link the account.
3. A link by the same person, provider and hash replaces the earlier one (the `arg` time moves
   forward only; an older time is refused), which is the re-sign-in.
4. `KindLink` and `KindSuspend` are admin or authority-delegate entries: the signer must hold
   `network.admin` or be the CA's delegate, like `KindPolicy`. **`KindLift` is signed by any live,
   non-suspended holder** who is not the target; no admin role is needed (a holder quorum
   outranks one admin, and the admin who suspended may be the rogue one). That is the one rule,
   in the text and in the state diagram. Tests: `TestLiftByNonAdminHolder`,
   `TestLiftRefusedNotHolder`, `TestLiftRefusedByTarget`, `TestSuspendedHolderCannotLift` (a
   suspended holder lifts nothing). `KindSsoRules` is
   class D: when a holder set is in force it needs the same k approvals as any class D action
   (RFC 0050, one more row in its list), because the rules decide who the authority writes
   grants for.
5. **The rules may not grant a gated role.** `apply` of `KindSsoRules` refuses (`ErrBadEntry`)
   a rules entry whose `org_rules[].grants` or `default_grants` name `network.admin`, any
   other role RFC 0050 marks class W, or a whole-network grant of a role that implies one. The
   authority also refuses at write time to write a `sso:` `KindGrant` or a provider invite
   carrying such a role. Without this a GitHub team maintainer (who is not an organisation
   owner) could mint ahto admins through team-to-role sync, bypassing co-signing, because the
   authority signs those entries with its delegate key. A role that needs co-signing is
   granted by an admin by hand, through `GrantRole`, as today. `admit_by_hand` may not be set
   false while a holder set is in force unless every `default_grants` and `org_rules` role is
   read-only. Grants an `org_rules` entry gives are never network-wide in scope: they are
   scoped to what an invite's grant names allow (the repositories and areas the rule lists),
   never the whole network.
6. **`KindSuspend`** applies only to a person who is live and holds the admission named in `F1`,
   and only when a holder set is in force (with none, no one could approve a removal, so an
   admin's removal is ungated as today, with `ErrLastAdmin`). The person stays in the table but
   counts as not live for every access check, every credential, grant and device peer of theirs,
   exactly as `KindRevokePerson` does; the difference is that a `KindLift` or a final
   `KindRevokePerson` follows. **A suspension never becomes a removal by waiting.** There is no
   timeout path: only k approvals (the quorum path, below) make the final `KindRevokePerson`
   for an admin or holder, and the checker of 4.3 can never remove one. An unlifted
   suspension simply stays; the holders lift or remove it. (A suspension that no one acts on is
   a visible state in the admin screen, with its age.) A person may not be suspended when that
   would leave fewer than k live, non-suspended holders (`ErrHolderFloor`, the `ErrLastAdmin`
   pattern, `snapshot.go:36-42,866`), nor leave no live, non-suspended admin (`ErrLastAdmin`
   itself). A suspended person cannot lift their own suspension, **and a suspended holder can
   neither co-sign nor lift**: a suspended holder's approvals do not count and its `KindLift`
   is refused (`TestSuspendedHolderCannotApprove`, `TestSuspendedHolderCannotLift`), so a stolen
   holder key that gets suspended stops counting at once. **After a `KindLift` the person
   cannot be suspended again by a single admin**: a second suspension needs the holders' quorum
   path, for as long as the admission stands. This stops a rogue admin from suspending every
   other admin, being the last live admin (`ErrLastAdmin` protects them), and re-suspending each
   after every lift. **The holders' quorum path:** k holders may suspend or remove an admin or
   another holder through the RFC 0050 request, approve and used entries, with a *holder* as
   the requester and no admin involved; the executor writes the `KindSuspend` or the final
   `KindRevokePerson`. It is co-signed, so it does not count against the limits below.
   **The limits are in `apply`:** ungated removals and suspends are counted over a sliding
   hour of log time, per signer (the signing credential's person, or the delegate key) and
   per network, at most `removals_per_admin_hour` (5) each and `removals_per_network_hour`
   (10) in all, so two admins cannot make ten between them. The counters are small rings of
   timestamps in the checkpoint state; the entry over a limit is refused (`ErrRateLimited`) on
   every node alike, so an admin node that writes entries directly, or `ahto p2p revoke`, is
   limited too. The rpc answers the refusal as `NEEDS_APPROVAL` when a holder set exists (go
   through the quorum path) and as `WAIT` with `retry_after` when there is none (no one could
   approve, so the answer is to wait). **Forward bound on log time:** nothing in a suspension or
   its lift reads a node's clock. The one clock rule is the existing one: an entry whose log
   time is more than `WallSkew` (5 minutes) past the reading node's clock is not stored and is
   retried by the next sync, and a writer never stamps past its own clock plus `WallSkew`
   (reader 8, `logv2.go:147`, `snapshot.go:1364`; RFC 0050 decision 8, "log time the log itself
   enforces"). The limits' hour is judged on that log time, so a writer cannot stamp entries
   ahead to reset them by more than `WallSkew`.
7. **The reader fence.** All four kinds need `KindMinReader` at the new `ssoReader` (the next
   number after `cosignReader` = 9, so 10). `VerifyVersion` goes to 7 because stored-entry
   rules change. A node that does not know the rule is fenced by the minimum reader and
   authorizes nothing, never more. The first write of any of them writes the `KindMinReader`
   entry first, as RFC 0047 did for groups. The split of class D for `KindRevokePerson`,
   `KindRevokeCredential` and `KindRevokeRole` (D6) is the same fence: below reader 10 every
   revoke stays class D, as RFC 0050 has it today.
8. The checkpoint state (`decodeState`) gains the link table, the rules and the suspension
   table, like the holder set.

**Rules message** (what `KindSsoRules.F0` holds, and what `Get`/`SetSignInRules` carry):

```proto
// The network's sign-in rules, signed into the log. A missing entry means no provider is on.
message SignInRules {
  // Which providers may sign people in, each with the public client id of the network's app
  // there. Empty: none (the default).
  repeated ProviderConfig providers = 1;
  // Google Workspace domains whose accounts may join: matched only against the verified
  // `hd` claim with email_verified true, never an email suffix. An account without `hd` never
  // matches. Empty: no domain rule, then a GitHub organisation rule or an admin's approval
  // must decide.
  repeated string allowed_domains = 2;
  // GitHub organisation (and optional team) to the roles a person gets. The first match wins.
  repeated OrgRule org_rules = 3;
  // A newcomer waits for an admin even when the rules let them in. The default is true.
  bool admit_by_hand = 4;
  // A linked person signs in with the provider again after this many days; 0 means never.
  // Only a person with a KindLink is ever refused for it (4.2), counted from the day the rules
  // are applied for people who are already linked.
  // The default is 30 (the personal profile's idle limit); an enterprise network sets 1 to 7.
  int32 resign_days = 5;
  // How often the authority asks the provider; 0 means the default, one hour; at least 5 minutes.
  google.protobuf.Duration check_every = 6;
  // How long LOST waits for a new sign-in before it suspends the person. Default 24 hours.
  google.protobuf.Duration resign_grace = 7;
  // The longest the checker lives on UNKNOWN answers for one person (the provider cannot be
  // reached) before it ends that person's sessions, not their keys. Default 24 hours.
  google.protobuf.Duration unknown_cap = 10;
  // The least time between the two GONE answers that finish a removal. Default 6 hours.
  google.protobuf.Duration gone_min_gap = 11;
  // Ungated removals and suspends one signer may make per hour of log time (5 by default),
  // and all signers together (10 by default). Counted in apply (section 5, rule 6).
  int32 removals_per_admin_hour = 12;
  int32 removals_per_network_hour = 13;
  // The roles a newcomer gets when only a domain rule matched (an invite's grant names).
  repeated string default_grants = 8;
  // Suspend, and on the second look remove, a person when the provider says GONE. The default
  // is true; false only reports it. An admin or a holder is never removed by the checker.
  bool remove_when_gone = 9;
}

message ProviderConfig {
  Provider provider = 1;
  string client_id = 2;
  // A second public client for the phone app: its app-link redirect (4.1). Empty: the phone
  // does not sign in with this provider.
  string mobile_client_id = 3;
  string mobile_redirect_uri = 4;
}

enum Provider { PROVIDER_UNSPECIFIED = 0; PROVIDER_GOOGLE = 1; PROVIDER_GITHUB = 2; }

message OrgRule {
  string org = 1;
  // Empty means every member of the organisation.
  string team = 2;
  // Grants by name, as an invite takes them (read, tasks.write). A gated role such as
  // network.admin is refused when the rules are set and again in apply.
  repeated string grants = 3;
}
```

The client id of each provider is public and goes in the rules (`providers`);
**the client secret does not**: it is a setting on the authority node
(`identity.sso.google.client_secret_file`, `identity.sso.github.client_secret_file`, a file path,
as `lake.webhook.secret_file` already is), and a new `AHTO_` line goes in `.env.example`.

Team to role runs at every check: the authority compares the grants the rules give to the
grants it wrote earlier (its entries carry the note prefix `sso:`) and writes `KindGrant` and
`KindUngrant` for the difference, only for roles that are not gated (rule 5 above). Grants an
admin wrote by hand are never touched. Taking a role away is always allowed; adding one is
the thing that is limited.

## 6. The calls

All in `ahto.identity.v1.IdentityService` (`proto/ahto/identity/v1/identity.proto`), each with
`(ahto.options.v1.needs)` and `(google.api.http)` like its neighbours. The generated MCP tool
for each is the service-prefixed snake case, as `p2p_announce_join` is for `AnnounceJoin`
(`docs/p2p.md`): `identity_start_provider_sign_in` and so on. `StartProviderSignIn` and `FinishProviderSignIn`
need no session (`NEED_PUBLIC`), as `CreateSignInChallenge` does; each has its own rate limit
(RFC 0032 limiter, per client address) and a bound on open states (1024). Apps call
`StartProviderSignIn`, `WatchSignIn` and `BindDeviceKey` on their local gateway.
`FinishProviderSignIn` is called by a gateway on the authority; an app never calls it, and the
`GET /signin/callback` route is plain HTTP, not an rpc (4.1).

```proto
// ---- sign in ----
rpc StartProviderSignIn(StartProviderSignInRequest) returns (StartProviderSignInResponse) {
  option (ahto.options.v1.needs) = NEED_PUBLIC;
  option (google.api.http) = {post: "/v1/identity/provider/start" body: "*"};
}
rpc FinishProviderSignIn(FinishProviderSignInRequest) returns (FinishProviderSignInResponse) {
  option (ahto.options.v1.needs) = NEED_PUBLIC;
  option (google.api.http) = {post: "/v1/identity/provider/finish" body: "*"};
}
rpc BindDeviceKey(BindDeviceKeyRequest) returns (BindDeviceKeyResponse) {
  option (ahto.options.v1.needs) = NEED_PUBLIC;   // the binding_token and the possession proof are the credentials
  option (google.api.http) = {post: "/v1/identity/provider/bind" body: "*"};
}

message StartProviderSignInRequest {
  Provider provider = 1;
  // For the admin's pending list: what the device is called ("Anna's MacBook").
  string device_label = 4;
  // Set only by a gateway forwarding for a client; an app leaves both empty and the local gateway
  // fills them. A request from an app with either set is INVALID_ARGUMENT.
  // Where the browser comes back to: the gateway's loopback http://127.0.0.1:<port>/signin/callback,
  // or the phone's registered app link. Anything else is INVALID_ARGUMENT.
  string redirect_uri = 2;
  // base64url SHA-256 of a verifier the gateway keeps (PKCE S256; "plain" is refused).
  string code_challenge = 3;
  // True when the sign-in is for the phone app (selects mobile_client_id and its redirect).
  bool mobile = 5;
  // SHA-256 of the public key the app will bind. The authority remembers it with the state and
  // BindDeviceKey refuses any other key. Required.
  bytes device_key_hash = 6;
  // From an app whose loopback is not the gateway's (a gateway in Docker): the port of the
  // one-shot listener the app opens on 127.0.0.1 for /signin/callback (1024 to 65535). The
  // gateway builds the redirect_uri from it and the app forwards code and state with
  // CompleteSignIn. 0: the gateway's own loopback route.
  int32 callback_port = 7;
}
message StartProviderSignInResponse {
  // The provider's page for the browser to open. The authority made it: it carries its client
  // id, the state, the nonce (Google), the challenge and the scopes.
  string authorization_url = 1;
  // Opaque; the gateway keeps it. Single use, 10 minutes. The local gateway answers its app
  // with its own sign_in_id instead of this (the app never needs the state).
  string state = 2;
  google.protobuf.Timestamp expires_at = 3;
  // Set by the local gateway for the app: what to pass to WatchSignIn. Random, not the state,
  // and never in authorization_url.
  string sign_in_id = 4;
  // 256 random bits, returned to the starting caller only; never in a URL or argv. CompleteSignIn
  // must carry it (the gateway's own loopback route does not need it).
  bytes completion_key = 5;
}

// From an app that listens on the loopback itself (a Docker gateway) and from the phone's
// relayed frame. The same function as GET /signin/callback; state and the gateway's verifier decide.
rpc CompleteSignIn(CompleteSignInRequest) returns (CompleteSignInResponse) {
  option (ahto.options.v1.needs) = NEED_PUBLIC;
  option (google.api.http) = {post: "/v1/identity/provider/complete" body: "*"};
}
message CompleteSignInRequest {
  string state = 1;
  string code = 2;
  // The completion_key from StartProviderSignIn. Required here and in the phone's relayed frame;
  // wrong or missing is state_unknown and leaves the state usable.
  bytes completion_key = 3;
}
message CompleteSignInResponse {}

// The app watches the result; it never sees a code, a verifier or a provider token.
rpc WatchSignIn(WatchSignInRequest) returns (stream WatchSignInResponse) {
  option (ahto.options.v1.needs) = NEED_PUBLIC;   // the sign_in_id (256 random bits) is the capability
  option (google.api.http) = {get: "/v1/identity/provider/signins/{sign_in_id}/watch"};
}
message WatchSignInRequest { string sign_in_id = 1; }
message WatchSignInResponse {
  enum State {
    STATE_UNSPECIFIED = 0;
    STATE_WAITING_BROWSER = 1;
    STATE_EXCHANGING = 2;           // the gateway has the code, the authority is checking
    STATE_BIND_DEVICE = 3;          // binding_token is set
    STATE_PENDING_APPROVAL = 4;     // request_id is set; the watch stays open until decided
    STATE_REFUSED = 5;              // reason is set
    STATE_EXPIRED = 6;
  }
  State state = 1;
  string binding_token = 2;
  google.protobuf.Timestamp binding_expires_at = 3;
  string request_id = 4;
  string reason = 5;                // same list as FinishProviderSignInResponse
  string account_label = 6;
  // For the welcome screen, set with BIND_DEVICE (network_name also with PENDING_APPROVAL).
  // Any may be empty; the app then falls back to account_label.
  string person_name = 7;           // a known person's name, or the provider's display name for a newcomer
  string role = 8;                  // the highest role the rules give, by name
  string network_name = 9;
}

// Gateway to authority only. No app calls this.
message FinishProviderSignInRequest {
  string state = 1;
  // The authorization code the gateway's callback received. The provider's token is never in a request.
  string code = 2;
  // The PKCE verifier whose hash was the challenge, kept by the gateway.
  string code_verifier = 3;
}
message FinishProviderSignInResponse {
  enum Outcome {
    OUTCOME_UNSPECIFIED = 0;
    // The gateway tells the app to bind a device key now with BindDeviceKey.
    OUTCOME_BIND_DEVICE = 1;
    // An admin must approve first; call again with the same state to watch, or use ListSignInRequests.
    OUTCOME_PENDING_APPROVAL = 2;
    // The rules refuse. reason says why in words that name no one else.
    OUTCOME_REFUSED = 3;
  }
  Outcome outcome = 1;
  // For BIND_DEVICE only: 256 random bits the authority made. Not a provider token.
  string binding_token = 2;
  google.protobuf.Timestamp binding_expires_at = 3;
  // For PENDING_APPROVAL.
  string request_id = 4;
  // For REFUSED: one of domain_not_allowed, org_or_team_required, email_not_verified,
  // provider_not_enabled, person_removed, person_suspended, role_not_allowed, state_unknown,
  // state_expired, code_refused.
  string reason = 5;
  // What the provider told the authority, as the admin sees it: "ana@acme.example", "github: ana-dev".
  // Shown to the person who signed in and to admins; never written to the log.
  string account_label = 6;
  // As in WatchSignInResponse; the gateway passes them on.
  string person_name = 7;
  string role = 8;
  string network_name = 9;
}

message BindDeviceKeyRequest {
  string binding_token = 1;
  // The nonce from CreateSignInChallenge (a separate call made just before), never derived from
  // the binding_token, that the new key signed (PossessionText). The credential's key must hash
  // to the device_key_hash given at StartProviderSignIn, or the call is refused.
  bytes nonce = 2;
  // The name the person shows, as the network's names policy allows (new persons only).
  string display_name = 3;
  // The device key (P-256 from the Secure Enclave, or any KeyType) with its proof of possession.
  NewCredential credential = 4;
}
message BindDeviceKeyResponse {
  Person person = 1;
  Session session = 2;   // the secret is a cookie, never here, as for VerifySignIn
  // The credential that was added (an existing bound key is a refresh: added is false).
  Credential credential = 3;
  bool added = 4;
}

// ---- the network's rules ----
rpc GetSignInRules(GetSignInRulesRequest) returns (GetSignInRulesResponse) {
  option (ahto.options.v1.needs) = NEED_READ;
  option idempotency_level = NO_SIDE_EFFECTS;
  option (google.api.http) = {get: "/v1/identity/signin-rules"};
}
rpc SetSignInRules(SetSignInRulesRequest) returns (SetSignInRulesResponse) {
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option (google.api.http) = {post: "/v1/identity/signin-rules" body: "*"};
}
message GetSignInRulesRequest {}
message GetSignInRulesResponse {
  SignInRules rules = 1;
  // Per provider: whether this authority has its client secret, and when it last answered.
  repeated ProviderStatus providers = 2;
}
message SetSignInRulesRequest { SignInRules rules = 1; }   // the whole set; no field-by-field merge
message SetSignInRulesResponse { SignInRules rules = 1; repeated ProviderStatus providers = 2; }
message ProviderStatus {
  Provider provider = 1;
  string client_id = 2;            // public; the one in the rules
  bool secret_present = 3;         // the file named by the setting exists on this node
  google.protobuf.Timestamp last_ok = 4;
  string last_error = 5;           // redacted; never a token
}

// ---- admit by hand ----
rpc ListSignInRequests(ListSignInRequestsRequest) returns (ListSignInRequestsResponse) {
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option idempotency_level = NO_SIDE_EFFECTS;
  option (google.api.http) = {get: "/v1/identity/signin-requests"};
}
rpc DecideSignInRequest(DecideSignInRequestRequest) returns (DecideSignInRequestResponse) {
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option (google.api.http) = {post: "/v1/identity/signin-requests/decide" body: "*"};
}
message SignInRequest {
  string id = 1;
  Provider provider = 2;
  string account_label = 3;        // admin-only text, see FinishProviderSignInResponse
  string device_label = 4;
  repeated string grants = 5;      // what the rules would give
  google.protobuf.Timestamp created_at = 6;
  google.protobuf.Timestamp expires_at = 7;   // 24 hours
}
message ListSignInRequestsRequest { int32 page_size = 1; string page_token = 2; }
message ListSignInRequestsResponse { repeated SignInRequest requests = 1; string next_page_token = 2; int64 total_size = 3; }
message DecideSignInRequestRequest {
  string id = 1;
  bool approve = 2;
  // Replaces the grants the rules would give; empty keeps them.
  repeated string grants = 3;
  string reason = 4;               // at most p2p.MaxNote bytes, no personal data
}
message DecideSignInRequestResponse {}

// ---- removal (the existing Revoke, extended, and the receipt) ----
// Revoke(person_id) is the one-click removal. Its response gains three fields:
message RevokeResponse {
  uint64 seq = 1;                                  // existing
  string removal_id = 2;                           // hex SHA-256 of the entry; set for a person
  google.protobuf.Timestamp committed_at = 3;      // the authority's clock when s.write returned
  enum Outcome {
    OUTCOME_UNSPECIFIED = 0;
    OUTCOME_REMOVED = 1;           // KindRevokePerson / KindRevokeCredential written
    OUTCOME_SUSPENDED = 2;         // an admin or holder: KindSuspend written; final only after k approvals
    OUTCOME_NEEDS_APPROVAL = 3;    // over a limit, a holder set exists: use the quorum path
    OUTCOME_WAIT = 4;              // over a limit, no holder set: wait retry_after
  }
  Outcome outcome = 4;
  google.protobuf.Duration retry_after = 5;        // WAIT only
  // SUSPENDED and NEEDS_APPROVAL: how many holder approvals the final removal (or the quorum path) needs,
  // and how many are in the log now. The terminal app shows "2 of 3".
  int32 approvals_needed = 6;
  int32 approvals_have = 7;
}

// Any other live, non-suspended holder (not the target; no admin role needed) lifts a suspension; written as KindLift, signed by the holder's own credential.
rpc LiftSuspension(LiftSuspensionRequest) returns (LiftSuspensionResponse) {
  option (ahto.options.v1.needs) = NEED_SESSION;   // the caller must be a live, non-suspended holder, not the target
  option (google.api.http) = {post: "/v1/identity/suspensions/lift" body: "*"};
}
message LiftSuspensionRequest { string person_id = 1; string reason = 2; }
message LiftSuspensionResponse { uint64 seq = 1; }

rpc WatchRemoval(WatchRemovalRequest) returns (stream WatchRemovalResponse) {
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option (google.api.http) = {get: "/v1/identity/removals/{removal_id}/watch"};
}
rpc GetRemoval(GetRemovalRequest) returns (GetRemovalResponse) {   // the whole receipt, for later
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option idempotency_level = NO_SIDE_EFFECTS;
  option (google.api.http) = {get: "/v1/identity/removals/{removal_id}"};
}
rpc ConfirmRemovalStep(ConfirmRemovalStepRequest) returns (ConfirmRemovalStepResponse) {
  option (ahto.options.v1.needs) = NEED_ADMIN;     // the admin's own client reports a step it did
  option (google.api.http) = {post: "/v1/identity/removals/{removal_id}/confirm" body: "*"};
}

message WatchRemovalRequest { string removal_id = 1; }
message GetRemovalRequest { string removal_id = 1; }
message GetRemovalResponse { RemovalReceipt receipt = 1; }

message WatchRemovalResponse {
  enum Step {
    STEP_UNSPECIFIED = 0;
    STEP_COMMITTED = 1;              // the entry is in the log
    STEP_SESSIONS_ENDED = 2;         // on the authority: count in n
    STEP_STREAMS_CUT = 3;            // open streams of the person: count in n
    STEP_KEYS_REVOKED = 4;           // credentials that stopped counting: n
    STEP_GRANTS_DROPPED = 5;         // grants that stopped counting: n
    STEP_PROVIDER_REVOKED = 6;       // the provider grant revoked and sealed tokens deleted
    STEP_PEER_APPLIED = 7;           // a peer holds the entry (peer_id)
    STEP_PEER_CUT = 8;               // a peer closed the person's device connection
    // Not connected; it refuses the person when it returns. device_label set: the removed person's
    // own device (peer_id is that device's peer). peer_id set and device_label empty: a silent
    // network peer. Both are listed in offline_peers.
    STEP_PEER_OFFLINE = 9;
    // Reported by the client through ConfirmRemovalStep. n = 0 is valid (nothing was shared) and
    // stays valid until the shares move into ahto (the terminal app's item A8); until then the
    // authority cannot check the number.
    STEP_SHARED_SESSIONS_CLOSED = 10;
    STEP_DONE = 11;                  // every live peer confirmed
    STEP_DONE_PARTIAL = 12;          // the 10 s cap passed; unconfirmed peers are listed in the receipt
    STEP_SUSPENDED = 13;             // an admin or holder: the suspension is in the log (final later)
  }
  string removal_id = 1;
  Step step = 2;
  string peer_id = 3;                // for the peer steps
  string device_label = 4;           // the removed person's device, when the log names it
  int32 n = 5;
  // From the authority's own clock: milliseconds from committed_at to this event.
  int64 since_commit_ms = 6;
  // From the peer's own clock: milliseconds from its receiving the entry to the step. No
  // clock skew in it, which is why both are shown.
  int64 peer_local_ms = 7;
  bool ok = 8;
  string error = 9;                  // redacted
  string reported_by = 10;           // the admin whose client reported it; empty for a node's own step
}
message RemovalReceipt {
  string removal_id = 1;
  string person_id = 2;
  string reason = 3;
  string removed_by = 4;             // the admin's person id, or "sso" for the checker
  google.protobuf.Timestamp requested_at = 5;
  google.protobuf.Timestamp committed_at = 6;
  repeated WatchRemovalResponse events = 7;
  int64 slowest_connected_ms = 8;    // the number the one-second target is read from
  repeated string offline_peers = 9;
  repeated string unconfirmed_peers = 10;  // connected at commit, no ack by the cap; shown red
  bool partial = 11;                       // true when the last event is DONE_PARTIAL
  // Set while the person is suspended (and kept after a lift, with lifted_at); empty for a removal.
  Suspension suspension = 12;
}
message ConfirmRemovalStepRequest {
  string removal_id = 1;
  WatchRemovalResponse.Step step = 2;        // only STEP_SHARED_SESSIONS_CLOSED is accepted
  int32 n = 3;                       // 0 is valid: no shared session, or shares not yet in ahto (A8)
  int64 took_ms = 4;
}
message ConfirmRemovalStepResponse {}
```

The peer's confirmation is not an rpc: a peer is a node and speaks the node protocol. A new
stream protocol `Proto(network, "removal")` (the same name pattern as `members`, `revoked`,
`phone`; add it to `limitedProtocols` in `relay.go`) carries one message, signed with the
peer's own key under a domain-separated context (`ahto/removal-ack/v1\n`):
`{removal_id, peer_id, applied_unix_ms, cut_unix_ms, local_ms, head_hash}`. The authority
accepts it only from a peer the log names live, keeps it for the receipt and writes one
audit line (`person.removed`, with the slowest time) into the existing journal. No ack is
written to the membership log: a log entry per peer per removal would grow the log by the
size of the network for a fact that is only a receipt.

### 6.1 Additions to existing messages, for the terminal app

One read tells the app a person is suspended, so no screen has to infer it from a failed call.
`Person` (identity.proto:611, last field 6) gains one field and one message:

```proto
message Person {
  // ... fields 1 to 6 unchanged ...
  // Set while the person is suspended (KindSuspend applied, no KindLift or final removal yet).
  // state stays what it is today; a suspended person reads as not in force for access, and this
  // says why. Absent for everyone else.
  Suspension suspended = 7;
}
message Suspension {
  google.protobuf.Timestamp since = 1;   // the log time of the KindSuspend
  string by = 2;                         // the suspending admin's person id, or "sso" for the checker
  string removal_id = 3;                 // the receipt of that suspension (GetRemoval)
  int32 approvals_needed = 4;            // k, for the final removal
  int32 approvals_have = 5;              // approvals in the log now
  google.protobuf.Timestamp lifted_at = 6;   // set in a receipt after a KindLift; never set on Person
}
```

`GetRemoval` carries the same `Suspension` in `RemovalReceipt.suspension` (field 12), so the
receipt page of a suspension shows who, since when and "2 of 3 approvals" without a second call.
`ListPersons` and `GetPerson` return the new field with the rest of `Person`; no new rpc reads
it. The additions are all new field numbers on existing messages, so older clients ignore them.

## 7. The one-second target, and how it is measured

**The target.** From the moment the removal is committed to the moment every *connected* peer
has closed the removed person's device connections and the authority has ended the person's
sessions and streams: p95 at most one second, on peers that are up and in the network's
usual region. A peer that is offline refuses the person when it returns, because it applies
the entry first (that is what `Revoke`'s existing guarantee already is). Offline peers are listed in the
receipt, not counted in the number, and the receipt shows peers that were connected but did not
confirm in red; it never reads DONE while one is red. A removal that takes more than one second is not an error;
the receipt shows which step and which peer.

**What the budget is made of.** These are targets to be checked, not measurements:

| Part | Where it is spent | Target |
| --- | --- | --- |
| Commit | `s.write` through the authority group (waits for quorum, bound `commitWait` 5 s today) | 150 ms |
| Entry reaches the peer | sync after commit, passed on by `nd.changed` | 300 ms |
| Apply, kick, cut | `OnChange` to `enforce` to `cutIfDenied` (revoke notice, close) | 50 ms |
| Ack back | the removal stream to the authority | 300 ms |
| Authority's sessions and streams | the new fan-out (D5) | 10 ms |

**How it is measured.** There are two numbers on purpose.

- *In the test rig*: an in-process network of N nodes on one machine (the `p2ptest` helpers
  already used by `TestFollowRevokeCloses`), so one clock. The test removes a person who has
  two devices, three sessions and two open streams, and asserts that every ack arrives in
  under one second, p95 over 200 runs, with the numbers printed. It fails when the
  fan-out hook is removed (as `TestFollowRevokeCloses` does for the publish hook), so it proves
  the mechanism, not the tick.
- *On a real network*: the receipt's `since_commit_ms` is read on the authority's clock
  alone, from commit to the ack's arrival, so it includes the way back and is an
  upper bound. `peer_local_ms` is the peer's own duration from receiving the entry to closing
  the connection, with no skew. A removal report that quotes one second quotes the first
  from a live run and says which hosts. The measurement on real hosts is part of the
  rehearsal, not of this document.

**Where "one second" holds and where it does not.** It is a bound for peers that are connected
and receive the entry. Every cut has its own bound, and the receipt says which one applied:

| Cut | Bound | Why |
| --- | --- | --- |
| Credentials, grants, device peers on a connected node | about 1 s | the entry applies on arrival; `cutIfDenied` closes the connection |
| Sessions on the authority | at the publish of the snapshot, ms | D5 |
| Sessions and streams on every other node | about 1 s, after the entry reaches that node | D5 is `Kick(person)` on every node's `OnChange`, not only the authority's; a session that a member node holds for the person ends there |
| The phone's stream and a phone paired as a device | up to the phone admit TTL, `phoneAdmitTTL` = 1 second (`src/p2p/phonestream.go:72`), after a log change that makes no new policy; at once when a new policy is made (RFC 0052: held until the TTL, a revoke makes a new policy and ends the stream at the next read or write); item frames may still arrive for at most one second | RFC 0052 status log, `TestPhoneAdmitRevokeWithinTTL` |
| A relay reservation | at the next `relayACL.revoked` pass, which closes the holder's connection (`relay.go:149`); a circuit whose source lost membership is cut by `Allowed`; the pass interval is read at PR 5 and printed | a reservation outlives the membership until the pass runs |
| A peer that is offline or cut off from the log | unbounded: it serves the removed device on its old snapshot until it syncs. This is named, not hidden: no design closes it without a clock everyone trusts | the receipt lists it as offline; removal does not claw back copies already made (a clone, an exported file, a screenshot) |
| A run in progress under the person's `run_as` and run grants stored for them | grants stored for the person stop counting at the snapshot like any grant; a run already executing is cancelled by the node that runs it when its `OnChange` kick fires (the same `Kick(person)` the streams use); a run whose node is offline finishes on that node | RFC 0030 dispatch and the run-as design of ADR 0080 (`atlas/adr/0080-agent-programs-run-as-their-own-user-and-the-claude-image-is-an-opt-in-target.md`, on the branch of PR #1411, not yet on main); the receipt counts runs cancelled; PR 5 reads the exact run store and records its location |
| The demo bootstrap and any other automated peer | an acking peer like the others: it appears in the receipt, and one that does not ack is listed unconfirmed | it must not be a silent exception |
| An admin's removal (suspension) | the same bounds as above; only the final removal waits for the k approvals | D6 |

**Where this does not hold today (found in code).** Open streams are rechecked every
`DefaultRecheckEvery` (30 s) and a session ends only "at its next call" (`revoke.go`
comment). So with nothing built, a removed person's idle stream can live up to 30 seconds. D5 closes it.

## 8. Threat model

| Threat | What happens | Why it holds |
| --- | --- | --- |
| The provider's token leaks to a client | It never reaches one: the exchange runs on the authority, the sealed token is kept on the authority's disk (mode 0600, sealed with AES-256-GCM under a key derived from the authority's delegated Ed25519 key, D12), and no message, event, audit line, log entry or error carries it. Errors pass through `redact` and a `secret` type that prints `***` | The only token a client holds is the `binding_token`, which proves nothing to a provider |
| Login CSRF: an attacker who sees the authorization URL signs in with their own account and calls `CompleteSignIn` with the victim's `state` | The victim's committed key would bind to the attacker's account. `CompleteSignIn` and the phone's frame need the `completion_key`, which only the starting caller holds and which is never in a URL; only the loopback route is exempt; and before `BindDeviceKey` the app shows `account_label` and the person for a Touch ID confirmation | A bound key is a credential of the person the account belongs to, so the confirm step is the last check |
| A code or state is replayed | `state` is single use, 10 minutes, bound to the provider, the redirect URI, the nonce and the PKCE challenge; the provider's code is single use at the provider; the verifier must match the challenge; a second `FinishProviderSignIn` on a spent state is `state_unknown` | An attacker who steals the code from the loopback (another local process) still lacks the verifier: it lives in the gateway's memory and never in the app, the browser or the phone |
| Login CSRF, an attacker's code finishing in the victim's browser | The browser is opened on `/signin/begin/<nonce>`, which sets an HttpOnly SameSite=Lax cookie bound to the sign-in before it redirects to the provider; both loopback callbacks need that cookie, so a process, or a container reaching the host's loopback, that only has the provider URL cannot complete it. `state` ties the finish to the start that made it, and `redirect_uri` must match the allow list | The gateway's `/signin/callback` answers only for a `state` an open sign-in of its own made, once, and only on loopback (`guard`) |
| Mix-up (a code from one provider presented as the other) | The state records the provider; the token endpoint called is the state's | |
| Open redirect | `redirect_uri` is matched against the allow list, not echoed; the provider also enforces its own registered list | |
| Anyone with a Google account joins | `allowed_domains` reads the verified `hd` and `email_verified`, never an email suffix; a Google account without `hd` never matches; no rule at all means nobody is auto-admitted; `admit_by_hand` is on by default, so an admin sees every newcomer once | An unverified GitHub email never counts |
| A GitHub account renamed or recycled | The subject is the numeric id | A recycled login has a new id |
| A device key is stolen | The key alone cannot sign in as a new person: a bound key is a credential of one person, and a stolen enclave key is not extractable. Its credential is revoked by `KindRevokeCredential` ("Remove" on My Devices), with the same receipt. The re-sign-in every N days does not help here: the thief has the key but not the provider account, so the next `provider_resign_required` stops them | ahto cannot tell from a P-256 public key that it was made in the enclave (no attestation of raw device keys). A passkey's attestation policy (`KindAttestation`) covers passkeys only. The client is told this in the sheet, and the limit is named here |
| A removed person signs in again with the same provider account | The subject hash belongs to a revoked person, so `FinishProviderSignIn` answers `person_removed` and the account is not auto-admitted again; an admin re-admits by hand (a new `KindPerson`, a fresh generation) | |
| The provider is down | Three cases. *New sign-in*: refused with `provider_unavailable` (fail closed: nothing can be proven). *The hourly check*: UNKNOWN changes nothing (fail open for the check). A person is not signed out because Google had an outage. *The re-sign-in date arrives while the provider is down*: the person gets up to 24 hours of grace, and only while the checker has seen UNKNOWN; after `unknown_cap` (24 hours) of UNKNOWN for one person their sessions end (keys stay) and they sign in again when the provider is back, so fail open is capped. *An admin's removal*: never touches the provider before the log entry, so it works with the provider down | Failing closed on a provider outage would lock the whole company out because of a third party, and the only person it protects against is one whose removal coincides with the outage, whom the admin button and the next successful check still catch. The cost is named: a person suspended at the provider during the outage keeps access until the next successful check, at most `check_every` after it ends (and the hand button works at once) |
| The authority node's token store is lost | Tokens are local to the node. A missing token is not LOST and not GONE: the person is "unchecked", shown to the admin, and signs in again at the re-sign-in date. No one is removed because a disk was lost | Removal needs a positive signal from the provider or from an admin |
| A compromised authority node | Out of scope: the node holds the delegated admin key and can write any entry already. The sealed tokens are one more thing it holds | |
| No holder set, and one rogue admin removes the others | With no holder set an admin's removal is a plain ungated revoke (only `ErrLastAdmin` stops the last), so a rogue admin can remove the other admins. That is today's behaviour and is stated, not hidden. The setup sheet suggests a holder set to any network with two or more admins, and the limits (5 per signer, 10 per network an hour) still apply, with `WAIT` as the answer | Nothing else can protect a network that has no one to approve |
| One stolen or rogue admin key tries to lock the network | It could remove every other admin and holder, leave fewer than k holders, and make every class D action and every re-admission impossible. Now: with a holder set, removing an admin or holder is a suspend, not a removal; `apply` refuses a suspend that leaves fewer than k live non-suspended holders or no live admin (`ErrHolderFloor`, `ErrLastAdmin`); any other live holder lifts it, with no admin role; after a lift one admin cannot suspend the person again, only the holders' quorum can; the removal is final only after k approvals, never by waiting; the limits (5 per signer, 10 per network an hour of log time) are counted in `apply` | The guardians' delayed path (RFC 0050) is still the way back if every holder is lost |
| An outsider reports a GitHub account to get it flagged | `GET /user/{id}` then answers 404 for an account that still exists. One 404 only suspends; a second look at least `gone_min_gap` later, or a negative organisation check, finishes a removal; an admin or holder is never removed by the checker; a sign-in or a lift ends the suspension | A 403 or 429 (the 60 an hour limit) is UNKNOWN |
| A GitHub team maintainer, not an org owner, adds themselves to a team to become an ahto admin | The rules may not name a gated role, in `SetSignInRules`, in `apply` of `KindSsoRules`, and again where the authority writes a grant; `SetSignInRules` is class D | See section 5, rule 5 |
| A person is mapped from a log reader to a public GitHub id | The subject hash is a keyed HMAC, computable only by the authority | A plain hash of a small public number is enumerable |
| The last admin is suspended at the provider | `ErrLastAdmin` refuses the removal; the checker reports it in `ProviderStatus.last_error` and in the journal, and does not retry harder | An owner with no admin cannot repair the network |
| Co-signing blocks the removal | See D6: only the removal of admins and holders waits, and the suspend does not | |
| A node that never gets the entry keeps serving the person | Named in section 7. The receipt marks it unconfirmed or offline, never DONE | Removal does not claw back clones already made |
| A removed person's device keeps a cached session | The session is ended on the authority (D5); other nodes read the same log snapshot and refuse the credential at the next call; the connection to the node is closed by `cutIfDenied` | |

## 9. Decisions

Engineering decisions (made here, by the design, for the review to challenge):

- **D1. A provider is a link of a person, not a credential.** The reserved `KIND_OIDC` slot
  stays reserved. A credential is something that signs a challenge; a provider account does not.
  The link goes in the log as `KindLink` so every node can refuse a second person for the same
  account and can tell whether a re-sign-in is due without asking the authority.
- **D2. Removal is `KindRevokePerson` and nothing new.** Its apply already ends keys, grants and
  device peers, and a later `KindPerson` starts a fresh generation (`snapshot.go:808-815`), so
  nothing of the old person comes back. There is no "revoke everything" entry kind because there
  is nothing left for it to do.
- **D3. `Revoke(person_id)` stays the one removal rpc, extended, and no `RemovePerson` is added.** Two
  rpcs that write the same entry would be the duplicate this repository's rules ask us to fold.
  The extension is additive response fields (an outcome, a removal id, a time), the receipt rpcs and `LiftSuspension`. The terminal app calls
  `Revoke` for "remove from the company" and `Revoke` with `credential_id` for one device.
- **D4. The rules are one signed entry.** `KindPolicy` is exactly two fields and `CheckPolicy`
  validates them; stretching it would change what every older node reads. A new kind needs the
  reader fence, which every new rule family has taken (RFC 0047 D2, RFC 0050).
- **D5. The authority ends a person's sessions and streams at the snapshot publish, not at
  the next call or the next recheck.** Needs two small changes: `LogV2.OnChange` holds one hook
  today and the node already uses it (study 0049 says so), so it becomes a short list; and the
  protocol's stream registry gets a `Kick(person)` that triggers the same `Reauthorize` the
  recheck already runs, now, for that person's streams. No new check is written: the existing
  one just runs earlier. Cost: one map lookup per publish for the sessions of the changed
  person, none per call. No new lock on the request path.
- **D6. A removal is split by who is removed, behind the reader fence.** RFC 0050 marks
  `IdentityService.Revoke` and `RevokeRole` class D (`apply` enforces it on every node, and
  `ahto p2p revoke` is covered because the rule is in `apply`), so with a holder set a removal
  would wait for k approvals and the one second is gone. But a fully ungated removal is not
  safe either: under co-signing one rogue or stolen admin key could remove every other admin and
  holder (`ErrLastAdmin` only guards the last one), leave fewer than k live holders, and so
  lock every class D action and every re-admission with no way back. This RFC proposes:
  1. **Ungated and immediate** (one admin, about one second): `KindRevokeCredential` (a
     device or key), and `KindRevokePerson` for a person who holds neither `network.admin`
     nor a holder key nor a guardian role.
  2. **Suspend, then final**, only when a holder set exists, for an admin, owner, holder or
     guardian: an ungated `KindSuspend` ends their sessions and refuses their credentials as
     fast as any removal; `KindRevokePerson` follows only after k approvals (class D as RFC
     0050 has it). Nothing removes a suspended person by waiting. Any other live,
     non-suspended holder can lift it (`KindLift`), with no admin role; after a lift one admin
     cannot suspend the same person again, but k holders can, through the quorum path, with a
     holder as requester and no admin. A suspend that would leave fewer than k live
     non-suspended holders or no live admin is refused in `apply`. `RevokeRole` of
     `network.admin` is not a suspension: it stays a role-only ungrant, class D when a holder
     set exists, with `ErrLastAdmin` as today.
  3. **Limits**, counted in `apply` over log time: one signer makes at most
     `removals_per_admin_hour` (5) ungated removals and suspends an hour and the network at most
     `removals_per_network_hour` (10), so two admins cannot make ten each. The entry over a
     limit is refused on every node (`ErrRateLimited`); `Revoke` answers `NEEDS_APPROVAL` when a
     holder set exists and `WAIT` with `retry_after` when there is none. Each removal is in the
     receipt and the journal.
  4. **Where it is enforced.** Not only in the rpc gate: the class D predicate in `apply` (RFC
     0050, the rule that refuses a CA-signed revoke without an approval on every node)
     becomes a function of the target: ungated for items 1 and 3, a suspend for item 2. It is
     the same predicate in `Revoke`, in `RevokeRole` and in `ahto p2p revoke`, so the CLI cannot
     do what the rpc cannot. All of it is behind `ssoReader` (rule 7 of section 5): below it
     every revoke stays class D, so an old node never accepts less than it did.
  5. **RFC 0050 is edited in this PR** (its class D list and its "Not through the gateway"
     paragraph point at the split, and `SetSignInRules` is added to class D).
  The re-admission (`KindPerson` again, `AdmitMember`, `CreateInvite`, `GrantRole`) stays gated.
  This is the owner's call, see Q1.
- **D7. Provider state is local to the authority node, the facts are in the log.** Tokens,
  `account_label`, the checker's counters and the last check are in a sealed local store; nothing there is needed to
  authorize a call. If the node is lost, people sign in again (see the threat table).
- **D8. Libraries.** Use `golang.org/x/oauth2` (already an indirect dependency) for the
  exchange and the PKCE helpers, and the OpenID Connect verifier of a maintained library
  (the one the review picks, `github.com/coreos/go-oidc/v3` is the usual one) for Google's ID
  token, instead of writing JWT verification. Every direct module is checked against the Go
  proxy for its latest version at the PR, as the project does. The GitHub calls reuse
  `forge.GetJSON` and the redirect-safe client.
- **D9. Defaults** (owner-approved with the terminal app's design, 2026-12-16): providers off
  until an admin turns them on and a client secret file exists; Google and GitHub first;
  `admit_by_hand` true; `check_every` one hour; only an admin may call `Revoke`, `SetSignInRules`,
  `ListSignInRequests`, `DecideSignInRequest`, `WatchRemoval`, `GetRemoval`. `resign_days` 30 and
  `resign_grace` 24 hours are engineering choices.
- **D10. ADR.** None is written now: the decisions above are proposed and an ADR records a
  decision that was taken. One ADR is written when the owner accepts the RFC (it will be
  the next free number then, not reserved here).
- **D11. PKCE and the redirect belong to the local gateway.** One code path: the gateway makes the
  verifier, serves `GET /signin/callback` on its existing mux, and exchanges through the
  authority; the terminal app, the CLI and the phone (through its paired Mac) are apps on that
  gateway and write none of it. The phone's first sign-in is not supported without a Mac (4.1).
- **D12. Keys for sealing and for the subject hash.** There is no sealing code in the repository
  (searched 2026-12-16 for AES, GCM, chacha20poly1305, secretbox, hkdf in `src` and `cli`). The
  only secret the authority already holds on disk is its delegated Ed25519 key
  (`p2p.LoadEd25519`, `src/p2p/key.go`, mode 0600). Two different things are made from it:
  (a) the **sealing key** of the token store, derived with HKDF-SHA-256 from the key's seed
  under the label `ahto/sso/seal/v1` and used with AES-256-GCM (standard library only, no new
  dependency); (b) the **subject key**, 32 random bytes made once, versioned, kept sealed
  under (a) beside the token store, and never derived. It is random on purpose: an HMAC key
  derived from the delegated key would change at `RekeyCA`, no old `KindLink` hash would
  match, and the same Google account could link to a second person. At a rekey the authority
  re-seals the store under the new sealing key in the same step, keeps the old signing key until the re-seal has succeeded and been read back (no key is ever dropped before that, and none after: the old key is retired, not deleted, until an admin removes it), and the subject key's value is
  carried over unchanged, so every hash still matches. A copy of the sealed key belongs in the
  authority's backup; with it missing and links in the log, sign-ins are refused
  (`secret_missing`). The limit is named: whoever reads the key file reads the sealed store and the
  subject key, which is why a compromised authority is out of scope (section 8).
- **D13. A holder quorum outranks one admin.** Lifting a suspension needs any live holder;
  suspending or removing an admin or holder through the quorum path needs a holder as requester
  and k approvals and no admin. The one-admin path is limited in `apply`, suspends a person once
  until a lift, and never removes by waiting (section 5, rule 6).

**Open question for the owner**

- **Q1.** May a removal skip the co-signing gate of RFC 0050 (D6)? Proposed: split. (i) A
  credential, a device, or a person with no admin role and no holder key: yes, ungated and
  immediate. (ii) With a holder set, an admin, owner, holder or guardian: an ungated suspend that
  ends access at once; the removal itself stays co-signed (k approvals; no timeout); any other
  live holder can lift; `RevokeRole` of admin stays a role-only class D ungrant. (iii) Limits of
  five per signer and ten per network an hour, counted in `apply`. Everything that adds access
  stays gated. The simpler answers are worse: "all ungated" lets one stolen admin lock out the
  rest; "all gated" loses the one second for the case that needs it most. If the owner picks
  "all gated", the receipt shows the wait as its first step.
- **Q2.** `SetSignInRules` is proposed as class D (it decides which grants the authority writes
  by itself). Owner call: the alternative is class W, which a single admin plus Touch ID passes.

## 10. Build order, small PRs

Each is one PR with its own tests, a spec change where the log changes, and the benchmark
against main where it touches a hot path. No code PR is started before this RFC is accepted.

| # | PR | What it holds | Hot paths | Needs |
| --- | --- | --- | --- | --- |
| 1 | `feat(identity): the provider interface, Google and GitHub, against fake providers` | `src/identity/provider`: `Provider{Start, Exchange, Check}`, Google (ID token), GitHub (OAuth, REST), PKCE helpers, a fake provider server for tests; settings and `.env.example` lines. No wiring, no proto | none (sign-in is not a hot path) | |
| 2 | `feat(p2p): KindLink, KindSsoRules, KindSuspend, KindLift, and the split of class D, behind the reader fence` | the four kinds, apply rules 1 to 8, `VerifyVersion` 7, checkpoint state, the class D predicate of RFC 0050 by target (`Revoke`, `RevokeRole`, `ahto p2p revoke`), `ErrHolderFloor`, `ErrRateLimited`, no removal by waiting, the lift by any live holder, the quorum suspend, the TLA+ membership and co-sign specs gain "one subject, one live person", "a suspend never leaves fewer than k holders" and "a revoke of an ordinary member is ungated, of an admin is not" | `apply` and load: the existing `logv2` benches before and after, ns/op, B/op, allocs/op | PR 1 not needed |
| 3 | `feat(identity): StartProviderSignIn (completion key, device key hash), WatchSignIn, FinishProviderSignIn, BindDeviceKey, and the gateway callback` | the flow of 4.1: the gateway's verifier and `GET /signin/callback` on the existing mux, the phone relay frame, the pending list in memory; sealed token store and the derived keys (D12); rate limits; the redirect allow list | none | 1, 2 |
| 4 | `feat(identity): sign-in rules, admit by hand, re-sign-in every N days` | `Get/SetSignInRules` (class D, no gated role), `ListSignInRequests`, `DecideSignInRequest`, the `provider_resign_required` refusal only for a person with a link, the grace from the day the rules apply, the session cap at creation, and the test of 4.2 | `VerifySignIn` (one more comparison, benched) | 2, 3 |
| 5 | `feat(identity): a removal ends sessions and streams at once, with a receipt` | `OnChange` as a list, `Kick(person)` on every node, run cancellation, `Revoke` outcome fields and the rate limit, `LiftSuspension`, `WatchRemoval`, `GetRemoval`, `ConfirmRemovalStep`, the removal ack stream, `DONE_PARTIAL`, audit line, and the cut bounds of section 7 measured | the publish hook: bench of publish before and after, and the soak test (goroutines back to baseline, flat heap) | 2 |
| 6 | `feat(identity): the hourly provider check, suspend and removal when the provider says gone` | the checker, OK, LOST, GONE (suspend, then a second look), UNKNOWN (403, 429, the cap), `resign_grace`, role sync from teams without gated roles, revoke at the provider | none (a ticker on the authority only) | 3, 4, 5 |
| 7 | `docs, cli, mcp: sign-in rules and removal` | `ahto identity sso ...` commands, `docs/identity.md`, the MCP descriptions, a rehearsal of the one-second number on real hosts | | 1 to 6 |

The terminal app builds against a fake authority from the shapes in section 6 until PR 3 and
PR 5 merge. A change to a shape here is a change to that contract; the calls above are
the contract.

## 11. Duplicates found while reading

1. **Two "admit a newcomer by hand" queues.** `P2PService` join requests (peer id, compare code, in memory)
   and, with this RFC, `ListSignInRequests` (a person proven by a provider). They are different
   objects today (a peer at the transport, a person at identity) and the second needs
   the provider's account label, but an admin sees two inboxes. Not folded here; PR 4 will say
   whether a join request can carry an optional `account_label` and `grants` so one list shows both.
2. **Two invite and join paths.** `identity.CreateInvite/AcceptInvite` (`KindInvite`/`KindJoin`) and
   `p2p.CreateInvite/JoinNetwork/AnnounceJoin/AdmitMember` (peer pairing). They write different
   entries to the same log. This RFC reuses the first and does not add a third.
3. **A second reader of the membership log.** `netIndex` in `src/identity/persons.go:72` replays
   entries a second time beside `p2p.Snapshot`, and has its own `KindRevokePerson` case. A new
   kind must be added in both until the identity side reads the snapshot. PR 2 adds the two
   cases and a test that fails when the two disagree (`TestNetIndexAgreesWithSnapshot`); folding them is a separate change.
4. **Revoke has two shapes** (`Revoke` and `RevokeRole`) and `RevokeSession` for sessions; the
   removal adds no fourth.
5. **A `secret` type in `src/forge` that prints `***`**, and `src/internal/redact`. The provider
   code reuses both; if the review wants one place, `forge.secret` moves to `internal`.
6. **PKCE and a redirect handler would have been written twice** (once in the terminal app, once
   for the phone). They are in the gateway once (D11); the apps carry none.
7. **OnChange holds one hook**, used by `Node.Follow`; D5 turns it into a list rather than
   adding a second mechanism.

## 12. Not in this RFC

- Microsoft, an email code, SCIM provisioning (a provider telling ahto about people before they
  sign in), SAML. The `Provider` interface leaves room; none is promised.
- The terminal app's screens and receipt page.
- Attestation of raw device keys.
- A group-by-group team sync beyond "organisation and team to grants".
- Anything on the hot path of `Authorize`: the person's removal is read from the same snapshot as before.

## 13. Status log

- 2026-12-16: written from the code at `ad61fed3`; nothing built.
- 2026-12-16 (PR 2 built, `feat(p2p): KindLink, KindSsoRules, KindSuspend, KindLift ...`, from `a3683ab5`): the four kinds, apply rules 1 to 8, `VerifyVersion` 7, checkpoint version 5 (a flag byte for the co-sign and sign-in trailers), `ErrHolderFloor`, `ErrRateLimited`, `ErrNeedsApproval`. Found while building, and decided: (1) RFC 0050's gate (`KindApprovalUsed`, step 3) is not built, so `apply` had no class D check at all; the split is one predicate (`removalOf`, read by `apply` and by `Snapshot.PersonRemoval`, which `identity.Revoke` calls to write `KindSuspend`) and class D means an open, log-applied action that k holders approved for `OpDigest(kind, fields)`, complete at least `ActWindowD` ago, spent by the entry that uses it; step 3 will read the same digest. (2) `ahto p2p revoke` signs a peer out of the v1 log (`p2p.Log`, `ActRevoke`) and writes none of the v2 revoke kinds, so the CLI needed no change; the claim in D6 item 4 that it is covered "because the rule is in apply" is true only of the v2 log. (3) A holder's credential is class D too: one admin revoking holder keys would otherwise leave fewer than k holders. (4) `KindLift` carries the holder's signature (above). (5) "Owner" and "guardian" have no notion in the snapshot: they are class D when they hold `network.admin` or a holder key. (6) The rules message is in `identity.proto` (`SignInRules`, messages only, no rpc); `admit_by_hand` is a plain proto3 bool, so an entry that omits it reads as off, and the apply rule refuses off while a holder set stands and a rule grants a write role. PR 4 decides whether the field needs presence. Specs: `CoSign.sso` (suspend floor, ungated or gated removal by target), `SsoLink` (one subject, one live person), each with a window cfg.
- 2026-12-16 (round 2): a suspension never becomes a removal by waiting (only k approvals), and `RevokeRole` of admin stays a role-only ungrant; one suspend per person until a lift, and the holders' quorum path with no admin; limits per signer and per network counted in apply, WAIT with no holder set; any live non-suspended holder lifts and a suspended holder cannot co-sign or lift; the forward bound on log time; the Docker callback through the host process with `CompleteSignIn`, never trusting the bridge; `sign_in_id` kept out of URLs; the device key's hash committed at start; a stable random versioned subject key carried across a rekey; the bind nonce from `CreateSignInChallenge`; `PEER_OFFLINE` field meaning; `n = 0` for shared sessions; welcome-screen fields; phone admit TTL 1 s; ADR 0080 named for run_as; org_rules never network-wide.
- 2026-12-16: revised after review: apply and `ahto p2p revoke` split behind the reader fence and RFC 0050's class D
  list edited (D6); Q1 answered as a proposal (suspend for admins and holders, rate limit); the cut bounds
  of section 7; provider checks (`hd`, two looks, UNKNOWN cap, 403 and 429); `provider_resign_required` only for a linked
  person; sealing and HMAC keys named (D12); PKCE and the callback moved into the local gateway (D11);
  `SetSignInRules` class D with no gated roles; `DONE_PARTIAL`.
- 2026-12-16: PR 1 built (`src/identity/provider`, against `a3683ab5`): `Provider{Start, Exchange, Check}`, Google
  (ID token through `go-oidc` v3.22.0 with a fixed key set, RS256 only; `iss`, `aud`, `exp`, then the nonce and
  `email_verified` read here), GitHub (`oauth2` exchange, `forge.GetJSON` for `/user`, `/user/emails` and the
  organisation membership), PKCE S256 helpers on `oauth2`'s, `providertest` (a fake Google and GitHub in one HTTP
  server that plays the browser's step and checks the client secret, the redirect and the verifier), and the
  settings `identity.sso.google.client_secret_file` and `identity.sso.github.client_secret_file`
  (`AHTO_IDENTITY_SSO_*`, read with `adapters.Secret`, so no third copy of "read a secret file"). Decisions taken
  while building, for the review to challenge:
  1. `forge.secret` became `forge.Secret` (exported, `Reveal`) and `forge.StatusError` carries the status code of
     any other non-2xx answer: the checker must tell GitHub's 401 (LOST) from a 5xx (UNKNOWN), and `GetJSON` gave
     only text. The text of every error is unchanged.
  2. A GitHub account whose primary email is not verified (or that has none) is refused at `Exchange`, as Google's
     `email_verified` false is: the same rule for both providers, though GitHub's email is not the subject.
  3. The two-look rule is data: `Outcome.Final` (true only when the organisation check also says "not a member")
     and `TwoLook{MinGap}.Confirms(first, second)` with `DefaultGoneMinGap` 6 hours; the checker (PR 6) owns the
     counters and the clock.
  4. Google's `Check` is the refresh grant only (`invalid_grant` is LOST, anything else UNKNOWN). The Directory API
     check that turns a suspended Workspace account into GONE is not built (PR 6).
  5. The redirect allow list is not checked by `Start` (it checks only that the address is http or https): it
     belongs to PR 3 with the callback. Every request goes through `redirect.Policy`, so a redirect to another
     host is refused and the token stays on the host it was built for.
  6. Duplicates: none new. `adapters.Secret` (read a secret from a file) and `forge.Secret` (prints ***) are reused.
     `source.readHookSecret` (`lake.webhook.secret_file`) is a second reader of the same thing beside
     `adapters.Secret.Read`; folding it is left as a follow-up.
- 2026-12-16 (PR 5 built, `feat(identity): a removal ends sessions and streams at once, with a receipt`, ADR 0088): `OnChange` is a list; `Gateway.Kick`; one cutting goroutine per node; the receipt in memory; the removal ack stream (peers that are authority voters ack, others are a follow-up); `Revoke` answers with outcome, removal id and approvals; `LiftSuspension` gained a draft step and a signature field (the lift entry carries the holder's signature); a revoke of an already suspended person writes the final removal. Not done here: the cut bounds for the phone stream, the relay reservation and a real-host run (rehearsal, PR 7).
- 2026-12-16 (PR 3 built, `feat(identity): StartProviderSignIn ... and the gateway callback`, on top of PR 2's head `285c2049`; ADR 0089): the five calls (`StartProviderSignIn`, `FinishProviderSignIn`, `CompleteSignIn`, `WatchSignIn`, `BindDeviceKey`), `GET /signin/begin/<nonce>` and `GET /signin/callback` as one public surface on the existing mux, the phone's frame (`PhoneFrame.sign_in`, field 20, and `sign_in_result`, 21), the pending list in memory, the sealed store and the subject key (D12), one rate-limit bucket (`protocol.NewLimiter`), the redirect allow list, and the TLA+ property `LiftNeverRevives` in `SsoLink.tla`. Found while building, and decided: (1) the start answer needed a `begin_url` field; (2) step 1's `StartParams` accepts only an http or https return address, so the phone's app link is an https universal link and a custom scheme is not built; (3) `KindInvite` needs a maker that is a person, so the authority writes it as the person of its own admin key and refuses to admit a newcomer if that key is no person; (4) a GitHub rule with a team never matches (the team check is step 6); (5) the gateway and the authority are one process here, a remote authority hop is a follow-up; (6) nothing writes `KindMinReader` 10 until `SetSignInRules` (step 4), so a real network has no rules and every start answers `provider_not_enabled`; (7) the watch is tied to the 256-bit `sign_in_id`, not to the starting connection. Reviewer notes: (a) who may write a `KindLink`. `apply` takes no entry that an admin or the CA's delegate did not sign (src/p2p/snapshot.go, `apply`, the signer line, for every kind but genesis and epoch), so the authority's admin key signs it. The person-or-admin question is therefore at the service layer: the only writer is `BindDeviceKey`, which writes a link only for the person a provider exchange proved (the binding token names the person and the subject hash) and whose new key proved possession over a challenge nonce, and no rpc takes a person id for a link from a caller, so neither an admin nor another person can link an account to someone else; an admin gives a newcomer an account only through `admit_by_hand`, which still ends in the person's own bind. (b) the model-checked invariant that a lift never brings back a removed person is `LiftNeverRevives` (SsoLink.tla, cfg `SsoLink` holds, cfg `SsoLink.liftrevoked` shows the window) with the Go test `TestLiftNeverRevivesRemovedPerson`.
- 2026-12-21 (PR 4 built, `feat(identity): sign-in rules and admit-by-hand requests, plus sign-in capabilities`; Implements: RFC 0059): `GetSignInRules`, `SetSignInRules` (class D: refused with `INVALID_ARGUMENT` for a gated grant, an unknown grant or provider, no client id, a `check_every` under 5 minutes; written as one `KindSsoRules` entry, after `KindMinReader` 10 on the first write, so production `maxReader` is now `ssoReader`; with a holder set and no quorum it answers `FAILED_PRECONDITION` reason `needs_approval`), `ListSignInRequests` (paged, oldest first) and `DecideSignInRequest` (approve lets the waiting `WatchSignIn` finish with `BIND_DEVICE`, deny ends it `REFUSED`), and the `GetInfo` capabilities `identity.sign_in.google` and `identity.sign_in.github`, each present only while its client secret is mounted and the rules in the log's snapshot enable it (read per call, not at start). Deviations from the proto above, decided: `ProviderStatus` carries no `last_ok` or `last_error` (nothing records them until the checker, step 6), and `DecideSignInRequest` has no `grants` override or `reason` (the rules' grants stand). Order of a rules write, decided after review: the holder approval is checked first (`LogV2.SignInRulesApproved`), then the log's last time against the clock (the fence turns on the log time rule, reader 8, so the writer follows the rule of `logv2.go` `timeReader`: reason `clock_behind_log`, nothing written), then the fence, then the rules; a refused call writes nothing. The fence is written at reader 10 and so also turns on readers 8 and 9, which the code already reads. One predicate (`Service.enabled`) serves both. Diagram: art-e0c5ff7229f8bc72d605

## 14. Public-node identity safety (2026-12-17)

**What was asked.** Before sign-in goes on at a public node (issue #1811), three properties must hold in code: the node's identity network is its own, its deny lists stay with sign-in on, and its sessions are hygienic.

**Found (code at origin/main, 2026-12-17).**

- Sign-in is on for the network whose `authority.member` is set, so the identity network is always one of the node's p2p networks. A public node that also relays for a network someone else runs could point `authority.member` at that network, and then that network's admins would admin the node and every person it signs in would join that network. Nothing refused it.
- `cli/settings.go` added the P2P, phone-link and picture denies only with sign-in off. With it on they dropped out, so a public node listed its peer IDs and members to any role that held a read. The debugger deny already held on a public node with sign-in on (`debugDeny(true)`).
- Every identity rpc that creates an invite, grants or revokes a role or a person, or sets a policy or guardians is declared `NEED_ADMIN`; `TestEveryRpcAuthorize` already covered all rpcs by need.
- The session cookie was HttpOnly and SameSite=Strict, but Secure only when the hop to the node was TLS (`Caller.TLS`), so behind a proxy that ends TLS it was not Secure.
- The origin rule for cookie-authenticated writes (`sessionWriteRefused`, `cookieOriginRefused`) and its tests already held.
- The provider sign-in start and bind were limited (`signInRate`); the key or passkey sign-in start, its finish and an invite's redemption were limited only by the per-client request bucket.
- The admin listener is never started for a public node (`adminAddr`), but had no test.

**Decided.**

1. `Settings.Validate` gains `publicAuthority`: on a public node with p2p on, a network with `authority.member` set must be the node's own, shown by the CA key it holds (the `<id>.ca.key` file must load and its public key must be the network's `ca`), and no other network of the node is the same one (same id or `ca`). Refusal at start with an error that names the network and never prints key material. First built as "lists no bootstrap peer"; the security review found that a bootstrap node's entry (id, ca, announce, listen) has no bootstrap list either, so the CA key is the test.
2. `denyP2P`: on a public node the P2P, phone-link and picture services stay out of the catalog with sign-in on or off. With `protocol.allow_remote` alone they stay out only while sign-in is off: a team gateway's admins govern their network through them, and the roles already hold them to `NEED_ADMIN`. The cost on a public node: the admin uses the CLI on the machine for peer administration.
3. The session cookie is Secure on a public node for any caller not on this machine, whatever the hop.
4. `Service.throttled` takes from the existing sign-in bucket (`signInRate`, unchanged) for the sign-in start, the finish and the invite redemption, on a public node only, keyed per client address (`ahto-addr`, the limiter's own client key) so a stranger cannot drain it for the owner. Behind a proxy that sends no forwarding header every visitor shares one key and the cookie is not Secure; docs/identity.md says the proxy must send `X-Forwarded-For`.
5. Tests pin each property, including the ones that already held (admin rpcs refuse a non-admin, the origin rule, the admin listener).

**Built.** The PR that adds this section (ADR 0071 for the write gate it extends; no new ADR). Not proven live: sign-in with a real browser behind the demo's proxy.

## 15. Share links for testers (2026-12-18)

**Asked.** Professional and safe sharing of demo access: an invite is a link the owner sends, and the terminal app's Share sheet makes, lists and revokes it over the API (owner via the terminal app, 2026-12-18).

**Found (origin/main 8e4c4613).** Invites are log entries (`KindInvite`, a hash and roles, `access_ttl` in the arg), made by `CreateInvite`, listed by `ListInvites`, spent by `AcceptInvite`, closed by `Revoke`; the web app's `InvitePage` already joined with a passkey from `/#invite=TOKEN`. Names and anything personal cannot go in the log (study 0092). The node's audit journal (`ListAuditEvents`) is the event source the terminal app reads; no other bus exists. Duplicates: none new; the join is still two transports (gRPC and REST) over `SignPossession`.

**Decided (ADR 0092).** One link, `/invite#TOKEN`, shown by the existing `InvitePage`; a read-only invite is 72 hours and 90 days of access by default; `PeekInvite` for the page; an optional 6-digit code (hash only, five tries); sender, invitee, code state and device kept beside the log; events in the audit journal; `Revoke` reports the sessions and connections it closed. Threats: the token never in a URL or log (fragment, body), the peek rate limited per address and answering one NOT_FOUND for any non-invite, the code never stored or logged in clear, no secret in an event.

**Built.** `src/identity/invites.go`, `invitemeta.go`, `revoke.go`, the proto (`PeekInvite`, fields on `Invite`, `CreateInviteRequest`/`Response`, `AcceptInviteRequest`, `RevokeResponse`), `ui/app` (`InvitePage`, `identity.ts`). Not proven live: a browser on the demo, and the terminal `--code` flag.

**Follow-up (2026-12-21, study 0140).** `/invite` with no readable token shows `InvitePage` in a needs-its-invite state with one field for the link or token, instead of Home.

**Follow-up (2026-12-22, study 0140).** `/invite#TOKEN` with a token the gateway does not know says so and offers no passkey button; the button stays off until the peek has answered, for at most ten seconds; a later answer still counts. Any other peek error (network, rate limit, a gateway without the route) still lets the person join, because the accept call decides.

Diagram: art-e3e508a057bdb8e5941f (artifacts/diagrams/invite-page-a-link-the-gateway-does-not-know.json)

## 2026-12-21: sign-in on a fresh Mac from day one (owner decision)

Diagram: art-e0c5ff7229f8bc72d605

The owner answered three questions about how a Mac that has just been installed signs in with Google or GitHub. These are decisions and **next steps; none of this is built.**

1. **Built-in ahto OAuth apps, each Mac's own gateway as the authority.** ahto ships its own Google and GitHub OAuth apps. The gateway on each Mac is the authority of the network that Mac founds on first run. There is no hosted ahto server in the path.
2. **The Google desktop client secret comes from CI.** The secret of the Google desktop app is added to release builds by CI and is never in the repository. A source build keeps `identity.sso.<provider>.client_secret_file`.
3. **The owner registers both apps.** The owner creates the Google and the GitHub app. No agent creates, copies or stores their secrets.

What follows from them:

- **GitHub uses the device code flow**, which needs no client secret. `StartProviderSignInResponse` gains a `device` block (`user_code`, `verification_uri`, `expires_in`, `interval`) and the gateway polls GitHub until the person has entered the code.
- **Founder defaults.** A fresh network enables both providers, its first sign-in binds the founder, and everyone after is admitted by hand (`admit_by_hand` on).
- **Capabilities.** `identity.sign_in.google` and `identity.sign_in.github` (built in step 4) tell a client which buttons to show; with the built-in apps they are present on a fresh Mac without a secret file.
- 2026-12-21 (founding sign-in built, `feat(identity): a founded network signs its founder in from day one, plus CancelSignIn`; Implements: RFC 0059): (1) **Founder defaults.** `SignInRules.founder_signs_in_first` (field 14) is set by `Service.FoundSignIn`, which a node that founded its network (CA key held, or named as the founding's guardian) runs at start while it holds a provider's client secret: it waits for the genesis and for this node to lead the group, then writes one `KindSsoRules` through `putSignInRules`, the writer `SetSignInRules` now also calls (no second writer): the providers whose public `identity.sso.<provider>.client_id` is set, `admit_by_hand`, and the claim. The fence of the first rules write (`KindMinReader`) is the "once": rules an admin set or cleared are never written over, and a node whose key is no person of the network writes nothing. `exchange` binds the first account to the founder (the person of the node's own key, with the roles that person already holds, never more) only when the rules say so, the sign-in was started from a local socket for a browser, no account is linked to anyone, and `bindPerson` re-checks under one lock so two sign-ins cannot both claim. With `admit_by_hand` and no `allowed_domains` (Google) or no `org_rules` (GitHub), a newcomer now waits on the admin's list with the default grants instead of being refused `domain_not_allowed` or `org_or_team_required`: the list is the rule. (2) **Identity before it is mounted.** A gateway has no identity service until its next start after a network is founded (`authority.member`), so an identity call now answers `FAILED_PRECONDITION` with `restart_required` (a saved network is a member) or `identity_off`, on REST (`Options.IdentityOff`); `errOff` carries `identity_off`. Not built: `CreateNetwork` with `takes_invites` (PR for create-network-invites) makes the CA and the v1 genesis but not an `authority.member` entry or the founding log, so a network it makes is not an identity authority until that follows; no live mount (the surfaces and the authorizer are fixed when the gateway starts). (3) **`CancelSignIn(sign_in_id, completion_key)`**, public, idempotent: spends the state, begin nonce, offered binding token and waiting request; a watch ends `REFUSED` with reason `cancelled`; a wrong key is `PERMISSION_DENIED`, an unknown id `NOT_FOUND`; an exchange that finishes after a cancel is dropped. (4) **`begin_url` follows the address the caller reached the gateway on** (`Caller.Host`, `X-Forwarded-Host` only with `allow_remote` and a loopback or trusted peer): the host's port when the host is loopback, always on 127.0.0.1 so the begin cookie and the return address are one host. The begin and callback routes keep their local-socket rule, so a gateway in a container still needs the app's own listener and `CompleteSignIn`. Diagram: art-3ce83171be5d0435e4d8 Review fixes: the admin's list is capped at 64 requests (`join_requests_full`, the join protocol's reason) and holds one request per provider account (a repeat replaces the earlier, whose watch ends `superseded`), because `admit_by_hand` with no domain or organisation lets any account reach the list. Known limit: the founder claim trusted any caller on the node's local socket (the same trust as `ahto ui`'s one-time code), so on a multi-user host any local user could claim the founder until the first sign-in; requiring the founder's device key (the CA holder's key or a Touch ID-bound key) or limiting it to the gateway's OS user is a follow-up. 2026-12-21: the claim now needs the node's console, a caller on this machine's socket that also sends the gateway's write token (`Caller.Console`, set by the guard whatever `allow_remote` says); while the founding window is open (`founder_signs_in_first` set, no account linked yet) a caller on the socket without the token is refused first, with nothing stored, as `write_token_required` (the client retries with the token); a caller off the socket, a phone, and every start after the first link are ordinary sign-ins. Diagram: art-8a3a069b5f707943c6c7

### Built 2026-12-21: GitHub by a code, and the apps ahto ships

Diagram: art-4b933ea83519a595f426

Steps 1 and 2 of the decisions above are built; the founder defaults and cancel are in the entry above, and the founding rules take the built-in client ids too.

- **Device flow.** `provider.GitHub` gains `StartDevice` and `AwaitDevice` (`src/identity/provider/device.go`) on golang.org/x/oauth2's `DeviceAuth` and `DeviceAccessToken`, so the interval, `authorization_pending` and `slow_down` (+5 s) are the library's, and `access_denied` and `expired_token` map to `ErrDeviceDenied` and `ErrDeviceExpired`. The account is read by the same `account()` the code flow uses (numeric id, verified primary email only). `StartProviderSignInResponse.device` (`DeviceAuthorization`: `user_code`, `verification_uri`, `expires_in`, `interval`) is set instead of the browser address when GitHub has a client id and no secret, or `identity.sso.github.device` is on; the gateway polls under the sign-in's own lifetime, and expiry or a drop stops the poll. The device code and the token never leave the gateway.
- **Built-in apps.** `src/identity/builtin.go` holds the two client ids (empty until the owner registers the apps) and `builtInGoogleSecret`, set by `scripts/build.sh` with `-ldflags -X` from `AHTO_GOOGLE_CLIENT_SECRET`, a repository secret that `release.yml` passes to the build steps. The settings `identity.sso.<provider>.client_id` and `device` are new; the rules' client id wins, then the setting, then the build's own. `ahto version` shows `sso: google secret: built in | file | none`.
- **Mounting.** `wireSignIn` mounts sign-in when GitHub has a client id even with no secret, and `identity.sign_in.github` follows `enabled`, which no longer asks GitHub for a secret on a Mac.
- Not proven live: a real GitHub app and a real Google desktop app (none registered yet), a tag build with the real secret, the Windows build (it does not take the secret).


## 2026-12-21: two sign-ins, and revoke from the account (owner decisions)

Diagram: art-3ce83171be5d0435e4d8

Decided, not built.

1. **Account sign-in comes first.** A person signs in to their account on ahto.dev (the ahto.dev account service, which also holds download and billing). The network's own sign-in follows on the Mac: its gateway checks Google or GitHub itself, and the network person is tied to the account by the provider subject.
2. **Revoking the account ends network access in three layers.** (a) A signed push from the ahto.dev account service, at once. (b) A signed revoke list, fetched each minute, as the backstop. (c) Short network sessions, re-checked against the newest list.
3. **If the account service cannot be reached,** a network keeps using the last list it holds for up to 24 hours, and a push lands as soon as the link is back.

## 2026-12-21: a network made in Term is the authority, and sign-in from a container

Diagram: art-3ffc1dfda29d12cbbc4d

Built (Implements: RFC 0059; PRD 0017; ADR 0071 for the locality rule).

**1. `CreateNetwork` with `identity_authority`.** The request gains `identity_authority` (off by default: no existing setting changes meaning). With `takes_invites` it runs what `ahto p2p ca init` runs for an authority member, through the same functions: `initCA`, then `foundNetwork` (the founding log at `GenesisPath`), and saves `authority.member: true` with the `ca` line. After the next gateway start the identity service mounts and `Service.FoundSignIn` writes the founder rules once. Only one network may set `authority.member` (the settings check refuses two), so when a saved network, running or in the saved file, already is the authority, or `takes_invites` is off, the network is made as before and the response says `identity_authority: false` with `identity_authority_reason` (`authority_exists:<network>` or `needs_takes_invites`); it is not an error. A failure removes only what this call made: the CA key and log (as before) and the authority folder when this call created it (`madeCA.Undo`, reached through `undoUnlessSaved`); a folder that existed is left. One duplicate found: `cli/p2p_invite.go` `createNetwork` and `p2pCAInit` both made the CA and could both found; they now share `initCA` and `foundNetwork`, and `ahto p2p init --save --invites` has no authority flag yet (follow-up).

**2. `protocol.sign_in_peers`, sign-in from a gateway in Docker.** The begin and callback routes answered only `Caller.SocketLocal`. A gateway in a container sees the Docker bridge as its peer, so the owner's Mac gateway could not serve the browser leg. New setting `protocol.sign_in_peers` (IP or CIDR list, off by default, needs `allow_remote`; a 0-bit prefix is refused). The guard sets `Caller.SignInLocal` only for a path that is under `/signin/` once cleaned (`/signin/../rpc` is not) and is not a gRPC request, and only when the peer is in the list (give the one bridge gateway address, one address such as `172.17.0.1`; a range is refused by Validate) and not in `trusted_proxies`, the Host and any Origin are loopback and the request carries no forwarding header. `Caller.LocalBrowser()` (`LocalSocket` or `SignInLocal`) is read by the two routes alone. `SignInLocal` is never `Loopback` or `SocketLocal`, so no write, no other route and no founder claim opens (the founder line in `StartProviderSignIn` is unchanged and reads `LocalSocket`; a test starts a sign-in as a bridge-peer caller and it waits on the admin's list).

Threat reasoning. Who can reach the port: on Docker Desktop the published port arrives from the bridge whatever the client's address, so the peer check cannot tell the owner's browser from a LAN machine when the port is published on all interfaces; the operator publishes it on `127.0.0.1` only, which the docs say. The Host check is the browser's honest signal (a page that rebinds a name, or a LAN browser, sends another Host and is refused), but a program can forge it, so the check is not the defence. What a forged request gains: `begin` needs an unspent 128-bit nonce only the starting app holds, and spends it; `callback` needs the cookie that `begin` set to that browser, the state and the PKCE verifier the gateway keeps; without them it gets the same page as an unknown state. So a forged request reaches nothing a stranger could not already reach, and the setting adds no authority. Not widened: the founder claim.

Tests: `src/protocol/signinpeers_test.go` (loopback ok; bridge peer ok only with the setting; LAN peer, LAN or rebinding Host, foreign Origin, forwarding header, listed proxy and validation refused), `src/identity/ssofounding_test.go` `TestSignInPeerNeverClaimsFounder`, `cli/p2p_create_invites_test.go` (flag on, default, another authority, no invites, failure undo, and two creates racing: the loser gets `authority_exists`, not `settings_invalid`). Not proven live: a real restart that mounts identity on a Term-made network, and a real browser through a Docker published port.

## 2026-12-22: who reports a client's removal step

Diagram: art-bc0366c08107b896381f

`ConfirmRemovalStep` now asks for `NEED_ADMIN`, the same need as `Revoke`, `GetRemoval` and `WatchRemoval`. The step is reported by the client that asked for the removal, and only an admin asks for one, so all four rpcs of a removal have one rule. `LiftSuspension` stays `NEED_SESSION`: a holder signs it, and a holder need not be an admin.

- **`WatchRemovalResponse.reported_by` (field 10)** is the person id of the admin whose client reported the step. It is empty for a step a node recorded itself, so a reader of the receipt can tell a report from a measurement. The number in the report is still the client's word, as said at `STEP_SHARED_SESSIONS_CLOSED` above.
- **Clients.** No released client calls the rpc against a gateway yet. The terminal app will call it right after `Revoke`, in the same signed-in session, so the new need changes nothing for it.
- **Not chosen:** only the one person who asked for the removal. An admin may finish what another began, and the receipt now names both (`removed_by`, `reported_by`).
- **Proof.** `TestConfirmRemovalStepIsAdminOnly` calls through a gateway: a holder who is no admin gets `PERMISSION_DENIED`, two admins are taken, and the receipt names each. With the old need it fails. No hot path: the rpc is one call per removal.

## 2026-12-28: a web page's session in two parts

Diagram: art-424d95042e61ccb4ea0e (artifacts/diagrams/page-session-two-parts.json)

**Decided.** The secret of a session that a web page opens has two parts of 32 random bytes. The session's id is the SHA-256 of both together, and the node keeps the id only, as before. A page's call needs both parts; its cookie alone is no session.

- **First part:** the cookie, `HttpOnly` and `SameSite=Strict` as before, now named after the port of the page's address (`ahto_session_8088`), so two gateways on one computer keep a session each.
- **Second part:** once, in the answer that opens the session (`Session.page_secret`), then in the page's storage. The page sends it in the `ahto-page` header. A WebSocket opened by a page takes no header, so there it is an offered subprotocol; the gateway answers with `ahto` or `mqtt` and never with the part. It is in no address, cookie, log or later answer, and a sign-in that renews a session gives no new one.
- **One place** (`callerOf`) turns a request into a session, for every surface. There is no list of exceptions: with one part missing the id names no session.
- **Files and pictures from `/raw`** are fetched by a signed-in page and shown or saved as a copy, with exactly the media type `/raw` answered. With sign-in off the plain address is used, as before.
- **Both loopback addresses.** A gateway that runs on the machine itself, on a loopback address, holds both: `127.0.0.1` and `::1` at its port. Where the machine has only one, it goes on with that one and says so in its log. If another program holds the other address, the gateway does not start and says what to do.
- **A program** (Ahto Term, the `ahto` commands, an agent's MCP client) keeps one secret, handed over as before and sent in the `ahto-session` header or the `ahto_session` cookie. A caller is a page when it sends `Origin`, `Sec-Fetch-Site` or `ahto-page`; for a page the `ahto_session` cookie is not read. `Sec-Fetch-Mode` or another cookie makes no page, since HTTP clients of programs send them.
- **Cached files:** an answer that never changes is kept by the browser per both parts (`Vary` names `ahto-page` too).

**What changes for clients.** A person signs in once more in each browser after the update: a stored session of a browser (its client begins with `Mozilla/`) without a mark of its parts is ended at the start, with the reason `one_part`. Programs stay signed in, also those that send the cookie. A `/raw` address opened in a tab of its own is refused while sign-in is on; the page's download works. The session file gains a field that an older ahto ignores, so going back works; there each browser signs in once more too.

**Not chosen.** A second check beside the cookie, with a list of surfaces to guard: each new surface could forget it. The whole secret in the page's storage: a script fault on the page could then read all of it.

**Proof.** `TestPageSessionTakesBothParts` (each part alone, on every way in, gRPC and a socket included), `TestNoGetOpensASession`, `TestImmutableVariesByTheSession`, `TestServeHoldsBothLoopbacks`, `TestServeRefusesATakenLoopback`, `TestOnePartSessionsOfBrowsersEnd`, `TestAuthorizeCaller`, `ui/app/test/page-part.test.ts`, and a run in Chrome against a gateway: sign-in, reload, a second tab, both sockets, a picture in a README, downloads, a refused download, sign-out; the sign-in, sockets and picture also in WebKit, by name and by number; the update from 0.2.14 and back. Hot path, `callerOf` on every request, M4 Pro, main then this change: no session 210 to 198 ns, a program 310 to 305 ns, a page 437 to 465 ns, with one or two allocations fewer.

## 2026-12-27: founding a network turns sign-in on without a restart (design)

Diagram: art-1d02999c2b2f190f8e36 (artifacts/diagrams/founding-a-network-turns-sign-in-on-without-a-restart.json)

Design only. No code until the terminal app has named what it needs.

**Asked.** `CreateNetwork` with `identity_authority` saves a network with sign-in, and the gateway then asks for a restart. A first network should work at once.

**Found** (main `679c8be2`, read, not run).

- `p2pRuntime.apply` (`cli/p2p.go`) starts any other new network live. It refuses one with `authority.member` after the start.
- `gateway()` (`cli/settings.go`) takes the sign-in service once. About 25 places there ask whether it exists. They decide the checks of a call (`Options.Authorize`, `Hide`, `Holds`, `Recheck`, `Redact`, `SessionError`, `Tester`, `Grants`), which rpcs a remote gateway serves (`denyP2P`, `debugDeny`), whether a write token is made, and whether `/signin/` and `IdentityService` are mounted.
- `src/protocol` asks `opts.Authorize != nil` in about 12 places, some of them twice within one call.
- A stream opened without sign-in has no recheck running (`Stream.watch` starts only when `Options.Recheck` is set), so nothing would end it later.
- The scope of an `Idempotency-Key` holds the write token without sign-in and the person with it (`records.go`).

**Proposed.**

1. **One value for all checks.** The hooks move from `Options` into one immutable value, `*Identity`, behind an `atomic.Pointer` in the gateway. A call loads it once at its start and uses that value to its end, so no call is judged half by the old rules and half by the new ones. The services in `cli` (`SetStanding`, `WithRoleView`, `SetAudit`, pull states) read the same holder. This replaces the `m != nil` tests; it is no second copy of them.
2. **Start first, switch second.** `apply` starts the service beside the running gateway, waits until it is leader and `NotReady()` is empty, then stores the value once. From that store on, every new call meets default deny.
3. **What is open ends.** After the store, every stream and WebSocket session opened under the old value is cancelled with `unauthenticated` and a reason that names sign-in. A stream registers first and loads the value again after that; when it changed, the stream ends itself. Without this order a stream that loaded the old value before the store and registered after the sweep would stay open with nobody to end it. A unary call in flight ends under the rules it began with.
4. **A failed start leaves a gateway that works, now and after a restart.** The wait for the leader ends after 10 seconds. Then the new service is closed and the old value stays. Today a saved `authority.member` whose service does not start is fatal at the next start (`serveP2P`), so leaving it saved could leave the owner without a gateway. So the call takes back what it made for sign-in, the setting and the founding files, with the undo `createNetwork` has. The network stays, with invites and without sign-in. The answer says so in the fields it has: `identity_authority` false and a reason, `authority_start_failed`. Asking again is safe.
5. **Mounted from the start.** `IdentityService` and `/signin/` are always mounted and answer `identity_off` until the switch, as an identity call does now. The catalog of rpcs is rebuilt at the switch, with the same function the start uses.
6. **The founder brings a key, in a step of its own.** Not in `CreateNetwork`: whoever holds only the write token could then leave a lasting key of an admin. See "The first key turns sign-in on" below.

**What a caller sees.** After the switch a call gets exactly the answer it would get after a restart with the same settings. So everybody who wrote without sign-in needs a credential from then on:

| Caller | Holds after the switch | Who gives it | Until then |
|---|---|---|---|
| The terminal app | a session by the founder's key, and its own agent credential with `phone.link` | the founder, with the first sign-in | the phone link and tasks are refused; it says "sign in" |
| `ahto` on this machine | the node's key, as today | nobody, it is there | works |
| The MCP connection of each agent | the agent credential of this machine, by `ahto mcp-headers` or `ahto mcp-proxy` | one run of `ahto setup`, for all agents together | every call is refused with the reason and that one step |
| The web page | a session | the founder's key or the one-time code of `ahto ui` | the sign-in page |
| A paired phone | what it had: its admission in the network and its signing key | founding carries live members over as workloads | the link pauses until the terminal app has signed in |

The terminal app says this before the click, with the names of the clients that called lately. The call log keeps the names of MCP clients since the last start, in memory; that it is enough is to be shown.

**Work that goes on.**

| Work begun without sign-in | After the switch |
|---|---|
| A crawl or an index build | goes on; it is the gateway's own work and asks no caller |
| A unary call | ends under its old rules, within its limit of 30 seconds |
| An agent run | the run itself goes on and its record names no person; what its program asks the gateway needs a credential and is refused without one. So the app asks before founding while a run is open |
| A subscription over MQTT or a WebSocket | ends, and the client connects again with a credential |
| A tool list a client keeps | the gateway sends `tools/list_changed` where the connection stays; a refused tool answers with the reason in any case |

**Cost.** One atomic load for each call and one for each stream. To be measured with the invoke benchmark against main; more than 5 ns or any new allocation is a reason to stop.

**Tests before code is called done.**

| Case | Must hold |
|---|---|
| From founding to the first sign-in | no caller but the founder gets in, on REST, gRPC, MCP, WebSocket and MQTT |
| Calls during the switch, with `-race` | each is judged by one value from start to end |
| A stream opened before the switch | ends at the switch and gives nothing after it |
| The service does not start (no leader in time, a file that cannot be written, a taken port) | the same calls get the same answers as before, and a real restart comes up |
| Many streams open during the switch | none of them is alive after it |
| Founding with a key | only that key becomes the founder; a wrong or missing proof founds nothing |
| The same create asked again after a cut connection | tells the true state and founds nothing twice |
| Two creates at once | one becomes the authority, the other answers `authority_exists` |
| Switch, then a real restart | a table of calls gets the same answers in both |
| A retry with the same `Idempotency-Key` across the switch | it is not answered with what another caller stored |

**Agreed with the terminal app.** One answer, when sign-in is ready, and no event. Aim: 2 seconds; limit: 10.

**A smaller first step, to be decided first.** A first network may need no sign-in at all. With invites only (`takes_invites`), a phone joins with an invite and an admit, and the asks and answers work: the service serves this machine only while sign-in is off, and serves only the phones the terminal app names. The phone signs each answer with its own key, which the terminal app kept at the admit. What is weaker than with sign-in:

- Any program of the same user on this Mac that reads the write token can make an invite, admit, revoke, or put an item before the phone. It cannot answer in the phone's name.
- Records name no person, and a removal gives no receipt.
- All callers have the same rights. That is right for one person and wrong for two.

So sign-in is due before a second person joins. An existing network is made an authority today only by `ahto p2p ca init` with the setting and a restart; live members are carried over. If the first step is taken, the switch of this section belongs to that moment, and `CreateNetwork` needs it only for a network that starts with several people.

**Also to correct:** the comments in `p2p.proto` say `restart_required` is always true for `CreateNetwork` and `JoinNetwork`. The server sets it by the result of the reload.

## 2026-12-29: the first key turns sign-in on (design)

Diagram: art-0c9317aa537bf82cc6bf (artifacts/diagrams/the-first-key-turns-sign-in-on.json)

Design only. The red team has read it; their points are in it. It uses points 1 to 5 of the section before (one value for all checks, start first and
switch second, open streams end, mounted from the start) and says who starts it and what is written.

**Asked.** Whoever sets up a first network in the terminal app is signed in at ahto for good: no code, no invite, no restart.

**Found.** A network made by the setup takes invites and has sign-in off. `ahto identity add-key --begin` answers there "identity is
off on this node", as it adds a key to a sign-in log that does not exist yet. The founding log can be written only with a restart after it,
and with the node's key alone, so the first sign-in is open until a person takes it.

**Proposed: one pair of commands on the gateway's machine.**

1. `ahto identity first-key --begin` asks the gateway for a nonce. It works once, for five minutes, and is kept in memory; a second `--begin`
   ends the one before. It is refused when no network takes invites, and when more than one does and none is named. It prints the network id,
   the node's peer ID, the fingerprint of the member log, the nonce and the state: `none`; `waiting`, a beginning from a failed start is there; or
   `on`. With `waiting` and `on` it names the owner's keys that are in it, and `on` gives no nonce. Nothing is written.
2. The app builds the text from what `CreateNetwork` answered, not from what was printed: `ahto/first-key/v1`, the network id, the peer ID, the
   member log's fingerprint, the nonce and the new key's id, one on each line. One finger signs one
   text, and the text fits no other step. The exact bytes are below.
3. `ahto identity first-key --finish` takes the key, its signature and the nonce through `--from`, checks the short code as `add-key` does, signs the same text with the
   node's key, which it reads on that machine, and sends both to the gateway (`IdentityService.StartWithKey`, this machine only). The write
   token alone is refused. That is the right `add-key` has today, no wider one.
4. The gateway checks the nonce, the three values against its own, and both signatures. Then, under the lock of the member log, it writes the whole beginning in one file,
   starts the sign-in service beside the running gateway, saves the setting and switches.
5. The answer has the fingerprint of the sign-in log and the ids of the owner's keys. The app compares both with `ahto p2p network` and
   its own key, and only then says that the person is signed in for good.

**The exact bytes.** Six lines of UTF-8 with one `\n` between them and none at the end. The nonce is 64 lower-case hex characters. The key id is the key as the log
keeps it and `add-key` takes it (`KeyV2`): the type byte, then the public key; for P-256 `02` and the 65 bytes of the uncompressed point, 132 characters. The
signature is what `VerifyKey` checks: for P-256 ECDSA with SHA-256 over these bytes, not a hash of a hash, as r and s of 32 bytes each, 64 bytes and no DER; either
form of s. The node's Ed25519 key signs the 32 bytes of the SHA-256.
Test vector: network `home`, peer `12D3KooWExamplePeer`, fingerprint `sha256:example`, the nonce of the bytes `00` to `1f`, and as the key the base point of P-256
(the public key of the private key 1): `02046b17d1f2e12c4247f8bce6e563a440f277037d812deb33a0f4a13945d898c296`
`4fe342e2fe1a7f9b8ee7eb4a7c0f9e162bce33576b315ececbb6406837bf51f5`, one line in the text. 255 bytes, SHA-256 `0e639df88fd374b202a3499ed65b2bdf3435753c9374600504ecb42e33bbbd89`.
A signature of it by that key, with the nonce of RFC 6979 and the low s, so it is the same each time: `2b70e72fd9739bd64941ba3acec1693f679f6f54dabe86799a920c34692647c2`
`6a44542501dbdb4ea7f16f6a2089d0abb97fea77bbef941d0e34ebe100495414`, r and then s. `VerifyKey` accepts it, and refuses it with its last bit changed.

**What is written.** `authority.Found` as today, with one more credential for the first person: `Founding.Credential` becomes a list, the node's
key and the person's. It is one file, written whole and renamed, so there is no state with an owner and without their key.

**The app's signature is only a proof.** It is checked once and never written into the log. Every entry after the delegation is signed by the node's key (`Founding.Admin`), as `add-key` does today. That
matters because `VerifyKey` takes either form of s and an entry of the log must have the low one (`domainV2.verify`): a signature from an app would need that check before it
could ever be one of an entry.

**Devices admitted meanwhile.** Founding carries the live members of the member log over. A device admitted or removed between the founding and the
switch would be missing, or still there. So admitting, removing and joining wait for the member log's lock until the
switch or its undo, ten seconds at most.

**When something goes wrong.**

| When | What is left | The next try |
|---|---|---|
| The finger is cancelled, or the nonce runs out | nothing was written; invites work, no restart | `--begin` again |
| Cut before the file is renamed | nothing | `--begin` again |
| Cut, or the service does not start, after the file is there | the file with both keys; the setting is not saved, so the gateway works without sign-in, also after a restart. The answer says `start_failed` | the same key, with a new nonce and both signatures: the device list is brought up to date and the start is tried again. Another key: refused with the reason `other_first_key` and the short fingerprint of the key that is there |
| Cut after the setting is saved | sign-in is on, now or at the next start, with the person's key in it | `--begin` says `on` and names the key |

The order is: the file, the service with a leader, the saved setting `authority.member`, the switch. So sign-in is never on without the person's key, a saved setting never
names a service that has not run once, and no caller ever meets sign-in on a gateway that would come up without it.

**How an app knows.** ahto names `identity.first_key` among its capabilities, as the program itself says them. The program the app runs and the gateway that answers can be of
two versions, so each says it for itself and both have to. An app that misses one offers no finger in
the setup and does not turn sign-in on. An error is never read as the answer.

**What changes for other callers** is the table in the section before: from the switch on every caller needs a credential. The app therefore
signs in with the new key at once and runs `ahto setup` for the agents of that machine in the same step.

**Agents that are connected at the switch.** Tried on 29 December with a restart in the place of the switch. An agent behind `ahto mcp-proxy` goes on by itself: with
`--headers-helper` already today, as the helper starts anew for each sign-in; with this machine's own key since the proxy reads the settings again (ADR 0062, 29 December). One with a plain HTTP entry is refused until setup has run and it has connected again. So
`ahto setup` writes the proxy, or the headers helper, from the start, also while sign-in is off: both work there and send the write token. Then nobody
has to be connected again at the switch. To be proven with a real agent of each kind that was connected before; what a client that runs the headers helper itself, without the proxy, does in a
connection that is open is not known yet.

**To decide by the owner.** A founder with a key of their own needs no open first sign-in, so the rule that lets the first Google or GitHub sign-in
become the owner is off from the start. Whoever has a key or passkey of their own can then not connect Google or GitHub to themselves, until that is built.

**After the review of this design (29 December).** Five points were added, and the open questions are answered.

1. *One beginning for every way to begin.* Today `foundNetwork` (`cli/p2p_members.go`) is content with any founding that is already there. So the file of a failed first key would decide the owner of a
   network that is begun later by `ahto p2p ca init`, by `CreateNetwork` with `identity_authority`, or by setting `authority.member` by hand. Each of these ways names the keys in a founding it finds and
   refuses to go on, unless it brings the same key.
2. *A second try is a whole new try.* It needs a new nonce and both signatures again, also with the same key. It only adds entries to the founding that is there and never makes a second genesis. Nothing of
   that log leaves the machine before the switch.
3. *A switch that fails after the setting is saved.* The setting is taken back, and the answer is `start_failed`. If it cannot be taken back, the answer is `saved_not_on`: sign-in will be on after the next
   start. The app says that the person is signed in only after a call without a credential was refused.
4. *The member log may move by itself.* Entries come from the network too, not only from calls. The head of the member log at the founding is kept and compared at the switch; what came between is carried
   over first. A removal that had to wait is done before the answer, or the answer names it as failed. The lock is taken only after both signatures were good, so nobody can hold it with a wrong one.
5. *`first-key --discard`* exists for a founding whose key is gone. "Sign-in was never on" is a mark beside the log, written before the first switch, and not the setting, which the write token can change. The
   file is set aside under another name, not deleted. The node's key signs a text of its own, `ahto/first-key-discard/v1`, with a nonce and the fingerprint of the file.

- The answer of `--finish` holds no session: it would be a secret that passes through `docker exec`, and the signature was given for another text. If that is wanted later, the app makes the secret and its hash
  stands in the signed text.
- A failed start keeps the file, with points 1 and 2.
- In a container both commands run by `docker exec`, as `add-key` does.
- `--begin` is refused to a call with a browser's `Origin` and to one from another machine. With the state `on` there is no nonce, so "answers as done" in the table is the answer of `--begin`.

**Tests before it may merge**, each on a running gateway: the three values wrong, one at a time; a nonce used twice and one after five minutes; the write token
without the node's key; the text of `add-key` and of a sign-in in the place of this one; a cut before and after each write; a device admitted during the
switch; an invite after a cancelled finger without a restart; a signature with the high s, which is accepted and leaves no trace in the log; the second try with the same and with another key; streams open at the switch; an invite made before the switch and used after it; the mapped port of a container; each other way to begin with a founding of another key there; an entry of the member log that comes from the network between the founding and the switch; a switch that fails after the setting is saved; `--discard` after sign-in was on once; a restart after each of them.

**Smallest first part.** Points 1 and 2 of the section before (one value, a live start) are the larger work and change no behaviour alone. They come first, as their own pull request.

## 2026-12-29: older programs sign in at a newer gateway

Diagram: art-5933905251f0ba6fa5c8 (artifacts/diagrams/older-programs-sign-in-at-a-newer-gateway.json)

**Found.** An `ahto` program of 0.2.12 to 0.2.15 could not sign in at a gateway of 0.2.16 or 0.2.17 over HTTP:
`unknown field "page_secret"`. That is the way of `identity join`, `identity login`, `mcp-headers --url`, and of
`mcp-headers` for a gateway in a container, so agents of such a machine lost ahto's tools with the update of the
gateway. Two causes met: the gateway writes every field of an answer also when it is empty, and the program refuses
a field it does not know (`callBody`, `src/identity/client.go`).

**Decided.**

- `Session.page_secret` is `optional`: it is in the answer only for a page that gets one. A released program cannot
  be changed any more, so the same holds for each field that is added to an answer those programs read.
  `TestOlderProgramsReadAnswers` reads those answers with the format of 0.2.12, the oldest kept working.
- A program from now on passes over fields it does not know.

**Left as it is.** `ahto node stats verify` of 0.2.12 and 0.2.13 reads the networks with the same reader and refuses
`Network.running`, which every gateway since 0.2.14 sets and the app needs. It says "not checked"; nobody is locked
out. The test names this field as the one exception.

**Tried** with the released programs 0.2.12, 0.2.13, 0.2.14, 0.2.15 and 0.2.16, each with its own folder: join with an
invite, login, `mcp-headers`. At a gateway of 0.2.17 the first four fail; at the repaired one all five work, and a
new program too.

## 2026-12-29: one value holds every sign-in check (built)

Diagram: art-9a2d4cf8a0728120a0ac (artifacts/diagrams/one-value-holds-every-sign-in-check.json)

**Asked.** Sign-in is to go on while the gateway runs, so that a first network works at once. This is the first part of that. It changes no behaviour.

**Found** (main `18ab7532`). The gateway kept ten checks as separate fields of `protocol.Options`: `Authorize`, `Hide`, `Holds`, `Recheck`, `Redact`, `SessionError`, `Tester`, `NamesVisible`, `Authority` and `Grants`. A call read them one after the other. Four parts read them once, when the gateway started: a surface that does not authorize, the write token in the web page, the tool list of MCP, and the base service.

**Built.**

- `protocol.Identity` (`src/protocol/identity.go`) holds the ten checks. It never changes once it is made. The gateway holds one behind an `atomic.Pointer`. The zero value is sign-in off.
- `Invoke` and `AuthorizeHTTP` load it once and hand it to every check of the call: the write gate, the gate for this machine, the decision, the filter of the answer, and the scope of an `Idempotency-Key`. A stream keeps it for its rechecks.
- The four parts that asked at the start now ask for each request.

Outside a call the value in force is read again where a request asks something else of it: the rate of a tester, a session that has ended (MCP), what the page, the tool list and the guide show, and whether a surface that does not authorize is served. None of these lets a call through; `Invoke` and `AuthorizeHTTP` decide after them, with one value.

Three rules came from the Red Team's reading of the first version:

- `Options` holds the value under a name (`Options.Identity`). As an embedded field its checks could still be read one by one from the options, which the gateway empties at the start, so a reader would have found sign-in off.
- The cache headers of an answer that never changes follow the value that let the request in (`Gateway.admittedBy`), not the one in force when the answer is written. An answer that was authorized for a person is never marked for shared caches.
- One function, `Gateway.setIdentity`, puts a value in force, at the start and later. It drops the tester check when `protocol.limits.tester` is off.

**Not in it.** Nothing replaces the value yet, except the tests. The next section has the rest.

**Measured** on an M4 Pro, four alternate runs of each, middle: `BenchmarkInvoke/unkeyed` 3,300 ns before and 3,100 ns after, 80 allocations in both; `keyed` 6,790 and 6,514 ns, 125 in both; `BenchmarkOpenStream/serial` 44,593 and 43,812 ns, 514 in both. The differences are within the noise: no slower.

**Tests.** `TestImmutableFollowsTheSignInOfTheRequest`: the cache headers of an answer whose sign-in changed on the way. `TestACallKeepsItsIdentity`: a value that takes the place of another while a call is decided counts for the next call only. `TestEveryPartReadsTheIdentityInForce`: the page, the tool list, a surface that does not authorize and a call all say the same before and after.

## 2026-12-29: sign-in goes on while the gateway runs (built, nothing calls it yet)

Diagram: art-1d02999c2b2f190f8e36 (artifacts/diagrams/founding-a-network-turns-sign-in-on-without-a-restart.json)

**Asked.** Points 1 to 5 of the design of 2026-12-27, so that the first key of a person can turn sign-in on without a restart.

**Built.**

- **One holder in the command line.** `signIn` (`cli/signin.go`) holds the sign-in service, none while it is off. The settings, the runs, the tasks, the pull requests, the debugger, the monitors, the intake of telemetry and `GetInfo` ask it at each call. Before, about 25 places asked once, when the gateway was built. With sign-in on, a caller who came in without it has no person and is refused as anybody else who is not signed in.
- **`Gateway.SwitchIdentity`** (`src/protocol/identity.go`) puts another value in force and makes the catalog of rpcs again. Every value carries its own end. A stream, a WebSocket, an MQTT connection and an event stream of MCP hang on the end of the value they read, with `context.AfterFunc`. That call runs at once when the end is there already. So a stream that read the old value before the switch and hangs itself on it after the switch ends as well, and no list has to be compared. `Recv` looks at the end before it hands an answer on. The status is `unauthenticated` with the reason `identity_switched`. A call with one answer ends as it began.
- **The rpcs left out follow the value** (`Identity.Deny`): the debugger, the network and the pictures on a gateway that takes remote callers are left out by other rules with sign-in than without.
- **Mounted from the start.** `IdentityService` is mounted when the gateway starts (`identity.LocalWhen`), as its in-process server takes no service later. It is in the catalog only while sign-in is on (`Local.WithSignIn`). `/signin/` answers `identity_off` until then.
- **The admin listener ends with the switch.** With `allow_remote` a second gateway on loopback serves `P2PService` without sign-in. Its server waits up to five seconds for open requests, the one that turned
  sign-in on among them, so from the switch on it refuses every call and its open connections end (`TestAdminListenerEndsWithTheSwitch`).
- **Start first, switch second.** `p2pRuntime.turnOn` (`cli/p2p.go`) starts the sign-in service of a network that runs here, waits up to 10 seconds until it leads and has its genesis, and then switches. The node keeps its connections. After an error the service is closed, the node follows its own log alone again (`Node.Unfollow`), and the gateway goes on as it was. The admin listener ends just before the switch, as it answers without a session.

**Not in it.** No rpc and no command calls it. A saved `authority.member` still waits for a restart at a reload, so nothing turns sign-in on by the way. The commands of the first key come next; they also take back the setting and the founding files when the start fails.

**One difference to a restart.** A gateway that takes remote callers and starts without sign-in does not open the debugger's store. After the switch its rpcs answer as closed until the next start.

**Measured** on 2027-01-02 against main `681dce57`, an M4 Pro, six runs each in turns, middle. A call costs the same time: `BenchmarkInvoke/unkeyed` 2,827 ns before and 2,825 ns after, `keyed` 6,216 and 6,178 ns, with the same allocations and 32 to 51 bytes more. Opening a stream costs more: `BenchmarkOpenStream/serial` 38,642 ns before and 39,764 ns after, 514 and 517 allocations. The three are the hook on the end of the value. The design named any new allocation as a reason to stop and look, so this was looked at: the hook is what ends every stream without a list to compare, it is paid once for each stream and not for a message or a call, and it stays.

**Tests.** `TestSignInGoesOnWhileTheGatewayRuns`, with and without `protocol.allow_remote`: a start without a founding fails and changes nothing; after the founding a read without a session is refused, the first step of a sign-in is not, and the node is the same one. Then the gateway is started again with the same settings: the OpenAPI document, the rpcs left out, the surfaces, the tools and the answers to eleven calls are the same as after the switch. `TestSwitchIdentityEndsWhatIsOpen`: a stream over REST, a WebSocket, MQTT and an event stream of MCP end. `TestSwitchIdentityMissesNoStream`: 64 callers open streams one after the other during the switch, with `-race`; all end with the reason, and one held open gives nothing after it. `TestServicesFollowSignIn`: what the services were handed before the switch follows it.

## 2026-12-29: the first key turns sign-in on (built)

Diagram: art-0c9317aa537bf82cc6bf (artifacts/diagrams/the-first-key-turns-sign-in-on.json)

What the design above asks for, on top of the live switch. New: `ahto identity first-key --begin`, `--finish` and `--discard`, the three calls behind them, and the
capability `identity.first_key`, which the program and the gateway each say of themselves.

**Where it differs from the design.**

- *The calls are in `P2PService`*, beside `CreateNetwork`: `BeginFirstKey`, `FinishFirstKey` and `DiscardFirstKey`. The design named `IdentityService`, but that is not served while sign-in is off. The
  command reaches them as `ahto p2p status` does, so in a container through the listener that only the container itself can reach.
- *The mark has three words.* It is the file `began` in the network's authority folder: `pending`, a first key wrote the founding and sign-in was never on with it; `starting`, the setting is about to
  be saved; `on`. One mark that only says "sign-in was on" is not enough: cut between the mark and the setting, it would later speak for a key whose sign-in never began.
- *No mark means as before.* A founding from an older version has none, and nothing is refused because of it. A first draft refused every founding with a key it did not know. A network whose node key
  was replaced after its founding would then not have started its sign-in again after an update. `TestMemberRestartKeepsGenesisAndFoundsNothing` found it.
- *A network whose sign-in was on takes no first key*, also when the setting is off again and also from before there was a mark (then the authority group's files say so). The setting can be
  changed with the write token, and a first key would add an owner.

**The order of writes, and what a cut leaves.**

| Cut after | Mark | At the next start |
|---|---|---|
| the mark, before the founding | `pending` | no founding: any way to begin works |
| the founding | `pending` | sign-in off; the same key tries again, another is refused, `--discard` sets the folder aside |
| the second mark, before the setting | `starting` | back to `pending`, as the line above |
| the setting | `starting` | the setting is taken out, sign-in is off, and the mark goes back to `pending`: the same key tries again |

**Who may call.** The gateway's own mark that a call comes from this machine, no page and no origin. A published port of a container and a proxy are not this machine. With sign-in off the write token is
needed as for every write, and `--finish` and `--discard` need the node key's signature besides.

**A failed switch takes the setting out**; it does not put the file back to what it was. A try before may have left the setting on (`saved_not_on`), and putting that back with the mark at `pending`
would leave a gateway that does not start: the setting asks for sign-in, and the mark refuses the key. Every failure of a start goes this way, also one before the setting is saved.

**A gateway that is cut in the middle, or could not take the setting out, starts without sign-in** (this changes point 3 of the review above). Its next start takes the setting out and says so in the log, and the
same key begins again, which brings the founding up to date with the member log. The mark says `on` before the switch, so a gateway
whose sign-in was on never takes this way (`settleFirstKeys`, `TestFirstKeyCut`).

**A second try after the group went on by itself.** The founding only grows at its end. When the group of the first try wrote an entry of its own after it, a certificate or a checkpoint, it takes no more of the
founding, and sign-in would go on with the devices of that first try. So before anything is saved the group's log has to hold the founding; when it went another way, the answer
is `start_failed` and names `--discard` (`TestFirstKeySecondTryCarriesARemoval`). Besides, the result itself is checked before
the setting is saved, whatever way it came (`authority.Carries`): each live member of the member log is in the group's log, nobody else is, and the key is one of the owner.

**No agent is offered the three calls** (`Local.NoTools`): an agent's `BeginFirstKey` would end the nonce the person is just signing.

**A removal that waited** for the member log's lock asks the identity log again once it has the lock, and is refused with `identity_member`
when the peer is admitted there now, as every `RevokeMember` with sign-in on.

**Tests**, on a gateway built as `ahto serve` builds it (`cli/firstkey_test.go`): each of the four values wrong, one at a time; each signature in the other's place; a nonce used twice, replaced, and after five minutes;
the signature of `add-key`; a device that comes by the network between founding and switch; a service that is not ready in time; a switch that fails; a setting that cannot be taken back; the second try with the same
and with another key; the cuts of the table; `--discard` with nothing there, with a wrong signature, and after sign-in was on; a call without the write token, from a page, from another machine
and through a proxy; an invite made before the switch and used after it; a restart after it.

The way of a container, `--begin` and `--finish` by the admin listener that ends at the switch, is tested without a container.

**Not tested yet**: a real container, and a real key of the terminal app.

**Hot path.** None of a call's own: the three calls run once in the life of a network.

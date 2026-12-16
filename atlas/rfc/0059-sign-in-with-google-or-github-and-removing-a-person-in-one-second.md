---
kind: rfc
number: 59
title: Sign in with Google or GitHub, and removing a person in one second
status: proposed
date: 2026-12-16
public: true
summary: "A person proves who they are once with Google or GitHub, in a browser, against the network's authority. The authority checks the provider's answer itself, never hands a provider token to a client, and binds the person's device key (a P-256 key made in the Secure Enclave) to that person with one new log entry, KindLink. Network rules (allowed email domains, a GitHub organisation or team to a role, admit by hand, re-sign-in every N days) are one signed log entry, KindSsoRules. When the provider says the person is gone, at the re-sign-in or in an hourly check, the authority writes the entry that already exists for removing a person, KindRevokePerson. That one entry already ends every key, grant and device peer of the person on every node that reads it; this RFC adds what is missing around it: ending the person's open sessions and streams at once instead of at the next call or the 30-second recheck, a receipt in which each peer confirms back with timings, and a measurement of the one-second target. Two new log kinds, six new rpcs, two additive fields on existing messages, seven small PRs. Nothing is built by this document."
---

# Sign in with Google or GitHub, and removing a person in one second

PRD 0017 (roles and permissions; the line that links this RFC is added there in the same PR).
Extends RFC 0014 (identity and the membership log v2; its "Not in this plan" kept company
sign-in out of scope, this RFC takes the OIDC half of that and leaves SCIM out), RFC 0047
(grants), RFC 0058 (roles, one access check), RFC 0034 (organizations on a node) and RFC 0050
(co-signed destructive actions, one point of contact in D6). ADR: none yet, see "Decisions".
Status: proposed; nothing is built. The terminal app's side (the sheets, the receipt page) is
drawn in its own repository; this RFC owns the authority and gateway side and the calls the
terminal app makes.

**In plain words.** Today a person joins a network with an invite token and signs in with a key
on their device. Nobody can say "everyone with a company Google account may join", and when an
engineer leaves, an admin removes the person, their devices and their grants by hand, one
screen at a time. This RFC lets a person sign in once with Google or GitHub, ties that account
to the device key, and gives the admin one button, "remove from the company", that ends the
person, their keys, their grants and their sessions on every connected node within about one
second and shows a receipt of who confirmed and when. The same removal runs by itself when
Google or GitHub says the account is gone.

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
| Admin approves a newcomer by hand | `P2PService` join requests: `ListJoinRequests`, `WatchJoinRequests`, `AdmitMember`, `DeclineJoinRequest` (keyed by peer id, in memory) | `proto/ahto/p2p/v1/p2p.proto:227-264`, `docs/p2p.md` | a duplicate risk; see 11 |
| Audit trail and who did what | `journal`, `ListAuditEvents`, `ExportAuditEvents`, `note("person.revoke", ...)` | `src/identity/journal.go`, `audit.go` | stores the receipt's summary; no new store |
| Hide secrets in text | `src/internal/redact` | | every provider error and log line |
| An outbound HTTP client with a token that never prints | `forge.secret`, `forge.GetJSON`, `internal/redirect` (a client that refuses a redirect off the host) | `src/forge/forge.go:41,119,149` | the GitHub REST calls reuse `forge.GetJSON` and the redirect policy |
| A reserved credential kind for OIDC | `reserved 3; reserved "KIND_OIDC"` | `identity.proto:686` | left reserved. A provider is a link of a person, not a credential (D1) |

**Not found (searched 2026-12-16 for oidc, oauth, openid, pkce, jwks, jwt, provider, sso in `src`, `proto`, `cli`, `docs`).** No OAuth or OIDC client, no ID-token verifier, no provider
abstraction, no stored provider token. `golang.org/x/oauth2` is an indirect dependency (go.mod).
RFC 0014 says company sign-in is out of scope; RFC 0055 names "an OAuth redirect" only as a
reason a hostname must stay stable. So the provider code is new; everything around it is reused.

## 3. Design in one picture

```mermaid
flowchart LR
  subgraph client [Terminal app or phone]
    B[system browser]
    K[(device key in Secure Enclave)]
  end
  subgraph authority [Authority node, holds the CA's delegated key]
    S[sign-in service]
    T[(sealed provider tokens, local)]
    R[hourly checker]
    L[(membership log)]
  end
  P[Google or GitHub]
  B <-->|authorize, consent| P
  client -->|StartProviderSignIn, FinishProviderSignIn, BindDeviceKey| S
  S <-->|code for token, userinfo, org, teams| P
  S --> T
  R <-->|is the account still good| P
  R --> L
  S -->|KindInvite + KindJoin + KindLink| L
  L -->|sync, OnChange, signed revoke notice| N[other peers]
  N -->|removal ack| S
```

Three rules hold everywhere:

1. **The provider's token never leaves the authority.** The client sends the authorization
   code and its own PKCE verifier; the authority exchanges them and keeps the token sealed on
   its own disk. No answer, event, log entry, audit line or error carries it.
2. **The log carries the fact, not the profile.** The log learns "person X is linked to a
   provider subject whose salted hash is H" and the network's rules. It never learns an email,
   a login or a name from the provider. The authority keeps those locally for the admin screen.
3. **Removal is one existing entry.** The new work is making that entry take effect on
   sessions as fast as it takes effect on keys, and proving it.

## 4. The flows

### 4.1 First sign-in and binding the device key

```mermaid
sequenceDiagram
  autonumber
  participant D as Device (Secure Enclave key)
  participant B as System browser
  participant A as Authority (IdentityService)
  participant P as Google or GitHub
  participant L as Membership log
  D->>D: make P-256 key, code_verifier, code_challenge
  D->>A: StartProviderSignIn(provider, redirect_uri, code_challenge)
  A->>A: check redirect_uri against the allow list, make state and nonce, keep them 10 min
  A-->>D: authorization_url, state
  D->>B: open authorization_url
  B->>P: sign in, consent
  P-->>B: redirect to redirect_uri with code and state
  B-->>D: the loopback or app link delivers code and state
  D->>A: FinishProviderSignIn(state, code, code_verifier)
  A->>P: code + client secret + code_verifier -> tokens (Google: ID token; GitHub: access token)
  A->>P: Google: verify ID token. GitHub: GET /user, /user/emails, org and team
  A->>A: apply the network's rules (domain, org or team), find the linked person
  alt rules refuse
    A-->>D: REFUSED + reason
  else person already linked (a new device of a known person)
    A-->>D: BIND_DEVICE + binding_token
  else new person and admit by hand
    A-->>D: PENDING_APPROVAL + request id
    Note over A: an admin sees it, DecideSignInRequest(approve)
    D->>A: FinishProviderSignIn again (or watch) -> BIND_DEVICE + binding_token
  else new person and admit by hand off
    A-->>D: BIND_DEVICE + binding_token
  end
  D->>A: CreateSignInChallenge
  A-->>D: nonce
  D->>A: BindDeviceKey(binding_token, nonce, NewCredential(DeviceKey + proof of possession))
  A->>L: new person: KindInvite, KindJoin, KindLink. Known person: KindCredential (+ KindAdmit for the peer), KindLink refresh
  A-->>D: Person + Session (cookie, as VerifySignIn)
```

Notes.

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
  expires in 60 seconds.
- Returning on a new device is `BindDeviceKey` for a linked person: it adds a credential and, for a
  device that is a peer, `KindAdmit` with the person in `F2` (what `AddCredential` writes today).
- The device key is a P-256 key. `DeviceKey` already takes `KEY_TYPE_P256`. A key made in the
  Secure Enclave cannot be exported, which is the point; ahto cannot prove from the key alone
  that it was made there (see 7, "A stolen device key").

### 4.2 A later sign-in, and the re-sign-in every N days

Day to day nothing changes: `CreateSignInChallenge` and `VerifySignIn` with the device key
(Touch ID), the network's session profile decides the idle and absolute limits.

The new rule: the person's link carries the time of the last provider check (`KindLink.arg`,
4.5). `VerifySignIn` refuses a person whose link is older than the network's `resign_days`
with a typed reason `provider_resign_required`, and a session never lasts past that date
(it is capped when it is made, once, not on every call). The client then runs 4.1 again
with the same device key; `BindDeviceKey` sees the key is bound already, writes a fresh
`KindLink` (time updated) and starts the session. One browser round trip every N days.

### 4.3 The provider says the person is gone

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
      R->>A: remove person, reason "sso: provider says gone"
      A->>L: KindRevokePerson (note "sso: provider says gone")
      A->>A: end sessions, drop sealed tokens, ask the provider to revoke the grant
      L-->>N: sync + OnChange kick
      N-->>A: removal ack with timings
    else LOST (the token no longer works, the account may still exist)
      R->>A: end this person's sessions now; keys stay
      Note over R: the person has resign_grace to sign in again, else removed as GONE
    else OK
      R->>R: set last_checked, write nothing
    else UNKNOWN (provider unreachable, 5xx, timeout)
      R->>R: change nothing, count it, show it (8)
    end
  end
```

### 4.4 One-click removal by an admin, with a receipt

```mermaid
sequenceDiagram
  autonumber
  participant T as Admin's terminal app
  participant A as Authority (IdentityService)
  participant L as Membership log
  participant N as Peers (Mac, phone, others)
  T->>A: Revoke(person_id, reason)  [admin, Touch ID confirm in the client]
  A->>A: s.revoke builds KindRevokePerson (existing code path)
  A->>L: s.write, committed (t1)
  A-->>T: seq, removal_id (= hash of the entry), committed_at
  T->>A: WatchRemoval(removal_id)
  par on the authority, at the publish of the snapshot
    A->>A: end every session of the person, kick their open streams (D5)
    A->>A: drop sealed provider tokens, revoke the grant at the provider
    A-->>T: RemovalEvent(SESSIONS_ENDED, n, ms)
  and on every peer
    L-->>N: entry arrives (sync, passed on), OnChange kick, enforce
    N->>N: cutIfDenied: tell the removed device with the signed entry, close it
    N-->>A: RemovalAck(peer, applied_ms, cut_ms) signed with the peer key
    A-->>T: RemovalEvent(PEER_CUT, peer, ms)
  end
  T->>T: close shared sessions of the person; ConfirmRemovalStep(SHARED_SESSIONS_CLOSED)
  A-->>T: RemovalEvent(DONE) when every live peer confirmed or at the 10 s cap
```

### 4.5 What a returning bound person looks like in the log

`KindLink` is the only place the provider's subject is bound to a person (section 5). Nothing
else in the log changes for a provider-signed-in person: roles are `KindGrant` entries as
today, a device is `KindCredential` and `KindAdmit` as today.

### 4.6 The checks, per provider

| | Google | GitHub |
| --- | --- | --- |
| What it is | OpenID Connect, authorization code with PKCE | OAuth 2.0 authorization code (with PKCE where the app supports it). Not OIDC: there is no ID token and no signed assertion |
| How identity is proven | The ID token from Google's token endpoint is verified: signature against Google's published keys (JWKS), `iss`, `aud` = our client id, `exp`, the `nonce` we made, `email_verified` true. The subject is `sub`. The hosted domain is the `hd` claim (a Workspace account); the domain rule reads `hd`, never the text after `@` alone | There is no token to verify, so the proof is the exchange: the authority sends the code, its client secret and the PKCE verifier to GitHub's token endpoint over TLS, and only then calls `GET /user` with the returned access token. The subject is the numeric `id` (a login can be renamed). Primary verified email from `GET /user/emails` (only a `verified` primary counts). A token or code given by a client is never accepted |
| Scopes | `openid email profile` (+ `offline_access` style: `access_type=offline`, `prompt=consent` once, for the check) | `read:user user:email read:org` |
| Role from | `hd` and allowed domains | organisation and team: `GET /orgs/{org}/memberships/{login}` (state `active`), `GET /orgs/{org}/teams/{slug}/memberships/{login}` |
| The hourly check | refresh the token. `invalid_grant` is LOST (a person who revoked the app looks the same as a suspended account). For Workspace networks the optional Directory API check (a service account with domain-wide delegation, one extra setting) reads `suspended` and the check becomes exact: suspended is GONE | `GET /user` with the stored token. 401 is LOST. Then `GET /user/{id}` (public): 404 is GONE (deleted or suspended). Org or team membership gone, when a rule requires it, is GONE for that rule |
| Revoke at the provider on removal | the token revocation endpoint | `DELETE /applications/{client_id}/grant` |

Two states, not one, because the provider cannot always tell a suspended account from a person
who revoked the app: GONE removes at once; LOST ends sessions at once, keeps the keys, and
removes after `resign_grace` (default 24 hours) if the person has not signed in again. That
keeps a person who tidied their Google permissions from losing their account, and still removes
a suspended person within a day even where only the weaker check exists.

## 5. The log entries

Two new kinds. Everything else is an existing kind. Field layout in the style of `logv2.go`:

```go
KindLink     = 30 // F0 person id, F1 provider ("google", "github"; 1 to 16 bytes of a-z), F2 the 32-byte subject hash; arg the unix seconds of the provider check that made it; needs ssoReader; never non-critical
KindSsoRules = 31 // F0 the rules, a deterministic proto of ahto.identity.v1.SignInRules, at most 4096 bytes; arg its schema version (1); needs ssoReader; never non-critical
```

(`KindApprove` is 29, the newest kind. `fieldCount` gets `KindLink: 3, KindSsoRules: 1`. The
actor and note fields after them are as for every kind.)

**Subject hash.** `F2 = SHA-256("ahto/sso/subject/v1\n" || network id || "\n" || provider || "\n" || subject)`.
The network id makes it useless for linking one person across networks; the provider's raw
subject (a Google `sub`, a GitHub numeric id) is never written. The authority recomputes it from the
provider's answer to find the person. The `provider` field is `F1`, so one person may hold one link per provider.

**Apply rules** (in `snapshot.go`, with the rest of the kinds):

1. The person in `F0` must exist and be live; otherwise the entry is refused.
2. A subject hash is linked to at most one live person. A second live link to the same hash is
   refused (`ErrBadEntry`): one Google account cannot become two persons. A link to a revoked person
   does not count, so a person removed and later admitted again, as a new person, can link the account.
3. A link by the same person, provider and hash replaces the earlier one (the `arg` time moves
   forward only; an older time is refused), which is the re-sign-in.
4. `KindLink` and `KindSsoRules` are admin or authority-delegate entries: the signer must hold
   `network.admin` or be the CA's delegate, like `KindPolicy`.
5. Needs `KindMinReader` at the new `ssoReader` (the next number after `cosignReader` = 9, so
   10). `VerifyVersion` goes to 7 because stored-entry rules change. A node that does not know
   the rule is fenced by the minimum reader and authorizes nothing, never more. The first write
   of either kind writes the `KindMinReader` entry first, as RFC 0047 did for groups.
6. The checkpoint state (`decodeState`) gains the link table and the rules, like the holder set.

**Rules message** (what `KindSsoRules.F0` holds, and what `Get`/`SetSignInRules` carry):

```proto
// The network's sign-in rules, signed into the log. A missing entry means no provider is on.
message SignInRules {
  // Which providers may sign people in, each with the public client id of the network's app
  // there. Empty: none (the default).
  repeated ProviderConfig providers = 1;
  // Email domains whose accounts may join (Google: the hosted domain). Empty: no domain rule,
  // then a GitHub organisation rule or an admin's approval must decide.
  repeated string allowed_domains = 2;
  // GitHub organisation (and optional team) to the roles a person gets. The first match wins.
  repeated OrgRule org_rules = 3;
  // A newcomer waits for an admin even when the rules let them in. The default is true.
  bool admit_by_hand = 4;
  // A person signs in with the provider again after this many days; 0 means never.
  // The default is 30 (the personal profile's idle limit); an enterprise network sets 1 to 7.
  int32 resign_days = 5;
  // How often the authority asks the provider; 0 means the default, one hour; at least 5 minutes.
  google.protobuf.Duration check_every = 6;
  // How long LOST waits for a new sign-in before it removes the person. Default 24 hours.
  google.protobuf.Duration resign_grace = 7;
  // The roles a newcomer gets when only a domain rule matched (an invite's grant names).
  repeated string default_grants = 8;
  // Remove a person when the provider says GONE. The default is true; false only reports it.
  bool remove_when_gone = 9;
}

message ProviderConfig { Provider provider = 1; string client_id = 2; }

enum Provider { PROVIDER_UNSPECIFIED = 0; PROVIDER_GOOGLE = 1; PROVIDER_GITHUB = 2; }

message OrgRule {
  string org = 1;
  // Empty means every member of the organisation.
  string team = 2;
  // Grants by name, as an invite takes them (network.admin, read, tasks.write).
  repeated string grants = 3;
}
```

The client id of each provider is public and goes in the rules (`providers`);
**the client secret does not**: it is a setting on the authority node
(`identity.sso.google.client_secret_file`, `identity.sso.github.client_secret_file`, a file path,
as `lake.webhook.secret_file` already is), and a new `AHTO_` line goes in `.env.example`.

Team to role runs at every check: the authority compares the grants the rules give to the
grants it wrote earlier (its entries carry the note prefix `sso:`) and writes `KindGrant` and
`KindUngrant` for the difference. Grants an admin wrote by hand are never touched.

## 6. The calls

All in `ahto.identity.v1.IdentityService` (`proto/ahto/identity/v1/identity.proto`), each with
`(ahto.options.v1.needs)` and `(google.api.http)` like its neighbours. The generated MCP tool
for each is the service-prefixed snake case, as `p2p_announce_join` is for `AnnounceJoin`
(`docs/p2p.md`): `identity_start_provider_sign_in` and so on. The two that start the flow
need no session (`NEED_PUBLIC`), as `CreateSignInChallenge` does; each of them has its own rate limit
(RFC 0032 limiter, per client address) and a bound on open states (1024).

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
  // Where the browser comes back to. Must match the authority's allow list: a loopback address
  // with any port and a fixed path (http://127.0.0.1:<port>/ahto/callback), or an app link the
  // network registered (the phone). Anything else is INVALID_ARGUMENT.
  string redirect_uri = 2;
  // base64url SHA-256 of a verifier the client keeps (PKCE S256; "plain" is refused).
  string code_challenge = 3;
  // For the admin's pending list: what the device is called ("Anna's MacBook").
  string device_label = 4;
}
message StartProviderSignInResponse {
  // The provider's page for the browser to open. The authority made it: it carries its client
  // id, the state, the nonce (Google), the challenge and the scopes.
  string authorization_url = 1;
  // Opaque; the client passes it back. Single use, 10 minutes.
  string state = 2;
  google.protobuf.Timestamp expires_at = 3;
}

message FinishProviderSignInRequest {
  string state = 1;
  // The authorization code the browser brought back. The provider's token is never in a request.
  string code = 2;
  // The PKCE verifier whose hash was the challenge.
  string code_verifier = 3;
}
message FinishProviderSignInResponse {
  enum Outcome {
    OUTCOME_UNSPECIFIED = 0;
    // Bind a device key now with BindDeviceKey.
    OUTCOME_BIND_DEVICE = 1;
    // An admin must approve first; call this again with the same state to watch, or use WatchSignInRequests.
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
  // provider_not_enabled, person_removed, state_unknown, state_expired, code_refused.
  string reason = 5;
  // What the provider told the authority, as the admin sees it: "ana@acme.example", "github: ana-dev".
  // Shown to the person who signed in and to admins; never written to the log.
  string account_label = 6;
}

message BindDeviceKeyRequest {
  string binding_token = 1;
  // The nonce from CreateSignInChallenge that the new key signed (PossessionText).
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
// Revoke(person_id) is the one-click removal. Its response gains two fields:
message RevokeResponse {
  uint64 seq = 1;                                  // existing
  string removal_id = 2;                           // hex SHA-256 of the entry; set for a person
  google.protobuf.Timestamp committed_at = 3;      // the authority's clock when s.write returned
}

rpc WatchRemoval(WatchRemovalRequest) returns (stream RemovalEvent) {
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option (google.api.http) = {get: "/v1/identity/removals/{removal_id}/watch"};
}
rpc GetRemoval(GetRemovalRequest) returns (GetRemovalResponse) {   // the whole receipt, for later
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option idempotency_level = NO_SIDE_EFFECTS;
  option (google.api.http) = {get: "/v1/identity/removals/{removal_id}"};
}
rpc ConfirmRemovalStep(ConfirmRemovalStepRequest) returns (ConfirmRemovalStepResponse) {
  option (ahto.options.v1.needs) = NEED_SESSION;   // the admin's own client reports a step it did
  option (google.api.http) = {post: "/v1/identity/removals/{removal_id}/confirm" body: "*"};
}

message WatchRemovalRequest { string removal_id = 1; }
message GetRemovalRequest { string removal_id = 1; }
message GetRemovalResponse { RemovalReceipt receipt = 1; }

message RemovalEvent {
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
    STEP_PEER_OFFLINE = 9;           // not connected; it refuses the person when it returns
    STEP_SHARED_SESSIONS_CLOSED = 10;// reported by the client through ConfirmRemovalStep
    STEP_DONE = 11;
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
}
message RemovalReceipt {
  string removal_id = 1;
  string person_id = 2;
  string reason = 3;
  string removed_by = 4;             // the admin's person id, or "sso" for the checker
  google.protobuf.Timestamp requested_at = 5;
  google.protobuf.Timestamp committed_at = 6;
  repeated RemovalEvent events = 7;
  int64 slowest_connected_ms = 8;    // the number the one-second target is read from
  repeated string offline_peers = 9;
}
message ConfirmRemovalStepRequest {
  string removal_id = 1;
  RemovalEvent.Step step = 2;        // only STEP_SHARED_SESSIONS_CLOSED is accepted
  int32 n = 3;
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

## 7. The one-second target, and how it is measured

**The target.** From the moment the removal is committed to the moment every *connected* peer
has closed the removed person's device connections and the authority has ended the person's
sessions and streams: p95 at most one second, on peers that are up and in the network's
usual region. A peer that is offline refuses the person when it returns, because it applies
the entry first (that is what `Revoke`'s existing guarantee already is). Offline peers are listed in the
receipt, not counted in the number. A removal that takes more than one second is not an error;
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

**Where this does not hold today (found in code).** Open streams are rechecked every
`DefaultRecheckEvery` (30 s) and a session ends only "at its next call" (`revoke.go`
comment). So with nothing built, a removed person's idle stream can live up to 30 seconds. D5 closes it.

## 8. Threat model

| Threat | What happens | Why it holds |
| --- | --- | --- |
| The provider's token leaks to a client | It never reaches one: the exchange runs on the authority, the sealed token is kept on the authority's disk (mode 0600, sealed with a key from the node's own key file), and no message, event, audit line, log entry or error carries it. Errors pass through `redact` and a `secret` type that prints `***` | The only token a client holds is the `binding_token`, which proves nothing to a provider |
| A code or state is replayed | `state` is single use, 10 minutes, bound to the provider, the redirect URI, the nonce and the PKCE challenge; the provider's code is single use at the provider; the verifier must match the challenge; a second `FinishProviderSignIn` on a spent state is `state_unknown` | An attacker who steals the code from the loopback (another local process) still lacks the verifier |
| Login CSRF, an attacker's code finishing in the victim's browser | `state` ties the finish to the start that made it, and `redirect_uri` must match the allow list | The loopback server on the client checks `state` before it forwards |
| Mix-up (a code from one provider presented as the other) | The state records the provider; the token endpoint called is the state's | |
| Open redirect | `redirect_uri` is matched against the allow list, not echoed; the provider also enforces its own registered list | |
| Anyone with a Google account joins | `allowed_domains` reads the verified `hd`, not an email suffix, and needs `email_verified`; no rule at all means nobody is auto-admitted; `admit_by_hand` is on by default, so an admin sees every newcomer once | An unverified GitHub email never counts |
| A GitHub account renamed or recycled | The subject is the numeric id | A recycled login has a new id |
| A device key is stolen | The key alone cannot sign in as a new person: a bound key is a credential of one person, and a stolen enclave key is not extractable. Its credential is revoked by `KindRevokeCredential` ("Remove" on My Devices), with the same receipt. The re-sign-in every N days does not help here: the thief has the key but not the provider account, so the next `provider_resign_required` stops them | ahto cannot tell from a P-256 public key that it was made in the enclave (no attestation of raw device keys). A passkey's attestation policy (`KindAttestation`) covers passkeys only. The client is told this in the sheet, and the limit is named here |
| A removed person signs in again with the same provider account | The subject hash belongs to a revoked person, so `FinishProviderSignIn` answers `person_removed` and the account is not auto-admitted again; an admin re-admits by hand (a new `KindPerson`, a fresh generation) | |
| The provider is down | Three cases. *New sign-in*: refused with `provider_unavailable` (fail closed: nothing can be proven). *The hourly check*: UNKNOWN changes nothing (fail open for the check). A person is not signed out because Google had an outage. *The re-sign-in date arrives while the provider is down*: the person gets up to 24 hours of grace, and only while the checker has seen UNKNOWN; after that the session ends. *An admin's removal*: never touches the provider before the log entry, so it works with the provider down | Failing closed on a provider outage would lock the whole company out because of a third party, and the only person it protects against is one whose removal coincides with the outage, whom the admin button and the next successful check still catch. The cost is named: a person suspended at the provider during the outage keeps access until the next successful check, at most `check_every` after it ends (and the hand button works at once) |
| The authority node's token store is lost | Tokens are local to the node. A missing token is not LOST and not GONE: the person is "unchecked", shown to the admin, and signs in again at the re-sign-in date. No one is removed because a disk was lost | Removal needs a positive signal from the provider or from an admin |
| A compromised authority node | Out of scope: the node holds the delegated admin key and can write any entry already. The sealed tokens are one more thing it holds | |
| The last admin is suspended at the provider | `ErrLastAdmin` refuses the removal; the checker reports it in `ProviderStatus.last_error` and in the journal, and does not retry harder | An owner with no admin cannot repair the network |
| Co-signing blocks the removal | See D6 | |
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
  The extension is two additive response fields and the receipt rpcs. The terminal app calls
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
- **D6. A removal is not stopped by co-signing.** RFC 0050 marks `IdentityService.Revoke`
  class D, so with a holder set and k of n configured, a removal would wait for approvals and
  the one second is gone. This RFC proposes that removing a person, a credential or a node (not
  an invite, not the re-admission) is *protective*: it only reduces access, so it runs on one
  admin's word and the approvals gate stays on the actions that increase access or destroy data.
  The re-admission (`KindPerson` again, `AdmitMember`, `CreateInvite`, `GrantRole`) stays gated. This
  changes RFC 0050's list and is the one owner call, see Q1.
- **D7. Provider state is local to the authority node, the facts are in the log.** Tokens,
  `account_label` and the last check are in a sealed local store; nothing there is needed to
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

**Open question for the owner**

- **Q1.** May a removal skip the co-signing gate of RFC 0050 (D6)? Recommended: yes for people,
  credentials and nodes, because it only reduces access and the whole point is one second; no for
  everything that adds access. If the answer is no, the removal waits for k approvals and the
  receipt shows the wait as its first step.

## 10. Build order, small PRs

Each is one PR with its own tests, a spec change where the log changes, and the benchmark
against main where it touches a hot path. No code PR is started before this RFC is accepted.

| # | PR | What it holds | Hot paths | Needs |
| --- | --- | --- | --- | --- |
| 1 | `feat(identity): the provider interface, Google and GitHub, against fake providers` | `src/identity/provider`: `Provider{Start, Exchange, Check}`, Google (ID token), GitHub (OAuth, REST), PKCE helpers, a fake provider server for tests; settings and `.env.example` lines. No wiring, no proto | none (sign-in is not a hot path) | |
| 2 | `feat(p2p): KindLink and KindSsoRules, the reader fence` | the two kinds, apply rules 1 to 6, `VerifyVersion` 7, checkpoint state, the TLA+ membership spec gains "one subject, one live person" | `apply` and load: the existing `logv2` benches before and after, ns/op, B/op, allocs/op | PR 1 not needed |
| 3 | `feat(identity): StartProviderSignIn, FinishProviderSignIn, BindDeviceKey` | the flow of 4.1 with the pending list kept in memory; sealed token store; rate limits; the redirect allow list | none | 1, 2 |
| 4 | `feat(identity): sign-in rules, admit by hand, re-sign-in every N days` | `Get/SetSignInRules`, `ListSignInRequests`, `DecideSignInRequest`, the `provider_resign_required` refusal, the session cap at creation | `VerifySignIn` (one more comparison, benched) | 2, 3 |
| 5 | `feat(identity): a removal ends sessions and streams at once, with a receipt` | `OnChange` as a list, `Kick(person)`, `Revoke` response fields, `WatchRemoval`, `GetRemoval`, `ConfirmRemovalStep`, the removal ack stream, audit line | the publish hook: bench of publish before and after, and the soak test (goroutines back to baseline, flat heap) | 2 |
| 6 | `feat(identity): the hourly provider check and removal when the provider says gone` | the checker, OK, LOST, GONE, UNKNOWN, `resign_grace`, role sync from teams, revoke at the provider | none (a ticker on the authority only) | 3, 4, 5 |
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
   cases and a test that fails when the two disagree; folding them is a separate change.
4. **Revoke has two shapes** (`Revoke` and `RevokeRole`) and `RevokeSession` for sessions; the
   removal adds no fourth.
5. **A `secret` type in `src/forge` that prints `***`**, and `src/internal/redact`. The provider
   code reuses both; if the review wants one place, `forge.secret` moves to `internal`.
6. **OnChange holds one hook**, used by `Node.Follow`; D5 turns it into a list rather than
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

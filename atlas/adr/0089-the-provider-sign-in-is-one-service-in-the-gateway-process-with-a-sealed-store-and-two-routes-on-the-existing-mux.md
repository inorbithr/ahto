---
kind: adr
number: 89
title: The provider sign-in is one service in the gateway process, with a sealed store and two routes on the existing mux
status: accepted
date: 2026-12-16
public: true
summary: "Sign in with Google or GitHub (RFC 0059, build step 3) lives in src/identity: the start, watch, finish and bind calls of IdentityService, one completion function behind the loopback route, the CompleteSignIn call and the phone's relayed frame, a sealed file for the providers' tokens and the subject key, and a public surface at /signin/ on the gateway's one mux. The gateway and the authority are one process here; a gateway forwarding to a remote authority is the same calls over a wire, later."
---

## Context

RFC 0059 (accepted 2026-12-16) lets a person prove who they are at Google or GitHub, in a browser, and
binds their device key to that person. Step 1 (src/identity/provider, #1739) is the providers and a fake
provider server; step 2 (#1740) is the log entries (KindLink, KindSsoRules, KindSuspend, KindLift). Step 3
is the flow itself, and this record is what was decided while building it.

Read on 2026-12-16, in the code:

- The gateway has one `ServeMux` (`Router`, src/protocol/http.go). A program adds a route with a
  `Surface`; with sign-in on, a surface that does not say how it authorizes is not served (ADR 0086). A
  public surface is the explicit way to say "my own checks decide".
- `guard` refuses a request that did not start on this machine, but with `allow_remote` it lets remote
  callers through. It sets `Caller.SocketLocal` for a request whose socket and Host are loopback and which
  no proxy marked.
- Invites, joins and credentials already bind a device key to a person (`AcceptInvite`, `AddCredential`);
  `joinID(nonce)` names the person. The invite's maker must be a person of the log.
- Rate limits: `protocol.limiter` (RFC 0032's bucket per key), `p2p.cellLimit` (join limits) and
  `golang.org/x/time/rate` in the sandbox host. None existed for a backend service.
- No sealing code existed (RFC 0059 section 2, searched 2026-12-16 for AES, GCM, HKDF).

## Decisions

1. **One service, no new server.** `StartProviderSignIn`, `FinishProviderSignIn`, `CompleteSignIn`,
   `WatchSignIn` and `BindDeviceKey` are methods of the existing `IdentityService`, all `NEED_PUBLIC`. The
   browser's two routes, `GET /signin/begin/<nonce>` and `GET /signin/callback`, are one public surface
   (`Service.SignInSurface`, mounted at `/signin/`) on the gateway's mux. Its handler answers only a request
   whose `Caller.SocketLocal` is true, because `allow_remote` must not open it (RFC 0059, 4.1).
2. **One completion function.** The loopback route, `CompleteSignIn` and the phone's relayed frame all call
   `completeSignIn(state, code, key, cookie, browser)`: the browser's call needs the cookie the begin route
   set, every other call needs the completion key, a wrong one leaves the state usable, the state is
   single use and good for 10 minutes, and the exchange runs on its own goroutine so no caller waits for the
   provider. `FinishProviderSignIn` is the same exchange, called with a verifier that must hash to the
   start's challenge.
3. **The gateway and the authority are one process in this step.** The PKCE verifier, the completion key and
   the begin nonce (the gateway's half) and the state, nonce and device key hash (the authority's half) are
   one in-memory record. A gateway that forwards to a remote authority is the same calls over the wire;
   `StartProviderSignInRequest.redirect_uri` and `code_challenge` are for it, and an app that sets either is
   `INVALID_ARGUMENT`. Until it exists a node that is not the authority does not serve the sign-in.
4. **The return address is made here and checked against an allow list.** `http://127.0.0.1:<port>/signin/callback`
   with a port of 1024 to 65535 and nothing else in the URL, or, for the phone, exactly the app link the
   rules name (`ProviderConfig.mobile_redirect_uri`). Step 1's `StartParams` takes only an `http` or `https`
   address, so the phone's link is an https universal link; a custom scheme would need that check
   relaxed and is not built.
5. **The start answer carries `begin_url`.** RFC 0059 4.1 draws "open /signin/begin/<nonce>" but its message
   had no field for it; it is `StartProviderSignInResponse.begin_url`. The provider's address
   (`authorization_url`) is in the answer only for the phone, which opens the provider itself. The state is
   never in an answer to an app.
6. **A bind is the existing entries plus a link.** A newcomer: `KindInvite` (the authority makes the token,
   60 seconds, the roles the rules give), `KindJoin` (spends it, makes the person and binds the key), then
   `KindLink`. A known person: `KindCredential` (when the key is new) then `KindLink`. The invite's maker is
   the person of the node's own admin key; a node whose key is no person refuses to admit a newcomer rather
   than naming another admin. The roles are checked again at write: a gated role is `role_not_allowed`.
   `device_key_hash` is SHA-256 of the key as the log keeps it (type byte, then the public key).
7. **Sealed store (RFC 0059, D12).** `sso.sealed` beside the sessions: AES-256-GCM under an HKDF-SHA-256
   key of the node key's seed, mode 0600, written by rename. It holds the providers' tokens and the random,
   versioned subject key. The key is made only while the log holds no link; with links and no key the
   sign-in is refused (`secret_missing`). `reseal(newSeed)` writes and reads back before it answers; no
   caller exists yet (a node key rotation is not a feature yet).
8. **Rate limits.** `protocol.NewLimiter` exports the RFC 0032 bucket (one implementation); the starts and
   the binds of a node have one bucket each (20 burst, 1 a second), the open sign-ins are capped at 1024, a
   binding token takes 5 wrong keys, and the gateway's own per-client limit still applies before a backend
   sees the call. A backend sees no client address, so the per-address limit is the gateway's.
9. **The phone's frame.** `PhoneFrame.sign_in` (20) and `sign_in_result` (21), handled in `HandleFrame` like
   the push token: one more case, a function the identity service sets with `PhoneLink.WithSignIn`, no lock
   taken before it. The phone never holds the verifier.
10. **Rules in this step.** Google: the verified `hd` must be an allowed domain. GitHub: the first
    `org_rules` entry whose organisation membership is active (`provider.Check` with `Org`), no team rules
    (a rule with a team never matches until the role sync of RFC 0059 step 6). `admit_by_hand` puts a
    newcomer on the pending list; `decideRequest` is the one function the admin's rpc will call (step 4).

## Alternatives rejected

- A second HTTP listener for the callback: the RFC says the existing mux, and a second listener is a second
  `guard`.
- Adding the bridge address of a container to the allowed list: every process on the bridge would be
  "local". The host process owns the loopback and calls `CompleteSignIn` with the completion key.
- A per-IP limiter inside identity: the backend has no address; the gateway has.
- Deriving the subject key from the node key: it would change with the key and make a second person of one
  account.

## Consequences

- Nothing writes `KindMinReader` 10 yet (`SetSignInRules` in step 4 does), so tests allow it
  (`p2p.AllowReaderForTest`) and a real network has no rules until then: every start answers
  `provider_not_enabled`.
- A watch is tied to the 256-bit `sign_in_id`, not to the connection that started it (RFC 0059 4.1 also
  names the connection); a gateway that forwards would bind it.
- A restart drops every pending sign-in; the person starts again.
- `Snapshot` gains the subject index (`Subject`, `HasLinks`) beside the links it already shares.

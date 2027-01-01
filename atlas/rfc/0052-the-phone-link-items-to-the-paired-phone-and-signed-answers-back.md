---
kind: rfc
number: 52
title: The phone link, items to the paired phone and signed answers back
status: proposed
date: 2026-12-12
public: false
summary: "A terminal app on the Mac publishes items (things that wait for the person) to its local gateway, which never lets the app listen on a network; the gateway carries them to the paired phone over a new member stream, /ahto/<network-id>/phone/1.0.0, and carries the phone's signed answer back, including the answer to an agent's permission prompt. The phone signs with its own P-256 key from the Secure Enclave, pinned on the Mac at the Admit click (the key travels in the join request of RFC 0051); only the terminal app verifies the signature, over the exact item id and content hash, once, before an expiry. The phone link is allowed on relayed (limited) connections between members, because carrier NAT often defeats hole punching. One new service, PhoneLinkService, five methods; the join, pairing and relay names of RFC 0051 and the signing helpers of the log are extended, not copied. All steps off by default. No code until the owner approves."
---

# The phone link, items to the paired phone and signed answers back

PRD 0013 (a section added by this RFC). Extends RFC 0051 (the relay, the join requests, the
pairing flow; question 4 there is answered here), RFC 0050 (step 5, the passkey assertion
challenge), RFC 0049 (the operation id and "a signer recomputes it") and RFC 0008 (the network,
the log, the gater; ADR 0008, one binary). Status: proposed; nothing is built.

**In plain words.** A terminal app on the owner's Mac has things that wait for the person: a
handoff to review, a held tool call, an agent that asks for permission. Today they show only on
the Mac. This RFC lets the Mac's ahto gateway carry them to the owner's phone, and carry the
person's answer back, signed on the phone, so the terminal app can check the answer itself.
The terminal app never opens a port: it calls its own gateway on loopback, as it already does.
The phone reaches the Mac through the network's own relay when the phone is on mobile data.

## App Attest (added 2026-12-15)

Implements ADR 0008 (one binary, standard library plus one CBOR decoder already in go.mod) for PRD 0013.

**What it proves.** The key the phone pairs with (its P-256 signing key) was handed to the gateway by an
instance of the app named in `p2p.phone.attest_app_id` (`<team id>.<bundle id>`), on a genuine Apple device,
with a hardware key whose assertions the gateway can check. So a copy of the member key and a script cannot
produce an answer the gateway takes as "from the app". It is a second factor on the phone's identity, not on
the person: the answer's own signature still proves what was decided, and the terminal app is still its only verifier.

**Fields (fixed with the phone app, none renumbered).** `PhoneFrame.attest_challenge = 15`
(`PhoneAttestChallenge{challenge}`, gateway to phone), `PhoneFrame.attest = 16` (`PhoneAttest{key_id,
attestation}`, phone to gateway), `PhoneAnswer.assertion = 7`.

**Flow.** At each stream start, with the mode not off, the gateway sends 32 random bytes bound to that stream
and spendable once (the first attestation frame spends it, good or not). The phone attests a new key over
`clientDataHash = SHA-256(challenge || signing public key, 65 byte X9.63 point)`. The gateway checks, offline and
in Apple's documented order: the x5c chain to Apple's App Attestation Root CA (a constant in `phoneattest.go`);
`nonce = SHA-256(authData || clientDataHash)` against the leaf extension 1.2.840.113635.100.8.2; key id equal to
SHA-256 of the leaf's public key point and to the credential id; `rpIdHash = SHA-256(app id)`; counter 0; aaguid
`appattest` or `appattestdevelop` (both accepted, the environment is recorded). The signing key comes from the
pairing: `AdmitMember` hands the pending request's key to the hub, because the paired list carries peer ids only.
Each later answer carries an assertion over `SHA-256(PhoneAnswer.signed)`; the gateway checks the signature over
`SHA-256(authenticatorData || clientDataHash)` with the stored key, the rpIdHash and a counter that strictly
rises, then stores it (the counter moves only after the app's queue took the answer; a refusal as busy leaves it, so the
phone's retry with the same assertion still holds). A retry of an answer already pending or answered is not asserted again (the same bytes
cannot carry a higher counter). The answer's own signature check stays in the terminal app and is unchanged.

**Lifetime of the challenge and the retry.** A challenge lives as long as its stream and is spent by the first
attestation frame on it, good or not; there is no timer. After a failed attestation the stream stays up and the
phone is not attested; it attests again on its next stream (a reconnect, or the app's relaunch), which gets a fresh
challenge. A phone that never attests runs as `warn` or `require` says. The nonce extension must be exactly one
SEQUENCE holding one `[1]` holding one 32-byte OCTET STRING, with nothing after any of them.

**Modes (`p2p.phone.attest`, default warn).** `off`: no challenge, nothing checked. `warn`: all checked, a failure
is logged (peer id and a reason word only) and counted, the answer goes on. `require`: an answer without a
valid assertion from an attested key is refused on the stream with reason `attest_required` (nothing attested or
no assertion) or `attest_invalid`. It needs `p2p.phone.enabled` and an app id; with no app id it stays off and the
gateway logs one line. No challenge, key, attestation or assertion byte is ever logged.

**Storage.** `<p2p.dir>/<network>.phone-attest.json`, mode 0600, a sibling of the push tokens (their file is a
bare map of tokens; this one holds keys and a counter that moves per answer, so the two do not share a
rewrite). Per phone: the admitted signing key, the attested key, key id, environment and counter. A phone that
leaves the paired list loses its record (an admitted key is spared for 10 minutes so the app's next list can arrive).

**Writing the counter.** The records are written off the hub's lock by a coalescing writer: a change marks them
dirty and arms one timer (1 s); the write copies the records under the records' own lock, then marshals and writes
outside it, one write at a time, and the gateway flushes on shutdown. The answer path does no disk I/O. A crash loses
at most the last second of changes: a counter not yet written reloads lower, so one assertion from that window could
be taken a second time (it needs the phone's hardware key, and the answer id is single use), but the file never
holds a lower counter than one it held before, because snapshots are taken in order under the writer's lock and a
counter only rises in memory. The warn line for a failed assertion is limited to one per 10 seconds; every failure is
still counted.

**Startup.** With `p2p.phone.attest_app_id` set (and the mode not `off`) the settings are refused when no Apple root is
built in (`p2p.phone.attest_app_id: is set but this gateway has no Apple App Attestation root certificate ...`),
so a gateway never runs App Attest with a pool that trusts nothing. A test fails until the root is pasted.

**What it does not prove.** A jailbroken or debugged device with a genuine key, a person who is not the owner,
or that the answer's content is what the person saw (that is the answer signature and the item hash). A phone
paired before this change has no admitted key on the gateway, so it cannot attest until it pairs again (warn
counts it; require refuses it). Apple's receipt and fraud-metric endpoint are not used (offline only). The
simulator has no App Attest: a simulator build never attests, so it needs `warn` or `off`.

## Open questions for the owner

1. May the phone link protocol cross a relayed (limited) connection between members? It must:
   carrier NAT often defeats hole punching, so a phone that cannot be punched would otherwise
   never connect. Recommendation: yes, `/ahto/<network-id>/phone/1.0.0` next to `members`, within
   the member-session relay limits of RFC 0051 section 3; the bulk fetches and the DHT stay
   direct-only. This is the answer to RFC 0051 question 4 for the phone.
2. Does the phone sign with its own Secure Enclave P-256 key, separate from its member (transport)
   key, with the public key carried in the join request and pinned on the Mac at Admit?
   Recommendation: yes. The member key says who may connect; the answer key says what the person
   decided. A copied app folder gives the first, never the second.
3. Is the terminal app the only verifier of an answer, with the gateway forwarding the signed
   bytes untouched? Recommendation: yes: the gateway cannot be trusted by the app anyway, and
   verifying twice costs a P-256 check and a copy for no gain; the gateway does the cheap checks
   (live member, open item, size, rate).
4. At the Admit click, does the gateway refuse an admit whose `signing_key` is not the one the
   pending join request carried? Recommendation: yes (`signing_key_changed`), and the compare code
   of RFC 0051 covers the key, so the person compares the key and the peer together.
5. Is "client member whose key is pinned on the Mac" enough to answer, or does it need a new
   grant (RFC 0047 has none for "may answer an item")? Recommendation: no new grant in v1; the
   pin is the grant, it is per phone, and the Mac's owner alone sets it.
6. Answer validity: at most 2 minutes for a permission prompt and at most 10 minutes for the
   other kinds, never past the item's own deadline? Recommendation: yes; the phone clock is
   corrected with the server time in the hello.
7. The relay cuts a circuit after 10 minutes (RFC 0051 section 3). Keep that and have the phone
   redial before it (make before break), or raise the duration for networks that turn the phone
   link on? Recommendation: keep 10 minutes and redial at 9; one number to explain.
8. May a passkey (web phone) sign answers? Recommendation: later (step 6), off by default, and
   only for `deny`, `seen`, `dismiss` and `focus`, never for an allow: a page the gateway serves
   can show text that is not what the hash covers (RFC 0050, "blind signing").
9. Does a stolen phone need a signed "subscribe" before the item feed starts, so a thief with the
   transport key but not the person's biometry sees no item lines? Recommendation: no in v1 (the
   lines are masked, at most 160 characters; revoke closes the door); decide after the first
   measurements.
10. One row per answer in the existing audit export (`ExportAuditEvents`), without any text?
    Recommendation: yes, and the terminal app keeps its own Inspector row.
11. The terminal app's own design (its RFC 0008) leaves an agent's permission prompt out of its
    version 1, because Ahto never answered an allow and the hook timeout behaviour was not
    confirmed. This RFC carries `allow_once` for a prompt because the owner asked for it. Confirm
    that an allow may be signed on the phone at all, and that it stays off until the hook
    timeout is measured? Recommendation: yes to both: the code exists in the wire, the terminal
    app's switch for it defaults off, and step 7 measures the hook first.
12. An allow is offered on the phone only when the screen shows the whole tool input, unmasked
    and untruncated (security read 2026-12-12, finding 1); otherwise the prompt shows `deny` and
    `focus` only (the app's code for "open it on the Mac"). Accept that a long or secret-bearing command cannot be allowed from the
    phone? Recommendation: yes; the signed text is what the person read.
13. May a second paired phone revoke the first (a signed `revoke_device`, lowering trust only), so
    a lost phone can be cut off when the owner is away from the Mac? Recommendation: yes, later
    (needs the passkey or a second Secure Enclave answer; deny-direction only).

## Asked (owner, 2026-12-12)

Write the phone link RFC: ahto carries items from the terminal app to the paired phone and
signed answers back, including the answer to an agent's permission prompt; the terminal app never
listens on the network (the owner's choice on the terminal app's side). Cover who may sign and
how it is verified, replay and a stolen phone, what ahto stores, the latency over a relayed link
(the protocol must be allowed on limited connections), extend what exists instead of adding a
second mechanism, and give the performance numbers and how they are measured.

## What exists (read 2026-12-12 on origin/main, head 6c19ee91)

Ahto side:

- The relay client and hop of RFC 0051 step 1 are built, off by default (`p2p.nat.relay_client`,
  `relay_service: always`, member-session `relay_limits`; #1533). A stream crosses a relayed
  (limited) connection only if its opener passes `network.WithAllowLimitedConn`; today only
  `streamCtx` (`src/p2p/relay.go:273-281`) does, with the reason "ahto membership sync", and
  its two callers dial `Proto(n.ID, "members")` (`src/p2p/node.go:398,428`). Nothing else
  can cross a circuit: this is the gap this RFC closes for one more protocol.
- `Proto(network, name)` builds `/ahto/<network>/<name>/1.0.0` (`src/p2p/sync.go:21`). The
  `members` stream goes through `peerconn.Wrap`, which asks the policy on each read and write so
  a revoked member's stream stops (`src/p2p/node.go:459`).
- `VerifyKey`, `SignDomain`, `VerifyDomain`, `DomainDigest` (`src/p2p/logv2.go:431,517,527,533`):
  keys carry a type tag (`KeyP256` is 0x02 followed by the 65 byte X9.63 point); a P-256
  signature is `r || s` (64 bytes) over `SHA-256(domain || message)`; the log requires the low
  `s`. These are the only signature check in the tree for node and credential keys, and the
  RFC 0050 design routes its approvals through them too.
- RFC 0051 (proposed; question 4 asks whether a relayed circuit may carry more than the
  hole-punch handshake; section 7 designs the join stream, `ListJoinRequests`,
  `WatchJoinRequests`, `JoinRequest`, `AnnounceJoin`, the compare code `T`, `DismissJoinRequest`,
  `RevokeInvite`; step 6 builds it). `JoinRequest` has `peer_id`, `name`, `device_kind`,
  `invite_id`, `compare_code`, `received`, `expires`: no key.
- RFC 0050 step 5 designs the WebAuthn assertion check as one function that both the sign-in
  service and the log call (`src/identity/webauthn.go`, `Service.assert`), with an approval
  challenge of its own domain.
- RFC 0049: the operation id is a content hash and a signer recomputes it and never signs an id a
  gateway returns. No approval, hold, deck or phone service exists in any proto
  (`proto/ahto/*/v1`, searched 2026-12-12), and no rpc of the gateway travels over a libp2p
  stream (RFC 0051, "Where bytes are copied").
- Every server stream in the protos is `long_lived` and has a REST mapping; no rpc takes a client
  stream (checked in `proto/ahto/*/v1`, 2026-12-12). The new service follows that: unary calls
  plus one server stream, so everything maps to REST and the generated clients.
- The p2p methods say "with identity off, only a loopback caller" for writing calls
  (`p2p.proto:10-12`); the terminal app is that caller.

Terminal app side (read from its design document and its core stand-in, 2026-12-12; read only):

- The app's remote module has no listening socket. It publishes items and receives answers
  through one outbound connection to the loopback gateway, and it is the only verifier of an
  answer: it pins the phone's key on the Mac, checks the signature, the item's open state and
  hash, the allowed code, the clock, a single-use nonce and the operation id, then acts once
  (its eleven checks, in order).
- A stand-in "fake ahto" and "fake phone" in its test tree speak the messages as JSON. Two
  differences from this RFC, listed so they are folded and not copied: (a) its signed bytes are
  length-prefixed fields under the domain `ahto-op-person-v2`, while the phone side's contract is
  a canonical JSON; this RFC takes one, the canonical JSON under the domain
  `ahto-phone-answer-v1` (next section), and the stand-in's `signed_bytes` becomes that one
  function; (b) it checks signatures as hex `r||s`; the wire here is raw 64 bytes `r || s`, low
  `s`, the form `VerifyKey` takes.
- Its key id is the first 32 hex characters of SHA-256 of the public key bytes
  (`key_id`); this RFC reuses that exact definition for `JoinRequest.key_id`.

## What the phone link is

```
 terminal app (Mac)            gateway (same Mac)                relay           phone
 ------------------   loopback   -------------------   libp2p    -------   libp2p  -----
 PublishItems  --------------->  items table, fan-out  ------------------------------->  items
 WatchLink  <---- answers ----  forward as received   <-- /phone/1.0.0 stream <--------  signed answer
 verifies, acts once, ResolveAnswer ->  result back to the phone ----------------------->  result
```

Two hops, one vocabulary. Both hops carry the same message types (`PhoneItem`, `PhoneDetail`,
`PhoneAnswer`, results), so the gateway forwards bytes it has not re-encoded.

- **Hop 1, app to gateway (loopback gRPC, the app dials out):** `PhoneLinkService`, below.
- **Hop 2, gateway to phone (libp2p):** the protocol `/ahto/<network-id>/phone/1.0.0`, opened by
  the phone, served by the Mac's gateway. It is long lived: the Mac pushes item updates down it
  and the phone sends answers and detail requests up it. Frames are a 4 byte big-endian length
  and a `PhoneFrame` (a protobuf `oneof`), at most 128 KiB; the member-sync stream's framing is
  reused if it has one (to read in the PR; any duplicate found is reported and folded).
- **Who dials whom.** The phone is a `client` member and does not listen. The Mac is a non-client
  member (`member` or `admin`), the only roles that may hold a relay reservation (RFC 0051 step
  3), so it is reachable through a relay. The phone composes the address it dials from what it
  already has: a relay member named in the log (or the invite's bootstrap), `/p2p-circuit`, the
  Mac's peer id (the invite's admin id). No new directory. If DCUtR makes a direct path, the phone
  opens a new link stream on it and the old stream drains (below).

### Items, kinds and answers

The item list is the terminal app's `items` list (one `PhoneItem` per row, a row never carries
content: kind, names, counts, times, one masked line of at most 160 characters). The detail of an
item is fetched when the person opens it (`PhoneDetail`: `hash`, `canonical` bytes the hash
covers, up to 64 KiB, and `expires_at`; no sections and no answers: a row's answers are on its
`PhoneItem`). Kinds (the app owns the list and may add to it; ahto carries them as opaque
strings and never reads one; the app's kinds today include `handoff`, `held_call`,
`workflow_ask`, `held_model_request`, `notice` and `permission_prompt`, among others). For a permission prompt the item
id is new for each prompt, the detail names the tool and the masked input, and `hash` covers the
tool name and the input exactly as the agent's hook received them. Its answers are `allow_once`
and `deny` only, and ahto never produces an allow itself: an allow exists only as a person's
signed answer, carried unchanged.

## Who may sign, and how it is verified

**The signer.** A P-256 key made in the phone's Secure Enclave with the person's biometry required
for each use ("the answer key"). Not the member key: the member key (the libp2p identity) lives in
the app and decides who may connect; the answer key decides what the person said. Two keys, two
jobs; the first can be copied from a phone backup or a rooted device, the second cannot leave the
chip.

**What the phone signs.** One message, UTF-8 JSON, keys sorted, no spaces:
`{aud, code, edit_sha256?, expires_at, hash, item, net, node, nonce, op, request_hash?, signed_at, text?, v}`.

| Field | Meaning | Why it is there |
| --- | --- | --- |
| `v` | 1 | format |
| `aud` | the terminal app's install id (from the hello) | an answer for one install is no answer for another |
| `net`, `node` | the network id and the Mac gateway's peer id (from the hello) | the same answer cannot be moved to another network or Mac (this is the "network id in the person bytes" the app asked RFC 0049 for) |
| `item` | the item id | the exact prompt: for a permission prompt, one id per prompt |
| `hash` | SHA-256 (hex) of the detail's `canonical` bytes, which the phone recomputes from what it shows | the exact content: a changed command or document is a different hash |
| `request_hash` | permission prompts: lower-case hex SHA-256 of the bytes defined under "request_hash, exactly" below | the answer cannot be used for another call |
| `code` | the answer code (`allow_once`, `deny`, `approve`, ...) | what was decided |
| `edit_sha256` | for `edit_approve`, the SHA-256 of the edited text | the edit is covered; its text travels in `PhoneAnswer.edit` beside the signed message, at most 64 KiB |
| `text` | the person's own words, for the codes `deny_with_reason` and `reply` only (required there, refused for every other code); at most 500 characters (Unicode code points, counted as runes, not bytes), one paragraph | the device key signs the text, so a relay or a gateway cannot change what the person said; the agent is told it is the owner's reply |
| `signed_at`, `expires_at` | Unix milliseconds | expiry (below) |
| `nonce` | 16 random bytes, base64url | single use |
| `op` | the operation id: hash of the other fields in RFC 0049's way | a signer recomputes it and never signs an id it was handed |

**Canonical form, exactly.** The phone builds the bytes and signs them; the verifier checks the
signature over the `signed` bytes as received and only then parses them. It never re-serialises
and compares. The parser refuses: a key not in byte order, any space or newline outside strings,
a duplicate or an unknown key, a number that is not a plain base-10 integer (no sign, fraction,
exponent or leading zero; times are Unix milliseconds below 2^53), a string with a control
character or a backslash (no escape is read there: every string except `text` is an ASCII identifier, hash
or base64url value, so none needs one), a byte outside ASCII, and a `v` it does
not know. `item`, `hash`, `net`, `node`, `aud`, `code` and the rest are ASCII only. `text` is the one
string that may hold UTF-8 and the only one that reads escapes, and only two: `\"` and `\\`.
Every other escape, a raw control character, a newline and a bidirectional control character
(U+061C, U+200E, U+200F, U+202A to U+202E, U+2066 to U+2069) or a line or paragraph separator
(U+2028, U+2029) is refused, and so is every Unicode format character (category Cf: zero width
U+200B to U+200D, U+FEFF, U+2060 to U+2064, the soft hyphen, the tag block U+E0000 to U+E007F); the text is never stripped or rewritten: the signed bytes are the truth. Test vectors with the bad cases go in step 3 and in the app.
`op` is SHA-256 (hex) of the canonical message with `op` removed (RFC 0049's way: the id is a
content hash), so no field can change without changing `op`; the app recomputes it from the
fields and refuses a mismatch.

**Answer codes with the person's text (decided 2026-12-14).** Two codes beside `allow_once`,
`deny` and `approve`: `deny_with_reason` (deny the call and tell the agent why) and `reply` (a text
answer to an agent's question). Both need `text` (1 to 500 characters); every other code refuses a
`text` key. The limit is `PhoneMaxText` (500, runes) in `src/p2p/phonelink.go` next to the other
limits, and `PhoneAnswerText(signed)` applies the whole rule (required or refused by code, length in
runes, valid UTF-8, one paragraph) and returns a plain reason; it runs after `VerifyPhoneAnswer`
over the same bytes and is strict on its own (a repeated, unknown or non-lower-case key, an escape in
`text` other than `\"` and `\\`, checked on the raw bytes, and trailing bytes are refused). The gateway never reads the signed bytes (it relays and scans only the item
and the id), so it does not call it: **Term must** call it (or the same rule) after the signature check
and `op` check and refuse an answer with a bad text as `bad_text`, before anything reaches an
agent. **The Mac masks secrets in the text before use** (Term's side, as it masks a detail's
canonical text): the signature covers what the person typed, the masking happens on the Mac when
the text is delivered, so the agent never sees a secret the person pasted by mistake. The text is
data: Term delivers it to the agent marked as the owner's reply (for example in a wrapper that names
the source and the answer id) and never as an instruction to run a tool or as the agent's own
prompt.

**`request_hash`, exactly (decided 2026-12-14, Term's form).** The lower-case hex SHA-256 of these
bytes, in order: the tool name as UTF-8, one `0x0A` byte, then `tool_input` of the permission
request hook, parsed and re-serialised as compact JSON: no space or newline outside strings, object
keys sorted bytewise (UTF-8) at every depth, numbers as `serde_json` writes them
(`float_roundtrip`), strings escaping only `"`, `\` and control characters, non-ASCII as raw UTF-8,
`/` not escaped. It is not the raw bytes of the hook's line. Golden: tool `Bash`, input
`{"command":"git push","description":"x"}` hashes the bytes
`Bash\n{"command":"git push","description":"x"}`, whose SHA-256 (hex) is
`f931a2d438401302b01dc26757b07a04d2a1e047d1ca08f84d998850e87900b7`. Term computes it and the phone copies it; Go does
not compute or check it anywhere (the hub never reads the signed bytes), so the signer and
verifier needed no change. If Go ever computes it: `encoding/json` escapes `<`, `>` and `&` by
default (use an `Encoder` with `SetEscapeHTML(false)` and drop its trailing newline), a struct's
keys do not sort (a `map[string]any` does), and float formatting can differ from `serde_json`: a
known edge to test with a number. **Two-minute rule.** There is no new field: the answer to a
`permission_prompt` is refused when `expires_at - signed_at` is over 120000 ms (the ordinary limit
is 600000). The item's deadline is now plus 120000 ms when the prompt is held and the effective
deadline is the smaller of that and `expires_at`; the phone cannot extend a hold. Go enforces no
validity window on a signed answer (the hub keeps results to `expires_at` plus 60 s only), so
Term enforces this.

**What the person read is what is hashed.** `hash` is SHA-256 of `canonical`, and `canonical` is
the exact rendering the phone draws (the masked, truncated text with control and bidirectional
characters removed by the app before it hashes): the phone renders from `canonical` and from nothing else, and
recomputes the hash itself. There is no `sections` in the proto: the detail has `canonical` and nothing else to draw from (the terminal app writes its own sections inside `canonical`, and a section of kind `visual` holds a picture, see RFC 0060). The terminal app builds `canonical` and its hash, so a gateway that shows the
phone other text breaks the hash at the app. For a permission prompt `request_hash` is the hash of
the real tool name and input (bytes as above); the phone cannot recompute it (it shows a rendering), so it only
copies it, and it binds the answer to one call, not to the display. Therefore an allow is offered
only when `canonical` is the whole input, unmasked and untruncated (question 12).
`allow_once` also needs an item id of at least 128 random bits, so a stolen phone cannot sign
ahead for a prompt that does not exist yet.

The signature is `r || s` (64 bytes, low `s`) over `DomainDigest("ahto-phone-answer-v1", message)`:
the phone hashes domain and message with SHA-256 and signs that digest, the form
`SignDomain`/`VerifyDomain` check, so there is one signature check (`VerifyKey`) and a signature
made for the log, for a sign-in or for RFC 0050 cannot pass as a phone answer, nor the reverse.
Two reads on the code (2026-12-12): `VerifyKey` accepts either form of `s` (`logv2.go:431`, the
log enforces low `s` elsewhere), so the low-`s` rule is the verifier's own check here, not
something `VerifyDomain` gives; and the Secure Enclave returns DER, so the phone converts to
`r || s` and normalises `s` to the low form before it sends. `DomainDigest` has no separator
after the domain; the domains in the tree today (`ahto-partial-cred`, `ahto-ceremony-cred`,
`ahto/node-stats/v1\n`, `ahto.debug.intake.v1`, the sign-in context) are none a prefix of
another, and a test in step 1 keeps it so: no domain may be a prefix of another. The key
is held in `KeyV2` form (`0x02` + the 65 byte X9.63 point).

**The pin.** The phone's answer key travels in the join request (RFC 0051 section 7): the
joiner's `JoinNetworkRequest.signing_key` and the wire message of the `join` stream carry it
(X9.63 uncompressed, base64url) next to the name and device kind, and `JoinRequest.signing_key`
and `JoinRequest.key_id` show it to the admin. Because the key must be what the person sees, the
compare code `T` of RFC 0051 section 7 (3) gets `signing_key` as one more length-prefixed field:
the person who compares the six digits has compared the key too, and a node that forwards the
announce cannot swap it. The gateway computes `T` and the key id, and
the app cannot trust the gateway, so the control the app relies on is the key id it computes itself
from the key bytes (its `key_id`, 32 hex characters), shown in its own Admit dialog and compared
with the key id on the phone's screen; `T` is the second check. The join message also carries a
proof of possession: a signature by the answer key, domain `ahto-phone-pair-v1`, over the network
id, the member peer id and the invite id, so a key that the phone does not hold, or a public key
copied from elsewhere, is refused at the gateway and again by the app before the pin. The app
refuses to pin a key already pinned to another peer id. At the Admit click the terminal app pins (peer id, key id, key) in its
own file and calls `AdmitMember` with the same `signing_key`; the gateway refuses it with
`signing_key_changed` if the pending request now holds another key (a re-announce in the gap). The
pin lives only on the Mac, in the terminal app, which is the trust root: a gateway that was
compromised cannot add a key. Until RFC 0051 step 6 (pairing) is built, the v1 flow stays: the
phone shows its key and peer id, the person gives both to the Mac at Admit (the app pins on that
click); the pin and the checks are identical.

**What the terminal app checks, in order** (its checks, restated; this RFC does not change them
except for the added fields): the surface is on; the sending peer (added by the gateway as
`from_peer`, taken from the authenticated stream, never from the message) is the peer the key was
pinned to; the key is pinned and not revoked; the signature verifies over the domain digest and `s`
is low; `aud`, `net` and `node` are this install, this network and this gateway; the item exists
and is open; `hash` equals the item's current hash; the code is allowed for the kind and for the
item's `answers`; `signed_at` is within 2 minutes of the Mac's clock and `expires_at` is not past
and not after `signed_at` plus the limit of question 6 and not after the item's deadline; the nonce
was not used by this key (a nonce is kept until `expires_at` plus 2 minutes, the clock skew, and in
the pin file so a restart does not forget it; when the set is full the answer is refused, never the
oldest nonce dropped); `op` equals the id the app computes. Then it acts once, through the same
function the Mac's own button calls; the first valid answer closes the item everywhere.

**What the gateway checks (cheap, before the app sees it):** the stream's peer is a live member
with a role of `client` or higher (the same policy the gater uses, asked once per frame through
`peerconn.Wrap`'s check) **and is on the paired list**: the app sends the peer ids it has pinned
(ids only, no keys) in `PublishItems.paired_peers`, and a member that is not on it gets its stream
reset before any item line or detail is sent. Without this every member of a shared network, such
as another person's phone, could open the stream and read item lines and details. An empty list
serves nobody. The item id is one the app has published and not resolved; frames from the phone are
at most 1 KiB (`hello`, `detail_get`, `ping`) or 72 KiB (`answer`), from the Mac at most 128 KiB;
the peer has not exceeded 10 answers per second (burst 20) or 1000 detail, terminal, push-token, attestation and sign-in frames per second (burst 1000; 2026-12-21, was 4, which a Deck load of detail requests tripped: a frame over it is refused alone, a detail with `rate_limited`, the stream kept, and only more than 1000 such refusals within 5 s reset it; the worst a stream costs is 1000 replies of at most 64 KiB, 64 MiB/s, for a paired member holding at most 2 streams; any frame of any kind is capped at 1100 per second; Diagram: art-91d1dc5a1668ce64b934); and the
gateway holds at most 2 phone streams per peer (the redial) and 16 in all, the rest reset. Across all
peers the app-bound queue holds at most 64 answer frames (8 MiB at the cap); when full the new frame
is refused with a result `busy`, never queued without bound, and no item has more than 4 answers
waiting. It does not verify the signature, hash the message or keep a nonce set.

**Single use and idempotent retry.** The nonce is single use per key at the app. A retry of the
same frame (the phone resends after a relay cut) is not a replay: the gateway keeps
(peer id, `answer_id`) (the `op`) to result for the answer's life plus 60 seconds and, for a repeat, sends
the stored result without telling the app again. The app still refuses a changed answer with the
same nonce.

### Replay, a stolen phone, and what an attacker gets

| Attack | What stops it | What is left |
| --- | --- | --- |
| Replay of a captured answer | the nonce is single use per key; the item closes at the first valid answer; the hash and `item` bind it to one prompt; `expires_at` ends it | nothing inside the expiry window for a closed item |
| An answer moved to another item, Mac or network | `item`, `hash`, `request_hash`, `aud`, `net`, `node` are signed | nothing |
| A man in the middle (relay, gateway) changing the text | the phone shows what it hashed and signs the hash; the app compares to its own item | a compromised gateway can drop or delay an answer; it cannot make the app act (the app verifies against a key only the person pinned) |
| Phone stolen, locked | the answer key needs the person's biometry; it stops working when the enrolled faces change (a flag the phone sets at key creation; the app cannot verify it) | the thief holds the member key: can connect, and read the item list lines until revoked (question 9) |
| Phone stolen, unlocked or biometry forced | an attacker can answer anything on the allowed list for the item's life, as the owner could | the cost of the feature; limited by the allowed list (never "always allow"), by per-answer expiry and by revoke; what it may also start is limited by the two switches and the offers list (section "The phone may start work on the Mac") |
| Revoke | the Mac's Revoke button removes the pin at once (the next answer is `unknown_device`); no network is needed; `ahto p2p revoke` removes the member in the log, the gater closes its connections and the relay drops its circuits (RFC 0008); the gateway then sends `PhonePeerChanged{REVOKED}` and the app unpins as well | an answer already verified cannot be undone; the log revoke reaches other nodes as the log is published |
| A leaked invite or a swapped key at pairing | the compare code covers peer, name, device kind and the key; the Admit click is a person looking at a key id; the gateway's `signing_key_changed` | an admin who clicks without comparing is not defended (RFC 0051) |
| Text injection into an agent: a typed `reply` or `deny_with_reason` steering an agent to run something | the text is data: delivered to the agent marked as the owner's reply, never as an instruction to run a tool; at most 500 characters, one paragraph, no control or bidirectional characters (refused, not stripped); the device key signs it, so only the person's own words arrive; secrets masked on the Mac | a person (or a thief with an unlocked phone and the biometry) can still say anything within 500 characters; the agent decides what to do with it, under its own permission prompts |
| A flood of answers by a member | the per-peer rate above; one valid answer closes an item | a hostile member costs the gateway a decode per frame, bounded by the rate |
| The phone's clock is wrong, or a gateway lies in the hello's `node_time` | the hello carries the server time; the phone offsets by it; the app refuses `clock` beyond 2 minutes of its own clock, so a lied offset only gets answers refused; the phone takes `node` from the authenticated remote peer id of the stream, never from the hello | an answer refused, never an answer wrongly accepted |
| A pin that never expires | revoke is the control; the Phones card shows "last answered" | a lost phone nobody revoked (question for the owner's habits, not a protocol) |

Table bounds in memory (finding 6 below): at most 256 items of 1 KiB (256 KiB); cached details at
most 4 MiB in all (the oldest drop and are asked for again); results 1024 at about 100 bytes; the
answer queue 8 MiB; 16 streams, each with one pooled 128 KiB read buffer (2 MiB). Worst case about
15 MiB per gateway; the soak reports the real figure. The phone treats a result from the gateway as
information only: the gateway can say "accepted" falsely, so the Mac's state is the truth and the
terminal app's next item update closes the item on the phone.

## What ahto stores, and for how long

| What | Where | How long |
| --- | --- | --- |
| The item table (the rows as published, the last detail per item) | gateway memory | until the app resolves the item plus 60 seconds; the whole table on a gateway restart (the app republishes a snapshot on reconnect) |
| Answer results by `answer_id` | gateway memory | the answer's `expires_at` plus 60 seconds; at most 1024 |
| The phone connection table (peer, name, since, path direct or relayed, round trip time, last frame) | gateway memory; `ListPhones` | while connected plus 10 minutes |
| One audit row per answer: time, peer, item id, code, status, reason; no text, no hash of text, no key | the existing audit export (`ExportAuditEvents`), a new event kind | the audit log's own retention |
| Nothing | the membership log, the settings file, disk | never; the item text, masked lines and details never reach a log, a metric or an event (the customer-data rule) |
| The pinned key and its nonces | the terminal app's own file | the pin until revoked; a nonce until its `expires_at` |
| Relay | nothing kept; it sees who connects to whom, when and how many bytes | counters only (RFC 0051 section 4b) |

The phone keeps nothing past an item's life (the phone project's rule, to be confirmed). Wake
pushes carry no content (RFC 0048); they are not part of this RFC.

## The relay requirement

Carrier NAT frequently defeats hole punching, so a phone on mobile data often has only the
relayed path. Without a rule for it the phone link would work on Wi-Fi and fail where it is needed.

1. **One protocol list for limited connections.** `streamCtx(ctx)` becomes `streamCtx(ctx,
   proto)` over one allowlist, `{members, phone}`: each opener passes the protocol it is about to
   open, the reason string is the protocol's name, and any other protocol is refused with
   `network.ErrLimitedConn` as today (the bulk fetches, the DHT and anything added later stay
   direct only). One function, one list; the `members` callers change by an argument.
2. **The handler checks the path too.** A frame handler reads `Conn().Stat().Limited` and applies
   the member-session budget on a limited path: the item list stays rows only, a detail up to 64
   KiB is still served, and an edited handoff text (up to 64 KiB) still passes; the circuit's own
   64 MiB each way and 10 minutes are the outer bound (RFC 0051 section 3).
3. **Roles.** The Mac is a non-client member and reserves a slot (1 per peer, within the 32); the
   phone is admitted as `client`: a client gets no reservation but may open a circuit to a live
   member through the relay (`AllowConnect(src=phone, dest=Mac)`, RFC 0051 step 3). The relay
   needs no new rule.
4. **The 10 minute cap.** A circuit ends at 10 minutes. The phone redials at 9, opens the new link
   stream with its last item `seq`, and the Mac sends the missed deltas (or a snapshot if it no
   longer holds them) before the old stream is closed; an answer in flight at a cut is resent by
   the phone and is idempotent (above). This is make before break, not a visible gap.
5. **Direct when it can be.** After a DCUtR success the phone opens the link on the direct
   connection and the relayed stream drains; round trips then fall to the direct path.
6. **What is not allowed.** Items and answers are small. The phone link refuses a frame over 128
   KiB and never carries repository or lake bytes.

## Names (for the terminal app and the phone app)

All in package `ahto.p2p.v1`. The service is in a new file `proto/ahto/p2p/v1/phonelink.proto`;
the join and admit names are added to `p2p.proto`.

**`PhoneLinkService`** (loopback only when identity is off; with identity on, the caller must be a
network admin or hold the grant `phone.link` (RFC 0047, 2026-12-12), as the writing p2p methods otherwise; every method has a REST mapping under `/v1/phone/`; the
terminal app is always the client):

| Kind | Name | Request fields | Response fields |
| --- | --- | --- | --- |
| rpc | `PublishItems(PublishItemsRequest) returns (PublishItemsResponse)` | `network`, `seq` (uint64), `snapshot` (bool: replace the whole table), `upserts` (repeated `PhoneItem`), `resolved_ids` (repeated string), `paired_peers` (repeated peer id: the only phones served) | `accepted_seq`, `phones_reached` (uint32), `refused` (repeated `RefusedItem`: `id`, `reason`; a row over 1 KiB is refused alone, the rest of the update is applied) |
| rpc, server stream, `long_lived` | `WatchLink(WatchLinkRequest) returns (stream WatchLinkResponse)` | `network`, `install_id`, `version` | `oneof event`: `hello` (`WatchLinkHello`: `gateway_peer_id`, `network`, `node_time`), `detail_requested` (`DetailRequested`: `request_id`, `item_id`, `from_peer`), `answer_received` (`AnswerReceived`: `from_peer`, `answer_frame` bytes holding a `PhoneAnswer` as received, `received` Timestamp, `relayed` bool, `answer_id`), `peer_changed` (`PhonePeerChanged`: `peer_id`, `name`, `state` enum `PHONE_STATE_CONNECTED` / `PHONE_STATE_DISCONNECTED` / `PHONE_STATE_REVOKED`, `relayed`, `language`: the phone's validated BCP 47 tag, empty when unknown; the connect event goes out at attach, so a phone whose hello names a language raises `CONNECTED` once more with it, and again if it changes) |
| rpc | `PublishDetail(PublishDetailRequest) returns (PublishDetailResponse)` | `request_id`, `item_id`, `detail` (`PhoneDetail`) or `refused` (reason) | empty |
| rpc | `ResolveAnswer(ResolveAnswerRequest) returns (ResolveAnswerResponse)` | `answer_id`, `status` enum `PHONE_ANSWER_STATUS_ACCEPTED` / `PHONE_ANSWER_STATUS_REFUSED`, `reason` (any snake case word, or empty; the set is open; in use: `bad_signature`, `unknown_device`, `device_revoked`, `replay`, `expired`, `clock`, `hash_changed`, `already_closed`, `not_allowed_remotely`, `too_large`, `busy`, `off`, `bad_frame`, `wrong_audience`, `wrong_network`, `wrong_node`, `request_mismatch`, `unknown_item`, `malformed`) | empty |
| rpc | `ListPhones(ListPhonesRequest) returns (ListPhonesResponse)`, no side effects | `network` | repeated `PhonePeer`: `peer_id`, `name`, `device_kind`, `connected`, `relayed`, `rtt`, `last_seen` |

| Message | Fields |
| --- | --- |
| `PhoneItem` | `id`, `kind`, `level` (`now`, `look`), `project`, `tab`, `title`, `line`, `since` (Timestamp), `count`, `deadline` (Timestamp), `deadline_action` (`deny`, `ask_on_mac`, none), `answers` (repeated `PhoneAnswerOption`: `code`, `label`), `has_detail` (a `detail_get` for an item without it is refused at the gateway), `machine`, `agent`, `agent_id` (field 16: the agent's `PhoneAgent.id`, empty when the item has no agent; lets the phone open the right agent page when two agents could own an item; not part of the signed detail or answer bytes) |
| `PhoneDetail` | `item_id`, `hash`, `canonical` (bytes the hash covers), `expires_at` (Unix milliseconds, int64) |
| `PhoneAnswer` | `item_id`, `answer_id` (the `op`), `signed` (the JSON message above, bytes), `signature` (64 bytes), `signer` enum (`PHONE_SIGNER_P256_RAW` now, `PHONE_SIGNER_WEBAUTHN` later), `edit` (bytes, at most 64 KiB) |
| `PhoneFrame` (the phone stream) | `oneof`: `hello` (`PhoneHello`: `version`, `install_id`, `network`, `node_peer_id`, `node_time`, `resume_seq`, `epoch`: the table epoch, random per hub; a `resume_seq` counts only under the same epoch; `language`: the phone's BCP 47 tag, empty when the app does not say, only in the phone's hello; the gateway keeps it only when at most 35 bytes of ASCII letters, digits and `-`, else empty), `items` (the same payload as `PublishItemsRequest`, as `ItemsUpdate`), `detail_get` (`request_id`, `item_id`), `detail` (`PhoneDetail` with `request_id`), `answer` (`PhoneAnswer`), `result` (`PhoneAnswerResult`: `answer_id`, `status`, `reason`), `ping` |

**Join, pairing and admit** (the names of RFC 0051 section 7, extended, no new method):

| Kind | Name | What changes |
| --- | --- | --- |
| field | `JoinNetworkRequest.signing_key`, `.signing_proof` | the phone's answer key (X9.63, base64url) and its proof of possession (domain `ahto-phone-pair-v1`); empty for a node that is not a phone |
| field | `JoinRequest.signing_key`, `JoinRequest.key_id` | what `ListJoinRequests` and `WatchJoinRequests` show the admin; `key_id` is the first 32 hex characters of SHA-256 of the key bytes (the app's existing definition) |
| wire | first message of the `join` stream | gains `signing_key`; the compare code `T` gains it as a length-prefixed field |
| field | `AdmitMemberRequest.signing_key` | optional echo of the key the admin saw; refused with reason `signing_key_changed` if it differs from the pending request |
| rpc | `AnnounceJoin`, `DismissJoinRequest`, `RevokeInvite` | unchanged |
| setting | `p2p.phone.enabled` | the phone stream and `PhoneLinkService`, default false |

**Relay and streams:** protocol `Proto(network, "phone")`, that is `/ahto/<network-id>/phone/1.0.0`;
`streamCtx(ctx, proto)` with the allowlist `{members, phone}` in `src/p2p/relay.go`.

**Signing:** domain `ahto-phone-answer-v1`; helper `SignDomain`/`VerifyDomain` unchanged.

## Performance (owner rule: numbers, copies, measurement)

No number is a result; each is an expectation with the way it will be measured. Hot paths this
adds: the gateway's item fan-out, the phone stream's frame loop, answer forwarding, and (in the
app) the verification. It adds nothing to the gater, the log or the `members` stream except one
extra argument to `streamCtx`.

**Bytes.**

| Message | Expected size on the wire | Basis |
| --- | --- | --- |
| One `PhoneItem` row | 250 to 450 bytes | id 26, kind 12, project and tab at most 40 each, title at most 70, line at most 160, a few small fields |
| A frame | + 5 bytes (length and `oneof` tag) + 16 bytes of AEAD tag per record + 12 bytes of stream framing | libp2p security and muxer |
| One `PhoneAnswer` | about 520 bytes (the JSON about 400, the signature 64, the envelope) | fields above |
| A result | about 40 bytes | status and reason |
| A detail | at most 64 KiB, typically 1 to 8 KiB | fetched on open only |
| A day of use | about 650 KiB at one item a minute | 1440 times 450 |

At 64 MiB each way per circuit the byte cap is out of reach; the 10 minute time cap is the one that
binds, which is why the redial is designed.

**Latency per item, expected (to be measured).** Terms: the app's loopback call is well under a
millisecond; the gateway adds one decode, one encode and a queue; P-256 verify is about 0.1 to 0.2
ms in the app. The rest is the network.

| Path | Item appears on a connected phone | Tap to the app acting (excludes the person's biometric time) | Cold connect (phone starts the link) |
| --- | --- | --- | --- |
| Direct (same Wi-Fi, or hole punched) | one way, tens of ms (target under 100 ms p50) | one way plus 1 ms (under 120 ms p50) | 2 to 3 round trips (TCP and security) or 1 (QUIC); under 300 ms |
| Relayed (carrier NAT) | phone to relay plus relay to Mac: the sum of two paths, 60 to 200 ms (target under 300 ms p50, under 800 ms p99) | the same, 60 to 200 ms (under 350 ms p50) | 4 to 6 round trips (relay, circuit, secure upgrade over it, protocol negotiation), 0.4 to 1.2 s |
| Phone app asleep | not ours: the wake push (RFC 0048) and the cold connect | | |

The human part (reading and the biometric prompt) is not in these numbers and dwarfs them. The
phone's goal, "a held call answered from the lock screen in under 30 seconds", leaves 29 seconds to
the person; the link must not use more than about 1 second of the remaining.

**Throughput.** One item per second is a flood for this surface. The design limit is the 128 KiB
frame and 10 answers per second per peer; the gateway can fan an update to a handful of phones with
one encode. Over the relay the bound is the relay's upload (RFC 0051 section 3), not this protocol.

**Zero copy on the forward path.** The rules (owner, 2026-12-12), applied:

- Items: `PublishItems` is decoded once at the gateway (it needs the ids to keep its table). The
  `ItemsUpdate` is encoded once into one buffer and the same slice is written to every connected
  phone stream: no per-phone encode. Copies left: the gRPC read, the gateway's decode (strings of
  at most 160 bytes), the encode, and the socket write (unavoidable).
- Answers: a frame is read into a pooled buffer; the gateway decodes the envelope for `item_id`
  and `answer_id` and nothing else, then puts the original frame bytes into
  `AnswerReceived.answer_frame` (a `bytes` field wire compatible with the message), so there is no
  re-encode. The app decodes it once. No hash, verify or `[]byte` to `string` conversion on the
  gateway's path (map lookups use the bytes form the compiler does not allocate for). The gateway
  verifies nothing and re-hashes nothing; the app verifies once.
- Details: forwarded as bytes, one copy per process boundary (gRPC and the stream).
- Locks and clocks: the aim is no lock on the frame loop: the item table is owned by one
  goroutine fed by a channel (no lock on the frame loop); the clock is read once per frame batch
  (for expiry of results), not per message; the per-peer rate limiter is one token bucket per
  stream, no shared state.
- Relay: the relay copies once in and once out (RFC 0051, "Where bytes are copied"); frames are
  encrypted once at each end and forwarded as ciphertext.

**How each is measured (benches to add; the existing harness is reused, no parallel one).**

| Bench or test | Where | Reports |
| --- | --- | --- |
| `BenchmarkPhoneAnswerForward` (frame in, `AnswerReceived` out) | `src/p2p`, beside `logv2_bench_test.go` | ns/op, B/op, allocs/op; target 3 allocations or fewer per frame |
| `BenchmarkPhoneItemsFanout/1`, `/4`, `/16` | same | ns/op and allocs per update for 1, 4, 16 phone streams; must be flat in allocs |
| `BenchmarkVerifyPhoneAnswer` (P-256 via `VerifyDomain`, low `s`) | same; the app has its own Rust bench | ns/op; next to `BenchmarkParseVerifyV2` |
| `BenchmarkReachViaRelay` and `BenchmarkStreamCopy`, extended with the phone protocol | RFC 0051's benches | time to the first frame, direct and relayed; allocs per MiB |
| `BenchmarkRelayCircuit`, with item-sized payloads | RFC 0051's bench | RTT p50 and p99 of a 500 byte request and answer, direct versus a circuit |
| Soak under `-race`: 16 phones connecting, redialing at the cut and disconnecting for several minutes | `src/p2p` | goroutines back to the baseline, heap flat after GC, no leaked item rows |
| pprof | in each code PR's Proof | `inuse_space`, `alloc_space` and CPU, top entries, before and after; RSS and goroutine count |
| Device runs (add as T7 to RFC 0051's test plan) | RFC 0051 step 7 | item to visible and tap to acted, direct and relayed, on a carrier, with device, OS, carrier and date; the limits and the budgets above are replaced by these numbers |
| The existing `BenchmarkAuthorizeV2` and the log benches | unchanged | must not move (no gater or log code changes) |

Every code PR carries the bench against main in its Proof section, names the hot paths it touches,
and lists the copies left with their reason.

## Steps, one PR each, all off by default

Each step is one PR with tests, a security read in the PR text, the performance proof above and
its own setting off. Order is the order of dependence.

1. **Relay allowance for the phone protocol.** `streamCtx(ctx, proto)` over `{members, phone}`
   (the phone stream does not exist yet; the test registers a test handler under the phone
   protocol name). Tests: three in-process hosts: the phone protocol crosses a circuit, an
   unlisted protocol fails with `ErrLimitedConn`, the existing members test is unchanged, the
   handler sees `Limited`, and no signing domain in the tree is a prefix of another. Security read: only the listed protocols cross; nothing else changes.
   Proof: `BenchmarkAuthorizeV2` and the existing p2p benches unchanged.
2. **The hub and the loopback service.** `phonelink.proto`, `PhoneLinkService`, the item table
   and fan-out, `p2p.phone.enabled`. Tests: a fake phone stream in process, publish, resolve,
   snapshot, detail round trip, answer forwarded byte for byte; identity rules as the other writing
   methods. Proof: the two forward benches, pprof, soak. Security read: who may call (loopback or
   admin), table bounds (at most 256 items, rows at most 1 KiB, details 64 KiB, results 1024).
3. **The phone stream.** The `/ahto/<network-id>/phone/1.0.0` handler and the phone's dialing
   helper, admission (live member, `client` or higher), `peerconn.Wrap` check, rate limits,
   `resume_seq`, idempotent retry, `Limited` handling, redial at 9 minutes. Tests: direct and
   relayed (three hosts, a relay with the limits on), a cut circuit with make before break, a
   revoked member's stream stops, a frame over 128 KiB resets the stream. Proof: relay RTT bench,
   soak. Security read: stranger and revoked peers, flood, a half open stream.
4. **Pairing carries the key.** `signing_key` in the join request, the wire message, the compare
   code `T`, `JoinRequest.signing_key` and `key_id`, `AdmitMemberRequest.signing_key` with
   `signing_key_changed`. Needs RFC 0051 step 6. Until then the manual flow works with the app
   alone. Tests: the proof of possession, the key is in `T` (a swapped key changes the code), a re-announce with another key,
   a malformed key refused. Security read: the code transcript with the key, the no-restart
   requirement.
5. **Revoke and peer events.** `PhonePeerChanged`, `ListPhones`, the audit row per answer
   (`ExportAuditEvents` kind), the closing of a revoked member's phone stream. Tests: revoke in
   the log closes the stream within one frame, the app gets `REVOKED`, an audit row has no text.
6. **A passkey signer (later; off).** `SIGNER_WEBAUTHN`: the assertion over the challenge
   `DomainDigest("ahto-phone-answer-v1", message)`, checked with RFC 0050 step 5's one assertion
   function; allowed codes only `deny`, `seen`, `dismiss`, `focus` (question 8). Skipped if
   question 8 says no.
7. **The device measurement and the Study.** T7 on a phone over a carrier, direct and relayed;
   the table of numbers with device and date; the limits (10 minutes, 64 MiB, 2 minutes) are
   replaced by what is measured.

10. **A generic push to the paired phone that is away (owner, 2026-12-14; off by default).** The
    owner's smaller first step toward a phone that learns of a waiting ask when the app is closed:
    the Mac's gateway sends the push itself, with no bootstrap in between. RFC 0048 (the wake through
    the bootstrap, so that a gateway that is down or asleep can still wake the phone) stays the later
    design; this step does not replace it and keeps nothing it would have to undo. The phone sends
    `PhonePushToken` (`PhoneFrame` field 14: token 1 to 100 bytes, environment `production` or
    `development`, anything else refused) after its hello. The gateway keeps it per paired phone
    peer id in `<p2p.dir>/<network>.phone-push.json` (0600), replaces it on each send, drops it when
    the phone is unpaired or APNs answers 410 or `BadDeviceToken`, and never logs it. When an item
    new to the table is published and a paired phone has no stream, one APNs alert goes to it: the
    text `Ahto: a question is waiting`, default sound, `interruption-level` `time-sensitive`,
    `apns-push-type: alert`, priority 10, collapse id `ahto-ask`; no item text, id or name. At most one a
    minute per phone; a bounded queue of 64 sends it off the publish path (a full queue drops and
    counts). Auth is a P-256 JWT (kid, iss, iat) made again every 50 minutes, over HTTP/2 to
    `api.push.apple.com` (`api.sandbox.push.apple.com` for `development`). Settings:
    `p2p.phone.push.{enabled,key_file,key_id,team_id,topic}`; a missing field or an unreadable key
    logs one error with the path and leaves the push off. Not built: an encrypted payload through a
    Notification Service Extension, Local Push Connectivity, and RFC 0048.
    Two facts to know: the push fires for any item new to the table, whatever its kind, not only
    asks; and after a gateway restart the app's first snapshot makes every item new again, so a
    restart with items waiting sends one push to each away phone with a token (still at most one a
    minute). `DeviceTokenNotForTopic` keeps the token and logs the topic setting as the error. Not proven live: a real
    send needs the owner's key on the Mac.

What stays off everywhere: `p2p.phone.enabled`, and the relay settings of RFC 0051.

Not built here, named so nobody assumes them: the wake push (RFC 0048); the phone app; the
terminal app's changes (it adopts the names above and folds its `signed_bytes` into the one
domain; it also replaces its stand-in).

## Reuse, and the duplicates found

- Reused: the `P2PService` join and admit names and the compare code (RFC 0051), `ListJoinRequests`
  and `WatchJoinRequests` as the admin's list (nothing new for the Admit window), `Proto(network,
  name)`, `streamCtx`, `peerconn.Wrap`, `VerifyKey`, `SignDomain`, `VerifyDomain`,
  `DomainDigest`, the `KeyV2` key form, the `long_lived` option, `ExportAuditEvents`, RFC 0049's
  rule that a signer recomputes the operation id, and RFC 0050 step 5's one assertion function.
- Duplicates found and folded: (a) the terminal app's stand-in signs length-prefixed bytes under a
  person-signature domain, the phone side's contract signs JSON; one is chosen here (the JSON, so
  the phone displays what it signs). (b) The app's `key_id` and a new `JoinRequest.key_id` would
  be two definitions; one is used. (c) A pin store in the gateway would repeat the app's; the
  gateway has none. (d) A second relay allowlist per protocol would repeat `streamCtx`; the list is
  one. (e) Framing for `members` and for `phone`: read in step 3 and shared if it exists.

## Security read (this document, 2026-12-12)

Read for a design, not a diff; the code PRs each carry their own.

| # | Finding | Handled |
| --- | --- | --- |
| 1 | A key in the join request could be swapped by a node that forwards an announce, leaving the admin's screen showing a key that is not the phone's | the key is a field of the compare code `T`; the admit echoes it |
| 2 | A verifier at the gateway would be trusted by a party that must not trust it | only the terminal app verifies; the gateway forwards and filters |
| 3 | A valid signature from the right key but the wrong connection | `from_peer` from the authenticated stream, checked against the pin's peer id |
| 4 | A retry after a relay cut looks like a replay and is refused, so the person taps twice | idempotent results by `answer_id` at the gateway; the app's nonce rule is unchanged |
| 5 | A passkey signs text that a gateway-served page shows | it never signs an allow (question 8) |
| 6 | The member key leaks and an attacker reads item lines | masked lines, revoke, question 9; no answer is possible without the answer key |
| 7 | The phone protocol on a circuit opens a relay path for a member to flood a Mac | per-peer rate, the relay's per-peer circuit limits (RFC 0051 L1 stays open and is not made worse), frames capped at 128 KiB |
| 8 | Customer data in logs | rows carry no text; the audit row has ids, code and status only |

### Security read 2026-12-12 (a fresh reader's pass on this document)

| # | Finding | Severity | Resolution |
| --- | --- | --- | --- |
| 1 | The phone signed a hash over `canonical` but drew `sections`, and for a prompt the hash covered the unmasked input the phone cannot see: a gateway could show other text with the true hash and the app would accept | high | the phone draws only from `canonical`, the hash is over that rendering, an allow only for a whole unmasked input (text above, question 12) |
| 2 | Any live `client` member could open the phone stream and read item lines and details, and send answers | high | the gateway serves only the app's paired list of peer ids (text above) |
| 3 | The pin came through the gateway: with a compromised gateway at pairing the key and `T` could both be forged | medium | the app computes the key id itself, the dialog compares it with the phone's screen; proof of possession at join; `T` is the second check |
| 4 | The text said `VerifyDomain` gives low `s`; it does not (`VerifyKey` accepts either `s`); DER versus `r || s` | medium | stated as the verifier's own check and the phone's conversion (text above) |
| 5 | Canonical JSON had no parsing rules (key order, numbers, unicode, duplicates) and `op` was undefined | medium | exact rules and `op` as a content hash, vectors in the tests (text above) |
| 6 | Unbounded queues and per-frame sizes; stream count per peer; answer cache keyed by `answer_id` alone | medium | caps, `busy`, (peer, `answer_id`) key (text above) |
| 7 | Nonce kept only to `expires_at`, lost on restart, or dropped when full | low | until `expires_at` plus skew, in the pin file, full means refuse |
| 8 | An allow with no human: the key policy (biometry each use) cannot be verified by the app, and a software key looks the same as a Secure Enclave key | medium | owner question 12 limits what an allow can be; an attestation check at pairing is a follow-up, not a v1 promise; the compare of key ids is the control |
| 9 | Item ids guessable would let a stolen phone sign ahead | low | 128 random bits for a prompt |
| 10 | This RFC carries an allow while the terminal app's own RFC 0008 leaves it out of v1 | medium | owner question 11 |
| 11 | A stolen phone can be revoked only on the Mac | low | owner question 13 |
| 12 | Phone's `aud`, `net`, `node` are told by the hello | low | `node` from the authenticated peer; the app checks the other two against itself; a wrong value only gets the answer refused |
| 13 | Relay path (member allowlist, the 9 minute redial under the 10 minute cap) | low, no new exposure found | the relay sees metadata only (circuit, bytes); the redial window has two streams for the same peer, capped at 2 per peer; the circuit is end-to-end secured, so the relay cannot read or alter frames |
| 14 | Privacy of item text on the wire and at rest | low | masked lines cross the relay inside the end-to-end secured circuit; gateway memory only, never a log, metric or event; the phone keeps nothing past an item's life (still to confirm) |

Not proven: nothing in this RFC ran. The latency numbers are expectations; carrier behaviour,
iOS background and wake timing, and the redial time at the 10 minute cut are for step 7. Whether the
protocol's `Limited` check on the inbound side matches what go-libp2p v0.52.0 does with limited
inbound streams is read in step 1, not assumed here.

### Access on a remote-open gateway (found 2026-12-12, issue #1574)

Found: `docs/p2p.md` says a public or remote-open gateway without sign-in leaves
`PhoneLinkService` out, but `cli/settings.go` denied only `p2p.*` in `protocol.rpcs` for that case.
The phone link is added to the served list later, so a caller that could reach the main port could
read `ListPhones` (writes still needed the write token). Fix: `phonelink.*` is denied in the same
append as `p2p.*`. The MCP tools come from the same `protocol.rpcs` policy (`protocol.mcp.allow` and
`deny` only narrow it further), so no second rule is needed. Proof: `TestPhoneLinkAccessWithoutSignIn`
in `cli/settings_test.go` fails on main (public and remote cases list no denied phone rpc and a
loopback call reaches the service) and passes with the fix; a loopback-only gateway still serves it.

### Who may call it with sign-in on: the `phone.link` grant (decided 2026-12-12, issue #1580)

Found: all five methods needed `network.admin`, which an agent credential cannot hold, so a
terminal app on the owner's Mac could publish nothing unless it signed in as the owner.
Decided (owner, 2026-12-12): a narrow grant `phone.link` (RFC 0047) that meets exactly the five
`PhoneLinkService` methods, or `network.admin`; nothing in `P2PService` (CreateInvite,
AdmitMember and the rest stay admin only). The preset `phone` is `read` plus `phone.link`; an agent
credential may hold it. Pairing a phone through the local gateway is a separate design (issue
#1580, part B). Study 0085.

## Agents and shared terminals on the phone (proposed 2026-12-13, not approved)

**Asked.** 2026-12-13: on a paired phone today only the Deck carries real data. The Agents and Terminals tabs have no source, because the
phone link carries items, details and answers only. The mobile app now shows those two tabs as
empty, with a line that says why (ahto-mobile study 0002, 2026-12-13). This section proposes the
smallest addition that fills them. Drafted by the mobile session, at Term's request; Term reviews
the Term side, the lead reviews ahto. No code until the owner approves.

**Term's answers (2026-12-13), binding here.**
1. Agents first. Term holds them today: tab, agent, project, state (working, idle, held,
   asking), since. Names and project paths are the person's data. They go only to that person's
   own admitted phones, never to a log, a metric or an event.
2. Terminals second, and only for a tab the person shared from the Mac. The share is per tab,
   shown on the tab and revocable there. The stream is read-only. For an unshared tab nothing
   goes out, not even a listing of its content. The standing rule is permission before a session
   is viewed. So the protocol carries the share state, and Term must be able to
   end a stream at once.
3. A "Now" summary last, and not through Term. Machine health, CPU, memory and the model
   gateway's figures are ahto's own data, so they come from the gateway in a later section.
   Term holds spend only partly.

**Term's review of this draft (2026-12-13, seven points), folded in.** Scope by person (1) and
tables that die with Term (2) were blocking; both are rules below. Who is watching shows on the
Mac (3), the first frame is the rendered screen (4), the hops that see terminal content are named
(5), times are Unix milliseconds as in the rest of RFC 0052 (6), and Term reuses its existing
per-tab share state, read-only only (7).

**Security read of draft 1 (2026-12-13, head 68bc7f75): 2 must-fix, 10 notes, all taken here.**
Must-fix 1 (the publisher model against the built `WatchLink`) is "One publisher per network"
below; must-fix 2 (the key control of the terminal stream) is "The terminal stream's controls".
The notes are taken where their subject is, and the open questions are listed at the end with a
recommendation each.

### One publisher per network (v1)

- **The publisher** is the one app whose `WatchLink` stream is open on that network. This is the
  rule already built: one app watches at a time, and a second `WatchLink` call takes over and ends
  the first with `ABORTED`. The agents table, the shared list and every terminal stream belong to
  that one stream. A takeover counts as the end of the first publisher (below) before the second
  publishes anything. Two Macs of one person running Term at once therefore do not both publish
  in v1; the second one to open Phone Link takes over. Several publishers per network (keyed by
  `install_id`) is open question 4; it would be the first sub-change of step 8, with its own test.
- **The receivers** are only the phones on that publisher's `PublishItems.paired_peers` list (the
  list that already gates item lines and details, above). The gate is that pin, not the member's
  role: a member that is not on the list, such as a second person's phone on the same network, or
  any other `client`, gets no agents row, no shared list and no terminal frame, and its
  `TerminalOpen` is answered `UNSHARED`.
- **Tables die with the publisher.** When the publisher's `WatchLink` stream ends (Term quits,
  crashes, turns Phone Link off, or another app takes over), the gateway at once clears the agents
  table and the shared list, sends each paired phone an empty `AgentsUpdate` and an empty
  `PhoneTerminals`, ends every open terminal stream with `end = STOPPED`, and refuses
  `TerminalOpen` until a publisher publishes again. A gateway restart clears everything the same
  way.
- **No one else sees them.** A network admin, the gateway's owner or another member has no call
  that lists another person's agents or terminals. The audit rows below hold ids only, never a name,
  a project, a title or content.

Every new request carries `network` (field 1, like every request of `PhoneLinkService`), needs
`NEED_PHONE_LINK` like the other methods, and is refused `FAILED_PRECONDITION` without an open
`WatchLink` stream on that network from the same caller.

### Agents

Hop 1 (Term to gateway, loopback):

```proto
// Replaces the agents table with the snapshot and sends it to the paired phones only.
rpc PublishAgents(PublishAgentsRequest) returns (PublishAgentsResponse) {
  option (ahto.options.v1.needs) = NEED_PHONE_LINK;
  option (google.api.http) = {post: "/v1/phone/networks/{network}/agents" body: "*"};
}

message PublishAgentsRequest {
  string network = 1;
  repeated PhoneAgent agents = 2;  // at most 256
}
message PublishAgentsResponse {}

message PhoneAgent {
  string id = 1;              // Term's tab id, stable while the tab lives
  string name = 2;            // at most 40 characters
  string machine = 3;         // display only, at most 40; never used to route or authorise
  string project = 4;         // a display name, at most 60; never a full path
  AgentState state = 5;
  int64 since_ms = 6;         // Unix milliseconds, as every time in RFC 0052
  string terminal_id = 7;     // set only when the tab is shared (below); empty otherwise
  string harness = 8;         // opaque, at most 40 ("claude", "codex", a custom one)
  string model = 9;           // opaque, at most 60
}

enum AgentState {
  AGENT_STATE_UNSPECIFIED = 0;  // refused on publish
  AGENT_STATE_WORKING = 1;
  AGENT_STATE_IDLE = 2;
  AGENT_STATE_HELD = 3;
  AGENT_STATE_ASKING = 4;
}
```

`harness` and `model` are strings the phone shows and never branches on; no code path on the
gateway or the phone depends on a vendor.

Hop 2 (gateway to phone): `PhoneFrame` gains `AgentsUpdate agents = 8` (`repeated PhoneAgent`,
always the whole snapshot, with the publisher's Mac peer id). It is sent on connect after `hello`
and again on every `PublishAgents`. There are no per-agent deltas: 256 rows of about 200 bytes are
about 50 KiB, inside the 128 KiB frame. Term publishes when a state changes, coalesced to at most
one snapshot a second.

**Agents are off by default.** The agents list reveals names and projects, so Term publishes it
only when the person turns on "Show agents on my phone" (a Term setting, off by default, beside
Phone Link). Off: Term does not call `PublishAgents`, and the phone's tab says agents are not
shared. `name` and `project` follow the masking rule of item lines (above): at most their length,
control and bidirectional characters removed, never a path.

### Status value (added 2026-12-14, step 8)

**Asked.** 2026-12-14, by the phone app: it needs one status value from the Mac besides the
agents table (the "Now" line of the Deck). Term's answer 3 above left the gateway's own machine
figures to a later section (step 10); this is smaller and different: one value the **app** holds
(a state word and one masked line), carried like the item table. It is a small addition in the
same pattern as `ItemsUpdate`, not a new model.

- **Same scoping.** One publisher per network (the open `WatchLink` stream), receivers only the
  phones on that publisher's `paired_peers` list, the table dies with the stream, a publish
  without a stream is `FAILED_PRECONDITION`. No call lists another person's status.
- **Hop 1.** `rpc PublishStatus(PublishStatusRequest{network, PhoneStatus status})`, `NEED_PHONE_LINK`,
  `POST /v1/phone/networks/{network}/status`. `PhoneStatus{state, line, since_ms}`: `state` is an
  opaque snake case word (at most 32 bytes) the phone maps to a symbol and the gateway never reads,
  `line` is one masked line of at most 160 characters (the masking rule of item lines), `since_ms`
  is Unix milliseconds. An unset status, or one with an empty `state`, clears the value.
- **Hop 2.** `PhoneFrame` gains `StatusUpdate status = 13` (`PhoneStatus status`, the publisher's
  peer id): the last value, whole, sent on connect after `hello` and the agents table (when one is
  held) and again on every change. Fields 9 to 12 stay free for the terminals above.
- **Off by default.** The same setting as agents, `p2p.phone.agents` (needs `p2p.phone.enabled`):
  the line is the person's data too. Off, `PublishAgents` and `PublishStatus` answer
  `FAILED_PRECONDITION`.
- **Names the phone's words map to.** The phone's `TerminalOpen`, `TerminalChunk` and
  `TerminalClose` are this RFC's `TerminalOpen` (phone to gateway, `PhoneFrame` 9), `TerminalFrame`
  (gateway to phone, 12; `data`, `seq`, `snapshot`) and `TerminalClose` (phone to gateway, 10); the
  end of a stream is `TerminalFrame.end`. The Term-to-gateway call is `PushTerminalFrame`, a unary
  call per batch, not a streaming `StreamTerminal`. The RFC's names are kept.

### Shared terminals, read-only

Term owns the share state: its existing per-tab share switch, shown on the tab; there is no second
switch. Shares are off by default, per tab, and end by themselves after one hour unless the person
renews them on the Mac (open question 1). The gateway only forwards, and forwards nothing for a
terminal Term has not shared.

```proto
// Hop 1: which tabs are shared now (the whole list; an empty list ends every share).
rpc PublishShares(PublishSharesRequest) returns (PublishSharesResponse) {
  option (ahto.options.v1.needs) = NEED_PHONE_LINK;
  option (google.api.http) = {post: "/v1/phone/networks/{network}/shares" body: "*"};
}
message PublishSharesRequest {
  string network = 1;
  repeated PhoneTerminal terminals = 2;  // at most 32
}
// may_type (2026-12-28): whether the person may type into the tab from the phone, so the phone shows an
// input line or not. Passed on, never enforced here: the app decides on every request. Not said is not no.
// PublishShares refuses a field it does not know, so an app sends it only to a gateway whose capabilities
// name p2p.phone.may_type.
message PhoneTerminal { string terminal_id = 1; string title = 2; string agent_id = 3; int64 expires_ms = 4; optional bool may_type = 5; }

// Hop 1: one batch of a shared terminal's output (Term batches every 100 ms), for one request.
// A unary call, so it has a REST path like every other method; the answer carries the flow control.
rpc PushTerminalFrame(PushTerminalFrameRequest) returns (PushTerminalFrameResponse) {
  option (ahto.options.v1.needs) = NEED_PHONE_LINK;
  option (google.api.http) = {post: "/v1/phone/networks/{network}/terminals/{terminal_id}/frames" body: "*"};
}
message PushTerminalFrameRequest {
  string network = 1;
  TerminalFrame frame = 2;
  string terminal_id = 3;     // must equal frame.terminal_id
}
message PushTerminalFrameResponse {
  bool accepted = 1;          // false: the request is gone (ended, revoked, unshared); stop sending
  TerminalEnd ended = 2;      // why, when accepted is false
}
message TerminalFrame {
  string terminal_id = 1;
  string request_id = 2;      // from TerminalRequested; single use, see below
  uint64 seq = 3;             // 0 for the snapshot, then +1 per frame of this request
  bytes data = 4;             // at most 16 KiB
  bool snapshot = 5;          // the first frame: the rendered screen (below)
  uint32 cols = 6; uint32 rows = 7;
  TerminalEnd end = 8;        // set on the last frame only
}
enum TerminalEnd {
  TERMINAL_END_UNSPECIFIED = 0;  // not an end
  TERMINAL_END_UNSHARED = 1;
  TERMINAL_END_CLOSED = 2;
  TERMINAL_END_STOPPED = 3;
  TERMINAL_END_SLOW = 4;
  TERMINAL_END_REVOKED = 5;
  TERMINAL_END_EXPIRED = 6;        // the share ran out before the phone opened it
  TERMINAL_END_DISABLED = 7;       // p2p.phone.terminals is off
  TERMINAL_END_PHONE_LIMIT = 8;    // this phone has two views open
  TERMINAL_END_NETWORK_LIMIT = 9;  // the network has eight views open
  TERMINAL_END_ALREADY_OPEN = 10;  // this phone has this terminal open already
}
```

New reasons are only ever added at the end, never renumbered. A phone treats a `TerminalEnd` value
it does not know as `CLOSED` (the view is over; it may open again).

- `WatchLinkResponse` gains `TerminalRequested terminal_requested = 5` (`request_id`,
  `terminal_id`, the phone's peer id and name) and `TerminalReleased terminal_released = 6`
  (`request_id`, `TerminalEnd`).
- `PhoneFrame` gains, from the phone, `TerminalOpen terminal_open = 9` (`terminal_id`) and
  `TerminalClose terminal_close = 10` (`request_id`). From the gateway it gains `PhoneTerminals
  terminals = 11` (the shared list, sent on connect and on every `PublishShares`) and
  `TerminalFrame terminal_frame = 12`.
- **Flow.** The phone sends `TerminalOpen`. The gateway checks that the phone is on the paired
  list and that the id is in the current shared list; if not, it answers a `TerminalFrame` (with the
  `terminal_id` the phone sent; there is no `request_id` yet) whose `end` says why, sends Term
  nothing and stops: `DISABLED` (the setting is off), `STOPPED` (no app is publishing), `UNSHARED`
  (the id is not on the list), `EXPIRED` (its `expires_ms` passed), `ALREADY_OPEN` (this phone has
  this terminal open, a second view of it is refused until the first is closed), `PHONE_LIMIT` (two
  views for this phone) or `NETWORK_LIMIT` (eight on the network), checked in that order. Otherwise it makes a new `request_id` and sends
  Term `TerminalRequested`. Term may still refuse (it answers with `TerminalFrame{end = UNSHARED}`
  for that request), even when the id is on the list. When it accepts, Term sends the snapshot
  first and the live output after it, each with `PushTerminalFrame`. The gateway forwards each
  frame to that one phone only.
- **The first frame is the rendered screen.** `snapshot = true` carries Term's rendered visible
  screen: the text and attributes of the visible rows and the cursor position, at `cols` by `rows`.
  It is not a replay of raw history, and scrollback is never sent. Later frames carry the bytes as
  the tab received them from that moment on. What the snapshot holds is Term's contract: the
  gateway does not render, parse or rewrite anything, it forwards the `data` bytes of every frame
  (the snapshot included) exactly as Term pushed them, and only checks the size (16 KiB), the
  `seq` and the request.
- **Seen on the Mac.** While a request is open, Term shows on the tab who is watching (the phone's
  name from `TerminalRequested`), one line per request, so two phones show as two watchers. The
  person can end any of them there.
- **Ending at once.** When the person unshares on the Mac (or the share expires), Term sends
  `PublishShares` without the tab and ends each of its requests with `end = UNSHARED`. The gateway
  drops anything it still holds for that terminal, sends each phone the end frame and refuses later
  `TerminalOpen` calls for it.

### The terminal stream's controls (must-fix 2)

- **Checked on every frame.** For each frame it forwards, the gateway checks again that the phone
  is still on the paired list, still connected and not revoked, and that the terminal is still
  shared. When a later `PublishItems` leaves the phone off the list, or `PhonePeerChanged{REVOKED}`
  arrives for it, the gateway ends that phone's terminal requests with `end = REVOKED`, tells Term
  with `TerminalReleased` and answers Term's next `PushTerminalFrame` for them `accepted = false`.
  Nothing is sent to that phone after that point. Cutting the phone's peer stream is not enough on
  its own; the terminal requests end too.
- **`request_id` is single use and bound.** The gateway makes it (128 random bits) for one
  `TerminalOpen` and binds it to (publisher stream, `terminal_id`, phone peer id). A frame whose
  `request_id` is unknown, ended, or bound to another terminal or another phone is dropped and
  counted (a metric with no content), never forwarded. A second paired phone of the same person
  opening the same terminal gets its own `request_id`, and Term streams to each separately.
- **No automatic resume.** A redial (the 9 minute circuit cap of step 3, a network change, the app
  coming back from the background) ends the phone's requests. The phone then sends a fresh
  `TerminalOpen`, which goes through the share check and Term's consent again, gets a new
  `request_id` and starts from a new snapshot. An old `TerminalOpen` or frame replayed after an
  unshare and a re-share matches no live request and is dropped.
- **Order.** `seq` starts at 0 (the snapshot) and grows by one per frame of a request. A phone that
  sees a gap or a frame out of order drops the view and sends a fresh `TerminalOpen`; it never
  repairs a screen from partial output.
- **Reading is not signed.** Opening a shared terminal needs no Face ID; the phone's pin on the
  paired list is the gate. A stolen, unlocked phone therefore sees every currently shared tab until
  the person revokes it on the Mac or the share expires; that is why shares are off by default, per
  tab, expire after an hour, and show the watching phone's name on the Mac. The mobile app's own
  idle lock (Face ID or app PIN after idle) covers the phone side.
- **Typing stays out of the stream, and when it comes it is signed.** No input frame exists in this section. Decided 2026-12-16: typing now exists as a separate signed `PhoneRequest` (section "The phone may start work on the Mac"), behind two switches, off by default. That section keeps the rule below: it must require a Secure Enclave signature over (`terminal_id`,
  `request_id`, the hash of the input, a nonce, an expiry), verified by Term (the gateway only
  forwards and filters, as for answers), so it cannot be added in a weaker form. Until the 2026-12-16 section is built, the phone never starts a run that types into a Mac's shell
  (Term's rule today); after it, only through a signed request with both switches on.

### Who reads the bytes, and what the path shows

- Terminal content is in clear in exactly two places: Term to the gateway over loopback, and inside
  the gateway process while it forwards one frame. From the gateway to the phone it travels inside
  the encrypted peer stream; a relay sees ciphertext only. The gateway never writes a frame, or any
  part of one, to disk, a log, a metric or a span.
- A relay still sees sizes and timing. A steady stream of frames every 100 ms is recognisable as a
  terminal being watched, even though its content is not.

### Flow control and limits

- **One frame in flight per request.** The gateway holds at most one frame per request. When the
  phone has not taken the previous frame by the time the next arrives (a slow or stalled phone),
  the gateway ends that request with `end = SLOW`, tells Term with `TerminalReleased` and answers
  `accepted = false`. The phone can open again and starts from a fresh snapshot. Term never buffers
  for the phone either.
- **The gateway enforces the rate**, not only Term: per request at most 64 KiB/s on a direct
  connection and 16 KiB/s over a relay; frames over the rate are refused with `accepted = false`
  and `end = SLOW`.
- **Caps.** At most 2 open terminal requests per phone and 8 per network at a time; a ninth
  `TerminalOpen` is answered `UNSHARED` with no `TerminalRequested`.
- **Why 16 KiB/s relayed.** The relay's circuit allows 64 MiB per 10 minutes, shared with items.
  Two streams at 64 KiB/s would use it up in about 8 minutes; at 16 KiB/s two streams use 19 MiB
  in 10 minutes, leaving the rest for items.

### What ahto stores

| What | Where | How long | Memory at most |
| --- | --- | --- | --- |
| The agents table (the last snapshot) | gateway memory | until the next `PublishAgents` or the end of the publisher's `WatchLink`; gone on restart | 256 rows, about 50 KiB |
| The shared list | gateway memory | until the next `PublishShares` or the end of the publisher's `WatchLink`; gone on restart | 32 rows, a few KiB |
| Open terminal requests | gateway memory | until ended | 8 requests per network |
| Terminal output | nowhere: one frame per request in flight, never logged | the time to forward one frame | 8 × 16 KiB = 128 KiB per network |
| Audit | one row per `TerminalOpen`, per refusal and per end: time, phone peer id, `terminal_id`, `request_id`, reason; no name, title or content | the audit log's retention | — |

### Steps (each one PR, behind `p2p.phone.enabled`, plus its own setting off by default)

8. **Agents.** The proto, `PublishAgents`, the frame, the snapshot on connect, the publisher rules.
   Hot path: one snapshot per second at most, encoded once and sent to each paired phone. Tests:
   publish reaches a fake phone on the paired list; a second person's phone and an unpinned client
   on the same network get no agents row; a takeover by a second `WatchLink` sends an empty
   snapshot before the new publisher's; ending the stream sends an empty snapshot and a later
   `PublishAgents` without a stream is refused; 257 rows and `AGENT_STATE_UNSPECIFIED` refused; a
   phone connecting later gets the last snapshot; no agent name or project in any log line (a test
   greps the captured log). Benchmark: a 256-row snapshot to 16 phones. Term adopts it behind its
   off-by-default setting; the phone renders its Agents tab from it.
9a. **Shares and refusals, no bytes.** `PublishShares`, `TerminalOpen`, `TerminalRequested`,
   `TerminalReleased`, the request binding, every refusal path, expiry. Tests: an unshared id is
   refused with no `TerminalRequested`; a second person's phone gets no shared list and its
   `TerminalOpen` is `UNSHARED`; Term refusing a listed id reaches the phone as `UNSHARED`; a
   ninth request per network and a third per phone refused; a replayed `TerminalOpen` after an
   unshare and a re-share starts nothing; two phones of one person get two request ids and Term
   sees two watchers.
9b. **The stream.** `PushTerminalFrame`, forwarding, the per-frame checks, flow control. Tests: a
   frame with a mismatched or ended `request_id` is dropped; unsharing ends a running stream within
   one frame and the gateway drops what it held; revoking the phone or leaving it off
   `paired_peers` ends its requests with `REVOKED` and nothing more reaches it; ending Term's
   `WatchLink` ends every stream with `STOPPED`; the one-frame buffer holds (a stalled phone ends
   with `SLOW`, the gateway's memory stays flat); a gap in `seq` makes the phone reopen; output
   never in a log, metric or span. Benchmark: forwarding at 64 KiB/s to 16 phones. Soak: a slow
   phone, a redial every 9 minutes, a flood of `TerminalOpen`. Security read: share state, a stale
   request id, a revoked phone, a second person, a flood.
   **Built 2026-12-14 (9a and 9b in one PR, setting `p2p.phone.terminals`, off by default, needs
   `p2p.phone.enabled`).** `PublishShares`, `PushTerminalFrame`, `TerminalRequested`,
   `TerminalReleased`, `PhoneFrame` 9 to 12 as written above, in `src/p2p/phoneterminals.go`. Bounds:
   32 shared terminals, a title of 60 characters, 2 views per phone and 8 per network (a refusal
   is an `UNSHARED` end frame and nothing for the app), 16 KiB of data per frame, 64 KiB/s per view
   (16 KiB/s on a relayed phone, a one second bucket), at most 2 terminal frames queued for one
   phone's writer (one per view at the two-view cap) before the view ends with `SLOW`. The hub keeps
   no output: a frame is encoded once into the buffer the phone's queue holds (one allocation, no
   second copy) and the count falls when the phone's writer has written it. State is two maps (the
   list, at most 32; the requests, at most 8), emptied on close, unshare, phone drop (`CLOSED`, or
   `REVOKED` when the app leaves the phone off `paired_peers`) and the end of the publisher's
   `WatchLink` (`STOPPED`). `expires_ms` is honoured by the gateway (a share past it counts as
   unshared); 0 means the app ends the share. The phone's only terminal messages are open and
   close: the stream resets any other tag, so no input can be sent. Still open: the per-frame
   check that a request's phone is on the list is made by ending the phone's requests as soon as
   it leaves (not per frame); a frame for an ended request is answered `accepted = false` with
   `CLOSED` whatever the real reason was (the app was told the reason by `TerminalReleased`); the
   audit rows and the counter metric for dropped frames are a count in the hub (`TerminalDropped`)
   and no audit row yet; the soak with a redial every 9 minutes and a flood of `TerminalOpen`
   over a real relay, the pprof soak and the security read of the stream are not done; Term and
   the phone adopt the calls.
10. **Now from the gateway.** A separate section, later: the gateway's own machine and model
    figures, not relayed through Term.

### Phone side (ahto-mobile, already shaped for this)

The Agents tab lists `PhoneAgent` rows with their harness and model as plain text. An agent in
`asking` or `held` links to its Deck item, and an agent with a `terminal_id` opens its terminal.
The Terminals tab lists the shared terminals and renders `TerminalFrame` data read-only, starting
from the rendered screen; on a gap, a redial or a return from the background it opens again. An
empty snapshot empties the tab again, with the line that Term is not connected or not sharing. The
phone keeps nothing after the app closes. Until these frames exist, the tabs say plainly that they
wait for Term.

### Open questions, each with a recommendation

1. **Share expiry.** Recommended: one hour, renewable on the Mac; Term shows the time left on the
   tab.
2. **Agents default.** Recommended: off, behind "Show agents on my phone" in Term; turning on Phone
   Link alone does not show agents.
3. **Relayed rate.** Recommended: 16 KiB/s per request over a relay, 64 KiB/s direct.
4. **Several publishers per network** (two Macs of one person publishing at once). Recommended: not
   in v1. If wanted, it becomes the first sub-change of step 8: the hub and `WatchLink` keyed by
   (caller, `install_id`), each publisher with its own tables, and a test that one never
   overwrites the other.

## The phone may start work on the Mac (decided 2026-12-16, issue #1711; the gateway side is built, the app and the phone are not)

**What changed.** Until now the phone answered what waited for it and could open and close a
view of a shared terminal; it never started anything and never sent input. On 2026-12-16 the
owner decided the paired phone may start work on the Mac, with four buttons: **Start a
workflow**, **New agent tab**, **Ask to type** (text into a shared terminal) and **Tell the
agent to run it** (from the Inspector, for example a test the agent did not run). Each send needs
Face ID on the phone. Two switches, both off by default, must be on for any of it to reach a
terminal. The sentences "never send input" (docs/p2p.md, `phone.terminals`), "no typing into an
agent" (the threats table) and "no input frame exists in this section" (shared terminals) are
replaced by this section: the terminal stream itself stays output only; a typed line travels as a
separate, signed request, never as a frame of that stream.

### The two switches

| Switch | Where | Default | Effect when off |
| --- | --- | --- | --- |
| `p2p.phone.requests` | the gateway (needs `p2p.phone.enabled`; startup refuses it otherwise, like `phone.agents`) | off | a `PhoneRequest` is answered `refused: gateway_off` and never forwarded; `PhoneOffers` is empty |
| the terminal app's own "phone may start work" switch (with a per-kind choice: workflow, new agent, text to an agent, text typed into a terminal; typing into a terminal is remote command running, so it has its own switch and can stay off while text to agents is on) | the terminal app | off | the app answers `refused: switched_off`; its `PhoneOffers` lists no kind as on |

The Mac's switch is the one that counts: the gateway's is a second lock, and it cannot turn a
Mac's off switch on. Turning either off ends the offers at once (an empty `PhoneOffers`); a request
already in the app's queue is refused `switched_off`. No default changes the behaviour of a
phone that is paired today.

### Messages (`proto/ahto/p2p/v1/phonelink.proto`)

Numbers checked 2026-12-16 on origin/main (head 06d29de5) and the open PRs: `PhoneFrame.body`
uses 1 to 14 on main; #1707 (App Attest) takes 15 and 16; #1708 adds `PhoneItem.agent_id = 16`
(a different message, no clash). So: `PhoneRequest request = 17`, `PhoneRequestResult
request_result = 18`, `PhoneOffers offers = 19`. Whichever of #1707 and this change is built
second re-checks the numbers before it takes them; a number is never reused.

```proto
// The phone asks the Mac to start something. Phone to gateway.
message PhoneRequest {
  string id = 1;              // equal to the signed nonce (16 random bytes, base64url, 22 characters); echoed in the result
  PhoneRequestKind kind = 2;  // START_WORKFLOW, NEW_AGENT or SEND_TEXT
  string target = 3;          // SEND_TEXT: a terminal id or a PhoneAgent.id; empty otherwise
  string name = 4;            // an id from PhoneOffers: a workflow, or an agent tool for NEW_AGENT
  string project = 5;         // an id from PhoneOffers; empty for SEND_TEXT
  string text = 6;            // SEND_TEXT: one line, at most 1 KiB (1024 bytes); empty otherwise
  bool submit = 7;            // SEND_TEXT to a terminal only: press Enter after the text
  bytes signed = 8;           // the canonical JSON the phone signed, exactly as signed
  bytes signature = 9;        // 64 bytes r || s, low s
  PhoneSigner signer = 10;    // as PhoneAnswer
  string target_kind = 11;    // SEND_TEXT only: "agent" or "terminal"; a copy of the signed target_kind
}
// The outcome, gateway to phone (the app's answer is carried back like an answer's result).
message PhoneRequestResult {
  string id = 1;
  PhoneRequestStatus status = 2;  // QUEUED, DONE, REFUSED or EXPIRED
  string reason = 3;              // a code from the table below; empty for DONE
}
// What the Mac allows, gateway to phone: on connect and on every change (last value, like
// StatusUpdate). Empty lists and no kind on while a switch is off.
message PhoneOffers {
  repeated PhoneOffer workflows = 1;   // id and a short label
  repeated PhoneOffer tools = 2;       // agent tools for NEW_AGENT
  repeated PhoneOffer projects = 3;
  bool start_workflow = 4;             // which kinds the terminal app has switched on
  bool new_agent = 5;
  bool send_text_agent = 6;            // SEND_TEXT to an agent (a line delivered at its idle wait)
  bool send_text_terminal = 7;         // SEND_TEXT typed into a terminal: remote command running, its own switch
}
```

`kind`, `target`, `target_kind`, `name`, `project` and `submit` are copies of what `signed` holds.
`id` is the signed `nonce`, said once and checked: the app refuses (`bad_request`) a request whose
`id` differs from the signed `nonce`, so the gateway's result table (keyed by peer and `id`) and the
app's nonce table name the same thing and there is no second id to keep apart. The gateway
and the app compare them with the signed bytes (the app must; the gateway need not). The phone
shows and offers only what `PhoneOffers` lists; `name` and `project` are ids from it, never a
path, a command line or free text. `text` is the one free string and is data: it is typed or
delivered as the owner's words, never run. `PhoneAgent.id` is the existing agent id of
`AgentsUpdate`.

### What is signed, byte for byte

Same style as the answer: UTF-8 JSON, keys sorted bytewise, no space or newline outside strings,
the parser rules of "Canonical form, exactly" above (no duplicate or unknown key, plain base-10
integers, ASCII only, no escape, no control character). There is no `text` string in the signed
bytes: only its hash, so the signed bytes are pure ASCII and the app reads none of the free text
until the signature has passed.

`{aud, device_id, expires_at, kind, name?, net, node, nonce, project?, submit?, target?, target_kind?, text_sha256, v}`

| Field | Meaning |
| --- | --- |
| `v` | 1 |
| `kind` | `start_workflow`, `new_agent` or `send_text`. It is inside the signed bytes, so a request can never be read as an answer, and an answer has no `kind` key, so it can never be read as a request; the two domains differ as well |
| `target` | `send_text` only: the terminal id or agent id; the key is absent for the other kinds |
| `target_kind` | `send_text` only, present exactly when `target` is: `agent` or `terminal`. An agent id and a terminal id share the one `target` field and could collide or be confused, so the phone says which it means and signs it; the app looks the target up in that table only (an `agent` target is never resolved as a terminal, nor the reverse), and a missing or other value is `bad_request`. `submit` is also bound to it (next row) |
| `name`, `project` | the offered ids, present only for the kinds that use them (`start_workflow` and `new_agent`: both) |
| `submit` | `true` only for `send_text` with `target_kind` `terminal` that should press Enter; absent means false. `submit` true with `target_kind` `agent` is refused `bad_request` (an agent line is delivered at its idle wait; there is no Enter to press) |
| `text_sha256` | lower-case hex SHA-256 of the UTF-8 bytes of `text`; always present (the SHA-256 of the empty string for kinds with no text) |
| `device_id` | the answer key's id: the first 32 hex characters of SHA-256 of the 65 byte X9.63 key (`AnswerKeyID`), the id the app pinned at Admit; the app computes it from the key it holds and compares |
| `aud`, `net`, `node` | as in the answer: the app's install id, the network id and the Mac gateway's peer id from the hello, so a request cannot be moved to another Mac or network |
| `nonce` | 16 random bytes, base64url, no padding (22 characters), single use; also the request `id` (the same string) |
| `expires_at` | Unix milliseconds, below 2^53; at most 60000 ms after the moment of sending |

The signature is `r || s` (64 bytes, low `s`) over `DomainDigest("ahto-phone-request-v1",
message)`: SHA-256 over the domain bytes followed at once by the message bytes, no separator, the
same helpers as the answer. `ahto-phone-request-v1` is not a prefix of `ahto-phone-answer-v1`,
of `ahto-phone-pair-v1` or of any other domain, and none is a prefix of it (the step-1 test over
the domain list gets this one). Go needs `PhoneRequestDomain` and `VerifyPhoneRequest`, a copy of
`VerifyPhoneAnswer` with the domain changed (one helper over the domain, not two copies of the
body; report the duplicate found when the code is written). The terminal app calls it; the gateway
does not.

Two added keys beyond the minimum the phone and terminal-app sides agreed on, for the red-team read to
confirm: `aud`/`net`/`node` (same reason as in the answer) and signing `name`, `project` and
`submit`. Without them a gateway could change which workflow runs, in which project, or whether
Enter is pressed, under a valid signature.

**Fixtures (mobile copies these byte for byte; Term and Go test against them).** Fixture 1
carries `"target_kind":"terminal"` (between `target` and `text_sha256`); fixture 2
(`start_workflow`) has no `target`, so it has no `target_kind`. Test key, never
a real key: the private scalar is `0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20`;
its public key (X9.63) is
`04515c3d6eb9e396b904d3feca7f54fdcd0cc1e997bf375dca515ad0a6c3b4035f4536be3a50f318fbf9a5475902a221502bef0d57e08c53b2cc0a56f17d9f9354`;
`device_id` is `4269889431e3131966fcaf6a45714194`. ECDSA signatures are randomized and differ
on every run: a fixture checks by verifying, not by byte comparison. The digest below is fixed and
the signature shown is one valid sample (a verifier must accept it; a signer need not reproduce it).

| | 1: `send_text` | 2: `start_workflow` |
| --- | --- | --- |
| `text` | `go test ./src/p2p -run TestPhone` | (none) |
| `text_sha256` | `6774e97fa8c2c3eee932c3344d291b9e48a2c131cf911619aa3bf658f0961751` | `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855` |
| signed bytes (the whole line, 372 and 361 bytes) | see below | see below |
| digest, SHA-256 of `ahto-phone-request-v1` then the bytes | `a56ded60dc8fd6bf79c80538bec60c445199eb80bc5b80b5a05789b9276d2640` | `e405da3303fca79d0c1ef2612c66e73aaa10624b1b7c3986c64bd71b89fa2959` |
| sample signature, `r \|\| s` | `32ee1546d4127d3aa0e4d72f63fafeb07eebe6b92c999186b8a515ce3fc74887703b112885711813b0172f4537047404758e96c2e8699f0598d156f54d7f81b1` | `314534c57d9f5dd06309ad0ca5fd111a4e877d0bb686a76b0050a14e236659f03adfff32a36e5e50dac7c886c39039103ea5c6b5222698f197d1a256527510a0` |

Signed bytes of fixture 1 (`send_text`, to terminal `t-7f3a91c2`, with Enter):

```
{"aud":"4f8c1a7e9b2d4c63a5e0b1d2c3f40516","device_id":"4269889431e3131966fcaf6a45714194","expires_at":1797422460000,"kind":"send_text","net":"net-example","node":"12D3KooWExampleGatewayPeer","nonce":"AAECAwQFBgcICQoLDA0ODw","submit":true,"target":"t-7f3a91c2","target_kind":"terminal","text_sha256":"6774e97fa8c2c3eee932c3344d291b9e48a2c131cf911619aa3bf658f0961751","v":1}
```

Signed bytes of fixture 2 (`start_workflow` `wf-release-check` in project `p-ahto`):

```
{"aud":"4f8c1a7e9b2d4c63a5e0b1d2c3f40516","device_id":"4269889431e3131966fcaf6a45714194","expires_at":1797422460000,"kind":"start_workflow","name":"wf-release-check","net":"net-example","node":"12D3KooWExampleGatewayPeer","nonce":"EBESExQVFhcYGRobHB0eHw","project":"p-ahto","text_sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","v":1}
```

(Made 2026-12-16 with a throwaway Go test over the repo's `DomainDigest`, `SignDomain` and
`VerifyDomain`; each signature was verified against the public key over the digest, fixture 2's
unchanged and fixture 1's new. The step that builds `VerifyPhoneRequest` adds these as
its golden test.)

### Who checks what

The path is the answer's path (`PhoneHub.answer` in `src/p2p/phonelink.go`, which relays the frame
to the app on `WatchLink` and sends the app's verdict back through `ResolveAnswer`): the gateway
relays and the app decides, because only the app holds the pinned key.

| Check | Gateway | Terminal app |
| --- | --- | --- |
| `p2p.phone.requests` on | yes: else `gateway_off` | n/a |
| the sender is a paired phone (the peer is on the app's `paired_peers` list, stream authenticated) | yes | yes (the key is pinned to that peer id) |
| frame size (`text` at most 1 KiB, the whole request at most 4 KiB), one line | size only: `too_large` | line and rules below |
| `expires_at` not more than 2 minutes past and at most 60 s plus 2 minutes ahead of the gateway's clock (the same 2 minutes of skew the app accepts) | yes: `expired` or `bad_request` | yes, against the Mac's clock (2 minutes of skew, as for answers) |
| a coarse flood limit per peer, over all its streams (the answer bucket: 10 per second, burst 20), and at most 8 requests open at the app per phone (`busy`) | yes: `rate_limited`, `busy` | n/a |
| a repeat of a request id | yes, on the unsigned `id` only: the stored result is returned and the app is not told twice. The gateway cannot tell a replay from a retry, and an `id` is only as good as the phone's word | yes: the replay defence rests here (`id` equal to the signed `nonce`, `expires_at` against the Mac's own clock, and a nonce store kept at least the lookahead plus skew) |
| signature, low `s`, domain, `aud`/`net`/`node`, `device_id`, copies equal the signed bytes, `text_sha256` equals the hash of `text` | no | yes: `bad_signature`, `unknown_device` |
| nonce single use (kept in the pin file, see "Nonce retention" below); once the signature has verified, the nonce is recorded as used here, before every check below | no | yes: `replay` |
| the kind is switched on, the id is in the offers | no | yes: `switched_off`, `not_offered` |
| the target exists in the table `target_kind` names, is shared, and belongs to a tab with "the phone may type here" on (terminal target); `submit` with an agent target | no | yes: `no_such_target`, `switched_off`, `bad_request` |
| for an agent target: the agent runs in a mode that still asks the person before acting | no | yes: `agent_mode` |
| for a terminal target: the idle rules below (an empty input line known from prompt marks) | no | yes: `not_idle` |
| rate and caps (see "Caps") | no | yes: `rate_limited` |
| the Mac is locked or asleep | no | yes: `mac_locked` |
| the text rules | no | yes: `bad_text` |

**Order of the checks (Term).** The signature check comes first. As soon as the signature
verifies, Term records the nonce as used, before any other check (`mac_locked`, `not_idle`,
`switched_off`, `rate_limited`, `not_offered`, `agent_mode`, `no_such_target`, `bad_text` and the
rest). A request refused for any reason after the signature passed therefore can never be
accepted later with the same nonce; the phone signs a new request with a new nonce to try again.
A request whose signature fails records nothing.

**At delivery the Mac checks again (revocation and switches).** A request can be `QUEUED` for up
to 5 minutes (a line to a busy agent), but only a switch-off used to cancel it, so a revoked phone
or a changed Mac state could still get its line typed. The checks above run once at acceptance
and run again, all of them, at the moment the line would be delivered (the agent's idle wait):
the device pin (a Revoke since acceptance removes it: `unknown_device`), the gateway's and the
Mac's switch and that kind's switch (`switched_off`), the offers (`not_offered`), the target
(still there, still shared, still the same `target_kind` table: `no_such_target`), the agent's
permission mode (still one that asks the person before acting: `agent_mode`) and `mac_locked`
(`mac_locked`). On a failure the app drops the queued line and sends `REFUSED` with the matching
reason as the second result; nothing is typed. Revoke and a switch-off also drop every queued line
of that device or kind at once, without waiting for the idle wait.

**Late second results (the gateway keeps the record).** The gateway keeps a result only to
`expires_at` plus 60 s, but the second result (`DONE` or `REFUSED`) can come up to 5 minutes after
the `QUEUED`. So the gateway keeps the request record (peer, `id`, last result) from the first
result until the second result arrives or the queue limit drops it, whichever is first (the
"queued per device" cap below), and only then starts the 60 s. A second result for an `id` with
a live record is relayed to the phone; one for an `id` with no record is dropped and counted (the
gateway never invents a result). A repeat of a request whose record is live gets the stored last
result and the app is not told twice. The app holds the nonce until the second result is sent
(and the retention below after it), so a request that is `QUEUED` cannot be replayed while it
waits.

**Nonce retention.** The nonce is kept at least `expires_at` plus the 2 minutes of clock skew plus
a margin of 1 minute (retention is at least the maximum expiry, 60 s, plus skew plus margin, never
exactly the skew); for a queued request it is kept until the second result plus the same margin.
It is held in the pin file, so a restart does not forget it. It is recorded as used as soon as
the signature verifies, before any other check, so a refused request keeps its nonce used for the
whole retention (see "Order of the checks").

**Caps.** Per device, in the app: at most 10 requests per minute in total, at most 4 per minute
of each kind (workflow, new agent, text to an agent, text into a terminal), and at most 8 `QUEUED`
lines per device at once (and the existing one queued line per agent). `rate_limited` covers
`QUEUED` too: a request over a cap is refused `rate_limited` at acceptance and is never queued;
a queued line counts against the per-minute caps when it is accepted, not again when it is
delivered. The gateway's flood limit counts frames, the app's caps count requests.

**Audit and notice (Mac).** Every request and every result is one audit row on the Mac: one row
when a request is accepted or refused at acceptance, and one for each result sent (so a queued
line has up to three). A row holds the request id, the device (`device_id`), the kind, the code
(the status), and the reason, and never the text. For a request that types into a terminal the
row also keeps `text_sha256` (the hash the phone signed, so the row can be matched to the
request), still never the text. The app also
shows a visible notice on the Mac of what arrived: which phone (its pinned name), which kind and
which target (the terminal or agent by its title), and, for a line typed into a terminal, a
plain statement that a phone typed into this terminal, because typing into a terminal is code
execution. The notice is shown when the thing is done (or refused), not only in a log.

Why the gateway forwards without verifying: the same reason as for answers (question 3). The key
is pinned only on the Mac, so a gateway verifying would add nothing a compromised gateway could
not fake, and it would have to hold keys it must never hold. Its job is to keep junk off the app:
size, expiry, who sent it, and its own switch. It does not touch the admit or admin paths: the
request is one more frame on the existing phone stream, from a peer already on the paired list,
and no call a request makes opens, admits, revokes or changes a member. Gateway state for a request
is the same bounded result table as for answers (the (peer, `id`) result kept to `expires_at` plus
60 s, longer for a `QUEUED` request: see "Late second results"), so a repeat gets the stored result and the app is not told twice; `PhoneRequest` frames count
toward the 64-frame app-bound queue, and a full queue answers `busy`.

**Text rules (Term).** `text` is valid UTF-8, one line, at most 1024 bytes; a line break is
refused as `bad_text`; a control character, a bidirectional control or a Unicode format character is refused
`bad_text`, never stripped (stripping would change what was signed and hashed: the Mac would type
something the phone did not sign, and a hash check after stripping could not tell); the
hash is checked on the text as received, then the rules, then nothing is changed. Secrets are
masked as in an answer's text (masking is shown to the person in the notice; a masked line is
`bad_text` rather than typed with a hole); an empty text is `bad_text`. For an agent target the text is
delivered as the owner's words in the wrapper that marks it so, never as an instruction to run a
tool. For a terminal it is typed as characters (bracketed paste when the terminal has turned it on, so
the shell does not run it as keystrokes with an Enter inside). When the terminal has no bracketed
paste, the app types nothing and refuses `bad_text` (a line with no paste guard could be read as
keystrokes by a program that is not a shell); it never falls back to raw typing. Enter is pressed
only when `submit` is true, `target_kind` is `terminal`, the app's own switch for typing
allows submit and the terminal is idle (below).

**Per-tab setting, "the phone may type here".** A setting on each tab, separate from the view
share (a tab can be shared for viewing with it off), off by default. Typing into a terminal is
offered and accepted only for a tab with it on and with the global terminal-typing switch on;
otherwise the target is not offered, and a request for it is refused `switched_off`. The setting
is read at acceptance and again at delivery.

**Agent permission modes.** Text to an agent (`send_text_agent`) is accepted only when the
target agent runs in a mode that still asks the person before acting; the modes that act without
asking (an auto mode, a bypass-permissions mode) are not accepted. Term checks the mode at
acceptance and again at delivery, and refuses otherwise with `agent_mode`. `PhoneOffers` lists
only agents in a prompting mode, and an agent whose mode changes to a non-prompting one drops
out of the offers at once. A `NEW_AGENT` tab started from the phone always starts in a
prompting mode, whatever the tool's default.

**Idle.** An agent is idle when it is at its own wait for input (the prompt for the next
message, the state `AgentsUpdate` reports as waiting for the owner) and has no tool call or
permission prompt open. A terminal is idle only when its input line is empty, known from the
shell-integration prompt marks (OSC 133) or from Term's own shell integration (the foreground
process being the shell is not enough). With no prompt marks, `submit` is refused `not_idle`,
and plain typing without `submit` is allowed only into an empty line known from the marks.
`not_idle` is the refusal when that does not hold: for an agent after 5 minutes of waiting, for
a terminal at once.

### Refusals

| `reason` | From | Meaning |
| --- | --- | --- |
| `gateway_off` | gateway | `p2p.phone.requests` is off |
| `not_paired` | gateway | the sender is not on the paired list |
| `too_large` | gateway | the frame or `text` is over the limit |
| `bad_request` | gateway or app | malformed, an unknown kind, an `expires_at` more than 60 s (plus the 2 minutes of skew, at the gateway) ahead, copies (or `id` and `nonce`) that disagree with `signed`, a missing or unknown `target_kind`, or `submit` true on an agent target |
| `expired` | gateway or app (status `EXPIRED`) | `expires_at` is past |
| `rate_limited` | gateway (flood) or app (the per-device, per-kind and queued caps; also covers `QUEUED`) | too many |
| `not_idle` | app | `send_text` to an agent that stayed busy for 5 minutes after `QUEUED` (the line is dropped), or to a terminal whose input line is not known to be empty (no prompt marks, or text already on the line; terminals never queue) |
| `agent_mode` | app | `send_text` to an agent whose permission mode does not ask the person before acting (an auto or bypass mode), at acceptance or at delivery |
| `replaced` | app | a newer line to the same agent replaced this queued one (one queued line per agent) |
| `busy` | gateway | the app-bound queue is full |
| `bad_signature`, `unknown_device` | app | the signature fails, or the key is not pinned or was revoked |
| `replay` | app | the nonce was used |
| `switched_off` | app | the Mac's switch, or that kind's switch, is off (for `send_text`, the agent or the terminal switch, by the target, and for a terminal also the tab's "the phone may type here" setting) |
| `not_offered` | app | the workflow, tool or project id is not in the current offers |
| `no_such_target` | app | the terminal or agent is gone or is not shared |
| `mac_locked` | app | the Mac is locked or asleep: nothing is typed into a locked Mac |
| `bad_text` | app | the text rules above (a control character, a line break, an empty text, or a terminal with no bracketed paste) |
| `no_app` | gateway | no terminal app is watching the link |

The status is `DONE` only when the app has done the thing (the workflow started, the tab opened,
the text typed). A line to a busy agent is not refused: the app answers `QUEUED` at once, after the signature,
expiry and replay checks, and a second result for the same `id` follows: `DONE` at the agent's
next idle wait, or `REFUSED` with `not_idle` (busy for 5 minutes) or `replaced`. So a request gets
one result, or two (`QUEUED`, then `DONE` or `REFUSED`). The 60 s `expires_at` bounds acceptance,
not delivery; the delivery checks are run again (see "At delivery") and a second result can
arrive up to 5 minutes later (see "Late second results"). The gateway's bounded result table keeps the last result per (peer, `id`). The phone treats the gateway's word as information only: the Mac's own state is
the truth, as for answers.

### Threats

| Attack | What stops it | What is left |
| --- | --- | --- |
| A stolen phone, unlocked, with Face ID forced or the passcode known | each send needs the Secure Enclave key; biometry per use is a flag the phone sets on that key and the Mac cannot verify it (a modified phone app could drop it), so it is a phone-side control, not a Mac guarantee; with App Attest (#1707) each request can also carry a fresh assertion that the key lives in the genuine app on a real device, which a copied key or a modified app cannot make; Term's switch is off by default and per kind; only offered ids start; 10 per minute per device; the Mac's Revoke removes the pin at once and is checked again at delivery, so a queued line of a revoked phone is refused; offers are an allowlist enforced at execution too, not only when they were offered (an id taken out of the offers after the phone saw them is refused `not_offered`); every request and result is audited and noticed on the Mac; nothing runs on a locked Mac | an attacker with the owner's face can start any offered workflow and type up to 1 KiB per request into a shared terminal until revoked: the cost of the feature. The offers list is the control: do not offer a workflow you would not want a thief to start |
| Replay of a captured request | the nonce is single use per key and kept past `expires_at`; `expires_at` is at most 60 s ahead; `aud`, `net`, `node` and `device_id` are signed | nothing inside the nonce window |
| A compromised gateway injecting requests | it holds no key; a request it makes fails the signature at the app; a request it replays fails the nonce; it cannot change `name`, `project`, `target`, `submit` or the text (signed or hashed) | it can drop, delay or refuse; it can flood the app's queue (the 64-frame bound and the per-peer limit contain it) |
| A compromised or hostile relay or member | same as above; a non-paired member is refused before the app sees it | a decode per frame, bounded by the rate |
| Text injection into a terminal (a pasted escape sequence, a newline that runs a second command, a bidirectional trick) | one line; line breaks, control, format and bidirectional characters refused `bad_text`; bracketed paste required (no paste guard: refused); a typed line is noticed on the Mac and audited; Enter only with `submit` and only when Term's setting allows it; secrets masked | the person can still type any one command into a terminal they chose, and with `submit` it runs. The terminal runs it as that terminal's user: this is the same power as typing on the Mac |
| Text injection into an agent (a prompt that steers it) | the text goes to the agent marked as the owner's words, never as a tool call; the agent's own permission prompts still apply (and are answered by signed answers as before) | the agent decides what to do with it |
| Starting a workflow with attacker-chosen arguments | the request carries ids only, from the offers list; the app maps an id to a fixed workflow and project; there is no path, no command line, no argument string | what the workflow itself does |
| A request moved to another Mac, network or phone | `aud`, `net`, `node` and `device_id` are signed and compared | nothing |
| An agent id taken for a terminal id (one `target` field), or Enter pressed for an agent line | `target_kind` is signed and picks the table; `submit` with an agent target is `bad_request` | nothing |
| Text to an agent that acts without asking, or into a line the person was typing | `agent_mode` at acceptance and at delivery; offers list only prompting agents; a new agent tab from the phone starts prompting; a terminal needs an empty input line known from prompt marks, and the tab's own "may type here" setting | nothing |
| A refused request tried again with the same nonce | the nonce is recorded used as soon as the signature verifies, before any other check | nothing |
| A queued line delivered after revoke or switch-off | the delivery checks run again; Revoke and switch-off drop queued lines at once | nothing |
| A request read as an answer, or an answer as a request | `kind` is in the signed bytes (an answer has none), and the domains differ | nothing |
| Many requests (cost, an unattended phone) | gateway flood limit; Term's caps (10 per minute per device, per kind, and queued per device); the bounded result table | a person at the phone can use the allowance |
| A clock that is wrong | the app compares against the Mac's clock with 2 minutes of skew, as for answers, and keeps the nonce longer than expiry plus skew by a margin; the gateway checks only "at most 60 s ahead" and "not past" | a request refused, never wrongly accepted |

A red-team read of this section is a step before any code (see the steps below).

### Steps, one PR each, all off by default

1. This RFC section, and the red-team read of it (no code).
2. Gateway: `PhoneRequest` (17), `PhoneRequestResult` (18), `PhoneOffers` (19), `PublishOffers` on
   the link, forwarding and the stored result, `p2p.phone.requests` (with its `.env.example` line
   and docs/p2p.md row), `PhoneRequestDomain` and `VerifyPhoneRequest` with the two fixtures as a
   golden test. Benches: the answer path's existing benches before and after (the request is a
   second kind of frame on the same path; it adds no allocation to an answer).
3. Terminal app: the switches, the offers, every check in the table above, the text rules, the
   typing and the start of the thing.
4. Phone: the four buttons, Face ID before each send, the fixtures byte for byte.

## Decision

Pending the owner's answers at the top. Nothing is built.

## Pictures in a detail (RFC 0060, 2026-12-16)

A section of kind `visual` inside `canonical` has a picture as its `body` (the closed JSON format of
RFC 0060: sequence, diagram, chart, table, page, text). `PublishDetail` runs `picture.CheckDetail`
on every canonical before it forwards it: a visual section that breaks the format refuses the whole
detail, the phone gets `refused: bad_picture` and the app gets `InvalidArgument` with the reason.
The picture is inside the hash like any section. A `page` picture's images still have to fit the
64 KiB detail; carrying them by hash in their own frames is issue 1723, not built.

## The sealed push (amended 2026-12-17, issue #1768; step 10 stays the generic push)

**Asked.** A generic push says only "a question is waiting". The owner chose that a push may also name
its network and item and open that item, with the text carried **encrypted** (not in the clear
alert, which Apple and any relay between could read). The phone team agreed the contract below.

**What it changes.** Nothing for a phone that sends no key: its push is byte for byte the step 10
push, collapse id `ahto-ask`. For a phone that sends one, the push also carries the newest item of
the publish that woke it, sealed to the phone, and the phone's notification extension (mutable
content) opens it and shows or routes to that item.

1. **The key.** `PhonePushToken` gains `bytes seal_key = 3`: an X25519 public key, exactly 32
   bytes. Any other length (none, 31, 33) is stored as no key; the token itself still counts and
   the push is generic. The key is kept next to the token in `<p2p.dir>/<network>.phone-push.json`
   (0600, same replace and drop rules as the token) and is never logged.
2. **The seal.** Go standard library `crypto/hpke` (Go 1.27), RFC 9180 base mode: DHKEM(X25519,
   HKDF-SHA256), HKDF-SHA256, ChaCha20-Poly1305. `info` is `ahto phone push v1`, `aad` empty. The
   output is base64 (standard alphabet) of `enc[32] || ciphertext`. No new dependency (ADR 0008).
   The plaintext is the JSON `{"v":1,"network":<network fingerprint>,"project":..,"title":..,"item":<id>,"kind":..}`.
   The network is the fingerprint of the log (the genesis hash, `Node.fingerprint`, the same value
   the join and status paths use), not the local network id; a hub with no node behind it (a test)
   seals an empty network (the network id is not the fingerprint, so a phone could not match it) and the phone opens the generic way.
3. **The payload.** With a key: `{"aps":{"alert":{"body":"Ahto: a question is waiting"},"sound":"default","interruption-level":"time-sensitive","mutable-content":1},"ahto":"<base64>"}`.
   The alert text stays the fixed `PushText`, so a phone that cannot open the seal still shows the
   generic alert. The whole JSON is at most 4096 bytes (APNs' limit): the **title** is cut, on a
   UTF-8 rune boundary, to the longest prefix that fits (a binary search on the encoded size, run
   only for a title that is too long, because JSON escapes make the size differ from the bytes). If
   the other fields alone do not fit, or the key is not a usable point, the push falls back to the
   generic one rather than sending nothing.
4. **The collapse id.** With a key: `"ahto-" +` the first 32 hex characters of SHA-256(`seal_key`
   `||` network fingerprint as UTF-8 `||` item id as UTF-8). Two pushes for one item on one phone
   replace each other at Apple; two different items do not collapse into one; the id is not
   linkable to a phone without its public key. Without a key: `ahto-ask`.
5. **Unchanged.** At most one push per phone per minute (the gate runs before the build). The push
   names the **newest new item of the publish that triggered it** (the last upsert not already in
   the table); a publish with no new item sends none.
   The item is named as it was at publish time: an item resolved between the publish and the send
   is still named, and the phone, finding it gone, opens the project. Collapse ids are per item, so
   pushes for different items stack on the phone instead of replacing each other; the one push per
   phone per minute cap still bounds how many can pile up. The queue, the 410 and `BadDeviceToken`
   drop, the topic handling and the no-logging rule are step 10's.

**What a reader of the wire learns.** Apple sees the generic alert, the payload size (a title cut to
fit makes long titles the same size), the collapse id (stable per phone, network and item, not
readable without the public key) and the time. The item text, project, id and network fingerprint
are inside the seal. The gateway holds only the public key, so a stolen token store lets no one read a push. Forward secrecy per push holds as HPKE uses a
fresh ephemeral key each time; a stolen phone key opens its old pushes, which the phone team
mitigates by keeping the key in the Secure Enclave or keychain.

**Build.** `src/p2p/phonepush.go` (`pushItem.build`, `pushToken.Seal`, `pushTokens.set` and `wake`
take the key and the item), `phonelink.go` (`publishLocked` returns the newest new item; `Follow`
gives each hub the node's fingerprint), `proto/ahto/p2p/v1/phonelink.proto` (`seal_key`). Tests:
`TestPhonePushSealedRoundTrip`, `TestPhonePushSealNegativeControl`, `TestPhonePushBadSealKeyIsGeneric`,
`TestPhonePushSealedSizeBound`, `TestPhonePushSealFallsBackToGeneric`, `TestPhonePushGoldenVector`;
the step 10 tests are unchanged and pass. The golden vector the phone team matches is
`src/p2p/testdata/phone-push-seal.v1.json`: a fixed recipient key, an `enc || ciphertext` that must
open to the plaintext, and the collapse id (the ciphertext of a real push is random, so the vector
pins the open side). Bench: `BenchmarkPhonePushBuild` (generic, sealed, sealed with a 20 KB title)
and `BenchmarkPhonePublishAway` (the publish path) against main, numbers in the PR.

**Not proven.** A real APNs delivery to a phone and the extension opening it; the phone side is the
phone team's.

## Status log

- 2026-12-12: proposed. Facts read on origin/main head 6c19ee91 (the relay step of RFC 0051 is
  merged), the terminal app's design document and core stand-in (read only), RFC 0050 step 5 and
  RFC 0049 on main.
- 2026-12-12: security read by a fresh reader: findings and fixes in the table above; owner questions 11 to 13 added.
- 2026-12-12: step 1 built (PR on `feat/phonelink-relay-allowance`): `streamCtx(ctx, proto)` over
  the one list `{members, phone}` (`limitedProtocols`, `src/p2p/relay.go`), `limitedPath(stream)` for
  the handler-side `Conn().Stat().Limited` check; the join protocol is not on the list. Tests:
  phone crosses a circuit and the handler sees `Limited`, an unlisted protocol gets
  `ErrLimitedConn`, the members test is unchanged, no signing domain is a prefix of another.
  Owner question 14 (new): may pairing (the join protocol) also cross a relay, so a phone on
  mobile data can pair? Not allowed by this step; today pairing needs a direct path.
- 2026-12-12: step 2 built (the hub and the loopback service), off by default (`p2p.phone.enabled`).
  `proto/ahto/p2p/v1/phonelink.proto`, `src/p2p/phonelink.go`. Differences from the text above, all
  forced by the code: (a) buf lint wants enum values prefixed by the enum name, so the enums are
  `PhoneAnswerStatus` (`PHONE_ANSWER_STATUS_ACCEPTED`/`REFUSED`), `PhoneState` and `PhoneSigner`
  (`PHONE_SIGNER_P256_RAW`); (b) `ResolveAnswerRequest` carries `from_peer` (the (peer, answer id)
  key of the result table needs it, and `AnswerReceived.from_peer` gives it); (c) the hub gives a
  detail request its own id so two phones cannot collide, and `ListPhones` and the connected and
  disconnected `PhonePeerChanged` events are in this step because the conn table is (revoke audit
  rows stay in step 5); (d) no detail cache yet (the app is asked each time; the 64 KiB bound holds);
  (e) one mutex covers the hub's maps instead of an owner goroutine: nothing under it waits, and the
  answer path is 2 allocations (213 ns/op measured); (f) answer verification is
  `VerifyPhoneAnswer` (low `s` plus `VerifyDomain`), called by the app and the tests, never by the
  hub. Per-peer rate limits, 2 streams per peer and `resume_seq` belong to the stream handler (step 3).
- 2026-12-12: step 3 built (the phone stream and the phone's dialing helper), off by default
  (`p2p.phone.enabled`). `src/p2p/phonestream.go` (the handler), `src/p2p/phoneclient.go` (the helper).
  Admission is the policy's live-member test (`Policy.liveMember`, the one the relay uses; every role
  the log gives, a client included) asked on every read and write through `peerconn.Wrap`, then the
  hub's paired list in `Attach`; a refusal is a reset before any item line. Frame cap 128 KiB read from
  the length alone (over it: reset, nothing read); from the phone 1 KiB for a hello, detail_get and
  ping, 72 KiB for an answer (the hub refuses over it); 10 answers per second (burst 20) and 4 detail
  requests per second per stream, over it the stream is reset; 2 streams per peer and 16 in all (in
  `Attach`); a hello within 10 s and some frame (the phone pings every 30 s) within 90 s, each write
  within 10 s. `resume_seq`: the hub keeps no deltas, so a phone whose seq is the hub's gets no table and
  a phone behind gets the whole table (the RFC's "or a snapshot"). The phone redials at 9 minutes with
  its last seq (`PhoneSession.Due`, `Redial`: make before break, the old stream closed by the caller).
  Differences: (a) the helper is `p2p.DialPhone` and `PhoneSession` inside `src/p2p`, not a separate
  package: it needs `Proto`, `ReadFrame` and `AppendFrame`, and a package that imports `p2p` cannot be
  imported by `p2p`'s own tests; the app binds it with a thin gomobile wrapper that owns the libp2p
  host; (b) the per-stream limiter was a second GCRA beside `connRate` (that one is atomic slots by IP); folded 2026-12-12 into `cellLimit` (a one-slot table, study 0079);
  (c) `PhoneLink` follows `Server.Swap`: hubs are kept per network across a restart, created for a new
  network and dropped for a gone one, and each node's handler is set at every Swap, which closes the
  gap step 2 left (a network added by a hot Reload had no hub until a restart); (d) a table over 128
  KiB (about 256 rows of 500 bytes) does not fit one frame: the stream is reset and the phone redials;
  splitting the snapshot is a follow-up. The relayed case waits for step 1: the handler marks a path
  `Limited` as relayed and applies the same bounds, the helper opens with the limited-connection
  allowance, but whether a host serves a stream on a circuit without the allowance on the listening
  side, and the relay RTT bench, are step 1's. Same Wi-Fi needs nothing from step 1.
- 2026-12-12: step 2 hardened after a second security read of PR 1560 (code read at head cf798f7d):
  (1) the answer scan reads the whole answer and refuses a repeated item or answer id as
  `bad_frame` (protobuf keeps the last value, the scan kept the first); (2) `WatchLink` is marked
  `read_only: false`, so with sign-in off it is a write and needs the write token (it takes the link
  from the real app and hands the caller the phones' answers); (3) when the watcher ends or is taken
  over, every answer and detail request still in flight is refused to its phone at once (nothing is
  stored, a retry reaches the next app); lows: the result ring is a fixed circle (no copy) that never
  evicts a newer result of the same key, the echoed answer id is capped, a snapshot never lowers the
  hub's seq and a seq over 2^62 is refused. Unchanged and stated: items have no TTL (item text lives
  in memory until the app resolves or replaces it, or the process ends); the hub dedupes on the
  phone-chosen answer id, and the app's single-use nonce, not the hub, is what stops a replay.
- 2026-12-12: the lows of the step 3 security read (issue 1565, study 0079): a stream a paired phone
  opens before its hello is counted per peer (2) and in all (16) by `PhoneHub.Open`; a member that is
  not a paired phone gets no place (reset at once), and a paired phone at its cap ends its oldest
  silent stream and takes the place (a redial is never held off by a half-open stream); the hub's gateway id is
  refreshed at `Follow` when a node was rebuilt with another key; the per-frame admission is cached per
  stream (the same policy and under 1 s; the admit and read check went from 8 allocations and about 800 ns to 0 allocations, about 130 to 290 ns; the whole read with its per-frame body slice is about 165 ns and 1 allocation); the
  per-stream limiter is a one-slot `cellLimit`. Tests added for the open race on both caps, a peer
  that never reads, a relayed stream and the gateway id. No TLA+ spec models the phone stream.
- 2026-12-14: step 8 built and the status value added (study 0109; PR on
  `feat/phonelink-agents-status`), off by default (`p2p.phone.enabled` plus `p2p.phone.agents`).
  `PublishAgents`, `PublishStatus`, `AgentsUpdate` (`PhoneFrame` 8), `StatusUpdate` (13),
  `src/p2p/phoneagents.go`. Differences from the text above: (a) the status value is new (section
  above); (b) the receivers are the hub's connected phones, which are exactly the paired ones
  (`Attach` refuses a peer that is not on the list and `Publish` drops one removed from it), so
  there is no second filter; (c) "the same caller" of the stream is the hub's one watcher: the hub
  has one `WatchLink` per network, whoever opened it; (d) the gateway does not rate limit
  `PublishAgents` (Term coalesces to one a second; an identical table is not sent twice); (e) a
  snapshot over one 128 KiB frame is `RESOURCE_EXHAUSTED` and leaves the held table as it was;
  (f) the takeover clears the table and status of the first publisher (the item table keeps its
  old rule). Terminals (step 9) are not built.
- 2026-12-14: the owner decided the phone link carries permission prompts' request hash, approvals
  bound to their fingerprint and answers in the owner's own words. Added the codes
  `deny_with_reason` and `reply`, the signed `text` key (500 runes, one paragraph, refused when
  malformed or on any other code, secrets masked on the Mac), the exact `request_hash` bytes and the
  two-minute rule (all above), a threats row, `PhoneMaxText` and `PhoneAnswerText` in
  `src/p2p/phonelink.go`. Read on origin/main head 324eadb6: the gateway never parsed the signed JSON (it relays
  it and the terminal app verifies), so Term must call the text check; no Go signer or verifier
  changed.
- 2026-12-15: App Attest built (PR `feat/phone-attest`, stacked on `feat/phone-push`; see "App Attest"
  above). The tests use a fake Apple CA chain made in the test; Apple's real chain and a real device are
  not proven. The root CA constant must be filled in from Apple's file before a release.
- 2026-12-15: a phone stand-in for live checks (PRD 0013, ADR 0008). Found: only a libp2p peer
  calling `p2p.DialPhone` could send `TerminalOpen`/`TerminalClose` (the app's TerminalRequested and
  TerminalReleased) or change the peer's language, so Term's live test faked that end. Decided: one
  hidden command in the one binary, `ahto p2p phone-dial` (`cli/p2p_phonedial.go`), on the existing
  client (`DialPhone`, `DialPhoneOpts{Language}`, `OpenTerminal`, `CloseTerminal`, `Recv`) and the
  keys of `cli/p2p.go` (`--new-key` writes the key at 0600 and prints the peer id, to admit and pair
  it first). It runs a dial-out-only client node on `--key`, prints one JSON line per received frame
  (kind, terminal id, request id, seq, byte count, end; never the data), closes the views it opened
  after `--for`, and exits non-zero when the gateway does not open the stream. It needs no new
  setting, listens on nothing and does not redial (a run is shorter than the 9 minute circuit).
  `PhoneSession` has no push-token sender on main, so the command has none either.
  Tests: `TestP2PPhoneDial` (language on the app's watch stream, TerminalRequested, snapshot line
  with its byte count, TerminalReleased) and `TestP2PPhoneDialNotPaired`, both in `cli`.
  Live run, 2026-12-15: the terminal app's live test ran against a scratch gateway (main
  d8eff036, phone, agents and terminals on, a CA network on loopback) with this command as the
  phone. Agents, status, items, shares and frames were accepted; the snapshot (seq 0, 36 B) and
  seq 1 to 3 arrived; TerminalReleased stopped the view; the app's labels switched to Croatian on
  the PhonePeerChanged carrying `hr`; the command exited 0. Found on the way: a Personal network
  (no CA) has no membership log, so a phone cannot be admitted to one; the live check needs a CA
  network. A share's end time is checked against the gateway's clock.
- 2026-12-16: the owner decided the paired phone may start work on the Mac (four buttons: start a
  workflow, new agent tab, ask to type, tell the agent to run it), behind Face ID and two switches
  off by default. New section "The phone may start work on the Mac": `PhoneRequest` (17),
  `PhoneRequestResult` (18), `PhoneOffers` (19), the signed bytes with fixtures, who checks what,
  refusals, threats, steps. Amends "never send input" here and in docs/p2p.md. Issue #1711.
  Design only; nothing built. No ADR is reversed (grep of atlas/adr for send-input and phone rules
  found none; the rule lived in this RFC and docs/p2p.md).
- 2026-12-16: phone requests: `PhoneOffers` splits the text switch into `send_text_agent` and
  `send_text_terminal` (the terminal app's lead and the mobile lead agreed): typing into a shell is
  remote command running and stays off on its own. One `SEND_TEXT` kind; the target picks the switch.
- 2026-12-16: phone requests: `QUEUED` status and the `not_idle` and `replaced` reasons (the
  terminal app's lead): a line to a busy agent is queued (one per agent), answered `QUEUED`, then
  `DONE` at its idle wait or refused after 5 minutes; terminals never queue. Expiry bounds acceptance.
- 2026-12-16: phone requests, design clarifications, all in the same section: (1) nonce first:
  once the signature verifies Term records the nonce as used before any other check, so a
  request refused for any reason can never be accepted later with the same nonce (check-order
  paragraph, table and nonce retention); (2) agent permission modes: text to an agent only in a
  mode that asks the person before acting, checked at acceptance and at delivery, reason
  `agent_mode`, offers list only such agents, a `NEW_AGENT` tab from the phone starts prompting;
  (3) idle terminal: an empty input line known from prompt marks (OSC 133) or Term's shell
  integration; no marks means `submit` is refused `not_idle`, and plain typing only into a line
  known to be empty (the definition of idle from the previous commit is replaced); (4) a per-tab
  setting "the phone may type here", separate from the view share, off by default; (5) the audit
  row of a terminal-typing request keeps `text_sha256`, never the text; (6) the earlier line in
  "Agents and shared terminals" that had the gateway check the signature now says Term verifies
  and the gateway only forwards.
- 2026-12-16: phone requests, review fixes (the reviewer's hold on #1712), all in the section "The
  phone may start work on the Mac", no new section: (1) a `QUEUED` line is checked again at
  delivery (device pin and revocation, both switches, offers, target, `mac_locked`) and refused
  with the matching reason; (2) the gateway keeps the request record until the second result or the
  queued cap, and the nonce stays held until then (late `DONE`/`REFUSED`); (3) one audit row per
  request and result (never the text) and a visible notice on the Mac of what arrived, from which
  phone, to which target; (4) signed `target_kind` (`agent` or `terminal`) added to the signed key
  list and to `PhoneRequest` as `target_kind = 11` (field numbers 17, 18 and 19 unchanged), and
  `submit` on an agent target is `bad_request`; fixture 1 regenerated with `target_kind` (fixture 2
  unchanged); (5) the request `id` equals the nonce; (6) control characters are refused `bad_text`,
  not stripped, and a terminal with no bracketed paste is refused `bad_text`; (7) "idle" defined;
  (8) per-kind and queued-per-device caps, and `rate_limited` covers `QUEUED`; (9) what App Attest
  adds per request, and that biometry per use is a phone flag the Mac cannot verify; (10) nonce
  retention is expiry plus skew plus a 1 minute margin; (11) offers are an allowlist enforced at
  execution.
- 2026-12-16: pictures in a detail (RFC 0060): `picture.CheckDetail` in `PublishDetail`, `bad_picture`
  refusal; `src/picture` is the one copy of the format (ADR 0081).

## Term review, 2026-12-12

The terminal app checked its verifier of `PhoneAnswer` against this RFC, `phonelink.proto` and
`src/p2p/phonelink.go` and found eleven places where they disagreed. Each is settled below; the
three now agree. Nothing here renumbers a field or reuses a number, and a phone build that
already parses the proto (TestFlight 1.0.8) still does: the only wire addition is `refused`
(field 3) on `PublishItemsResponse`, which is the app's hop, not the phone's, and a reader
that does not know a field skips it.

| # | Item | Decision (what was right) |
| --- | --- | --- |
| 1 | The RFC said a detail carries sections and answers | The proto and the code were right: `PhoneDetail` is `item_id`, `hash`, `canonical`, `expires_at`. The RFC text is changed; a row's answers stay on `PhoneItem`. |
| 2 | `model_request` against the app's `held_model_request` and five more kinds | The kind is opaque: the app owns the list and may add kinds; ahto never reads one. The RFC and the proto comment now say so and name the app's current kinds only as examples. |
| 3 | `open_on_mac` against the app's `focus` | `focus`. The code is an app-owned string the gateway carries unread; the RFC follows the app. |
| 4 | Edit text "in the detail path" against `PhoneAnswer.edit` | The proto and the code were right (`PhoneAnswer.edit`, at most 64 KiB, covered by `edit_sha256`). The RFC is changed. |
| 5 | Enum names and reasons | The proto names are right (`PHONE_ANSWER_STATUS_ACCEPTED`, `PHONE_SIGNER_P256_RAW`, `PHONE_STATE_*`); the RFC is changed. A reason is any snake case word (lower case letters, digits, underscore, at most 64 bytes) or empty; the lists are examples and now include `wrong_audience`, `wrong_network`, `wrong_node`, `request_mismatch`, `unknown_item`, `malformed`, `bad_frame`. The gateway checks the form in `ResolveAnswer` and `PublishDetail` (`refused`). |
| 6 | Control characters "shown escaped"; JSON escapes | The app removes control and bidirectional characters before it hashes `canonical`; the hash covers what is drawn, so either way is sound and the RFC follows the app. The signed message carries only ASCII identifiers, hashes and base64url values, so the parser reads no escape at all and refuses a backslash; this is stricter than the old text and no phone signs an escape. |
| 7 | Units | `PhoneItem.since` and `deadline` are Timestamps; every other time (`expires_at`, `signed_at`) is Unix milliseconds. Stated in the RFC and the proto. |
| 8 | One row over 1 KiB refused the whole publish | Only that row is refused: the rest is applied, `PublishItemsResponse.refused` names it (reason `too_large`), and an older row with the same id is removed so a stale prompt cannot stay on the phone. The table, id and frame bounds still refuse the whole call. |
| 9 | `has_detail` required for `detail_get` | Kept, and written down: a `detail_get` for an item without it is refused at the gateway and never reaches the app. |
| 10 | `PhoneHello.epoch` missing from the names table | Added to the table. |
| 11 | Pin the app's fixed answer vector | `TestPhoneAnswerTermVector` in `src/p2p/phonelink_test.go` checks `VerifyPhoneAnswer` and `DomainDigest` against it. No per-item hash on `PhoneItem` is added. |

## Term gaps, 2026-12-12 (issue #1579)

The terminal app built its phone link transport against the gateway and found four gaps (numbered here as in its request list; its item 2, a grant for the admin calls, is a separate change). All four
are additive: no field is renumbered or reused, and a phone build that parses the proto
(TestFlight 1.0.8) still does. The one new field, `AnswerReceived.answer_id` (field 5), is on the
app's hop, not the phone's; a reader that does not know a field skips it. Study 0083.

| # | Gap | Decision |
| --- | --- | --- |
| 1 | `WatchLinkRequest.install_id` was dropped and the phone hello had none, so a phone could not learn `aud` | The hub keeps the install id of the app's last `WatchLink` (`PhoneHub.WatchAs`; an empty one keeps the last) and puts it in `PhoneHello.install_id` (field 2, already in the proto) of each hello it sends. `aud` is the app's install id (see the answer table above); the gateway never checks it: the app compares `aud` with its own install id and refuses `wrong_audience`, so the check and the hello agree by construction. `VerifyPhoneAnswer` checks the signature only. A phone already connected when the watch starts keeps the hello it got and learns the id when it next dials; a second hello mid-stream was not added, because a phone may not expect one. |
| 3 | A gateway with the phone link off answered `not_found` with no reason, like a network the node is not in | The gateway serves `PhoneLinkService` with the link off too (`p2p.OffPhoneLink`): every method answers `not_found` with an `ErrorInfo` of reason `phone_link_disabled` (`protocol.ReasonPhoneLinkDisabled`, built with `protocol.ReasonStatus` like the other reasons). A network the node is not in stays a plain `not_found`. The service is served this way only when `p2p.enabled` is on and the link is off; with p2p off it is not served at all (as `P2PService` has no networks to speak of), so the default gateway's catalog and counts do not change. Its methods are still admin-only. |
| 4 | `AnswerReceived` did not carry the answer id | `answer_id` (field 5) is the id the hub already scanned from the frame, so an app that cannot decode the frame can still call `ResolveAnswer`. It reuses the string the hub already built for its map key: no new allocation. |
| 5 | When a watch ended the item table stayed and phones kept items nobody could answer | When the app's watch ends (not when another app takes over) the hub clears the table, bumps `seq` and hands every phone an empty snapshot (`ItemsUpdate{snapshot: true}` with no upserts). Smallest choice: the phone already handles a snapshot, so no new frame or field exists. It costs a flicker if the app restarts; the next app publishes its table again. No frame is sent when the table was already empty. |
- 2026-12-12: what the 1 s admission cache lets a revoked member do (security read of step 3). The
  cache is a yes for one stream, valid while the node's policy value is the same and for 1 s at most.
  A revoke makes a new policy, so it ends the stream at the next read or write at once; the window is
  a log change that does not make a new policy, or a member's own expiry. In that window, at most one
  second, the revoked member's stream still receives item frames (the table and deltas), and its
  answer frames still reach `HandleFrame`, which checks that the stream is attached to the hub
  (`h.conns`), not the member's standing. That is accepted: an item frame holds what the phone was
  paired to see, a second later; an answer is a signed approval the app verifies against its own
  device list and signature, so a hub that forwards one from a just-revoked member gives it no power.
  Tests: `TestPhoneAdmitRevokeWithinTTL` (the same policy: held until the TTL, then refused; a new
  policy: refused at once) and `TestPhoneStreamRevokedMemberStops`.
- 2026-12-14: step 10 built (PR `feat/phone-push`): the generic push above. The sender is the standard
  library only (crypto/ecdsa, net/http over HTTP/2, a minimal JWT). Tests use an in-process HTTP/2 TLS
  server in place of APNs and a key made in memory.
- 2026-12-16: step 2 of "The phone may start work on the Mac" built (issue #1711, branch
  `feat/phone-requests-1711`), the gateway side only, off by default (`p2p.phone.requests`, refused at
  startup without `p2p.phone.enabled`). `PhoneRequest` 17, `PhoneRequestResult` 18, `PhoneOffers` 19
  as in the section; `PhoneRequestKind` and `PhoneRequestStatus` enums, `PhoneOffer`. Differences from
  the text, forced by the code: (a) the app-bound event is `WatchLinkResponse.request_received`
  (field 7) and it reuses the `AnswerReceived` message (the phone's own `PhoneRequest` bytes in
  `answer_frame`, the request id in `answer_id`), one event builder for both; (b) the app answers
  through a new `ResolvePhoneRequest` rpc (the answer's `ResolveAnswer` has two states, a request has
  four and a second result) and publishes through `PublishOffers`; (c) the gateway's expiry check
  (`expired`; `bad_request` for an `expires_at` over 60 s ahead or none) reads the signed
  `expires_at` out of the signed bytes with a key search and a digit read, not a parse (a request
  has no unsigned copy of it; the app still verifies it and checks it against the Mac's clock), a
  gateway result is kept for 11 minutes (the answer's life, longer than the 5 minutes a line may be
  queued) and not to `expires_at` plus 60 s, and the flood limit is one bucket per phone over all
  its streams (a fixed hashed table on the hub, `reqRate`; a phone already holds at most two
  streams) and at most 8 requests open at the app per phone, so one phone cannot fill the 64 slots; (d)
  `PhoneOffers` is empty while the switch is off because `PublishOffers` then relays an empty value
  whatever it is given. Duplicates found and folded: `VerifyPhoneAnswer`'s body is now
  `verifyPhoneSigned(domain, ...)` shared with `VerifyPhoneRequest`; the answer's two-field scan is
  `scanFields`, shared with the request; the answer's event builder carries both; the test helper
  `noEvent` already existed (phoneterminals_test.go) and is reused. There was no canonical-JSON
  builder for answers to reuse (the answer's signed bytes are written by the phone and by hand in
  tests), so `PhoneRequestSigned.Bytes` is the first one. Both fixtures verify byte for byte
  (`TestPhoneRequestFixtures`). Not built: the terminal app's checks, the offers it publishes and the
  phone's buttons (steps 3 and 4).
- 2026-12-16, review folds on the gateway step: the expiry pre-filter allows the same 2 minutes of
  clock skew as the app on both bounds (`phoneClockSkew`; past by more than 2 minutes is `expired`,
  ahead by more than 60 s plus 2 minutes is `bad_request`), so a phone with a clock 90 s off is no
  longer refused for what the app accepts. A request the sweep drops after the result's life (11
  minutes) is answered with `EXPIRED` and the reason `timeout` instead of silence.
- 2026-12-16, the app and the phone can see whether phone requests are on: the phone only learned
  `gateway_off` after the user had signed with Face ID. `PublishOffersResponse` now carries
  `requests_on` (field 1) and `PhoneOffers` carries `requests_on` (field 8), both read from the
  existing `requests` atomic on the hub (no new state). The gateway sets the phone's value itself
  and replaces whatever the app sent; with the switch off the phones still get the empty
  `PhoneOffers`, now with `requests_on` false, and with it on they always get the offers frame
  (also when nothing is offered) with `requests_on` true. The value is that of the moment offers
  are sent: switching `p2p.phone.requests` off at runtime sends the phones the empty `PhoneOffers`
  (`requests_on` false) at once when offers are held (`setRequests`); switching it on shows on the
  next `PublishOffers`. Tests: `TestPhoneOffersRequestsOn` and the
  relay and off tests. Bench `PhoneItemsFanout` main vs branch unchanged (the offers path has no
  bench of its own and is not a hot path).
- 2026-12-17: the sealed push built (issue #1768, branch `feat/p2p-encrypted-push`): `seal_key` on
  `PhonePushToken`, HPKE seal of the newest new item, collapse id from the key, network and item.
  See "The sealed push". The generic push is unchanged for a phone with no key.

## A kept answer an outside verifier re-checks (added 2026-12-18)

Implements ADR 0091 for PRD 0013. Decided 2026-12-18: an owner's answer can unlock a merge only if the
owner's device signed it and a process that took no part can re-check it.

**The record.** One JSON object, kept by the app next to the ask:

| Field | Meaning |
| --- | --- |
| `signed` | the canonical JSON the device signed, as a string, byte for byte |
| `signature` | r \|\| s, 64 bytes, base64url, low s |
| `key_id` | lower-case hex SHA-256 of the signer's key (KeyV2's form), the hash `device_key_hash` already commits to |

**The signed object** is the answer form of this RFC (same domain `ahto-phone-answer-v1`, same
digest, same strict parser) with five keys added to its set: `ask`, `option`, `repo`, `pr` and `head`. A merge
go has a CLOSED key set: `v` (1), `ask` (the ask id, ASCII, not empty), `code`, `option`, `repo`
(`owner/repo`), `pr` (the number), `head` (the full commit id, 40 or 64 lower-case hex digits), `nonce` (ASCII,
base64url of at least 16 bytes), `signed_at` and `expires_at`. Every other key is refused, `item`, `hash`, `aud`, `op`, `net`,
`node`, `request_hash`, `edit_sha256` and `text` included: nothing of an ordinary answer is read by the check.
`code` is the new code `merge` (`PhoneCodeMerge`), required, with no `text`. Only `merge` unlocks a merge: an
ordinary `approve`, `allow_once` or any other code under the shared domain never does, and neither does a
`deny` beside a "Merge" option. The `option` must equal exactly `Merge` or `Merge #<pr>` (the pull request
asked), not begin with it. The text rule is the one of `PhoneAnswerText` (`phoneBadRune`: no control, format,
line or paragraph separator or bidirectional character), and `ask`, `repo`, `nonce`, `head` are ASCII only.

**What the device shows.** For a merge go the device draws its own fixed label, the repository and pull
request (`repo#pr`) and the short head, all taken from the very fields it signs (`repo`, `pr`, `head`). It
never draws the asker's label or title, so what the person read and what was signed cannot differ.

**Where the keys come from.** The paired device keys ahto already knows: the phone's answer key pinned at the
Admit click (above) and, for an answer on the Mac, the Mac's own device key. `ahto ask verify --keys <file>`
reads them, one base64url key (KeyV2's form) per line. A key that is not in the file is refused. The file is
the whole trust root, so the command refuses one that is a link, is not owned by the user or can be written by
group or others, or that sits in a folder group or others can write (`identity.ReadTrustFile`: one open without
following a link, the checks on that descriptor, the read from it; the mode rule `LoadPeer` applies to its sidecar).
On a platform with no owner check the command refuses with "no owner check on this platform yet". The
guard runs `verify`, not the agent that wants the merge, and its keys come from the node's paired-device store
or from key ids pinned in the guard's own config. A keys file the gated agent can write proves nothing.

Since 2026-12-22 three more cases are refused (issue #1831). The folder must belong to the user or to root, because
its owner can replace the file whatever its mode says. A named pipe is refused at once: the open no longer waits
for a writer. A file over 1 MiB is refused; before, only its first 1 MiB was read, so a key further down looked
unknown. Only the folder that holds the file is checked, not the folders above it.

Diagram: art-dd49394e326571a8d140 (artifacts/diagrams/ahto-ask-verify-how-the-keys-file-is-checked.json)

**What `ahto ask verify --record <file> --pr owner/repo#n --head <sha> --keys <file>` checks**, in order: the
key id names a known key; the signature is valid over `DomainDigest("ahto-phone-answer-v1", signed)` and its
s is the low one; the signed bytes parse by the strict rule (no unknown or repeated key, plain integers, no
escape, `v` 1, a full head); the code is `merge`; the option is exactly `Merge` or `Merge #<pr>`; `repo`, `pr` and `head` equal the ones asked;
`now` is not after `expires_at`, and `signed_at` is not more than 2 minutes ahead. It exits 0 or prints one
plain reason and exits 1.

**The guard merges that head.** The guard reads the pull request's current head itself (not from the
asker) and merges with `gh pr merge --match-head-commit <head>` (or the API `sha` field), so a push after the
go makes the merge fail instead of landing other code.

**Replay and expiry.** A window is at most 10 minutes (the ordinary limit above). A go names one head, so
it cannot move to another head or pull request; replaying it for the same head repeats the same merge. A
list of used nonces is a follow-up.

**A Mac answer needs its own device key.** A click on the Mac is no signature. The Mac answers as a device
only with a key of its own (a Secure Enclave key behind Touch ID), paired and listed like the phone's; until
then a Mac click is not a go. Term keeping the signed bytes and signature of each answer, and adding that
key, are Term's steps; ahto ships the verifier and the format.

**Code.** `p2p.VerifyAskRecord` (src/p2p/askrecord.go) over `verifyPhoneSigned` and `signedFields`, the walk
that `PhoneAnswerText` now shares; `ahto ask verify` (cli/ask.go). Golden record: src/p2p/testdata/ask-record.v1.json.

## The phone comments on an artifact picture element (decided 2026-12-19, issue #1873)

Implements ADR 0008 for PRD 0013. Decided 2026-12-19 (issue #1873): artifact comments from the phone get
their own switch in `PhoneOffers`, off by default; they are not the existing send-text-to-agent switch.
The gateway side is built; the terminal app and the phone are not.

**What it is.** A fifth request kind, `artifact_comment` (enum `PHONE_REQUEST_KIND_ARTIFACT_COMMENT = 4`):
the paired phone comments on one element (a node or an edge) of a picture that came from an artifact.
Face ID before each send, the same signature, the same relay as the other kinds; no new route.

**Proto (`proto/ahto/p2p/v1/phonelink.proto`, numbers checked 2026-12-19 on origin/main).**

| Message | Field | Number |
| --- | --- | --- |
| `PhoneRequestKind` | `PHONE_REQUEST_KIND_ARTIFACT_COMMENT` | 4 |
| `PhoneRequest` | `artifact` (string) | 12 |
| `PhoneRequest` | `version` (uint32, 1-based) | 13 |
| `PhoneRequest` | `element` (`ArtifactElement`) | 14 |
| `PhoneRequest` | `reply_to` (string, optional, a `cmt-` id) | 15 |
| `ArtifactElement` | `kind` ("node" or "edge"), `id` | 1, 2 |
| `PhoneOffers` | `artifact_comment` (bool) | 9 |

The comment's words are the existing `text` field (at most 1 KiB, no control characters: the `send_text`
rules). An edge id is `from->to`; a step of a sequence is an edge named by its number.

**Signed bytes.** The signed kind string is `artifact_comment` (the lower case of the enum name, as
`send_text` is for `SEND_TEXT`). Five keys join the canonical JSON, all inside the signature, keys sorted
bytewise: `artifact`, `element_id`, `element_kind`, `reply_to` (absent when empty), and `version` (a plain
base-10 integer). The text stays out, as always, only `text_sha256`. Order of the whole object:
`artifact, aud, device_id, element_id, element_kind, expires_at, kind, name?, net, node, nonce, project?,
reply_to?, submit?, target?, target_kind?, text_sha256, v, version`. `PhoneRequestSigned.Bytes` refuses an
`artifact_comment` with a missing artifact or element, a `version` of 0, an element kind other than
`node` or `edge`, a `reply_to` that does not start `cmt-`, or any of `name`, `project`, `target`,
`target_kind`, `submit`; and it refuses the five new keys on any other kind. The app verifies, as for the
other kinds (`VerifyPhoneRequest` is the one verifier and the gateway never reads the signed bytes); the
app also checks that the proto copies equal the signed values.

**The switch.** `PhoneOffers.artifact_comment` is true only while the terminal app's own "Comment on
artifacts" switch is on (off by default); absent reads as off. While `p2p.phone.requests` is off the
phones get the empty `PhoneOffers` (`requests_on` false), so this flag is false too; nothing new was
needed for that.

**Gateway checks (extending the `too_large`/`bad_request` column).** After its switch, the size, the id and
before the expiry, the gateway reads the request's bytes in place (no decode) and, for this kind only:
`artifact` 1 to 128 bytes, `version` from 1, `element.kind` exactly `node` or `edge`, `element.id` 1 to
128 bytes, `reply_to` empty or `cmt-` then at most 128 bytes in all. The kind is read as an int32 (as every decoder reads an enum), so a kind with bits above 32 set is still
checked; and once the kind is `artifact_comment`, a malformed outer wire is refused `bad_request` (fail
closed). The text is bounded by the existing `too_large` (1024 bytes). Whether the artifact, the version or the element exists is the app's decision.

| `reason` | From | Meaning |
| --- | --- | --- |
| `bad_artifact` | gateway | `artifact_comment` with no artifact name, or one over 128 bytes |
| `bad_version` | gateway | `artifact_comment` with `version` 0 or absent |
| `bad_element` | gateway | `artifact_comment` with no element, a kind other than `node` or `edge`, or an id empty or over 128 bytes |
| `bad_reply_to` | gateway | `reply_to` over 128 bytes or not starting `cmt-` |
| `switched_off` | app | "Comment on artifacts" is off (as for the other kinds) |
| `not_offered`, `no_such_target` | app | the artifact, its version or the element is unknown: app's call |

**A refusal's words (added 2026-12-19, agreed with the phone and terminal-app sides).**
`PhoneRequestResult` gains `string detail = 4` and `ResolvePhoneRequestRequest` gains `string detail = 6`
to carry it. It holds the words the phone shows for a refusal: optional, at most 200 characters (runes), no
control, format or bidirectional character, never text the person typed. Only the terminal app sets it. The
gateway copies it from `ResolvePhoneRequest` into the result untouched (and keeps it in the stored result a
retry gets), and never sets one: `gateway_off`, `too_large`, `bad_*`, `expired`, `no_app`, `timeout` carry
none. A detail over 200 characters, invalid UTF-8 or with such a character is refused to the app as
`InvalidArgument`, like a `reason` that is not snake case: the request stays open and nothing is sent,
nothing is cut. `reason` stays the code the phone acts on; an empty `detail` means the phone uses its own words.

**The ask's visual section.** A section of kind `visual` in a detail's `canonical` (RFC 0060) may carry
`artifact` (text, 1 to 128 bytes) and `version` (whole number from 1), only when its picture came from an
artifact; the phone reads them to offer the comment button and to fill the request. `picture.CheckDetail`
refuses, as `bad_picture`, a visual section with only one of the two, an empty or longer artifact, a
version that is 0, not a whole number or over 2^32-1, or a key twice. A section that is not `visual` is not
read for them. The keys sit inside `canonical`, so the hash covers them.

**Cost.** `request()` makes one in-place pass over the request's bytes to read the kind (no allocation
added; `BenchmarkPhoneRequestForward` 264 B/op, 2 allocs/op before and after, about 60 ns/op slower).

**One walker for the phone scans (2026-12-19, issue #1881).** The id/text scan (`scanFields`) and the
comment check (`artifactCommentRefusal`, including its element pass) read the wire through one function,
`walkFields`, so the bounds and malformed-wire handling live in one place. A phone request whose wire is
malformed is refused `bad_request`, for every kind, before anything is relayed to the app; a phone answer
whose wire is malformed is refused, as a request is (`bad_frame`), before it takes a pending slot, a
per-item count or an attest counter step. A request or answer whose string fields are not valid UTF-8 is refused too (the same codes), and a refusal echoes
only an id that is valid UTF-8, cut on a rune boundary. A request whose element is malformed inside is refused `bad_request` whatever the kind (for
`artifact_comment` too: the whole-request check runs first, so `bad_element` is for a well-formed element that
breaks the rules). A broken element is `bad_element`; the int32 kind compare stays.
`BenchmarkPhoneRequestForward`: 264 B/op, 2 allocs/op before and after. Study 0130.

## One body per phone frame (2026-12-19)

`PhoneFrame`'s body is a oneof, and the stream now enforces it before dispatch. The stream gate admits a frame by its first tag (size cap and rate limit of that kind), and `HandleFrame` refuses, by resetting the stream, a frame that carries more than one body field or a body other than the one the gate admitted, so the limits that applied are those of the body that is acted on. A frame whose only body is a sign-in (field 20) has its own gate case (at most 4 KiB, the same per-stream limiter as detail, push and attest). See study 0131.

**Outgoing strings are valid UTF-8 (2026-12-20, issue #1897).** `proto.Marshal` fails on a string field that is
not valid UTF-8, and since #1895 `phoneFrame` then logs once and drops the frame, so the phone never sees that
item. The gateway cleans the display text where it enters the phone link (`phoneText`: an invalid byte run
becomes one U+FFFD; a valid string is not touched or written back): item `kind`, `level`, `project`, `tab`,
`title`, `line`, `deadline_action`, `machine`, `agent` and each answer's `code` and `label` (`Publish`); the
detail's `hash` (`PublishDetail`); an agent's `name`, `machine`, `harness`, `project`, `model`
(`PublishAgents`); the status `line` (`PublishStatus`); a shared terminal's `title` (`PublishShares`); an
offer's `label` (`PublishOffers`); and the `reason` and `detail` of a request result and the `reason` of an
answer result (the frame builders). The existing length caps count characters and run after the clean, so a
run of bad bytes counts as one. Ids (`id`, `agent_id`, `terminal_id`, an offer or detail id) are keys, not
display text: one that is not valid UTF-8 is refused `InvalidArgument`, never rewritten. A terminal frame
carries only ids (matched against live requests) and bytes, so it needs no clean. `BenchmarkPhoneText` on a
valid string: 0 allocs; the one-item publish costs about 65 ns more (11 strings). Study 0130.

## Refusals of the phone stream are logged (2026-12-20, issue #1909)

Implements ADR 0008 for PRD 0013. Every reset in `servePhone` now logs one warning (`p2p: phone stream refused`) with the network, the phone's short peer id, the step (`admit`, `open`, `hello`, `attach`, `frame`) and the reason, and never an address or key. A (peer, step) logs at once, then at most once a minute with a `suppressed` count, in a bounded `src/internal/lru` cache. A failed phone dial keeps its cause in the error, addresses removed. Study 0135.

Update (2026-12-20, issue #1911): the refusal limiter also caps each step at 20 lines per minute over all peers (`phoneRefuseStepCap`), because peer ids are free to make and the per-peer limit alone did not bound the log. Past the cap that step logs nothing more in the window; the next allowed line for it carries the count of the ones left out in `suppressed`. Same limiter, one fixed array indexed by step under its existing lock. Study 0135.

## The phone notices a dead stream (2026-12-20, issue #1915)

Implements ADR 0008 for PRD 0013. After each `PhonePing` the phone session runs one libp2p ping round (32 random bytes echoed, 10 s bound) on the connection the phone stream itself runs on, not on any connection to the gateway. Two misses in a row (a failed `PhonePing` write counts) close that connection, reset the stream and make `Recv` return `ErrPhoneStreamDead`; the caller dials in full instead of redialling on the same connection. The gateway is unchanged and old gateways work, since libp2p's ping is on in every node. The phone has no frame rate limit, so nothing counts against one. Study 0136.

## Why an item closed, and a locked Mac (2026-12-24)

Implements ADR 0008 for PRD 0013. Diagram: art-bb316e31832f9c86818c (artifacts/diagrams/phone-why-closed-and-mac-locked.json).

**Asked** 2026-12-23 by the terminal app and the phone. A phone that shows a question learned only that it closed, so
"answered on the Mac" and "the agent is gone" looked the same. And an app that sends no offers because the Mac's screen
is locked looked the same as one with everything switched off.

| Message | Field | Number |
| --- | --- | --- |
| `ResolvedItem` | `id`, `why`, `replaced_by` (strings) | 1, 2, 3 |
| `PublishItemsRequest` | `resolved` (repeated `ResolvedItem`) | 7 |
| `ItemsUpdate` | `resolved` (repeated `ResolvedItem`) | 5 |
| `PhoneOffers` | `mac_locked` (bool) | 10 |

**Why an item closed.** `why` is one of answered, dismissed, withdrawn, replaced, agent_gone and expired. It never says
who closed the item and carries no free text. It is a string and not an enum, as the other reasons of the phone link
are. The gateway empties a word it does not know, so a newer app never loses an update for it; the phone reads an empty
word as closed. `resolved_ids` stays the list of what closed: an id that is only in `resolved`, or twice, is refused
`InvalidArgument`, and so is an id over 128 bytes or not UTF-8. More than 256 entries are refused `ResourceExhausted`.
A row the gateway refuses for its length stands in `resolved_ids` with no reason.

An update that would pass the 128 KiB of one frame only because of the reasons goes without them. What closed matters
more to the phone than why.

A phone that was away gets the whole table, which holds no closed items, so it learns no reason later.

**A locked Mac.** The app sets `mac_locked` beside empty lists and publishes again when the Mac is unlocked. The gateway
hands it on as the other offers: to paired phones, as the last value, replaced by an empty `PhoneOffers` when the app
leaves or `p2p.phone.requests` is off. It says the screen is locked, not that the Mac sleeps.

**Older versions.** An older gateway refuses a field it does not know, so the app sends the new fields only to a gateway
that has them. An older phone ignores them.

**Refusals and a phone's open terminal.** Found on 2026-12-24: at most two terminal frames wait for one phone, and the
end frame of a refused open counted as one. Two refusals on a slow link ended another terminal of that phone as `SLOW`.
Now only output counts, so an end frame takes no place. `BenchmarkPhoneTerminalFrame`, five runs in turns: 315 to 343 ns
before, 356 to 384 ns after, one allocation as before. One terminal sends at most 64 KiB a second.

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
    `open_on_mac` only. Accept that a long or secret-bearing command cannot be allowed from the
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
covers, sections of masked text up to 64 KiB, `answers`, `expires_at`). Kinds (the app owns the
list; ahto carries them as opaque strings and never interprets one): `handoff`, `held_call`,
`workflow_ask`, `model_request`, `notice` and `permission_prompt`. For a permission prompt the item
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
`{aud, code, edit_sha256?, expires_at, hash, item, net, node, nonce, op, request_hash?, signed_at, v}`.

| Field | Meaning | Why it is there |
| --- | --- | --- |
| `v` | 1 | format |
| `aud` | the terminal app's install id (from the hello) | an answer for one install is no answer for another |
| `net`, `node` | the network id and the Mac gateway's peer id (from the hello) | the same answer cannot be moved to another network or Mac (this is the "network id in the person bytes" the app asked RFC 0049 for) |
| `item` | the item id | the exact prompt: for a permission prompt, one id per prompt |
| `hash` | SHA-256 (hex) of the detail's `canonical` bytes, which the phone recomputes from what it shows | the exact content: a changed command or document is a different hash |
| `request_hash` | permission prompts: SHA-256 of tool name and input as the hook got them | the answer cannot be used for another call |
| `code` | the answer code (`allow_once`, `deny`, `approve`, ...) | what was decided |
| `edit_sha256` | for `edit_approve`, the SHA-256 of the edited text | the edit is covered; its text travels in the detail path, at most 64 KiB |
| `signed_at`, `expires_at` | Unix milliseconds | expiry (below) |
| `nonce` | 16 random bytes, base64url | single use |
| `op` | the operation id: hash of the other fields in RFC 0049's way | a signer recomputes it and never signs an id it was handed |

**Canonical form, exactly.** The phone builds the bytes and signs them; the verifier checks the
signature over the `signed` bytes as received and only then parses them. It never re-serialises
and compares. The parser refuses: a key not in byte order, any space or newline outside strings,
a duplicate or an unknown key, a number that is not a plain base-10 integer (no sign, fraction,
exponent or leading zero; times are Unix milliseconds below 2^53), a string with a control
character, an unpaired surrogate or an escape other than `\"`, `\\` and `\uXXXX` for controls
(text is NFC, identifiers are ASCII), and a `v` it does not know. `item`, `hash`, `net`, `node`,
`aud` and `code` are ASCII only. Test vectors with the bad cases go in step 3 and in the app.
`op` is SHA-256 (hex) of the canonical message with `op` removed (RFC 0049's way: the id is a
content hash), so no field can change without changing `op`; the app recomputes it from the
fields and refuses a mismatch.

**What the person read is what is hashed.** `hash` is SHA-256 of `canonical`, and `canonical` is
the exact rendering the phone draws (the masked, truncated text with control and bidirectional
characters shown escaped): the phone renders from `canonical` and from nothing else, and
recomputes the hash itself. `sections` is not a second text: it is derived from `canonical` on the
phone, or dropped. The terminal app builds `canonical` and its hash, so a gateway that shows the
phone other text breaks the hash at the app. For a permission prompt `request_hash` is the hash of
the real tool name and input; the phone cannot recompute it (it shows a rendering), so it only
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
the peer has not exceeded 10 answers per second (burst 20) or 4 detail requests per second; and the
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
| Phone stolen, unlocked or biometry forced | an attacker can answer anything on the allowed list for the item's life, as the owner could | the cost of the feature; limited by the allowed list (never "always allow", no typing into an agent), by per-answer expiry and by revoke |
| Revoke | the Mac's Revoke button removes the pin at once (the next answer is `unknown_device`); no network is needed; `ahto p2p revoke` removes the member in the log, the gater closes its connections and the relay drops its circuits (RFC 0008); the gateway then sends `PhonePeerChanged{REVOKED}` and the app unpins as well | an answer already verified cannot be undone; the log revoke reaches other nodes as the log is published |
| A leaked invite or a swapped key at pairing | the compare code covers peer, name, device kind and the key; the Admit click is a person looking at a key id; the gateway's `signing_key_changed` | an admin who clicks without comparing is not defended (RFC 0051) |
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
network admin, as the writing p2p methods; every method has a REST mapping under `/v1/phone/`; the
terminal app is always the client):

| Kind | Name | Request fields | Response fields |
| --- | --- | --- | --- |
| rpc | `PublishItems(PublishItemsRequest) returns (PublishItemsResponse)` | `network`, `seq` (uint64), `snapshot` (bool: replace the whole table), `upserts` (repeated `PhoneItem`), `resolved_ids` (repeated string), `paired_peers` (repeated peer id: the only phones served) | `accepted_seq`, `phones_reached` (uint32) |
| rpc, server stream, `long_lived` | `WatchLink(WatchLinkRequest) returns (stream WatchLinkResponse)` | `network`, `install_id`, `version` | `oneof event`: `hello` (`WatchLinkHello`: `gateway_peer_id`, `network`, `node_time`), `detail_requested` (`DetailRequested`: `request_id`, `item_id`, `from_peer`), `answer_received` (`AnswerReceived`: `from_peer`, `answer_frame` bytes holding a `PhoneAnswer` as received, `received` Timestamp, `relayed` bool), `peer_changed` (`PhonePeerChanged`: `peer_id`, `name`, `state` enum `PHONE_STATE_CONNECTED` / `DISCONNECTED` / `REVOKED`, `relayed`) |
| rpc | `PublishDetail(PublishDetailRequest) returns (PublishDetailResponse)` | `request_id`, `item_id`, `detail` (`PhoneDetail`) or `refused` (reason) | empty |
| rpc | `ResolveAnswer(ResolveAnswerRequest) returns (ResolveAnswerResponse)` | `answer_id`, `status` enum `PHONE_ANSWER_ACCEPTED` / `PHONE_ANSWER_REFUSED`, `reason` (snake case: `bad_signature`, `unknown_device`, `device_revoked`, `replay`, `expired`, `clock`, `hash_changed`, `already_closed`, `not_allowed_remotely`, `too_large`, `busy`, `off`, ...) | empty |
| rpc | `ListPhones(ListPhonesRequest) returns (ListPhonesResponse)`, no side effects | `network` | repeated `PhonePeer`: `peer_id`, `name`, `device_kind`, `connected`, `relayed`, `rtt`, `last_seen` |

| Message | Fields |
| --- | --- |
| `PhoneItem` | `id`, `kind`, `level` (`now`, `look`), `project`, `tab`, `title`, `line`, `since`, `count`, `deadline`, `deadline_action` (`deny`, `ask_on_mac`, none), `answers` (repeated `PhoneAnswerOption`: `code`, `label`), `has_detail`, `machine`, `agent` |
| `PhoneDetail` | `item_id`, `hash`, `canonical` (bytes the hash covers), `expires_at` |
| `PhoneAnswer` | `item_id`, `answer_id` (the `op`), `signed` (the JSON message above, bytes), `signature` (64 bytes), `signer` enum (`SIGNER_P256_RAW` now, `SIGNER_WEBAUTHN` later), `edit` (bytes, at most 64 KiB) |
| `PhoneFrame` (the phone stream) | `oneof`: `hello` (`PhoneHello`: `version`, `install_id`, `network`, `node_peer_id`, `node_time`, `resume_seq`), `items` (the same payload as `PublishItemsRequest`, as `ItemsUpdate`), `detail_get` (`request_id`, `item_id`), `detail` (`PhoneDetail` with `request_id`), `answer` (`PhoneAnswer`), `result` (`PhoneAnswerResult`: `answer_id`, `status`, `reason`), `ping` |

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

## The local-owner helper for the pairing calls (issue #1580, 2026-12-12)

Status: proposed. Design only; no code until the owner answers the questions below and an
independent security read of this section passes (the first read, 2026-12-12, held it; this text
answers it, see study 0083). Part A of the owner's decision (a narrow
`phone.link` grant for the five `PhoneLinkService` methods) is a separate, smaller change;
RFC 0047 holds the grant model and cross-refers here (its section of 2026-12-12).

### Asked

With sign-in on, every pairing call is `NEED_ADMIN` (`proto/ahto/p2p/v1/p2p.proto`:
`CreateInvite` line 45, `AdmitMember` 77, `RevokeInvite` 120, `ListJoinRequests` 195,
`WatchJoinRequests` 205) and an agent credential cannot hold `network.admin`
(`src/identity/grants.go:153-154`). The terminal app on the owner's own Mac therefore cannot pair
the phone unless it signs in as the owner. The owner decided: pairing goes through a local-owner
helper, designed here first.

### What exists (read on origin/main at b41f0426, 2026-12-12)

- Sign-in on: `Authorize` lets a call through only with a live session whose credential holds
  the need; `network.admin` meets everything (`src/identity/authorize.go:111-121,180`).
  Every refusal is journaled `call.denied` (`authorize.go:557-560`).
- A caller on this machine's socket is told apart from a remote one: `Caller.LocalSocket()`
  (`src/protocol/principal.go:72`), set from the socket peer, Host, Origin and the absence of a
  forwarding header (`src/protocol/http.go:95-121`). Identity already uses it for one thing: the
  one-time code of `ahto ui` is minted and redeemed only on the local socket
  (`authorize.go:97-99,433-443`, `cli/ui.go:234`).
- The write token (`cli/settings.go:378-388`, kept 0600 under the data dir by `lakedir`) is
  minted only with `allow_remote` when sign-in is on (`settings.go:382`); with sign-in on
  and `allow_remote` off it does not exist. It proves "this machine", not "the owner", and
  `Authorize` does not read it.
- The admin listener (`cli/p2p_admin.go:22-30`, `src/protocol/admin.go:28-56`) exists only for
  `allow_remote` with sign-in off. Not available here.
- `ahto ui --phone` (`cli/ui_phone.go`, RFC 0047 "Phone sign-in") has the owner's own session
  make a member invite for a phone's passkey. It runs as the owner by design.
- `AdmitMember` already looks up the pending join request of the peer and refuses a changed
  signing key and a revoked invite (`src/p2p/service.go:215-243`); one admit per request
  (`:251-253`). `RevokeInvite` records ids in a file beside the log (`p2p.proto:110-120`).
- `authorize.go` has a helper `pin` that overwrites a request field after the check
  (`authorize.go:549-555`), used for scoped grants; the journal is one hash-chained file a day
  under `audit/`, never request content (`src/identity/journal.go:24-26,40-43`), and `rpc`s
  marked `secret` (`CreateInvite`, `AdmitMember`) keep no text in the call log
  (`src/protocol/mcp.go:389`).
- The join protocol has the name, device kind and compare code (`src/p2p/join.go:140-225`,
  `Node.Announce` `:264`, `JoinRequest` `p2p.proto:645-665`), but nothing in the gateway calls
  `Announce`, and `JoinNetworkRequest` (`p2p.proto:447-457`) has only invite, fingerprint and
  listen addresses.

### The threat, plainly

Anything the same OS user can read is readable by every process of that user: the write token,
the node key (`owner`), the agent credentials, a session file. So no file and no loopback
socket proves "the owner" against a malicious local process or an agent that was handed the
user's rights. The only things such a process cannot do are things that need a human act on a
surface it cannot drive: a Touch ID or passkey prompt, a screen only the owner sees (the phone's
digits), or a click in the owner's signed-in browser session (which another page on the same
host can forge today, see "What exists today for a cross-origin write"). Other macOS users on
the same Mac reach loopback too; the lease and the token are tied to the app's bearer hash and to
the owner's session, not to the user name, so they do not widen that. The design therefore does not try to authenticate the app. It lets a local
caller ask, and the owner approve, with the approval bounded and visible.

### The options, weighed

| Option | What it proves | A malicious local process, or a stolen agent credential, could | Verdict |
|---|---|---|---|
| Loopback admin listener (`p2p_admin.go`) | a process in the network namespace | do everything P2PService offers, no owner step; also absent with sign-in on | no |
| Write token (`settings.go:376`) | the file is readable by the caller | read it (same user) and call whatever the token opens; with sign-in on it opens nothing | no |
| Owner session or `ahto ui --phone` flow | the caller is the owner | that is signing the app in as the owner, which the owner decision refuses; a copied cookie or key is the owner for every call | no, for the app; yes, as the place the owner approves |
| Unix socket, file mode 0600 | the same uid | connect, as above | no |
| Unix socket with peer credentials (LOCAL_PEERCRED, audit token, code signature of the peer) | the uid, and maybe the binary | the uid is shared by every agent; a signature check is bypassed by anything that can inject into or spawn the app; macOS only | defence in depth, later, not the proof |
| One-time code the owner confirms in the UI | a human with the owner's session saw this exact request and typed or clicked | file a request (a prompt the owner declines); it cannot approve | recommended base |
| Passkey or Touch ID confirmation per admit | a human present at the Mac, per irreversible act | nothing without the finger; at worst a misleading prompt | recommended for admit |

### Recommendation: the app asks, the owner approves and types, the gateway acts

Revised 2026-12-12 after an independent security review (below). The terminal app never
receives an admin credential. It holds a pairing lease the owner approved. One new surface, in
`src/identity` beside the one-time code, serves it. Its rules, in the order the review fixed them:

1. **Ask, and show who asks.** The app calls `RequestPairing{network}` on the loopback gateway.
   It is allowed only when `Caller.LocalSocket()` (as `CreateOneTimeCode`,
   `authorize.go:97-99`), the setting is on, and the call carries the hash of a bearer the app
   made (fresh 256 bits it keeps in memory; the bearer is the secret, only its hash is kept in
   memory and never journaled). The answer carries a **device-flow code**: a short code (eight characters, no
   look-alikes, from the gateway's random source) that the app prints **in its own window**. The
   approve screen shows the same code and the owner approves only the request whose code matches
   what the app shows. The User-Agent is no longer the proof of who asks: any process of the same
   user can set it, so the screen shows it as untrusted text beside the code, never instead of it.
   One request may be pending (`already_pending` otherwise), life 10 minutes (`phoneInviteTTL`).
   **A deny starts a cooldown** (60 seconds, doubling to 10 minutes after repeated denies, reset
   by an approve or by sign-out): a process that is denied cannot re-ask in a loop, and a rogue
   request filed first can be told apart by its code and denied without costing the real app more
   than the cooldown. The pending request holds one slot, but the owner sees the code first: the
   real app's request is the one whose code is on the owner's own screen. Rogue request filed
   first, real app gets `already_pending`: the app says so in its own window, the owner denies
   the one whose code the app does not show, and the app asks again after the cooldown. The lease
   holder holds the invite and the fingerprint, so who got the lease matters; this is the step
   that decides it.
2. **Approve, with an exact origin and a single-use token.** `ApprovePairing` is declared
   `NEED_ADMIN` (default-deny as every rpc), so no agent credential can call it, and the CLI
   with the node key is deliberately not an approval path. A session cookie is not enough on its
   own (finding below: today a page on any other localhost port can send a write with the
   cookie). So `ApprovePairing` and the admit confirm (step 4) both need:
   - **an exact own-origin check** done in the gateway: the `Origin` header must be present and
     equal the scheme, host and port of this request (`OwnOrigin`, `config.go:415`, as the
     WebSocket upgrade already requires at `http.go:90`), and a request with `Sec-Fetch-Site`
     other than `same-origin` is refused. `LoopbackOrigin` (`config.go:407`) is not enough: it
     accepts any loopback port;
   - **a single-use server-side token** the UI fetches in a read the page's own origin can see
     (`GetApprovalToken`, answer readable only by the own origin, no CORS headers). The token
     names the stored request (pending request id and its code, or the admit's request id), lives
     60 seconds, is spent on first use whether it succeeds or not, and a journal line names the request id, never the token.
   - **the server executes what it stored for the token**, never what the POST body says: the
     body carries the token and, for an admit, the typed digits; the network, the role, the
     peer, the invite id, the key id and the lease's limits all come from the stored request.
   A UI session that has gone idle needs the existing reauth first (`errReauth`,
   `authorize.go:32,127`). Approval mints the lease.
3. **The lease** is bound to the hash of the app's bearer, one network, 10 minutes, memory only,
   and covers exactly four calls. Enforcement is in the gateway after the check, so a request
   field the app sends is overwritten or refused, never trusted:
   - `CreateInvite`: `network` pinned (`pin`, `authorize.go:549`), `ttl_seconds` capped at the
     lease's remaining life, and **`bootstrap` pinned to empty** (`p2p.proto:424`: empty is the
     network's own; a lease holder must not name a peer the invite would point the phone at),
     at most 3 invites, the invite id remembered as the lease's own. `pin` rewrites request
     fields only (`authorize.go:549-555`: string fields, not lists), so `bootstrap` is cleared
     by a small new helper beside it, with the same test.
   - `ListJoinRequests` and `WatchJoinRequests`: `pin` cannot filter an answer, so the helper
     adds **response filtering**: only rows whose invite id the lease made (`joinservice.go:27,40`
     return every row today), and **`compare_code` blanked in every row** (see step 4). The
     filter sits where the answer leaves the gateway, in the same place for the unary and the
     stream, and a stream that cannot be filtered is refused.
   - `RevokeInvite`: only an invite id the lease made.
   The lease check, the admit confirm and `pair.off` run under the **same reload mutex** as
   `RevokeInvite` (`service.go:268`), so a Reload cannot interleave with a lease check or an
   admit; a lease lookup in `Authorize` itself is **lock-free** (`Authorize` must not lock or
   allocate: an atomic pointer to an immutable lease table, swapped whole on approve, expire and
   off). Ending the lease on **sign-out has no hook today** (`SignOut`, `sessions.go:87`, ends
   the session and tells nobody): the code PR adds one hook there, and until it is built the
   lease ends at its 10 minutes or at `pair.off` only, which the code PR states and tests.
   **What survives:** leases are memory only, so a restart ends them; a signed invite does not
   end with a restart (the revoked set is a file beside the log, but an unrevoked invite is
   valid until its own expiry). On start the gateway therefore revokes every invite it recorded
   as a lease's own (the ids are kept in the same file as revokes), so an unscanned QR does not
   outlive the lease it was made under. After the lease has expired `RequestAdmit` is refused
   (`lease_expired`): the join request may still sit in the table, but an admit needs a lease
   to start it, so the app asks again and the owner approves again.
4. **Admit is a separate human act, per admit, and the owner types the digits.** The lease does
   not carry `AdmitMember`. Session plus a click is not enough: the lease holder has the invite,
   so it can be the joiner itself, under any name (`name` is untrusted, `p2p.proto:645`), and a
   click would admit it. What the owner can see and the app cannot is the phone's screen. So:
   - The app calls `RequestAdmit{peer_id, invite_id, signing_key}`. The gateway **refuses when
     no pending join request exists** for that peer and invite. (Today `AdmitMember` accepts an
     admit that matches no request, as a human act, `service.go:217,235`. That stays for a
     person with `network.admin`; the helper path never reaches it.)
   - The confirm screen shows: network name and id, peer id, `key_id`, device kind, the name as
     escaped untrusted text, the fixed role, the invite's expiry, the lease's device-flow code,
     and the request's age. It shows **no compare code**, and `ListJoinRequests` withholds it
     from the app (step 3), so the app cannot read it and have the owner "confirm" what it knows.
   - The owner **types the six digits shown on the phone** into the screen. The gateway compares
     them in constant time with the code it holds. A wrong entry counts against three tries for
     that request, then the request is dropped and the lease ends.
   - **The confirm is bound** to the peer id, the invite id, the `key_id` and the code, all
     stored with the request when the screen is drawn, and **re-checked at execute time**: a
     same-peer re-send replaces the request in the table (`pairing.go:296-310`: "the same peer
     sending again replaces its own earlier request"), so a request that changed between the
     screen and the confirm (other name, key or code, or gone) makes the confirm fail with
     `request_changed` and the owner starts again.
   - Execution goes through `Server.AdmitMember` (`service.go:205`), never `ops.Admit`
     directly: that is the only place that checks the revoked set, the changed signing key and
     the one-admit-per-request rule (`service.go:215-253`) and reloads the running node. The
     role is fixed, the invite and key come from the stored request, `expires` is the owner's
     (RFC 0050 step 5 will add a passkey assertion; until it is built the typed digits, an
     exact origin and a live session are the proof, and the limit is stated: a human who
     controls the owner's signed-in browser and the phone's screen). The app learns only ok.
     One confirm, one admit.
   - **`grant_key` and `grant_ttl_seconds`** (`p2p.proto:475,516,518`) belong to `AdmitMember`
     for a pre-shared-key network. The helper never takes them from the app: a network with a
     pre-shared key is refused by `RequestAdmit` in the first version (`unsupported`), a
     network without one has nothing to seal, and `grant_ttl_seconds` is the owner's field on
     the confirm screen if it is ever enabled.

### Rejected alternative: session plus an explicit click

The earlier draft let the owner confirm an admit with a click in a signed-in session. Rejected
by the 2026-12-12 review: a click proves a signed-in browser saw the request, not that the
request is the owner's phone. The lease holder holds the invite and its fingerprint and can
join its own device with any name, so the click admits an attacker whose request looks right;
a forged click from another localhost page (finding below) does the same with no human at all.
Typing the digits only the phone shows closes both. The cost is one more step for the owner;
the owner is asked to choose (question 2), and this section stays proposed until it does.

### What exists today for a cross-origin write (CORS, read 2026-12-12 on origin/main 3d4a71a6)

Checked because the review did not. Read, not run live.

- **No CORS anywhere.** `Access-Control` and `OPTIONS` appear in no file of `src/protocol`
  (grep, 2026-12-12). No response sets `Access-Control-Allow-*`, and nothing answers a
  preflight: an `OPTIONS` falls to the router (`http.go:255-265`) and gets 404 or 405 with no
  allow headers. So a page on another origin cannot read any HTTP answer, and a request that
  needs a preflight (`PUT`, `PATCH`, `DELETE`, a JSON content type, or a custom header such as
  the session header) is not sent.
- **A "simple" request needs no preflight, and is sent.** A cross-origin `POST` whose content
  type is `text/plain` (or a form type) goes out without a preflight and with cookies. The
  gateway does not ask for a JSON content type: the REST path reads the body whatever it is
  (`http.go:277`) and binds it as JSON (`transcode/bind.go:78-94`); JSON-RPC and MCP take any
  body that is valid JSON (`jsonrpc.go:70-80`). So `fetch(url, {method: "POST", body: json,
  credentials: "include", mode: "no-cors"})` from a page works as a write.
- **The cookie goes with it.** The session cookie is `SameSite=Strict` (`principal.go:177`), but
  "site" ignores the port: a page at `http://localhost:3000` is same-site with the gateway at
  `http://localhost:8080`, so the browser sends the cookie. (`127.0.0.1` against `localhost` is
  cross-site and is held back; the same host name on another port is not.)
- **The guard lets it through.** `LoopbackOrigin` accepts any loopback origin
  (`config.go:407`; use at `http.go:86`), the socket peer and Host are loopback, so the request
  is `SocketLocal`. `OwnOrigin` is applied to WebSocket upgrades only (`http.go:90`). No
  session-authenticated call checks `Origin` (`identity` reads it only for passkeys:
  `service.go:275,349`, `webauthn.go:226`).
- **Result:** the answer cannot be read, the write happens. That is a hole in the current code,
  not only in the future helper: while an owner is signed in on a loopback gateway, any page the
  owner's browser has open on another localhost port (a dev server, a local tool, a page that
  asks the browser to call a localhost address) can send a state-changing call, including
  `AdmitMember`, as the owner. It needs a loopback gateway with sign-in on, a signed-in
  browser, a hostile page on a loopback port, and the caller knowing the request shape. It is
  filed as its own issue and fix (the same exact-own-origin rule on every session-authenticated
  write and a required JSON content type), not left to the helper; the helper's rules in step 2
  are the part of it this design owns.

### What the helper can never do

Enforced in the gateway, not in the app, each with a test in the code PR:

- Never a role above the fixed one (`client`, question 3; never `bootstrap`, `relay`, `member`
  if `client` is chosen, a CA or guardian role, or `network.admin`); `AdmitMember`'s `roles` is
  overwritten, not validated.
- Never any identity rpc: no guardian, `RekeyCA`, `SignQuorumRequest`, grants, invites to the
  sign-in service, sessions, one-time codes.
- Never read or export a key. `CreateInvite` signs the invite with the network's CA key inside
  the gateway (that is existing behaviour); the helper signs nothing else and no response holds
  key material.
- Never another network than the one in the lease, and never a network the gateway does not run.
- Never revoke or remove a member, and never revoke an invite it did not make. Question 4: it
  may revoke its own invites only (recommended).
- Never change settings, never turn itself on, never extend or renew its own lease, never
  approve its own request (`ApprovePairing` is admin).
- Never admit without a fresh owner confirm for that exact peer, invite, key id and code, with the
  six digits typed by the owner, re-checked at execute time (step 4), and never through
  `ops.Admit` directly: only `Server.AdmitMember`.
- Never read the compare code (withheld from `ListJoinRequests` and `WatchJoinRequests`), and
  never see an invite that is not its own.
- Never name a bootstrap peer in an invite, and never take `grant_key` or `grant_ttl_seconds`.
- Never reach an rpc outside the list; every other call on a lease is `PermissionDenied` and
  journaled as `call.denied`.

### Audit

The existing journal (`audit/`, hash-chained, `journal.go:24-43`) and its person field. New
actions, one line each, target and reason only: `pair.request` (network id, client label cut to
64 bytes), `pair.approve` and `pair.deny` (the approving person, lease id), `pair.call` (lease
id, rpc name, network id, outcome; the existing `call.write` and `call.denied` rules otherwise),
`pair.admit_request` and `pair.admit` (peer id, invite id, key id, role, confirming person),
`pair.expire`, `pair.off` (leases and invites ended). Never in a line or a log: the invite, its
fingerprint, the app's secret or its hash, the join name, the compare code, a signing key, or
anything the app sends to the phone (items, answers, terminal content: those never pass this
helper). Reads (`ListJoinRequests`) are journaled as `pair.call` with a count, never the rows.
Refusals (wrong secret, expired lease, an rpc outside the list, a second pending request) are
journaled, but **capped per lease**: at most 20 refusal lines per lease (and per pending request
before there is a lease), then one `pair.refusals_capped` line with the count and nothing more
until the lease ends; a request that arrives from the app side with no lease is counted in memory
and journaled at most once a minute. The reason: the journal writes at most `journalRate` = 100
events a second and past it only counts (`journal.go:28-30,154-157`, an `audit.suppressed` line
after), so an app flooding refusals could push the owner's own `pair.approve` and `pair.admit`
lines into the suppressed count. **Owner-side events are exempt from suppression**: `pair.approve`,
`pair.deny`, `pair.admit` and `pair.off` are written even past the rate (the code PR adds a
class to `journal.note`, `journal.go:140`, that skips the `dropped++` branch, bounded because
only a signed-in owner session can raise them and each costs a confirm), and the test floods
refusals past 100 a second and then asserts the approve and admit lines are in the chain.

### Switched off

Setting `p2p.pairing_helper` (env `AHTO_P2P_PAIRING_HELPER`; the earlier name
`p2p.phone.pairing_helper` said phone, but the helper also covers a Mac that joins), beside
`p2p.phone` (`src/p2p/settings.go:62`), default off: the RFC rule is that every step ships off, and
it turns on only when `p2p.enabled` is on too. Off means `RequestPairing` answers
`Unimplemented` and nothing is stored. Turned off on a running gateway (a Reload): every pending
request and lease ends at once, and every invite the helper made is revoked by the gateway
itself (`RevokeInvite`'s file, written before the call answers), so an unscanned QR is dead.
A phone already admitted stays a member: removing a member is a separate owner act. Question 5
asks whether it should default on once reviewed.

### Terminal app joining as a Mac (the second point of #1580)

Not fixed by this design; a separate item. A Mac that joins with `JoinNetwork` never shows as a
join request with name, kind and compare code because `JoinNetworkRequest` has no name or
device kind and nothing calls `Node.Announce` (`src/p2p/join.go:264`). The fix is small and
independent: two optional request fields (`name`, `device_kind`) and the gateway calling
`Announce` when the joined network's node starts (the network starts at the next restart,
`p2p.proto` `JoinNetwork` comment, so the announce waits for it). The helper does not depend on
it: for a phone the join already carries all three. Until it is built, `RequestAdmit` for a
Mac is refused (`unsupported`): there is no phone screen and no compare code to type, so the
strict flow has nothing to check. A Mac is admitted by a person with `network.admin`, as today.

### Open questions for the owner

1. Approve in the web UI only (recommended), or also a Touch ID prompt in a small native helper?
2. Admit by the strict flow, the owner typing the six digits shown on the phone (recommended,
   this design), or by a click in a signed-in session (rejected by the review: the lease holder
   can be its own joiner and a click admits it; a forged click from another localhost page does
   the same)?
3. Role the phone is admitted as: `client` (recommended, least) or `member`?
4. May the helper revoke the invites it made (recommended), or none?
5. Default off until reviewed and live-proved (recommended), then on with `p2p.phone.enabled`?
6. Lease life 10 minutes and at most 3 invites (recommended), or shorter?
7. Fix the Mac join announce first (recommended: after the helper), or before?

### Not proven

Nothing ran. The UI surface for approval does not exist (`ui/app` has only the catalog entries
for the join request rpcs); the passkey step-up is RFC 0050 step 5. WebAuthn from a plain
`http://localhost` origin was not tried here.

## Decision

Pending the owner's answers at the top. Nothing is built.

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
  host; (b) the per-stream limiter is a second GCRA beside `connRate` (that one is atomic slots by IP);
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
- 2026-12-12: design of the local-owner helper for the pairing calls added (issue #1580, proposed; study 0083). Design only.
- 2026-12-12: revised after the independent security review (HOLD): device-flow code and deny cooldown, exact own-origin check and single-use token for approve and admit, typed six digits for admit through `Server.AdmitMember`, refusal cap and journal exemption for owner events, the other review items, and a CORS read of the current code (a simple cross-origin POST with the session cookie from another localhost port is accepted today).

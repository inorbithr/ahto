---
kind: study
number: 135
title: the phone stream refused a phone without a log line
status: done
date: 2026-12-20
public: true
summary: "Every refusal in Node.servePhone was a bare stream reset, so a paired phone that got no stream left nothing to say which gate shut it out. Each refusal now logs one rate-limited warning with the network, the phone's short peer id, the step and the reason. A failed phone dial also keeps its cause, with addresses removed."
---

## What was asked

Issue 1909 (PRD 0013, RFC 0052, ADR 0008): log one warning per refusal in the phone stream with the network, the short peer id, the step and the reason, never an address or key; log the first at once and then at most one line per minute per (peer, step), with a count of the ones left out; a test per refusal path and for the redial. A second ask, from the phone side: `DialPhoneResume` dropped the cause of a failed connect or stream open.

## What was found (2026-12-20, main at d7f703f8)

- `Node.servePhone` (`src/p2p/phonestream.go`) reset the stream with no line at: the admit gate (`phoneAdmit.allowed`), `PhoneHub.Open` returning nil, a failed hello read, a hello that did not decode, was not a hello or named another network, a failed `AttachResume`, the frame-size and rate checks in the loop, and `HandleFrame` returning false.
- A phone that is a connected peer and listed as paired got no stream and the gateway log was silent, so no gate could be named.
- `DialPhoneResume` (`src/p2p/phoneclient.go`) turned every `Connect` and `NewStream` failure into the bare `errPhoneDial`.
- Existing helpers: `src/internal/lru` is the bounded cache; the one-time logs in `keepGenesis` (sync.Once) and the `fails == 1` warn in `dialBootstrapPeers` are separate, per-process or per-peer-state forms of log-once, not a keyed rate limit; they stay as they are.

## What was decided

One helper, `phoneRefuse` (`src/p2p/phonerefuse.go`), called only on refusal paths. Its limiter is a mutex around an `lru.Cache` of (peer, step) pairs, 1024 entries, so a flood of peer ids cannot grow it. The first refusal logs at once; later ones inside `phoneRefuseWindow` (one minute) only count; the next line after the window carries `suppressed`. The accepted path calls nothing new.

Reasons are computed on the refusal path only: `phoneAdmit.why` says disabled, not named in the membership log, revoked or expired, not allowed by the gater, or not a live member; `PhoneHub.isPaired` separates "not on the paired list" from "no free slot" for `Open`; `helloRefusal` separates undecodable, not a hello and another network; `AttachResume` errors log their status message; `phoneGateReason` separates a second body field from a body the tag did not announce. Peers are logged by `ShortString`, never an address.

For the dial, `dialErr` keeps the cause: `errors.Is(err, errPhoneDial)` and the cause both hold, and the cause's text goes through `sanitizeDial`, which replaces multiaddrs and IP addresses with `<addr>`.

## What was built

`phonerefuse.go`, the calls in `servePhone`, `isPaired` in `phonelink.go`, `phoneRefused` on `Node`, and `dialErr(ctx, cause)` in `phoneclient.go`. Tests: `TestPhoneStreamRefusalsAreLogged` (nine refusal paths plus attach, one line each with step and reason, no full id or address, a redial inside the window logs nothing, the next line after the window says `suppressed`), `TestPhoneRefusalsAreBounded`, `TestPhoneDialErrorNamesTheCauseNotTheAddress`.

**Update (2026-12-20, issue #1911).** The per-peer limit does not bound the log when the caller changes its peer id each time: every new id logs once. The same limiter now also keeps, per step, a window start and a count (a fixed array under the existing lock, no allocation): at most `phoneRefuseStepCap` (20) lines per minute per step over all peers; the next allowed line of that step carries the count left out in `suppressed`. Test: `TestPhoneRefusalsAreCappedPerStep` (100 distinct ids at `admit` log 20; `open` keeps its own budget; after the window one line says `suppressed` 80).

## What stays unproven

- Not run against the gateway where the phone was seen; the first real line will name the gate.
- A revoke in the middle of a stream ends it inside `peerconn.Wrap` and is not logged here.
- A request refused with a reply (rate limit, bad request) is not a reset and stays as it was.

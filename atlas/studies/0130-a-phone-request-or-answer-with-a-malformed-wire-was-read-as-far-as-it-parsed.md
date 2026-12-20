---
kind: study
number: 130
title: a phone request or answer with a malformed wire was read as far as it parsed
status: done
date: 2026-12-19
public: true
summary: "PhoneHub.request and PhoneHub.answer read the id, text and item with scanFields, which stops at the first malformed field and keeps what it read, so a frame whose wire broke after those fields was relayed to the app (and an answer took a slot and moved the attest counter). Only artifact_comment refused a broken wire. Both now refuse a malformed wire for every kind, and a frame whose string fields are not valid UTF-8 (issue 1881)."
---

## What was asked

Fold the two protowire scans over a phone request into one walker (issue 1881; PRD 0013, RFC 0052, ADR 0008).

## What was found

- `src/p2p/phonelink.go` and `src/p2p/phonerequests.go` (origin/main 4d0af163, 2026-12-19): `scanFields` ignored the walk's failure. A request or answer whose wire broke after the id (a truncated tag, a length past the end, a varint over 10 bytes, an unclosed group) was still relayed, except for kind `artifact_comment`, whose own check refused it `bad_request`.
- For an answer the same read let a malformed frame take a pending slot, a per-item count, and an attest counter commit.
- A frame whose wire was valid but whose string fields (a request's text, an answer's answer_id) were not valid UTF-8 was also relayed and took a slot, though a decoder rejects it; the refusal frame echoing such an id could not be encoded, and `phoneFrame` dropped that error. An id over the cap was cut mid-rune.
- The new tests `TestPhoneRequestMalformedWireRefusedForEveryKind` and `TestPhoneAnswerMalformedWireTakesNothing` fail on that code and pass on the fix.

## What was decided

One walker (`walkFields`) reads the wire; `scanRequest` and `scanAnswer` read each frame in one walk and return its error. A request with a malformed wire is refused `bad_request` for every kind; an answer is refused `bad_frame`; both before any state changes. The same refusal applies when a string field is not valid UTF-8; a refusal echoes only a valid id, cut on a rune boundary, and `phoneFrame` logs an encoding error once. Other callers of `scanFields` (verification and extraction of fields from frames already accepted) keep the partial read: none of them needs the whole wire to be well formed.

## What was built

`walkFields`, `scanRequest`, `scanAnswer`, `echoID`, the refusals, and the tests above; `BenchmarkPhoneRequestForward` stays at 264 B/op, 2 allocs/op.

## What stays unproven

No phone or terminal app was involved; unit tests and a benchmark only.

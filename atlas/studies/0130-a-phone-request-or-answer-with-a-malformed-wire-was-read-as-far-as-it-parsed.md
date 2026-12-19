---
kind: study
number: 130
title: a phone request or answer with a malformed wire was read as far as it parsed
status: done
date: 2026-12-19
public: true
summary: "PhoneHub.request and PhoneHub.answer read the id, text and item with scanFields, which stops at the first malformed field and keeps what it read, so a frame whose wire broke after those fields was relayed to the app (and an answer took a slot and moved the attest counter). Only artifact_comment refused a broken wire. Both now refuse a malformed wire for every kind (issue 1881)."
---

## What was asked

Fold the two protowire scans over a phone request into one walker (issue 1881; PRD 0013, RFC 0052, ADR 0008).

## What was found

- `src/p2p/phonelink.go` and `src/p2p/phonerequests.go` (origin/main 4d0af163, 2026-12-19): `scanFields` ignored the walk's failure. A request or answer whose wire broke after the id (a truncated tag, a length past the end, a varint over 10 bytes, an unclosed group) was still relayed, except for kind `artifact_comment`, whose own check refused it `bad_request`.
- For an answer the same read let a malformed frame take a pending slot, a per-item count, and an attest counter commit.
- The new tests `TestPhoneRequestMalformedWireRefusedForEveryKind` and `TestPhoneAnswerMalformedWireTakesNothing` fail on that code and pass on the fix.

## What was decided

One walker (`walkFields`) reads the wire; `scanFieldsErr` returns its error. A request with a malformed wire is refused `bad_request` for every kind; an answer is refused `bad_frame`; both before any state changes. Other callers of `scanFields` (verification and extraction of fields from frames already accepted) keep the partial read: none of them needs the whole wire to be well formed.

## What was built

`walkFields`, `scanFieldsErr`, the two refusals, and the tests above; `BenchmarkPhoneRequestForward` stays at 264 B/op, 2 allocs/op.

## What stays unproven

No phone or terminal app was involved; unit tests and a benchmark only.

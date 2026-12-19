---
kind: study
number: 131
title: a phone frame was gated as one body kind and dispatched as another
status: done
date: 2026-12-19
public: true
summary: "PhoneFrame's body is a oneof, but the stream gate read only a frame's first tag while HandleFrame read every field and dispatched by a fixed priority, so a frame with two body fields was sized and rate-limited as one kind and acted on as another. The stream now enforces one body, the one its gate admitted, before dispatch."
---

## What was asked

Make a phone frame carry exactly one body, the one its gate admitted, so the size cap and rate limit that apply are those of the body that is acted on. Give a frame that holds only a sign-in (field 20) its own gate case.

## What was found (2026-12-19, main at 4d0af163)

- `src/p2p/phonestream.go` chose the cap and the rate limit from `frame[0]` alone (answer, request, push, attest, detail, terminal open and close). The request case was commented "field 17 and no other" but checked only the first two bytes.
- `src/p2p/phonelink.go` `HandleFrame` read every length-delimited field of the frame and dispatched by a fixed order: push, attest, sign-in, answer, request, detail, open, close. A frame carrying two body fields was therefore gated by the first and handled as the highest-priority one present.
- Tests that send such frames: a request behind a detail tag was handled as a request (no request budget charged); an answer behind a request tag was handled as an answer.
- Field 20 (sign-in) had no gate case, so a frame that started with it reset the stream: a sign-in alone never reached `signInFrame`.

## What was decided

A frame carries one body. The stream loop tells `HandleFrame` which field its gate admitted (`want`); a frame with any other length-delimited field, or with more than one, is refused by resetting the stream, as an unknown first tag already is. Sign-in gets its own case: tag `0xa2 0x01`, at most 4 KiB, charged to the same per-stream limiter as detail, push and attest. `HandleFrame` keeps its single pass over the frame; the dispatch switches on the one field found instead of on a priority.

## What was built

`HandleFrame(c, frame, want)` returns false for a second body or a body other than `want` (0 takes the frame's own first body field). The stream loop sets `want` in each gate case and resets the stream on false. New tests in `src/p2p/phone_frame_gate_test.go`; `BenchmarkPhoneHandleFrame` added. Cost: no new allocation; `BenchmarkPhoneAnswerForward`, `BenchmarkPhoneRequestForward`, `BenchmarkPhoneTerminalFrame` and `BenchmarkPhoneHandleFrame` are within noise of main.

## What stays unproven

Not run against a phone or a live gateway. The ping and hello gate cases drop the frame without dispatch, so a second body behind them never reaches `HandleFrame`.

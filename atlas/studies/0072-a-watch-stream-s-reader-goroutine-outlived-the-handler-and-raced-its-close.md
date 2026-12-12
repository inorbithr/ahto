---
kind: study
number: 72
title: A watch stream's reader goroutine outlived the handler and raced its Close
status: built
date: 2026-12-11
public: true
summary: "The REST/SSE writer (writeEvents) started a goroutine that calls Stream.Recv and could still be inside Recv when the handler returned and its deferred Stream.Close ran. Close reads fields Recv writes (err, items, done), so the race detector flagged it (seen in cli TestWatchRunSSEPlainHTTP1 on CI). writeEvents now cancels the call and waits for the reader to exit before it returns. The TestStreams SSE helper in src/source also failed on a legal ': heartbeat' comment frame and now skips comment frames."
---

Links: RFC 0002 (the gateway and its server-sent events, with the 2026-11-26 SSE addition), RFC 0033 (agent runs).

## What broke

CI check-full of a pull request failed with `WARNING: DATA RACE` while running the cli tests (TestWatchRunSSEPlainHTTP1), 2026-12-11. Evidence from that log, on main at fdcbbfd1:

- Read by the HTTP handler goroutine: `Stream.Close` (src/protocol/invoke.go, the `once.Do` body reads `s.err`, `s.items`), called by the `defer call.Close()` in `Gateway.rest` (src/protocol/http.go).
- Previous write by the reader goroutine started in `writeEvents` (src/protocol/http.go): `Stream.Recv` writes `s.done`, `s.err`, `s.items`.

`writeEvents` returned as soon as its client was gone or the stream ended, and only closed `done`; the reader goroutine could still be blocked in `call.Recv()` and finished that Recv after, or during, `Close`. This is a production bug (a plain data race on the call's own fields, harmless in effect but undefined by the Go memory model), not a test bug.

## The fix

`writeEvents` now, on return, closes `done`, cancels the call (so a Recv waiting on the backend returns) and waits for the reader goroutine to exit. Close then runs with no other goroutine inside the call. No lock was needed. The WebSocket relay (src/protocol/ws.go) reads in the handler goroutine and has no such goroutine.

TestStreams (src/source/streams_test.go): its `sse` helper split the body into frames and failed with `not an event: : heartbeat` on the keep-alive comment frame the server writes every 15 s (and ": open"), legal per RFC 0002 and TestStreamHeartbeat. Under `-race` a slow stream can cross that interval. The helper now skips comment frames, as `watchRoute` next to it already did. There was no second reader to fold: `sse` (whole body) and `watchRoute` (live) are two readers of different shapes in the same file, both now ignoring comments.

## Proved

src/protocol/protocol_test.go `TestStreamCloseAfterClientGone` fails under `-race` on the old code every time (reproduced 2026-12-11) and passes after. `go test -race -count=30` of TestStream*, TestStreams and TestWatchRunSSEPlainHTTP1 after the change. The original cli test did not reproduce locally in 120 runs before the change; the window is narrow.

## Not proven

The heartbeat failure of TestStreams was not reproduced before the change; its cause is read from the helper's code and the server's heartbeat.

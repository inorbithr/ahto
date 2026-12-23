---
kind: study
number: 150
title: A revoke can end a members sync before the peer writes
status: built
date: 2026-12-23
public: true
summary: "TestSyncStopsWhenRevokedMidExchange failed once in CI. The node ended the stream as it should, only earlier than the test expected. The test now accepts a stream the other node ended because the peer is no longer allowed, and nothing else."
---

# What was asked

Diagram: art-3736bf9d98bb27ea1f67 (artifacts/diagrams/a-revoke-in-the-middle-of-a-members-sync.json)

Issue #2039: `TestSyncStopsWhenRevokedMidExchange` (`src/p2p/members_test.go`) failed once in CI on 2026-12-23, on a pull request that changes nothing in `src/p2p`. The error was `stream reset (remote): code: 0x0`, where node b writes its head.

# What was found

- The test opens a sync from b to a, reads a's head, revokes b in a's log, lets b write, and expects b to read nothing.
- a asks its members policy before every read and write, and after every read (`src/internal/peerconn`, study 0049). After it sent its head, a starts to read what b holds.
- Usually a is already waiting in that read when the revoke lands. b's write then goes through, a asks again and resets the stream, and b reads nothing.
- When a has not started to read yet, the check before the read finds the revoke and resets the stream at once. b's write fails. That is the ending the test wants, one step earlier, and the test counted it as a failure.
- The product is right in both orders. Only the test was wrong.

# What was decided

b's failed write is accepted when a ended the stream because b is no longer allowed. There are two such errors: a stream reset by the other node, and a connection the other node closed with the code "gated", which is how a node closes a revoked peer (`cutConns`).

`errors.Is(err, network.ErrReset)` was not enough: libp2p's error for a closed connection matches it too, on either side, so a host that shut down would have passed the test.

Making a wait until it reads was not chosen: it needs a hook in the product for one test, and the early order is a real one.

What it cannot tell apart: a resets the stream with the same code when its exchange fails for another reason, such as its own time limit of 30 s. The stream's deadline in the test is 10 s, so that limit cannot be reached.

# What was built

`cutOff` in `src/p2p/members_test.go` names the two errors, and `TestSyncStopsWhenRevokedMidExchange` uses it for b's write. The read after a write that went through is as it was.

# Evidence

On 2026-12-23, on macOS. Each case ran five times, with files replaced for the run only (`go test -overlay`):

| Case | Result |
|---|---|
| The early order forced, the old test | fails 5 of 5, with the message of the red CI run |
| The early order forced, the new test | passes 5 of 5 |
| The stream's deadline is over before b writes | fails 5 of 5, `deadline exceeded` |
| b's own host is closed before b writes | fails 5 of 5, `connection closed (local)` |
| a's host is closed before b writes | fails 5 of 5, `connection closed (remote): code: 0x0` |
| a no longer asks its policy during a sync | fails 5 of 5, `a sent revoked b ... in the middle of a sync` |

The early order was forced with a wait of 100 ms before the check in `peerconn`'s `Read`, and one of 400 ms before b writes. The order did not come up by itself in 60 runs of the old test. The new test passes 60 runs with `-race`. All tests of `src/p2p` pass.

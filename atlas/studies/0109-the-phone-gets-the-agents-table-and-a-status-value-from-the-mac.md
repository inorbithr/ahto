---
kind: study
number: 109
title: The phone gets the agents table and a status value from the Mac
status: built
date: 2026-12-14
public: true
summary: "RFC 0052 step 8: PublishAgents and a new PublishStatus keep the last value of the one publisher, send it to the paired phones only, and drop it when the publisher's WatchLink ends. Off by default behind p2p.phone.agents. Terminals (step 9) are the next PR."
---

# What was asked

The phone app had only the Deck on real data. It asked for (a) the agents list (RFC 0052 step 8), (b) a status value kept as the last value like `ItemsUpdate`, and (c) read-only shared terminals (step 9). Push wake (RFC 0048) is not approved and not built.

# What was found

Read on 2026-12-14 against main `44cfa317`.

- The hub already ends a table with the publisher: `WatchAs` clears the item table when its watch ends (`src/p2p/phonelink.go`), and a second watcher ends the first with `ABORTED`. A takeover did not clear anything, which the RFC's extension needs for agents.
- The hub's `conns` are exactly the paired phones: `Attach` refuses a peer not on `paired_peers` and `Publish` drops one removed from it. So fan-out to `conns` is the scoping rule; a second person's phone never has a stream to receive on.
- `PhoneMaxFrame` is 128 KiB. 256 rows of the longest allowed fields are about 200 KiB, so a row count alone does not keep a table inside one frame; the writer resets a stream on a frame over it.
- The phone's words (`TerminalOpen`, `TerminalChunk`, `TerminalClose`, `StreamTerminal`) differ from the RFC's (`TerminalFrame`, `PushTerminalFrame`); the RFC's names are kept.

# What was decided

- A second setting, `p2p.phone.agents`, off by default and valid only with `p2p.phone.enabled`, gates both calls: names, projects and a status line are the person's data.
- Each value is kept as the encoded frame a phone gets: encoded once under the lock, queued as the same slice to every phone, resent as that slice to a phone that connects later, with no copy. An identical table is not sent twice.
- A takeover and the end of the stream clear agents and status and send each phone an empty one, before the next publisher publishes. A publish without a stream is `FAILED_PRECONDITION`.
- Text limits are in characters (a byte length under the limit is never over, so the common row skips the rune count). Errors name an index, never a value, and the code does not log: a test captures the log and the error texts and greps for the names.
- The status value is an opaque state word (snake case, at most 32 bytes) and one line (at most 160 characters), in the same pattern as `ItemsUpdate` and scoped the same way. It is recorded in RFC 0052.

# What was built

`proto/ahto/p2p/v1/phonelink.proto` (`PublishAgents`, `PublishStatus`, `PhoneAgent`, `AgentState`, `PhoneStatus`, `AgentsUpdate`, `StatusUpdate`, `PhoneFrame` 8 and 13), `src/p2p/phoneagents.go`, the hub and service hooks in `src/p2p/phonelink.go`, `Phone.Agents` in `src/p2p/settings.go`, `cli/p2p.go`, `.env.example`, regenerated sdk, `docs/grants.md`, api catalog.

Tests (`src/p2p/phoneagents_test.go`): a publish reaches the paired phone only, a phone off the list is refused and an unpinned one dropped; a later phone gets the last table and status; a takeover and the end of the stream send empty values and refuse later publishes; 256 rows pass and 257, a long field, an unset state, a repeated id and a table over one frame are refused; the setting gate; no name in any log line or error.

Benchmarks (Apple silicon, `-benchmem`, count 3, against main): the existing benches are unchanged (`PhoneItemsFanout/16` 1.1 to 1.3 us, 375 B, 5 allocs on both; `PhoneAnswerForward` about 250 ns, 304 B, 2 allocs on both; `PhoneFrameRead` about 170 ns, 512 B, 1 alloc on both). New: `PhoneAgentsFanout` 256 rows about 93 us and 16.5 KiB in 4 allocations for 1, 4 and 16 phones (one encode; the cost does not grow with phones); `PhoneAttachWithAgents` about 930 ns.

# What stays unproven

No live phone or Term was run; the stream path is covered through the hub only. Terminals (step 9a and 9b) are the next PR. A soak with a pprof heap is not part of this change (no long-lived object beyond two held frames, bounded at 128 KiB each).

---
kind: study
number: 75
title: A Reload or SIGHUP after stop() could start nodes nobody closes
status: built
date: 2026-12-12
public: true
summary: "stop() closed the nodes without the reload mutex, so a Reconfigure or SIGHUP after it started nodes nobody closed; Server.Close now sets a closed flag under the reload mutex, swaps in an empty list and drains, and Reload and Reconfigure fail after it. A psk restart leaks no goroutine (measured)."
---

# What broke

`cli/p2p.go` `stop()` cancelled the node context and closed `srv.Nodes()` without the reload mutex and without `Swap`/`Drain`. A `Reload` (SIGHUP, or a saving call through `Reconfigure`) that took the mutex after it could build and start nodes that no one closed (issue #1557, follow-up of #1544, RFC 0051 step 6b).

# Evidence

- Before: `stop()` read `r.m` and `r.srv.Nodes()` with no lock; the race test `TestReloadRacingStopLeavesNoNode` (`cli/p2p_reload_test.go`) found one more race of the same kind while building the fix: `close()` read `r.m` while `apply` wrote it (`-race`, 2026-12-12).
- Goroutines after a network restart (psk-file change through `Reload`, `TestReloadRestartGoroutines`, Apple M4 Pro, 2026-12-12): before 30, right after 10 restarts 31, after a 500 ms settle 30. `Node.Close` ends the node's `Start` goroutine; no leak, so nothing to fix there.
- `BenchmarkServerNode` baseline (`-count=6`): 7.1 to 11.3 ns/op, 0 B/op, 0 allocs/op.

# The fix

`Server.Close(max)` (`src/p2p/reload.go`): under the reload mutex it sets `closed`, swaps in an empty list and drains the nodes in parallel, then returns them for the caller to close. `Reload` and `Reconfigure` return `FAILED_PRECONDITION reload_failed` once closed, and `Reconfigure` does not run its change. `stop()` is once-only and `close()` takes the nodes from `Server.Close` before it closes the identity, so it no longer reads `r.m` while a reload writes it.

# Not proven

A real SIGHUP delivered by the OS during stop (the test calls `Reload`, the SIGHUP body); no Linux run.

## SIGHUP with P2P off (2026-12-23)

Diagram: art-2172cfb9fd24d8c6c3df (artifacts/diagrams/ahto-storage-gc-bundle-install-and-reload-signal.json)

With P2P off the gateway did not listen for `SIGHUP`, so the signal ended the process, also for a
gateway run as a service or in the background. A closed terminal sends the same signal to a
foreground `ahto serve`, and that one should still end: otherwise it would live on unseen, holding
the port and the lake. So with P2P off:

- the gateway has a terminal (stdin, stdout or stderr, asked through `ui.Terminal`): it does not
  listen, and `SIGHUP` ends it as before;
- it has none (service, container, `-b`): it logs one line that there is nothing to reload. There is
  no running copy of the settings a reload would replace (`never_share` is handed to the gateway
  only with a network).

The P2P-on path is as before. Both use one helper, `onHangup` in `cli/p2p.go`.

`TestServeBackground` sends the signal to a running gateway with P2P off and no terminal and checks
that it still answers. `TestHangupWithP2POff` checks both cases, with the terminal question stubbed.
A real terminal being closed was not tried. Not covered: a signal that arrives before the gateway has read its config or after it
began to stop. Windows has no `SIGHUP`.

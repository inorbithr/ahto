---
kind: study
number: 94
title: Four p2p tests failed under load because they raced a detach, a reconnect, a reset dial or a close
status: built
date: 2026-12-12
public: true
summary: "Under the race detector with two CPUs and four test binaries at once, TestPhoneStreamNoLeak, TestStrangerSoak and TestDHTFindsMembers failed on test races, not product faults; TestServerWatchPeers failed once and could not be reproduced alone."
---

# What was asked

Main CI was red twice from `src/p2p` tests under load (PRD 0013, RFC 0052, ADR 0008). Run the whole
package under load, list every test that fails even once, and decide for each whether the product
or the test is wrong.

# What was found

Method (2026-12-12, Mac): the package built with `-race`, four binaries at once, GOMAXPROCS=2,
`-test.count=8` each: 32 runs of the whole suite. Before the change:

| Test | Before (of 32) | After (of 32) | Cause | Wrong side |
| --- | --- | --- | --- | --- |
| TestStrangerSoak | 7 | 0 | `dial tcp ...: connection reset by peer` from the dial itself: a full accept queue refuses a stranger before the node sees it | test |
| TestPhoneStreamNoLeak | 3 (alone: 4 of 150) | 0 (alone: 0 of 150) | the test closes a stream and dials the next at once; the hub drops the closed stream on its own goroutine, so a slow detach leaves a third stream of the peer against `phoneMaxPerPeer` (2) and `Attach` refuses it (`ResourceExhausted`, stream reset) | test |
| TestDHTFindsMembers, step "c drops b" | 1 | 0 | after `ClosePeer(b)` the test polls once for "not connected"; B redials C in the gap and the state is never seen | test |
| TestServerWatchPeers | 1 | 0 | "b leaves" not seen within 10 s; 0 of 90 runs of this test alone under the same load | not determined |
| TestDHTFindsMembers, step "c reaches b through the dht after a stale address" | 0 (not reached in the failing run) | 2 | `connect` to B fails at once with only the stale address; the test fails on the first attempt by design | not determined |

The last row was hidden by the earlier failing step; the 2 of 32 failures are not changed here (the
test requires the first attempt to succeed, which is the property RFC 0052 relies on for a moved
phone link, so a retry would weaken it without knowing whether the DHT lookup or the test is at
fault).

The phone stream refusal is the per-peer cap working as designed (RFC 0052, make before break:
two streams at most). The hub releases a stream when its handler returns; nothing is held after.

# Decision

Fix the tests, leave the product. `TestPhoneStreamNoLeak` waits, with `testwait.Eventually` and the
hub's `Phones()` list, for the closed stream to detach before the next dial. `openStranger` counts
a reset or refused dial as a refusal (the outcome the test measures) instead of failing.
`TestDHTFindsMembers` repeats the cut inside its `Eventually`, as the later step of the same test
already does. `TestServerWatchPeers` is not changed: a guess would be a sleep.

# What was built

Test changes in `src/p2p/phonestream_test.go`, `keyed_test.go` and `dht_test.go`; failure counts
after the change are in the pull request.

# What stays unproven

The `TestServerWatchPeers` failure. It needs the whole suite running beside it, so a leftover from
another test is likely; no log line from the one failure says more.

# Later: a reserved port taken back (2026-12-16)

`TestMCPToolsChange` (`src/protocol`) reserves a port with `127.0.0.1:0`, closes it, and binds
it again later for a backend that comes up late. Under the full suite another test held that
port in between, and the bind failed with `address already in use` (seen in a pull request's
check-full the same day). The bind in `reflectionServerAt` now retries for up to five seconds;
a port taken for good still fails the test with the bind error.

# Addendum 2026-12-17: TestP2PMultiNode restart rebinds a port it no longer owns (issue 1796)

CI run 50098375140 (PR 1749, which does not touch p2p) failed `TestP2PMultiNode` with `timed out: b closes c` after libp2p logged `failed to listen`. The test already binds port 0 on the first start. The race is the restart of node a: it must listen where b and c last dialed it, so it rebinds the exact TCP and UDP ports it had, and another parallel test can take one of them in between. go-libp2p v0.52.0 (`swarm_listen.go`) only logs `listening failed` when some addresses bind and starts the node anyway, so `p2p.New` returned no error and the node came up without its QUIC or TCP address (the node-start API hides a partial bind; the product code is unchanged). Dial-ins then failed and the test waited 10 s on a state that could not come.

Change (test only): `loopNode.up` checks that every requested transport bound, fails the test at once with the error, and on a restart retries for 5 s before failing. Not reproduced on a failing run here: 60 runs with `-count=20` x3 under load on the Linux host all passed with the change (the old code was not run), so the cause is read from the code and the CI log, not shown by a red run. Other pre-picked-port helpers, left alone because they need the port before the node starts: `freePort` in `src/p2p/addrs_test.go` and the closure `freePort` in `cli/p2p_test.go`.

# Addendum 2026-12-17: the last pre-picked ports in p2p tests (issue 1800)

CI run 50113901454 (PR 1749, which does not touch p2p) failed `TestBootstrapLoopbackWithLANNode` with `dial to self attempted`. The test picked two ports with `freePort` (listen on 127.0.0.1:0, read the port, close) and gave them to the nodes; the node under test bound the bootstrap node's port in between, so the bootstrap address pointed back at the dialer. The same pre-pick existed as a `freePort` closure in `cli/p2p_test.go` (`TestP2PServeReloadsPeers`) and in `TestAnnounceOverridesListen` (Linux only).

Change (tests only; `Node.Self().Listen` already shows the bound address, so no product code moves):
- `TestBootstrapLoopbackWithLANNode` listens on `/ip4/0.0.0.0/tcp/0` and reads the port back with a new `tcpPort` helper after each node starts.
- `TestP2PServeReloadsPeers` writes `tcp/0` into the config and reads each network's port from `GET /v1/p2p/networks/{id}/self` once the service is up. The reload in that test rewrites the same config, so the networks keep their nodes and ports.
- `TestAnnounceOverridesListen` must put the listen port into the announced address before the node exists, so it is the one place that needs a fixed port. `startOnFixedPort` picks a port, starts the node, and retries with a new port for up to 5 s when nothing bound (libp2p starts a node that bound none of its addresses, so an empty listen set counts as a failed bind); then it fails the test with the bind error, as `loopNode.up` does from #1798.
- Both `freePort` helpers are gone.

Duplicates left: `loopNode.addr` (`cli/p2p_multinode_test.go`) and `addr` (`src/p2p/p2p_test.go`) both build a TCP listen address with the peer ID from `Self().Listen`. They sit in different packages, whose test files cannot be imported, and sharing them would mean an exported non-test helper, so they stay as two small copies. `bindError` stays in `cli` (it checks the requested transports; the p2p tests need the empty-set check only).

Proof: runs under load on the Linux host are in the pull request. Not reproduced from a red run here; the cause is read from the CI log and the code.

# Addendum 2026-12-17: TestRevokedWindowOpensNothingElse waited for the OS to tell a holding peer (issue 1795)

The issue read the line "the window lasted 2.0027s (bound 2s)" as a failed wall-clock bound. It is a `t.Logf`; the assertion is `bound-200ms <= d <= bound+2s` (1.8 s to 4 s), so 2.0027 s never failed it, and the code sets its own deadline (`RevokedNoticeTimeout`, `revoked.go`) with no injected clock in the package. The only failure was the next line, "the open phone stream: the stream stayed open": a separate cause, not a consequence of the timing.

Reproduced on the Mac, unloaded (2026-12-17): `go test -count=8 -run TestRevokedWindowOpensNothingElse` failed 3 of 8; the Linux host passed 288 of 288 (24 binaries at GOMAXPROCS=2, race) and 50 of 50. In a failing run the node's side was closed (`Connectedness` NotConnected, no connection to the peer) while the peer's side still showed one open TCP connection; it learned of the close about 28 s later (the yamux keep-alive), never within the 3 s `wantReset` allows. A matrix of 5 runs per case isolated the trigger: with the peer's notice handler holding the stream unread (the test's `held`, "takes it and never answers"), the peer was not told in 6 of 10 runs; without it, in 0 of 10, with or without a phone stream. The node's close completed (no goroutine stuck in a close); why a holding peer misses the TCP close on macOS was not found.

Decision: test fix. The test now asserts the node's own side of the open phone stream (the hub holds one before the revoke and none after the cut) instead of waiting on the peer's `Recv`, which measures the operating system. The product is unchanged. Not proven: whether libp2p or the OS keeps the close from a peer holding an unread stream (macOS only so far); a real revoked peer that holds the notice stream learns of the cut late, though the node refuses it everything meanwhile.

# Addendum 2026-12-17: TestParentProbes timed out starting ps under load (main run 50141242068)

Main CI on 5ea1dae1, a deploy-role change that does not touch `src/debug`, failed `TestParentProbes` in `src/debug/rewrite/toolexec` with `psComm ""` after 2.02 s. The probe helpers (`lsof`, `ps`) run under a 2 s `probeTimeout`. On a runner busy with the whole test job, starting `ps` took longer than that, so the probe returned empty. It was not wrong.

Decision: test fix. `probeTimeout` becomes a package var, and the test raises it to 30 s for its own run, then restores it. No test in the package runs in parallel. The test checks what the probes find, not how fast they answer. The production bound stays 2 s.

# Addendum 2026-12-23: saving read the network settings without the lock (issue 2029)

Diagram: art-308801e788618b5dd197 (artifacts/diagrams/network-settings-lock.json)

`TestRelayAddrsExported` failed in CI with a data race: the test cleared the bootstrap list under the
node's lock while `saveAddrs` copied the whole network settings without it. The product has the same
pair. `SetPeers` swaps the peer and bootstrap lists under the lock at a config reload, and four readers
did not take it: `saveAddrs`, `saveSeen`, the save of the membership log and `ReloadLog`. They only use
the network's name for a file name, so no wrong file was written.

They now read the settings through `Node.network()`, which takes the lock. The savers call it before
they take a lock of their own, so no new order of locks exists.

`TestSetPeersWhileSaving` fails under the race detector on the old code, in all four readers, and
passes on the new one, 3 of 3 together with the address, last-seen, reload and bootstrap tests.

# Addendum 2026-12-22: a revoked peer is told of the cut at once (issue 1812)

Diagram: art-647f36e0011af6f51ad3 (artifacts/diagrams/cutting-a-revoked-peer.json)

Asked: a revoked peer that waits on an open stream should learn of the cut at once, not at its keep-alive about 28 s later, the case the addendum on issue 1795 left open.

Found (macOS, libp2p v0.52.0, go-yamux v5.1.0, read from their source): `ClosePeer` closes a TCP connection without writing anything. The yamux session drops the raw connection first and resets its streams afterwards, so neither a GoAway nor a stream reset reaches the peer. The peer then depends on the operating system to report the closed connection, and on macOS it often does not notice until its own keep-alive. `Conn.CloseWithError` does write: yamux sends a GoAway before it closes, QUIC a CONNECTION_CLOSE with the code. Why macOS misses the plain close was not found.

Also found: `CloseWithError` waits for the write in progress. Against a peer that stopped reading, calling it in place held the cut for 14.5 s (3 of 3 runs), which is yamux's write timeout.

Decision: product fix. `Node.cut` replaces the three `ClosePeer` calls that enforce the membership log (`enforce`, `cutIfDenied`, `tellRevoked`). It closes each connection with `network.ConnGated` in a goroutine the node waits for at its own close, resets the node's side of every stream at once, and returns after at most `cutWait` (250 ms). A peer that does not read cannot delay its own cut, and what it held open here ends at once.

Known limit: a node that itself closes within about 15 s of cutting a peer that stopped reading waits for that write, up to the same write timeout. libp2p gives no handle on the raw connection to end it sooner.

Proof (macOS, 2026-12-22):
- `TestRevokedPeerLearnsOfTheCutAtOnce` (the peer's blocked `Recv` ends within a second) failed 7 of 10 runs before the change and passes 20 of 20 after it.
- `TestCutOfAPeerThatStoppedReadingIsNotDelayed` puts a proxy that stops reading between the two nodes: 20 of 20 pass, the cut taking 251 to 253 ms. With `CloseWithError` called in place it fails 3 of 3.
- The p2p, identity and CLI packages pass, and the revoke, cut and reservation tests pass 5 times under the race detector.

Not proven: Windows, and a live network between two machines.

## 2026-12-23: a fifth one, the bounds of the phone hub

`TestPhoneHubPendingAndResultBounds` failed once in CI with `pending = 63` (issue 2022). The hub keeps 64 events for the
app, and the phone's arrival is one of them. The test sent 64 answers without reading any, so with a reader that was
not scheduled meanwhile the last answer found no place and was refused as busy, as it should be.

- **Shown.** With a reader that waits 2 ms after the hello, the old test failed 5 times of 5 with `pending = 63`, and the
  new one passed 5 times of 5. Without the wait the old one failed once in 11,000 runs on a laptop.
- **Fixed.** The test reads up to each answer's event before it sends the next answer. The hub did not change.

Diagram: none (one test, no part changed)

# Addendum 2026-12-23: a dial that failed while the member connected (main run 51336278228)

Diagram: art-09e511b369ffd843e368 (artifacts/diagrams/dial-while-member-connects.json)

`TestDHTFindsMembers` failed once on main at "c reaches b through the dht after a stale address". This time the
product was wrong, in two places of `Node.connect`.

- **A failed dial to a member that is connected.** C dials B at an old address, and B connects to C while that dial
  runs. The dial fails, and the lookup that should bring B's new address answers from C's own memory, as B is
  connected. `connect` then said "all dials failed" with a working connection to B open, and the member waited out a
  retry time. Shown by printing the state at the failure: C connected to B, and only the old address known. `dial` now
  takes a peer that is connected after a failed dial as reached, and `connectOnce` still asks that connection for
  identify or a ping.
- **Two connects to one member at once.** `connect` closes every connection to a peer that seems to refuse this node
  and dials once more. Start, Publish and the background dials can name the same member at the same time: Start still
  dials the bootstrap peers when the log it got starts a background run. What one of them closed could be the
  connection the other just made, which gave "the peer closed the connection; this node is not on its list". One
  connect to a peer now runs at a time (`holdDial`).

**Proof.** The test under the race detector on a Linux server, 8 processes of 2 CPUs each at once:
17 of 3,200 runs failed before, and none of 4,000 with both changes. With the second change alone 10 of 3,200 failed.
`TestOneConnectPerMember` covers the second part by itself.

# Addendum 2026-12-24: a full queue that had one free place (main run 51597295867)

`TestPhoneRequestBusy` failed once on main with "the phone got no frame". The test fills the hub's queue to the app and
expects the next request to be refused as busy. Its fake app moves events to its own buffer. The test counted that
buffer and the queue, but not the one event the app holds between the two. When the app was slow, it took that event
only after the queue was filled, so the queue had one free place and the request was accepted.

- **Shown.** With an app that waits 2 ms for each event and a pause of 5 ms before the request, the old test failed 5
  times of 5 with the same message, and the new one never.
- **Fixed.** The test sends exactly as many events as the buffer, the one in the app's hand and the queue take. After
  the last one nothing moves. The hub did not change.

Diagram: none (one test, no part changed)

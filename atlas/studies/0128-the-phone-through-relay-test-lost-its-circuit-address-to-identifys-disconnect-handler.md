---
kind: study
number: 128
title: the phone-through-relay test lost its circuit address to identify's disconnect handler
status: done
date: 2026-12-19
public: true
summary: "TestPhoneReachesGatewayThroughRelayFromHello failed about 1 run in 200 at -cpu 8 under -race (issue 1882). When the last connection to a peer closes, libp2p identify re-adds the addresses it saw and deletes every address with the temporary TTL, in the background; it could run after the test had added the circuit address, which left only the address nobody listens on. The test now stores the circuit address with a longer TTL. The code under test is not at fault."
---

## What was asked

Find the race or timing assumption behind the one failure of `TestPhoneReachesGatewayThroughRelayFromHello` (issue 1882, 2026-12-19) and make the test deterministic (PRD 0017, RFC 0014, ADR 0062). Study 0125 and PR 1863 fixed another p2p test race of the same family.

## What was found

- Reproduction: `go test -race -p 4 -cpu 8 -count=200` failed 3 of 200 runs (1.5 percent); `-cpu 1` and `-cpu 2` passed 200 of 200 each. The failure is always `the phone did not reach the gateway through the relay: p2p: the phone stream could not be opened`, 0.16 to 0.19 s into the test.
- A temporary log of the second dial's own error showed two shapes: `all dials failed` with only `/ip4/127.0.0.1/tcp/1` tried (nat's announced address, nothing listens there), and `no addresses`. In both the circuit address handed to `DialPhone` was gone from the phone host's peerstore afterwards, while the node's dial filter allowed it. A temporary event log showed identify had finished before the close, and that the host's disconnect notification arrived after the test had already cleared the addresses.
- Cause, from go-libp2p v0.52 `p2p/protocol/identify/id.go` (`netNotifiee.Disconnected`, lines 1038 to 1073): when the last connection to a peer closes, identify takes a snapshot of the peer's addresses, re-adds it with the recently-connected TTL and then calls `UpdateAddrs(peer, TempAddrTTL, 0)`, which deletes every address with the temporary TTL. It runs in the background, after `ClosePeer` returns. `DialPhone` adds the circuit address with exactly that TTL. With several cores the handler could run after the test's `ClearAddrs` and `AddAddrs`: it re-added the announced address from its earlier snapshot and deleted the circuit address.
- No code under test is involved: the hello, the relay list and the dial are correct, and a real phone does not clear its addresses and redial in the same millisecond. `src/p2p/phonerequests.go` and `phoneartifact_test.go` were not touched.
- Two attempts that did not remove it: waiting for the node's member-dial run to end (3 failures in 600 runs afterwards) and waiting for `IdentifyWait` on the connections before closing them (3 failures in about 1000), because identify had already finished; the failing step is its disconnect handler.

## What was decided

The test stores the circuit address with a one-hour TTL before the dial, as a phone that kept the relay address from the hello would. The handler can no longer delete it, whatever the order; the re-added announced address only costs one refused dial next to it.

## What was built

`src/p2p/phonerelays_test.go`: one `AddAddr` with the reason in a comment.

## What stays unproven

The identify mechanism is shown by the dial error (the circuit address missing from the peerstore, the filter allowing it) and by the failure rate before and after, not by a trace of the identify write itself. The numbers are from one Mac; Linux CI is the arbiter.

## Note (2026-12-20, issue 1904): a fresh dial right after a drop

The same disconnect handler can remove the temporary-TTL addresses of a peer whose last connection just closed. The bootstrap retry added for issue 1904 (Study 0134) dials a dropped bootstrap peer from its configured address (`bootstrapInfos`), which the peerstore handling does not touch, and waits at least 30 s after a failure, so it does not meet this race. A caller that dials a peer within milliseconds of a drop, using only addresses stored with the temporary TTL, still can.

## Note (2026-12-20, issues 1843 and 1839): three more flakes of the same kind

- `TestRelayLimitsEnforced` (issue 1839) failed on its second `Connect`: the first circuit ended at its byte limit, identify's disconnect handler dropped the temporary-TTL circuit address that `Connect` had stored, and only nat's announced `/ip4/127.0.0.1/tcp/1` was left (refused, as the issue's error showed). The test now pins the circuit address for an hour before that dial, as above. The wait on the real listen address the issue suggested was not the cause: the address was right, it was gone from the peerstore. The 2 s sleep that follows is the duration limit itself and stays.
- `TestReloadStartsRestartsAndFails` (issue 1839): the wait "the watches registered" held when four nodes ran, which was already so, so the restart could swap `delta` out before its `WatchPeers` found the node (`NotFound`). The watch stream now records its first `Send`, which happens after registration, and the test waits on that with `testwait.Eventually`. The `address already in use` log line comes from the restart's listen retries (`restartBackoff`) and was not the cause.
- `TestFindActivityMatchGit/derived=true` (issue 1843): the fixtures sent every request through `http.DefaultClient`, and `httptest.Server.Close` of any parallel test closes the idle connections of `http.DefaultTransport`, which breaks a request that just took one (`http: CloseIdleConnections called`). The source fixtures now use their own client and transport (`fixtureClient`).
- Not proven: the flakes were seen on CI only, rarely; the runs in the PR show no failure after the fix, not that the rate is zero. Other packages that use `http.DefaultClient` next to an `httptest` server (not searched) can still hit the third cause.

## Note (2026-12-22, issues 1942 and 1959): two waits that assumed an order

Diagram: art-741f6a8eb0adee9f6dec

- `TestPhoneFrameRequestAfterDetailIsRefused` (issue 1942) writes three frames with two bodies each. The node resets the stream on the first, so the second or third write can fail with `stream reset (remote)`, which the test treated as fatal. A 200 ms sleep between the writes made it fail 5 of 5. Only the first write must succeed now. The end check uses `wantReset`, so a stream left open fails; the old check took a read that found nothing as a close.
- `TestRelayReservationRenewedAfterLinkDrops` (issue 1959) first waited for the relay's reservation count. The relay counts a reservation before it writes the answer (go-libp2p v0.52.0, `p2p/protocol/circuitv2/relay/relay.go`, `handleReserve`, lines 229 and 248). Closing nat's connections in that gap fails the request, and AutoRelay then backs that relay off for one minute (`src/p2p/relay.go`, `WithBackoff(time.Minute)`), longer than the 10 s wait. The log of CI job 157057515282 (2026-12-21) shows `p2p: relay reservation refused` with `error reading reservation response message`, then the failure at `relay_test.go:205` after 20.14 s. Delaying the relay's answer by 300 ms reproduced the same failure 3 of 3.
- The same test had a second, thin margin: after a held reservation drops, the next one is asked for at AutoRelay's next call to the peer source, up to 10 s later (`WithMinInterval`), which equals the wait. Five runs on unchanged code took 10.08 to 10.13 s each.
- The test now waits until nat itself holds the relay, hides the relay from AutoRelay while the link is down, and asks every 200 ms. The candidate age is set to the same value, because AutoRelay's periodic call can otherwise pause for up to about a minute when a request outlasts the interval (`p2p/host/autorelay/relay_finder.go`, `runScheduledWork`); without it the delayed runs still failed.
- The product is not at fault: a node renews within about 10 s of losing a held reservation. A link that drops while a request is in flight costs the one-minute backoff, as configured.
- After the fix: 50 of 50 (issue 1942) and 300 of 300 (issue 1959), 30 of 30 each with `-race` and with `-cpu 1`, on one Mac; 5 of 5 for each delay shape. Not proven: the rate on Linux CI.

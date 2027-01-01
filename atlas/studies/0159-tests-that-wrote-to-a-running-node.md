---
kind: study
number: 159
title: Tests that wrote to a running p2p node with no lock
status: built
date: 2027-01-01
public: true
summary: "Three p2p tests wrote fields of a node that was already running, with no lock. The race detector fails each of them once a background run reaches the field. Each now takes the lock or the place of the reader. Tests only."
---

## What was asked

Two p2p tests set the bootstrap retry wait of a started node with no lock, while the node's
dial loop reads it. Prove whether that is a data race, repair the tests only, and look for
more writes of the same kind in `src/p2p`.

Diagram: art-5fa4e5ca27c0b7e0b18f (artifacts/diagrams/p2p-tests-writing-fields-of-a-running-node.json)

## What was found (2027-01-01, main at 662ae086)

The dial loop reads `bootMin` under `nd.mu` (`src/p2p/dht.go:248-249`). A node with a
membership log also runs an expire tick every `EnforceEvery` (30 s), which settles pairing
requests and starts the dial loop (`src/p2p/node.go`, `expire` and `enforce`). A test that
lasts longer than a tick, as on a busy machine, shares the node with that run.

Each test ran under `-race` with a probe put in a copy of the file through `go test
-overlay`, so no file of the repository changed for it.

| Test (line on main) | Write | Probe | Unrepaired |
|---|---|---|---|
| `TestRelayReservationRenewedAfterLinkDrops` (`relay_test.go:224`) | `nat.bootMin` | an unreachable bootstrap peer added under `mu`, one dial loop run, 1 s wait | 1 data race: the write against the read at `dht.go:248` |
| `TestAdmitMemberChecksThePendingRequest`, after expiry (`admit_pending_test.go:75`) | `pair.now` | 31 s wait | 1 data race: the write against `pairing.go:537`, reached from the expire tick |
| `TestDialSkipsClientMember` (`dht_test.go`) | `lg`, `tried` | 31 s wait | 1 data race on `lg`, and the test fails: the tick's run had already logged the skip, so the test's own log held no line for the phone |
| `TestBootstrapRetriedAfterStart` (`p2p_test.go:623`) | `bootMin` | 31 s wait | passes, no race |

For the relay test a wait alone does not make the race: the read happens only after a
bootstrap dial failed in a background run, so the probe injects that failure.

`TestBootstrapRetriedAfterStart` cannot race. Its node is made but not started at the write,
and its network has no membership log, so no expire tick runs. Every reader of the field is
started by `Start`, after the write. The test is unchanged.

## What was decided

- A field that has a lock is written under that lock (`nd.mu`, `pair.mu`).
- `lg` has no lock, and `tried` and `skipped` belong to the dial loop, whose runs never
  overlap. The dial test therefore claims `nd.dialing` before it writes them, so the loop
  cannot run beside the test, and forgets what an earlier run noted.
- No product code changes.

## What was built

Three test files: `src/p2p/relay_test.go`, `src/p2p/admit_pending_test.go`,
`src/p2p/dht_test.go`. With the same probes and `-race -count=3`, the three repaired tests
and the unchanged fourth pass 3 of 3 with no data race. Claiming the loop alone was not
enough for the dial test: it then failed 3 of 3 on the missing skip line, until it also
reset `skipped`. Without probes the four tests pass `-race -count=3`, and `golangci-lint`
reports no issue on `./src/p2p/...`.

## What stays unproven

- Not run on Linux, and not run as the whole `src/p2p` package under load.
- Other writes to a running node in these tests were read, not run, and left as they are,
  because no reader was found that can meet the write: `nc.h` in `p2p_test.go:442`,
  `na.g.secured` in `members_test.go:647`, `pair.lim.now` and `pair.lim.perIP` in
  `join_test.go:112` and `joinlimit_test.go:159`, and `pair.redial` in `join_test.go:738`.
- The `now` fields of the phone hub in the phone tests were not examined.

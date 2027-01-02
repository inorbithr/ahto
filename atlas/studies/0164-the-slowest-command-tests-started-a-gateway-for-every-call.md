---
kind: study
number: 164
title: The slowest command tests started a gateway for every call
status: built
date: 2027-01-02
public: true
summary: "The package cli came close to the 20 minutes go test gives one package, and passed them once. Six of its 476 tests took a fifth of its time, mostly in starts of test gateways and in compiling one module again. They now share what they start. Tests only."
---

## What was asked

Main's full check failed on 1 January 2027 because `cli` ran for 1,202 s, and `go test` stops a
package after 20 minutes (#2186). Find the slowest tests of the package and shorten them, without
one check less.

Diagram: art-3e627b025aa988b8ec43 (artifacts/diagrams/the-slowest-cli-tests-what-they-share.json)

## What was found (2027-01-02, main at 681dce57)

The whole package with the race detector and four processors on a Mac: 476 tests, 344 s, none
beside another. On GitHub's machines it took 525 to 1,202 s in 27 runs of 1 and 2 January. The six slowest tests
took 69.6 s together:

| Test | Seconds | Where they go |
|---|---|---|
| `TestRestartGatewayCallerCheck` | 21.8 | 24 gateways, one for every call, about 0.9 s each |
| `TestQuerySchemaListsDerivedTables` | 13.2 | the same 2 to 3 MB module compiled twice |
| `TestCheckAffectedNotSure` | 9.8 | two crawls, then 29 runs of the command |
| `TestRemoteFunctionTestNeedsToken` | 8.5 | 5.8 s before its first call, mostly the same module compiled again |
| `TestRemoteWritesAllowed` | 8.4 | 10 gateways for 9 cases and a read |
| `TestP2PCACheckpoint` | 7.8 | 3 authority nodes, 2.3 to 3.3 s each |

None of them waits for a fixed time. They pay for starts.

## What was decided

- Cases share what is slow to start when nothing of one case can reach the next, or when it can be
  undone. Where a call takes effect, the test undoes it and first checks that nothing is in effect,
  so a leak from one call to the next fails the test.
- No case, operation or way to call is left out.
- The tests stay one after the other: most set variables of the environment, which `go test` does
  not allow beside other tests.

## What was built

Six test files in `cli`, no product code:

- The restart check starts one gateway per case, 4 in place of 24. An armed restart is waited for
  and reset, a saved settings file is removed.
- The remote writes: cases side by side with the same settings and caller share a gateway, 6 in
  place of 10. The read that must not be refused is now asked of all six.
- One folder of compiled modules for the package, as `src/function` has one. The module compiles
  once for two tests.
- The not-sure cases are committed before the one crawl.
- The two checkpoint cases without the CA key share a node. The refusal also checks that the log
  did not grow.

## What it gives

| Test | Before, s | Now, s |
|---|---|---|
| `TestRestartGatewayCallerCheck` | 21.8 | 5.4 |
| `TestQuerySchemaListsDerivedTables` | 13.2 | 14.3 |
| `TestCheckAffectedNotSure` | 9.8 | 9.3 |
| `TestRemoteFunctionTestNeedsToken` | 8.5 | 3.2 |
| `TestRemoteWritesAllowed` | 8.4 | 6.0 |
| `TestP2PCACheckpoint` | 7.8 | 5.5 |
| Together | 69.6 | 43.6 |

Both with the race detector on the same Mac, but not at the same hour and not on a quiet machine, and "now" is a run of these six with other tests of the package.
Read it as a size, not as a measurement. The schema test runs before the other one that needs the module, so it still pays for compiling it; the other no longer does.

## Proof

- Nine faults planted one at a time, each red in the test meant for it: a check left open, forged headers let in, a missing token let in, a read refused, a module's description not read, the derived tables left out, a sure answer where none is, the CA key not asked for, a draft not committed. Without a fault the same build is green.
- The control found a mistake of this change: a comma in a new test name came into its temporary folder, and the tests' own command splits `--config` at commas. The name has none now. `ahto` itself does not split there.
- With the sign-in change of #2194 (`-race`): 60 tests passed, 0 failed, 0 skipped.
- In a random order, that order twice in one process (`-shuffle=on -count=2 -race`): every changed test passed both times, no race, nothing skipped.
- `go vet` and `golangci-lint` on `./cli`: clean.

## What stays unproven

- How much GitHub's machines gain: read it from the run of the pull request.
- `derive.Run` compiles the module once more in `TestQuerySchemaListsDerivedTables`. It takes no
  folder for compiled modules, and that is product code, so it is left as it is.

## Follow-ups

- The limit of a package is 30 minutes since #2195. The package still grows with each feature, so
  the lasting repair is to run it in two parts. #2186.

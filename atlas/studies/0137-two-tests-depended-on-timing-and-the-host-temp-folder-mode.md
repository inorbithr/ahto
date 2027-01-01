---
kind: study
number: 137
title: Two tests depended on timing and on the host's temporary folder mode
status: built
date: 2026-12-20
public: true
summary: "TestInviteCodeTriesRace only sometimes hit the burn-during-an-in-flight-right-code order, and TestAskVerifyCommand failed on a host whose temporary folder is group-writable; the first now holds the right code at a test hook, the second keeps its good-path keys file in its own 0700 folder."
---

# What was asked

Issue 1837: make `TestInviteCodeTriesRace` catch a missing admit flag in the try reservation every time, not 4 runs out of 5. Issue 1835: make `TestAskVerifyCommand` independent of the mode of the host's temporary folder (PRD 0017, RFC 0014, ADR 0062). Both are test-only fixes; the code under test is correct.

# What was found

- `TestInviteCodeTriesRace` (`src/identity/invite_share_test.go`) started 20 wrong codes and one right code behind one start channel and looked at the end state. Whether the right code was between its compare and its admission when the wrong codes ran depended on scheduling, and a failing order needed the wrong codes to run after the admission. With the `m.Admit` check removed from the try reservation in `redeemCode` (`src/identity/invites.go`) the old test failed 4 runs of 5 (issue 1837, 2026-12-18).
- `TestAskVerifyCommand` (`cli/ask_test.go`) put the keys file directly in `t.TempDir()`. `ReadTrustFile` refuses a keys file whose parent folder group or others can write, so the good path failed under a 0775 `TMPDIR` (issue 1835, 2026-12-18). The refusal is correct.

# What was decided

- A nil-checked test hook, `Service.codePause`, is called for a right code twice: after the compare and after the admission is recorded. The test holds the right code at one point per sub-test while the 20 wrong codes run to the end, then releases it. Held after the compare, the wrong codes burn the invite and the right code must be refused; held after the admission, the wrong codes must be refused without a try and the right code must join. Both orders now happen on every run. This is the one production line group of the change; it is nil outside tests and sits on the right-code path only, not on the wrong-code path.
- The keys file of the good path moves into a 0700 folder made inside `t.TempDir()`. The refusal cases stay as they were.

# What was built

`src/identity/service.go` (the hook field), `src/identity/invites.go` (two nil-checked calls), `src/identity/invite_share_test.go` (the test), `cli/ask_test.go` (the folder).

# Evidence (2026-12-20, one Mac)

- `TestInviteCodeTriesRace -count=50` passes; with `-race -count=10` it passes. With `m.Admit` removed from the reservation line the test fails on every run (10 of 10).
- `TestAskVerifyCommand -count=50` passes, and passes under a 0775 `TMPDIR`.

# What stays unproven

The hook proves the two orderings of one right code against the wrong ones; interleavings inside the metadata file write are not covered. Linux CI is the arbiter.

# Addendum 2026-12-23: a ratio of two times on a starved machine

Diagram: none (tests, no part changed)

`TestTablesOfManyItems` failed once in CI and once on a busy laptop: four times the items took 13.9 times as long. Measured on
a Linux server, the parse of one line of 25,000 to 400,000 items takes 0.16 to 2.4 s, exactly in step with the size, also with
eight processes at once. In the CI run all three tries of the larger size were slow and the smaller one was not: the test
timed three of one size, then three of the other. Now `TimeFitsSize` times both sizes in turn, keeps the shortest of each and
goes on for up to eight rounds until the ratio fits. The shortest times only get nearer to the true ones, so more rounds do
not hide a parse that looks through everything for each item. The two tests that compared times use it.

# Addendum 2026-12-23: the port of a closed server was given to the next one

Diagram: art-8830fe0fcd673b0987c0 (artifacts/diagrams/dead-server-port.json)

`TestTestMCPServer` failed once in CI (issue 2031) with `dead: ok:true tool_count:1`. The test made a "dead" server by
closing one, and then started the next. The system may give the next server the same port, and then the
dead address answers. `cli/identity_test.go`, `src/agenttap/tap_test.go` and
`src/objstore/multipart_test.go` had the same pattern.

All four now use `127.0.0.1:1`, which nobody serves, as many other tests do.

# Addendum 2026-12-23: a step and its own parts were added up

Diagram: none (one test, no part changed)

`TestHeadLoadStepsLogged` failed once in CI: the whole load took 193 ms, "below the sum of the steps" of 202 ms. The steps
`rust_lock_wait`, `rust_count` and `rust_derive` are parts of the step `rust` (`src/query/rustmod.go`), so their time was
added twice. The rest of the load is usually longer than that and hid it. The test now leaves the parts out of the sum. The
product did not change.

# Addendum 2026-12-23: a frame the phone already has still counted as queued

Diagram: none (one test, no part changed)

`TestPhoneStreamTerminals` failed once in CI: the second of two frames was refused with `TERMINAL_END_SLOW`.
Two terminal frames may be in flight for a phone, and the writer counts a frame out after it has written it.
On a busy machine the phone had the refusal from the step before while it still counted, so the first frame
was the second in flight and the next one was refused. With the writer held up by 50 ms before it counts,
the old test fails with that text in the first run and the new one passes ten of ten.

The test now waits for the first frame before it pushes the second. That a refusal counts against the
frames of another view of the same phone is a fault of its own and is fixed apart from this.

# Addendum 2026-12-23: a request that compiled a module met the limit of one call

Diagram: none (one test, no part changed)

`TestRemoteFunctionTestNeedsToken/not_public` failed again in CI (issue 1668) with `504 deadline_exceeded`, on a pull
request that changes no Go file. The call that must succeed uploads a Go module of 2 to 3 MB, and the gateway compiled it
inside the request. With the race detector on a slow runner (the `cli` package took 1,053 s there, 561 to 796 s in three
green runs of the same day) that took longer than the 30 s one call may take.

How long a compile takes is not what the test is about, so it now compiles the module first, with no limit, in the folder
where the gateway keeps compiled modules, and the request only loads it. The gateway's limit is unchanged, and the call
without the token must still be refused with 403. The test logs how long the call took.

Measured on a laptop with both builds held to the slow cores (`GOMAXPROCS=2`, background priority, race detector), ten runs
each, side by side: the call took 24.9 to 56.1 s before, and four of ten runs failed with that text; it takes 1.2 to 2.5 s
now, and all ten pass.

# Addendum 2026-12-24: a test that searched a program for two words

Diagram: none (one test, no part changed)

Main's check failed at 530c14de in `install:test` with "--force did not replace the unreadable one"; the
other 45 checks passed. The installer had replaced the file. `scripts/install-test.sh` decided that by
searching the installed `ahto` for `exit 7`, the text of its own stub. The program carries the web app when
`ui/app/dist` was built before it (`scripts/lib/webui-sync.sh`), the web app carries the docs, and
`docs/development.md` says "exit 75". The checks run side by side: in that run three of them had copied the
web app in before this test built its program. In a run with another order the test passes.

Reproduced on one Mac at 530c14de: a program without the web app does not hold the text and the old test
passes, a program with it holds the text on 4 lines and the old test fails with the same message. A Linux
build without the web app passes too.

The line above it, "an unreadable ahto was replaced", had the same fault the other way round: with the web
app in the program it would have passed on a replaced file. Both now compare whole files with `cmp`: the
stub before, the real program after. No other script in `scripts/` searches a built `ahto` for a word.

A pull request did not show it because `install:test` runs only when its own six inputs change. That stays:
the result no longer depends on what the program contains.

# Addendum 2026-12-24: the Swift chain test was too big for its runner

Diagram: none (one test, no part changed)

`TestSwiftLongChain` parses a chain of 60,000 calls and one of 240,000 and fails when the second takes more than nine
times as long. In `test:noir` it went red twice: 11.7 times, then 13.4 times (1.26 s and 16.89 s). Both runs were of
one pull request that changes nothing in the parser, and the test passed in the other test step of the same runs.

**Is the parser at fault? No.** On a Linux server with the race detector, best of three:

| Calls | Time | Bytes per call |
| --- | --- | --- |
| 60,000 | 0.96 s | 2,039 |
| 120,000 | 1.86 s | 2,043 |
| 240,000 | 3.90 s | 2,035 |
| 480,000 | 8.40 s | 2,021 |

Two processors and a memory limit of 1.5 GB give the same, and so does JavaScript. The test itself holds 3.3 GB at its
peak with the race detector, on a runner that compiles other packages beside it. That this shortage made the large
size slow is the likely cause and not proven: the runner's memory was not recorded.

**What it did not see.** What makes such a chain slow is a look at the text before each call, which holds all calls
before it. `maxReceiver` stops that look at 1,024 bytes. With names of one letter there is little text to look at, so
a chain of 15,000 and 60,000 calls passes with the limit taken out.

**Changed.** The called name has 200 letters, and the chain 4,000 and 16,000 calls. The test uses `TimeFitsSize`, as
its neighbours do, which times both sizes again on a busy machine; its own copy of that is gone. The factor nine stays.
`TestSwiftDeepChain` keeps a chain of 60,000 calls, without a clock.
A fast search through the text is still too quick for the clock (7.6 times), so the test also asks `receiver` for its limit.

| | before | now |
| --- | --- | --- |
| Time, race detector, two processors | 14.4 s | 0.6 s |
| Peak memory | 3.3 GB | 0.35 GB |
| Beside four busy loops on the same two processors | not run | 5 of 5 pass |
| `maxReceiver` taken out | not run | fails |

# Addendum 2026-12-24: tests of growth count their own processor time

Diagram: none (one test helper, no part changed)

**Asked.** Two more pull requests went red in `test:noir` on tests they do not touch: `TestRustGlobsOfManyScopes` (13.0
times, 537 ms and 7.0 s) and `TestSwiftDeepTypeUses` (11.5 times, 65 ms and 743 ms). With the Swift chain that makes three
tests of one kind in one day. All use `TimeFitsSize`, which fails when four times the size takes more than nine times as long.

**Is the parser at fault? No.** The Rust shape takes 2.0 to 2.3 microseconds a call from 20,000 to 160,000 calls, on a
quiet machine and on one slowed down on purpose.

**Cause.** The helper read the clock on the wall. The runner has few processors and runs several test programs at once. A run of
65 ms finds a quiet moment in eight rounds, and one of 743 ms does not, so only the large size carries the neighbours. That is
the same picture as a bend. It is read from the numbers: what else ran in those seconds was not recorded. The addendum above
gave memory as the likely cause for the Swift chain; this fits all three.

**Changed.** `OwnTime` in `src/parse/clock_unix_test.go` reads the processor time of the test's own thread, and the four users
of `TimeFitsSize` time their parse with it. The factor of nine stays, no test is skipped, and no size changed. On a system with no
such clock it is the clock on the wall, as before.

**Measured.** The four tests with the race detector on 4 cores of a Linux server, beside two more runs of the whole suite, 20
times each way, 300 factors each: median 4.1 before and now, highest 9.0 before and 6.7 now. None went red, the old ones
neither.

**Still caught.** With the kept names of a function and the step budget (`steps`) taken out of `rustglob.go`, the Rust test fails
at 15.8 times (1,000 and 4,000 calls; at its own size it runs into minutes). With only the names taken out it passes, because
the budget ends the work.
The kept lists of a scope are not guarded by it: without them the time still fits the size, because a scope holds at most 256 globs.

# Addendum 2026-12-28: a test counted the timers of the server beside it

Diagram: none (one test file, no part changed)

**Asked.** `ui/app/test/outage.test.ts` failed once in CI: 12 waits where the app allows 9.

**Found.** The app cannot give more than nine: `src/outage.ts` goes back to the first step only after a good answer. The
test replaced `setTimeout` for the whole process and counted every caller, and the file's own Vite server runs in the same
process. On Linux its file watcher sets a timer for each folder it reads; on a Mac it uses another way and sets none. With
the Linux way switched on by hand and folders written while the tests ran, the old test failed in 11 of 12 runs, with 10
to 241 waits. Which folder was read in the CI run is not known.

**Decided.** The replaced timers count only what `src/outage.ts` sets; every other caller keeps the real timer. The number
stays exactly nine, and the failure text lists the waits.

**Proven.** The same runs with folders written: 48 of 48 pass.

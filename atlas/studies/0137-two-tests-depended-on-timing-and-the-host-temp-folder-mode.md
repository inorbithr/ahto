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

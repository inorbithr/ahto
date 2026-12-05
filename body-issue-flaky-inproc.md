## What happened
`TestDirectMatchesBufconn/deadline_expires` in `src/inproc/direct_test.go` failed once (line 186) during a full `mise run -j 3 check:all` on a loaded shared build host, 2026-12-05.

The direct call returned `DeadlineExceeded "context deadline exceeded"`. The bufconn call returned `DeadlineExceeded "stream terminated by RST_STREAM with error code: CANCEL"`. Both are DeadlineExceeded, but the messages differ, so the test that compares them fails. It passed in the other three runs of the same commit.

## Why it matters
`mise run check` and CI go red on a loaded host with no code fault.

## Suggested fix
Compare the status code only, or accept both messages for the deadline case.

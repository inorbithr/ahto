# The jail check read the VMM's ids before the jailer's child had exec'd

- Date: 2026-12-11
- Issues: none filed; found in the sandbox live test of PR #1492
- Read at: origin/main 54a60f0f (2026-12-11). Tests ran on the Mac and, for the linux-only files, as root and as uid 1000 in a Linux container; nothing ran on a Linux host with KVM.
- Related: RFC 0028 (sandbox provider and Firecracker), PRD 0005 (the closest PRD: it names the runs a sandbox VM sends)

## What was asked

Fix the jail check (`jailPID`) so that it no longer refuses a boot just because it looked too early, without weakening what it checks.

## Short answer

- The check refused a boot with "the jailed process runs as uids [0 0 0 0], not 900000" once, in GitHub Actions run 48717213476 (PR #1492, TestLive, 2026-12-11 05:00:09.587 UTC, 0.45 s after the test began). It failed before the API wait, the configuration and InstanceStart, so no guest ran.
- This is the check refusing, as designed: nothing was handed to a caller. The defect is the timing of the look, not the refusal.
- Cause (inferred from the code and the log; the jailer's source was not read; not reproduced): with `--new-pid-ns` the jailer forks a child, writes the pid file and its parent exits (RFC 0028, Tracking). `cmd.Wait()` returns at that exit, and `boot` called `jailPID` at once. The child may not yet have chrooted, dropped its ids and exec'd, so the one process in the cgroup was still the jailer, running as root.
- Fix: the check waits, in 5 ms steps, bounded by the boot context and 2 s, until the one process in the cgroup runs the jail's Firecracker file, then checks its ids once. It stays fail-closed.

## Evidence

| What | Where |
|---|---|
| The check read the cgroup once, right after the jailer's `Wait` | `src/sandbox/firecracker/jail_linux.go:194-212` (before this change), called at `provider_linux.go:473` |
| The jailer exits after forking when `--new-pid-ns` is set | RFC 0028 lines 114 and 259; `jailerCmd` passes `--new-pid-ns` |
| The one refusal | run 48717213476 (PR #1492), TestLive, error text `the jailed process runs as uids [0 0 0 0], not 900000`, 05:00:09.587 UTC on 2026-12-11, 0.45 s after the test began |
| Nothing ran after it | the API, configuration and `InstanceStart` calls come after the check in `boot` |

The `[0 0 0 0]` fits a jailer that has not yet dropped its ids. It would also fit a VMM that kept root; the log alone cannot tell the two apart, which is why the fix does not accept a root process for a moment: it keeps looking only while the process is not Firecracker, and refuses a Firecracker that runs as root.

## Decision

`jailPID(ctx, cgroup, uid, exe)` now:

1. Looks at the cgroup every 5 ms (`tick.Until`) until the boot context ends or 2 s have passed.
2. Two or more processes: refused at once.
3. One process whose `/proc/<pid>/exe` is not the jail's Firecracker (the file in the chroot, compared by device and inode, which holds across mount namespaces): keep looking. No process: keep looking.
4. One process that is the jail's Firecracker: all four uids and all four gids must be the jail's id, and the supplementary groups empty or only that id. Any other value refuses at once, and `create` destroys the jail (the existing path: `Destroy`, which kills the cgroup).
5. At the deadline the error says what was last seen (the exe link or "no process").

The `/proc` root is a package variable (`procRoot`), as `cgroupRoot` is, so tests write a fake tree. Rejected: a fixed sleep after `Wait` (slow, and still a guess), and accepting a root process for a while (it would open a window where a VMM that kept root passes).

## Built and proven

- `jail_linux_test.go`: the jailer-then-firecracker transition passes; a Firecracker that stays root is refused; a wrong gid, another gid, an extra group and a root group are each refused at once (the test's wait is a minute, so waiting to the deadline would fail it); two pids refused; a process that stays the jailer, an empty group and an ended context are refused, the first naming the exe it saw.
- `live_linux_test.go`: TestLive repeats create and destroy 20 times, so that this race would show in the root job's run. About 0.2 s per boot, so a few seconds.
- Run as root and as uid 1000 in a Linux container; `go test ./src/sandbox/...` on the Mac; `GOOS=linux golangci-lint run ./src/sandbox/...`: 0 issues.

## What stays unproven

The race itself was not reproduced, and the jailer's source was not read: "inferred from the code and the log; the jailer's source was not read; not reproduced". Whether the exe file in the chroot has the basename of `--exec-file` (what the code assumes) and the real timing of the transition are checked only by the root job's TestLive on a host with KVM.

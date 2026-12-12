# Sandbox exec as merged in #1475: a live test that can skip, a kill nobody checked, a disk check outside the lock

- Date: 2026-12-11
- Issues: #1475 (the change under study), this fix is its follow-up (PR #1492)
- Read at: origin/main 54a60f0f (2026-12-11). Tests ran on the Mac and, for the linux-only files, as root in a debian container; nothing ran on a Linux host with KVM.
- Related: RFC 0028 (sandbox provider and Firecracker), ADR 0008

## What was asked

Three weak points of #1475 as merged, plus two stale lines, fixed in one small PR with a test each.

## Short answer

- Weak point 1: the root job of `sandbox.yml` required a PASS only for TestLive and TestLiveHost, so the three live host tests added by #1475 (TestLiveHostParentCap, TestLiveHostCapGateway, TestLiveHostKilledSweep) could skip or vanish and the job stayed green.
- Weak point 2: `killAll` discarded the error of the cgroup.kill write and never looked whether the group emptied, yet the host's stop error said the processes "were killed".
- Weak point 3: the disk bound was checked in `create`, outside the lock `reserve` holds, and counted what a live guest had written so far, so two concurrent creates could both pass room that fits one.
- All three are fixed with tests. What stays unproven: a run on a real Linux host (real cgroupfs, real microVMs, the new check on a real root log).

## 1. Evidence on main 54a60f0f

| Weak point | Where | What it did |
|---|---|---|
| Skippable live tests | `.github/workflows/sandbox.yml:125` | `for t in TestLive TestLiveHost` required a PASS for two tests; the skip grep named the same two. A skip or an absence of the other three was never noticed. |
| Ignored kill | `src/sandbox/firecracker/provider_linux.go:258` | `_ = os.WriteFile(.../cgroup.kill ...)`: a permission or path error vanished, and no wait for the group to empty. |
| Unchecked report | `src/sandbox/firecracker/host_linux.go:289` | `k.killAll()` then an error saying "its sandboxes' processes were killed", true or not. |
| Disk check outside the lock | `provider_linux.go:348` (`p.admitDisk`) and `:367` (`reserve`, which takes `h.mu`) | The walk of the folder ran before `reserve`; two creates both read the same use, both passed, both took a slot. |
| Current use, not size | `src/sandbox/firecracker/disk_linux.go:57` | A work disk is sparse; a guest that was reserved but not booted had written nothing, so it counted as zero. |

## 2. A fact that shaped the check

TestLiveHostCapGateway is the child process TestLiveHostParentCap starts as the user. In the root run it also appears as a top-level test and SKIPs by design (it needs the parent's environment). A rule "no SKIP of any named test" would therefore fail every run. The parent echoes the child's output into the log with `t.Logf`, so the child's PASS is the indented line the check requires; only an indented SKIP of it fails. TestLiveHostKillChild is the same kind of child and is not required.

## 3. Decision per item

1. A script, `scripts/sandbox-live-check.sh`, run by the workflow step, rather than more inline shell: it is testable on fixture logs (`scripts/sandbox-live-check-test.sh`, 15 cases: each test missing, skipped or failed, the gateway echo missing or skipped, the by-design top-level skip accepted). No new action, no new permission, no untrusted input in a `run:` line.
2. `killAll` returns an error: the failed write, or a group still populated after `killWait` (`cgroup2.WaitEmpty`, the helper `cgroup2.Kill` already uses; no second implementation). A gone group is a clean stop. The host logs the error and its stop error says the kill failed instead of "killed". Test with plain files standing in for cgroupfs, so no root is needed.
3. The check moved into `reserve` under `h.mu` (`host.admitDiskLocked`); it adds, for each live guest, its full `workMiB` minus the blocks its work disk already holds, so a booting guest counts in full and nothing is counted twice. One implementation: `admitDisk` is removed. The cost is a folder walk under the lock, a few milliseconds for a folder of a handful of jails; `Create` is not a hot path.
4. Not done, on purpose: the `$/.github/workflows/windows.yml` call in `release.yml` stays. ADR 0008 (note 2026-12-03) records it as the self-repository form GitHub added on 2026-07-30, kept because zizmor flags the `./` form; releases that use it passed on 2026-12-11. The request called it a typo; the repository's own record says otherwise. The go-engineer line `go get go@1.27.4` is corrected to 1.27.5, the pin in `mise.toml` (go.mod has `go 1.27`).

## 4. Proof and what is not proven

- Proven: the new tests, the whole `src/sandbox/...` and `src/internal/cgroup2/...` suites, and `GOOS=linux golangci-lint` (0 issues); actionlint on `sandbox.yml` is clean.
- Not proven: a run on a Linux host. The firecracker root tests of PR #1492 are the first run of the new check on a real log, and a real cgroupfs kill that fails or leaves a process has not been seen. A concurrent create under real load is covered only by the unit test.

## 5. Known cost and one more finding (2026-12-11)

- Known cost: the disk walk runs under the host lock on every create; fine at today's guest counts.
- ENOENT on the `cgroup.kill` write has two causes: the group is gone, or the kernel has no `cgroup.kill` (Linux before 5.14), where the directory exists and the write fails the same way. `New` does not refuse such a kernel (no kernel or `cgroup.kill` check in `src/sandbox/firecracker` or `src/internal/cgroup2`), so `killAll` now stats the group: gone is a clean stop; present is an error naming the kernel requirement, joined with what the bounded wait (`cgroup2.WaitEmpty`, `killWait`) finds, and only an empty group counts as stopped. `cgroup2.Kill` has the same ENOENT shape but removes the group afterwards and is not changed here.

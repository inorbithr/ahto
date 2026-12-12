---
kind: adr
number: 77
title: The jail check identifies the VMM by its file and waits for it; it never trusts a name; it fails closed at a 2 s bound
status: accepted
date: 2026-12-11
public: false
summary: "Before a sandbox VM is handed on, the provider waits until the jail's one process runs the jail's Firecracker file (device and inode), then requires every uid, gid and supplementary group to be the jail's id. A wrong id refuses at once and destroys the jail; a VMM that never appears refuses at 2 s or the boot context, whichever is first."
---

## Context

- The provider starts Firecracker through the jailer with `--new-pid-ns`. The jailer forks a child and its parent exits; the child then chroots, drops its ids and execs Firecracker. For a short time the cgroup's one process is the jailer's child, still root (RFC 0028).
- The check in `boot` read that process once and refused it: "the jailed process runs as uids [0 0 0 0], not 900000" (GitHub Actions run 48717213476, 2026-12-11; study 0070). The refusal was correct, nothing was handed on; the look was too early.
- A name (`comm`, the path `/proc/<pid>/exe` reports) is not an identity: a process in its own mount namespace sees another path, and a name can be copied.

## Decision

1. The VMM is identified by the device and inode of the file `/proc/<pid>/exe` opens, compared with the Firecracker binary placed in the jail's chroot. A name or a path is never compared.
2. The jail's cgroup must hold exactly one process. Two or more refuse at once.
3. Once that process runs the jail's Firecracker file, all four uids (real, effective, saved, file system), all four gids and the supplementary groups must be the jail's id; the groups may be empty or only that id. Anything else refuses at once and the provider destroys the jail.
4. The check polls (5 ms steps) only while the process has not yet become that file: the jailer's child, still running the jailer's file, is waited for. A process that is neither is also waited for until the bound; refusing it at once was tried (a check on the jailer's device and inode) and failed TestLive on the CI host, where the process showed the jailer's path but not its inode, so it is left out until that is understood.
5. The wait ends at the earlier of the boot context and 2 s. At that point the check fails closed with an error that names the executable last seen. This is the refusal of before, reached later, not a new way to pass.
6. Nothing is handed to a caller before the check has passed.

## Alternatives rejected

- Match the process name or the path in `/proc/<pid>/exe`: spoofable and different in another mount namespace.
- Read the ids of the jailer's parent or skip the check when the ids are root: the check is the proof that the VMM dropped its privileges before the guest runs.
- Retry the whole boot on a refusal: a real wrong id would then be retried.
- Wait without a bound: a VMM that never starts would hold the boot until the boot context ends.

## Consequences

- A boot no longer fails because the check looked 0.45 s too early; a VMM that runs with the wrong id still fails at once.
- A boot adds at most a few polls in the normal case (the exec takes milliseconds).
- A jail whose Firecracker never execs costs up to 2 s before it is destroyed.
- Tests: fake `/proc` and cgroup files, run on the Mac, as root and as uid 1000 in a Linux container; TestLive repeats create and destroy 20 times. Not proven on a Linux host with KVM outside CI.

### Should a longer BootTimeout raise the 2 s cap?

No. The 2 s covers one step, the jailer's child chrooting, dropping ids and exec'ing, which takes milliseconds; the guest's boot, which BootTimeout bounds, comes after the check. A longer BootTimeout would only make a broken jail wait longer before it is refused, and the context already shortens the wait when BootTimeout is shorter than 2 s. Raise the cap only with a measured exec that takes longer on a loaded host; none is on record (run 48717213476 needed well under the bound).

## Status log

- 2026-12-11: accepted, with the fix in PR #1494 (RFC 0028 update of the same date, study 0070).

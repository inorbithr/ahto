---
kind: rfc
number: 28
title: A sandbox provider interface and a jailed Firecracker provider
status: accepted
date: 2026-11-30
public: false
summary: "Package src/sandbox defines Provider, Sandbox, Capabilities, Spec, ExecRequest and Event: one interface for running a command in an isolated machine, with a whole, explicit exec environment (nothing inherited). Package src/sandbox/firecracker implements it on Linux: a native REST client for the Firecracker API socket, a launcher that runs Firecracker only under the jailer (chroot ahto builds, per-sandbox uid and gid, new pid and mount namespaces, cgroup v2 memory, cpu and pids limits), a guest with no network device whose only way out is vsock to the host src/vsock forwarder and the src/egress gate, and a static guest agent (PID 1) that runs commands with streamed output, copies files in and out and proxies egress. An image task builds the kernel and an ext4 root with git, node and npm from pinned, hashed downloads. Dispatch from another peer and the lake come later."
---

## Problem

ahto runs agents and their commands on the peer that serves a request. Today a run is a
local child process: it shares the host kernel, the host file system and the host network.
To run code the caller does not fully trust (an agent, a repo's own scripts) ahto needs a
boundary that holds even when the code is hostile, and it needs one interface so that the
dispatcher does not care which boundary a peer offers.

This RFC adds that interface and the first provider: a Firecracker microVM, run under the
jailer, with no network device.

## Design

### The interface (src/sandbox)

- `Provider`: `Name()`, `Capabilities()`, `Create(ctx, Spec) (Sandbox, error)`.
- `Sandbox`: `ID()`, `Exec(ctx, ExecRequest, emit func(Event)) (code int, err error)`,
  `CopyIn(ctx, path, data, mode)`, `CopyOut(ctx, path)`, `Stop(ctx)`, `Destroy(ctx)`.
- `Capabilities` names the isolation (`microvm`), the network (`none` or `egress-gate`), the
  largest `Spec` and copy the provider takes, and whether it can snapshot (not yet).
- `Spec` holds the id, memory, vCPUs, the size of the writable `/work` disk and an optional
  `Egress` allow list (hosts and ports). No `Egress` means the guest reaches nothing.
- `ExecRequest` holds argv, the whole environment, the working directory, the uid and gid and a
  timeout. `Validate` refuses a nil environment, a malformed or repeated variable, a NUL byte,
  a relative directory and a negative timeout. Nothing is inherited from ahto or from the
  guest's init. `sandbox.Env(parent, keep, set...)` builds an environment from an allow list
  through `src/internal/childenv`, the one place ahto builds a child's environment.
- `Event` carries its `Source` (`guest` or `host`), so a record built from events can tell
  what the guest claims from what the host saw.
- `CleanPath` and `ValidID` are the checks every provider applies to copy paths and ids.

Choices made against the first sketch of this interface:

- `Destroy` takes a context. It must be callable more than once and after a failed `Stop`.
- The env is required, not defaulted. A forgotten env is an error, not the host's env.
- Copy sizes and message sizes are bounded in the protocol, not by trust in the guest.
- Proc and file events (process tree, file writes) are not part of this PR. The event type
  is open for them.

### The Firecracker provider (src/sandbox/firecracker)

The provider builds on Linux only. Elsewhere `New` returns `sandbox.ErrUnsupported`, so the
module still builds for Windows and macOS.

**REST client.** A small client over the API Unix socket, with `net/http` and a dialer that
connects to the socket. It covers what the provider uses: `PUT /machine-config`,
`/boot-source`, `/drives/{id}`, `/vsock`, `/actions` and `GET /` and `/vm/config`. Firecracker's
errors come back as `fault_message`. The official Go SDK is not used: its repository was
archived on 2026-11-10, and the API the provider needs is small.

**Version and config check.** Before boot the provider reads `GET /` and refuses a VMM below
the pinned minimum (v1.17.0). After configuration it reads `GET /vm/config` and refuses to boot
when the config holds a network interface, a balloon, a memory hotplug device, an MMDS
config or more than the two drives it set.

**Devices.** A read-only root drive (shared, one inode for all sandboxes on a peer), a
writable `/work` drive per sandbox (a fresh sparse ext4 file, owned by the jail user, deleted
with the sandbox), and vsock. Nothing else: no network interface, no balloon, no serial
console. Boot args:
`reboot=k panic=1 nomodule 8250.nr_uarts=0 i8042.noaux i8042.nomux i8042.nopnp i8042.dumbkbd swiotlb=noforce cryptomgr.notests quiet loglevel=0 init=/sbin/ahto-guest`.
Mitigations stay on.

### The jail launcher

The provider runs as root (it needs `CAP_SYS_ADMIN`, `CAP_MKNOD`, `CAP_SETUID`,
`CAP_SETGID` and cgroup writes for the jailer) and refuses to start otherwise.

- **Base directory.** ahto creates the chroot base itself and checks that it and every parent
  are owned by root and not writable by group or others. This follows the jailer advisory of
  2026-01-23 (GHSA-36j2-f825-qvgc): an unprivileged user who can write the chroot base or its
  parents can race the jailer with a symlink. The firecracker and jailer binaries and their
  parents get the same check.
- **Per-sandbox ids.** Each sandbox gets a uid and gid from a configured range (default
  from 900000), unique among the live sandboxes of the process. The id is `ValidID` checked.
- **Jail contents.** Before the jailer runs, ahto creates `<base>/firecracker/<id>/root`
  owned by root with group gid and mode 0750, links the kernel and the root image into it
  (hard link when on the same file system, else a copy), owned by root and mode 0444, creates
  the `/work` disk owned by uid:gid with mode 0600, and creates `vsock/` with mode 01770, owner
  root and group gid. That is the layout the `src/vsock` forwarder checks: the socket
  directory sits directly in the chroot, the chroot has group gid, and the directory is
  sticky and group-writable so Firecracker can create its socket and nothing else.
- **Jailer flags.** `--id`, `--exec-file`, `--uid`, `--gid`, `--chroot-base-dir`,
  `--cgroup-version 2`, `--parent-cgroup`, `--cgroup memory.max=`, `--cgroup cpu.max=`,
  `--cgroup pids.max=`, `--resource-limit fsize=` and `no-file=`, and `--new-pid-ns`. Never
  `--no-seccomp`; Firecracker's default seccomp filter stays on. After `--`:
  `--api-sock /run/firecracker.socket` and `--level Warning`.
- **Tracking.** With `--new-pid-ns` the jailer exits after it forks Firecracker and writes
  the host pid to `<chroot>/firecracker.pid`. The provider reads that pid, checks that it is
  in the sandbox's cgroup and opens a pidfd for it, so a reused pid can never be signalled.
- **Stop.** `SendCtrlAltDel` makes the guest agent kill its processes, sync, unmount `/work`
  and reboot; with `reboot=k` the VMM then exits. Stop waits on the pidfd until its context
  ends, then kills.
- **Destroy.** Writes `1` to `cgroup.kill` of the sandbox's cgroup (this takes every process
  in it, including one that called `setsid`), waits until `cgroup.events` says it is empty,
  removes the cgroup, and removes `<base>/firecracker/<id>` without following symlinks.
  Destroy is idempotent. `Sweep` removes what a crashed ahto left: chroots and cgroups under
  its base and parent cgroup that no live sandbox owns.

### Network: vsock only

The guest has no network device. Its only channel is vsock:

- host to guest: the provider dials guest port 52 through `src/vsock.Dial` (the `CONNECT`
  handshake on the device's Unix socket);
- guest to host: when `Spec.Egress` is set, the provider starts an `src/egress` gate with the
  allow list and an `src/vsock` forwarder that maps guest port 1027 to the gate. The guest
  agent listens on `127.0.0.1:3128` and forwards each connection to host port 1027. Every
  exec gets `HTTPS_PROXY` and `HTTP_PROXY` set to `http://ahto:<token>@127.0.0.1:3128` (and
  `NO_PROXY` empty), replacing any the caller passed. The gate checks the token, the host
  and the port, resolves the name on the host and connects only to public addresses.

A process in the guest that ignores the proxy has no route anywhere: there is no interface
but loopback.

### The guest agent (src/sandbox/guest)

A static Go binary (`CGO_ENABLED=0`) installed as `/sbin/ahto-guest` and started by the kernel
as PID 1.

- **Init.** Mounts proc, sysfs, devtmpfs, devpts, cgroup2, and tmpfs on `/dev/shm`, `/tmp`
  and `/run`; mounts `/dev/vdb` on `/work`; brings `lo` up. It runs no other service.
- **Reaping.** One goroutine reaps every child (`wait4(-1)` on `SIGCHLD`) and hands each
  status to the exec that waits for that pid, so orphans re-parented to PID 1 never pile up.
- **Exec.** Each command runs in its own guest cgroup (created per exec, the child is placed
  into it at clone time) and its own process group, with stdin from `/dev/null`, the
  environment exactly as sent, and the requested uid and gid. stdout and stderr stream as
  events in chunks of at most 32 KiB. On timeout, on the host closing the connection, and
  after the command exits, the agent writes `cgroup.kill`, so no process the command left
  behind survives it, including one that called `setsid`.
- **Copy.** `put` writes the bytes to a temporary file in the target directory and renames it
  into place; `get` reads a regular file and refuses anything over the limit. Both take only
  absolute paths and refuse a symlink as the final component.
- **Egress.** The `127.0.0.1:3128` listener described above.
- **Shutdown.** On `SIGTERM` or Ctrl-Alt-Del: kill every process, sync, unmount `/work`,
  reboot.

### Wire protocol (src/sandbox/wire)

One vsock connection per operation. The host writes one `Request` JSON line (`ping`, `exec`,
`put`, `get`); the agent answers with `Event` JSON lines (`hello`, `start`, `stdout`, `stderr`,
`exit`, `data`, `done`, `error`), each with a sequence number and the guest's time. A `put`
sends the file raw after the request; a `get` answers with a `data` event and the file raw.
A line is at most 1 MiB, an output chunk 32 KiB, a file 64 MiB. Unknown fields are refused.

### Image build (mise run sandbox:image)

`scripts/sandbox-image.sh` builds on Linux, without root and without Docker:

- downloads the kernel and the Ubuntu 24.04 base root of Firecracker's CI build
  20261125-454a9e84e707-0, the Node.js v24.22.3 tarball and the Ubuntu git 2.43.0 packages,
  each checked against a pinned SHA-256 before use;
- inside one `fakeroot` session: unpacks the base root, extracts the git packages, unpacks
  Node.js into `/usr/local`, installs the cross-compiled guest agent at `/sbin/ahto-guest`,
  creates `/work`, and runs `mkfs.ext4 -d` to make the root image;
- writes `SHA256SUMS` for the kernel and the image, and stores both in the CAS by hash when
  an ahto data directory is given.

Claude Code is not baked in: `npm install -g` resolves the newest dependency tree at build
time and is not reproducible without a lockfile. Installing it is a documented step for now.

### Threat model

The attacker controls everything inside the guest: the command, the files in `/work`, the
guest kernel after boot, and the guest agent's answers. The host trusts nothing the guest
says beyond the protocol's bounds.

| Risk | Control | Proof |
|---|---|---|
| A guest secret leak from ahto's env (I5) | Exec env is whole and explicit; `Validate` refuses nil; the agent never adds its own env | unit tests; live test reads `env` in the guest |
| Guest reaches the network (I7) | No network device; only vsock to a gate with an allow list and public-only addresses | live test: direct connect fails, denied host refused, allowed host passes |
| Firecracker escape lands as root on the host (I8) | Jailer only: chroot, per-sandbox uid and gid, new pid and mount namespaces, default seccomp, cgroup limits | live test reads `/proc/<pid>/status` (uid, `Seccomp: 2`), the cgroup and the mount namespace |
| Old or wide VMM (I9) | Minimum version; refuse a config with a network interface, balloon, hotplug memory or MMDS | unit tests on the check |
| One sandbox reads another's work (I10) | Separate chroots, uids and work disks | live test with two sandboxes |
| A process outlives its sandbox or command (I13) | `cgroup.kill` on the host for Destroy; a guest cgroup per exec, killed on timeout and exit | live test: a `setsid` sleeper is gone |
| Events forged by the guest (I16) | Every event carries `Source` | unit test |
| Symlink race on the jail base (GHSA-36j2-f825-qvgc) | ahto creates and checks the base and the binaries' parents | unit test with a group-writable parent |
| A huge line or file from the guest exhausts host memory | Line, chunk and copy bounds on read | unit tests |

The model API key and the GitHub token (I4, I6, I17) never enter this PR's path: no
credential is put in the guest. The egress gate's token is in the guest's proxy URL; it only
keeps other host processes off the gate.

## Chunk 1 (2026-11-30)

### Asked

Start a Firecracker microVM on Linux and run a command in it through one Go interface: the
provider, the jail launcher, the guest image and the guest agent. Dispatch from another peer
and the lake are later work.

### Found

- Firecracker v1.18.0 is current; its API spec (`firecracker_spec-v1.18.0.yaml`) has the calls
  above. The official Go SDK repository was archived on 2026-11-10.
- Jailer docs, v1.18.0: with `--new-pid-ns` the jailer forks, writes the child's pid to
  `<chroot>/firecracker.pid` and exits; it copies only the exec file into the jail and makes
  `/dev/kvm`; paths given to Firecracker are inside the jail.
- GHSA-36j2-f825-qvgc (2026-01-23): a symlink race in the jailer when the chroot base or its
  parents are writable by an unprivileged user.
- Firecracker CI artifacts for build 20261125-454a9e84e707-0 (kernel 6.18.62 with vsock, ext4
  and virtio-rng built in, and an Ubuntu 24.04 squashfs) are public with fixed URLs; their
  hashes are pinned in the image script.
- Node.js v24.22.3 (LTS, 2026-11-10) and Ubuntu noble git 1:2.43.0-1ubuntu7.4 and
  libcurl3t64-gnutls 8.5.0-2ubuntu10.16 cover git, node and npm without a package manager in
  the build. perl is not in the base image, so git commands written in perl are missing.
- ahto already has the host side of vsock (`src/vsock`, RFC 0025), the egress gate
  (`src/egress`), the allow-list env (`src/internal/childenv`) and the CAS (`src/cas`).

### Decided

- One provider-neutral interface in `src/sandbox`; providers in sub-packages.
- A native REST client, not the archived SDK.
- The jailer always; no tap device; egress only through vsock and the gate.
- A per-exec cgroup in the guest so a command's processes die with it.
- Claude Code install is a documented step, not part of the image build.

### Built

Filled in as each piece lands.

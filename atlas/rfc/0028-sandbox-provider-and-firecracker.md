---
kind: rfc
number: 28
title: A sandbox provider interface and a jailed Firecracker provider
status: accepted
date: 2026-11-30
public: false
summary: "Package src/sandbox defines Provider, Sandbox, Capabilities, Spec, ExecRequest and Event: one interface for running a command in an isolated machine, with a whole, explicit exec environment (nothing inherited). Package src/sandbox/firecracker implements it on Linux: a native REST client for the Firecracker API socket, a launcher that runs Firecracker only under the jailer (chroot ahto builds, per-sandbox uid and gid, new pid and mount namespaces, cgroup v2 memory, cpu and pids limits), a guest with no network device whose only way out is vsock to the host src/vsock forwarder and the src/egress gate, and a static guest binary (init as PID 1, the agent as its child) that runs commands with streamed output, copies files in and out and proxies egress. An image task builds the kernel, an ext4 root with git, node and npm, and the Firecracker and jailer binaries from pinned, hashed downloads. The image locks every account and has no set-id file, and the guest mounts everything nosuid; Claude Code comes from a locked npm set installed without scripts. A live test boots real microVMs (boot p50 about 209 ms). Dispatch from another peer and the lake come later."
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
  are owned by root and not writable by group or others. A sticky directory such as `/tmp` is
  allowed on the way, never as the base itself. This follows the jailer advisory of
  2026-01-23 (GHSA-36j2-f825-qvgc): an unprivileged user who can write the chroot base or its
  parents can race the jailer with a symlink. The firecracker and jailer binaries, the kernel,
  the root image and `mkfs`, and their parents, get the same check after symlinks resolve.
  The base must also sit on a file system mounted without `nodev`: Firecracker opens
  `/dev/kvm` inside the jail, and on a `nodev` mount (a common `/tmp`) that fails late, at
  `InstanceStart`. `New` refuses such a base up front. A lock file in the base keeps a second
  provider off it.
- **What a provider claims.** Besides its base, a provider holds a lock on its parent
  cgroup directory and a byte-range lock on its uid range in a shared file under `/run`.
  A second provider that shares either is refused at `New`: two providers on one parent
  cgroup would each sweep the other's live sandboxes, and two on one uid range would run
  jails as each other's uids. `New` also refuses a range that reaches a user or group in
  `/etc/passwd` or `/etc/group`, or a range in `/etc/subuid` or `/etc/subgid`.
- **Per-sandbox ids.** Each sandbox gets a uid and gid from a configured range (default
  from 900000), unique among the live sandboxes of the process and claimed host-wide as
  above. The id is `ValidID` checked.
- **Jail contents.** Before the jailer runs, ahto creates `<base>/firecracker/<id>/root`
  owned by root with group gid and mode 0750, links the kernel and the root image into it
  (a hard link when the image is root's, not writable by others and on the same file system,
  else a copy as root with mode 0444), creates
  the `/work` disk owned by uid:gid with mode 0600, and creates `vsock/` with mode 01770, owner
  root and group gid. That is the layout the `src/vsock` forwarder checks: the socket
  directory sits directly in the chroot, the chroot has group gid, and the directory is
  sticky and group-writable so Firecracker can create its socket and nothing else.
- **Jailer flags.** `--id`, `--exec-file`, `--uid`, `--gid`, `--chroot-base-dir`,
  `--cgroup-version 2`, `--parent-cgroup`, `--cgroup memory.max=`, `--cgroup cpu.max=`,
  `--cgroup pids.max=`, `--resource-limit fsize=` and `no-file=`, and `--new-pid-ns`. Never
  `--no-seccomp`; Firecracker's default seccomp filter stays on. After `--`:
  `--api-sock /run/firecracker.socket` and `--level Warning`.
- **Namespaces.** The jailer starts in new network, IPC and UTS namespaces of its own
  (`CLONE_NEWNET`, `CLONE_NEWIPC`, `CLONE_NEWUTS`). The jailer leaves Firecracker in the
  network namespace it starts in, so without this a VMM the guest took over would share the
  host's network and abstract sockets. It gets an empty environment.
- **Tracking.** With `--new-pid-ns` the jailer exits after it forks Firecracker. The provider
  tracks the sandbox by its cgroup, not by a pid: it reads `cgroup.procs`, requires exactly
  one process there running as the jail's uid, and signals nothing by pid. Every later wait
  and kill goes through the cgroup (`cgroup.events`, `cgroup.kill`), so a reused pid is never
  touched.
- **Stop.** The provider sends the agent a `poweroff` request. The agent answers and signals
  init, which kills every process, syncs, unmounts `/work` and reboots; with `reboot=k` the
  VMM then exits. Stop waits until the cgroup is empty, at most 10 s; past that it kills
  the cgroup and returns an error that says so. It also kills when its context ends first. `SendCtrlAltDel` is only the fallback when the agent does not answer: with the
  pinned 6.18.62 kernel the i8042 keyboard controller never binds, so the guest never sees
  Ctrl+Alt+Del (see Found).
- **Destroy.** Writes `1` to `cgroup.kill` of the sandbox's cgroup (this takes every process
  in it, including one that called `setsid`), waits until `cgroup.events` says it is empty,
  removes the cgroup, and removes `<base>/firecracker/<id>` without following symlinks.
  Destroy is idempotent. `Sweep` removes what a crashed ahto left: chroots and cgroups under
  its base and parent cgroup that no live sandbox owns. `New` runs it once at start. It
  checks each id against the live sandboxes right before it removes it and holds that id
  from Create while it does, so a sandbox created while Sweep runs is never swept.

### Network: vsock only

The guest has no network device. Its only channel is vsock:

- host to guest: the provider dials guest port 52 through `src/vsock.Dial` (the `CONNECT`
  handshake on the device's Unix socket);
- guest to host: when `Spec.Egress` is set, the provider starts an `src/egress` gate with the
  allow list and an `src/vsock` forwarder that maps guest port 1027 to the gate. The guest
  agent listens on `127.0.0.1:3128` and forwards each connection to host port 1027. Every
  exec gets `HTTPS_PROXY` and `HTTP_PROXY` set to `http://ahto:<token>@127.0.0.1:3128` (and
  `NO_PROXY` empty), replacing any the caller passed. The gate checks the token, the host
  and the port, resolves the name on the host and connects only to public addresses that are
  not the host's own: every address of the host's interfaces is refused, public ones too,
  so the proxy never reaches a service on the host.

A process in the guest that ignores the proxy has no route anywhere: there is no interface
but loopback.

### The guest agent (src/sandbox/guest)

A static Go binary (`CGO_ENABLED=0`) installed as `/sbin/ahto-guest`. The kernel starts it as
PID 1 (init); init starts the same binary again as its child (`ahto-guest agent`), which
serves the host. Keeping them apart means a crash in the agent ends in a clean power off
rather than a kernel panic, and init's only work is mounts, reaping and shutdown.

- **Init.** Mounts proc, sysfs, devtmpfs, devpts, cgroup2, and tmpfs on `/dev/shm`, `/tmp`,
  `/run` and `/home`; mounts `/dev/vdb` on `/work`; brings `lo` up. It runs no other service.
- **Reaping.** Init reaps every orphan re-parented to it (`wait4(-1)` on `SIGCHLD`). When the
  agent itself ends, init powers off.
- **Exec.** Each command runs in its own guest cgroup (created per exec, the child is placed
  into it at clone time) and its own process group, with stdin from `/dev/null`, the
  environment exactly as sent, and the requested uid and gid. stdout and stderr stream as
  events in chunks of at most 32 KiB. On timeout, on the host closing the connection, and
  after the command exits, the agent writes `cgroup.kill`, so no process the command left
  behind survives it, including one that called `setsid`.
- **Copy.** `put` writes the bytes to a temporary file in the target directory and renames it
  into place; `get` reads a regular file and refuses anything over the limit. Both take only
  absolute paths and refuse a symlink anywhere on the path, not only as the final
  component: a command in the guest could otherwise point `/work/out` at any file in the
  guest and have the agent, which runs as root, read or replace it.
- **Egress.** The `127.0.0.1:3128` listener described above.
- **Shutdown.** On a `poweroff` request the agent signals init with `SIGTERM`. On `SIGTERM`,
  `SIGINT` (what the kernel sends init for Ctrl+Alt+Del) or the agent's end, init kills every
  process, syncs, unmounts `/work` and reboots.

### Wire protocol (src/sandbox/wire)

One vsock connection per operation. The host writes one `Request` JSON line (`ping`, `exec`,
`put`, `get`, `poweroff`); the agent answers with `Event` JSON lines (`hello`, `start`, `stdout`, `stderr`,
`exit`, `data`, `done`, `error`), each with a sequence number and the guest's time. A `put`
sends the file raw after the request; a `get` answers with a `data` event and the file raw.
A line is at most 1 MiB, an output chunk 32 KiB, a file 64 MiB. Unknown fields are refused.
The host does not trust the guest to end a call: an exec with a timeout ends on the host
at the timeout plus 5 s even when no `exit` comes, and a `get` reads into a buffer that
grows with the data, up to the size the guest announced, instead of allocating the limit
first.

### Image build (mise run sandbox:image)

`scripts/sandbox-image.sh` builds on Linux, without root and without Docker:

- downloads the kernel and the Ubuntu 24.04 base root of Firecracker's CI build
  20261125-454a9e84e707-0, the Node.js v24.22.3 tarball and the Ubuntu git 2.43.0 packages,
  each checked against a pinned SHA-256 before use;
- inside one `fakeroot` session: unpacks the base root, extracts the git packages, unpacks
  Node.js into `/usr/local`, installs the cross-compiled guest agent at `/sbin/ahto-guest`,
  creates `/work`, locks every account (the base root leaves root's password empty),
  strips every set-id bit, fails if either remains, and runs `mkfs.ext4 -d` to make the
  root image;
- extracts `firecracker` and `jailer` from the pinned v1.18.0 release, and writes
  `SHA256SUMS` for the kernel, the image and both binaries.

The guest agent is built with Go when the build host has it; elsewhere it is cross-compiled
and passed in with `AHTO_GUEST`, and the script refuses one that is not static.

Claude Code is not in the default image. `AHTO_SANDBOX_NPM=scripts/sandbox-npm` adds it
from a locked set: a `package.json`, a `package-lock.json` in which every package names its
registry tarball and SHA-512 (the script refuses one that does not), and a `bin` file that
lists the commands to link. The image's own npm runs `npm ci --ignore-scripts` into
`/usr/local/lib/ahto-npm`, so every tarball is checked against the lock and no install
script runs. Claude Code sets up its command in an install script; the `bin` file links
`claude` to the native binary its platform package ships instead. npm skips an optional
package whose hash does not match rather than failing; the `bin` check then fails the
build, since the program is missing.

### Threat model

The attacker controls everything inside the guest: the command, the files in `/work`, the
guest kernel after boot, and the guest agent's answers. The host trusts nothing the guest
says beyond the protocol's bounds.

| Risk | Control | Proof |
|---|---|---|
| A guest secret leak from ahto's env (I5) | Exec env is whole and explicit; `Validate` refuses nil; the agent never adds its own env | unit tests; live test compares `env -0` in the guest with the request |
| Guest reaches the network (I7) | No network device; only vsock to a gate with an allow list and public-only addresses | live test: direct connect fails, denied host refused, allowed host passes |
| Firecracker escape lands as root on the host (I8) | Jailer only: chroot, per-sandbox uid and gid, new pid, mount, network, IPC and UTS namespaces, default seccomp, cgroup limits | live test reads `/proc/<pid>/status` (uid, gid, `Seccomp: 2`, `NoNewPrivs: 1`), the cgroup and five namespaces |
| Old or wide VMM (I9) | Minimum version; refuse a config with a network interface, balloon, hotplug memory or MMDS | unit tests on the check |
| One sandbox reads another's work (I10) | Separate chroots, uids, cgroups, mount namespaces and work disks | live test with two sandboxes |
| The guest agent (root in the guest) follows a link the command planted | Copy refuses a link anywhere on the path | unit test |
| A config path a user can change runs code as root | Every path in `Config` resolves to root's files in root's directories | unit test |
| A process outlives its sandbox or command (I13) | `cgroup.kill` on the host for Destroy; a guest cgroup per exec, killed on timeout and exit | live test: a `setsid` sleeper is gone |
| Events forged by the guest (I16) | Every event carries `Source` | unit test |
| Symlink race on the jail base (GHSA-36j2-f825-qvgc) | ahto creates and checks the base and the binaries' parents | unit test with a writable parent |
| A huge line or file from the guest exhausts host memory | Line, chunk and copy bounds on read; a `get` buffer grows with the data | unit tests |
| The command user becomes root in the guest | Every account locked, no set-id file in the image, every guest mount `nosuid` | live test: `su -c id` fails, `find / -perm /6000` is empty, mounts are `nosuid` |
| A guest that never answers holds a host call or Stop | Exec deadline of timeout plus 5 s; Stop bounded at 10 s, then killed | unit tests |
| A second provider kills or impersonates the first's sandboxes | Locks on the parent cgroup and the uid range; uid range checked against host users and subordinate ids | unit tests |
| A guest reaches a host service through the gate | The host's own interface addresses are refused | unit test |
| An image package runs or pulls unpinned code | `npm ci --ignore-scripts` from a lock with SHA-512 per package | build refuses a lock without hashes; live test runs `claude --version` |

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
- Jailer probe on the test host, 2026-11-30: the jailer runs Firecracker in the network
  namespace it was started in, so a jailer started from the host leaves the VMM in the
  host's network namespace. The jail is `<base>/<exec-file name>/<id>/root` and the cgroup
  `<cgroup root>/<parent>/<id>`.
- Same day: on a `nodev` tmpfs `/tmp` the boot gets as far as `InstanceStart` and fails with
  "Error creating KVM object: Permission denied".
- Same day: with kernel 6.18.62 and the pinned boot args the guest log shows
  "i8042: PNP detection disabled" and "probe with driver i8042 failed with error -22".
  `SendCtrlAltDel` then never reaches the guest and Stop waited for its deadline (10.05 s).
  Dropping `i8042.dumbkbd` did not help; dropping all i8042 args broke the boot. `SIGINT` to
  the guest's init powers it off in about 100 ms.

### Decided

- One provider-neutral interface in `src/sandbox`; providers in sub-packages.
- A native REST client, not the archived SDK.
- The jailer always; no tap device; egress only through vsock and the gate.
- A per-exec cgroup in the guest so a command's processes die with it.
- Claude Code install is a documented step, not part of the image build.
- Track a sandbox by its cgroup, never by a pid.
- Stop through the agent (`poweroff`), with Ctrl+Alt+Del only as the fallback.
- Refuse a `nodev` base and any config path a user could change, at `New`.

### Built

| Piece | Where | Commit |
|---|---|---|
| Interface, wire protocol, this RFC | `src/sandbox`, `src/sandbox/wire` | 9d5e4ec |
| Firecracker REST client and config check | `src/sandbox/firecracker/client.go`, `vm.go` | 82fef3d |
| Shared stderr tail buffer, `vsock.DialUnix` | `src/internal/tail`, `src/vsock` | bb66688 |
| Guest init and agent, host wire client | `src/sandbox/guest`, `entrypoint/guest` | 6cf4698 |
| Jail launcher and provider | `src/sandbox/firecracker/jail_linux.go`, `provider_linux.go` | 7357879 |
| Image task | `scripts/sandbox-image.sh`, `mise run sandbox:image` | 87e409e |
| `nodev` base refused | `jail_linux.go` | 80169bb |
| `poweroff` op, live test | `wire`, `guest`, `provider_linux.go`, `live_linux_test.go` | 32d5c09, 5d800bd |
| CI lint fixes; the guest test accepts a killed straggler that is a zombie, since a container's PID 1 may never reap it | `firecracker`, `guest`, `sandbox.go`, `wire` | 3a38ca5 |

Reused rather than rebuilt: `src/internal/childenv` for every environment,
`src/internal/atomicfile` for copy in, `src/vsock` for the host side of vsock (its splice is
now exported as `vsock.Splice` for the guest's proxy), `src/egress` for the gate.

Duplicates found and not folded in this PR: process-group kill code in `src/agent`,
`src/git` and the guest; atomic writes in `src/cas` and the adapters next to
`src/internal/atomicfile`; a file lock in `src/lake` next to the provider's locks; string
clipping in `src/forge`, `cli/security.go` and `src/depwatch`. The stderr tail buffer was
folded into `src/internal/tail`; this PR's three clip copies into `words.Clip`; the two
`cgroup.events` polls (host and guest) into `src/internal/cgroup2`.

### Proof (2026-11-30)

| Where | What | Result |
|---|---|---|
| macOS | `go test -race ./src/sandbox/... ./src/vsock/... ./src/internal/tail/... ./src/agent/...`, `go vet` for linux, darwin and windows, `gofmt -l` | pass, clean |
| macOS | `golangci-lint run` with `GOOS=linux` and `GOOS=darwin` on every package this RFC touches | 0 issues |
| macOS | `go test -race ./...` | pass except `TestFunctionCommand`, which needs `-tags=duckdb_arrow` and passes with it |
| CI | `ahto-check run`: lint, vet, vuln, test on Linux | pass |
| Linux test host, user | firecracker, guest and vsock unit tests | pass |
| Linux test host, root | guest unit tests, firecracker unit tests, `TestLive` with `AHTO_FIRECRACKER_LIVE=1` | pass |

`TestLive` on Firecracker v1.18.0, kernel 6.18.62: boot from jailer start to the agent's
hello p50 207.8 ms (min 194.4 ms, max 219.3 ms, 5 boots); Stop 115 ms; git 2.43 and
node v24 run as uid 1000; copy in and out; the guest env equals the request; the guest has
only `lo` and a direct connection fails; `git ls-remote` reaches github.com through the
gate and gitlab.com is refused; a `setsid` child dies with its command; Firecracker runs as
the jail uid with seccomp 2 and no-new-privs, in its own five namespaces, alone in its
cgroup; a second sandbox cannot read the first's work; after Stop and Destroy no cgroup,
jail, process or stage directory is left.

## Security review fixes (2026-11-30)

### Asked

A security review of the PR on 2026-11-30 found six holes. Each is fixed here with a test
that fails before the fix and passes after; none is left as a limit.

### Found and fixed

| Hole | Why it mattered | Fix | Fails before, passes after |
|---|---|---|---|
| The command user (uid 1000) could become root in the guest | The base root leaves root's password empty and ships setuid `su`, and `/` was mounted without `nosuid` | The image locks every account and strips every set-id bit, and the build fails if either remains; the guest remounts `/` read only with `nosuid` and `nodev` | `TestMountsRefuseSetID` (unit); live on the old image: `su -c id` printed `uid=0(root)`, 15 setuid files, `/` mounted `ro,relatime`; live on the new image: all three refused |
| One provider could kill another's VMs | Only the base was locked, but the parent cgroup and the uid range are shared defaults, so a second provider's Sweep killed the first one's live cgroups | Locks on the parent cgroup and the uid range; the range is checked against host users, groups and subordinate ids | `TestClaimRefusesASharedCgroupOrUIDRange`, `TestIDsFree` |
| `AHTO_SANDBOX_NPM` ran unpinned install scripts | `npm install` resolved the dependency tree at build time and ran every package's scripts as the build user | A locked set installed by `npm ci --ignore-scripts`; the script refuses a lock without a registry tarball and SHA-512 per package | build with a hash removed: refused; with a hash changed: npm skipped the package and the build failed; live: `claude --version` from the locked set |
| The host trusted the guest to end calls | Exec had no host-side deadline, and Get allocated 64 MiB before any data came | Exec ends at its timeout plus 5 s; Get grows its buffer with the data, capped at the announced size | `TestClientExecEndsAtTimeoutPlusGrace` (hung before), `TestClientGetGrowsWithTheData` (67 MB allocated before) |
| Unbounded or racy host code | Stop waited on the guest without its own bound; Sweep judged ids by a list of live sandboxes taken before it listed the directories | Stop waits 10 s, then kills and says so; Sweep checks each id right before removing it and holds it from Create | `TestStopIsBounded`, `TestSweepSparesASandboxCreatedMeanwhile` |
| The egress gate let a guest reach the host | It refused loopback and private ranges, but not the host's own public addresses | The host's interface addresses are refused, read at each check; if they cannot be read, everything is refused | `TestGateRefusesHostAddresses` (the gate and its socket check), `TestHostRefusal`, `TestOwnAddr`; all with documentation addresses through a test hook for the host list |

The unit tests for the claims, Sweep and Stop are Linux tests; they ran on the Linux test
host as a normal user and run in CI. Their fail-before proof used a build of the old logic.

### Interfaces

`Provider` and `Sandbox` are unchanged. `wire.Client` gained a `Grace` field (zero means
`wire.ExecGrace`, 5 s). `Stop` now returns an error when the guest did not power off within
its bound, after it killed it. New: `src/internal/cgroup2` (`Populated`, `WaitEmpty`, `Kill`)
and `words.Clip`.

### Proof

`TestLive` on Firecracker v1.18.0, kernel 6.18.62, with the rebuilt guest and image:
pass. Boot from jailer start to the agent's hello p50 209.4 ms (min 207.3 ms, max
220.7 ms, 5 boots), against 207.8 ms before the fixes; Stop 111 ms. With the locked npm
set in the image: pass, boot p50 210.2 ms, `claude --version` answers.

## Exec timeout on macOS (2026-11-30)

### Asked

After the security review fixes merged, `TestClientExecEndsAtTimeoutPlusGrace` failed on
macOS with `read pipe: i/o timeout`, while it passed in CI on Linux. Find the cause and
make the test pass on both systems without weakening what it proves.

### Found

The cause was in the client, not in the test. `open` gives the connection the context's
deadline, so Exec has two timers that fire at the same instant. On Linux the context's
timer usually wins, and Exec returns the cause, `no exit from the agent`. On macOS the
connection's read often fails first; the context is not yet done at that moment, so Exec
returned the raw read error. It failed about one run in three on macOS.

### Decided and built

When a read fails with `os.ErrDeadlineExceeded` and the context has a deadline, Exec waits
for the context to end and then returns its cause. The wait is bounded: the connection's
deadline is the context's, so the context is done at that instant. A read error without a
deadline is returned as before. The other calls do not map the context's cause, so they are
unchanged.

### Proof

`TestClientExecNamesTheTimeoutWhenTheConnectionEndsFirst` makes the connection fail first on
every run: it failed before the fix (`err = i/o timeout`) and passes after. On macOS,
`TestClientExecEndsAtTimeoutPlusGrace` passed 200 runs in a row and every `TestClientExec`
test passed 300 runs; the sandbox packages pass with `-race`.

## WaitEmpty test on Linux (2026-11-30)

### Asked

`TestWaitEmpty` in `src/internal/cgroup2` failed on the Linux test host, also on a clean
`main`, and passed in CI. Find whether the test or `WaitEmpty` is wrong, fix it, and make
sure `WaitEmpty` never reports a busy group as empty.

### Found

The test was wrong. Its writer used `os.WriteFile`, which truncates `cgroup.events` and then
writes it. While `WaitEmpty` polled every 10 ms, a read could land between the two and see
an empty file. `Populated` then found no `populated` line and returned an error, which
failed the test. On the test host (tmpfs `/tmp`) the old test failed 6 of 20 runs.

The kernel never does this: `cgroup.events` is generated whole on each read, so a read sees
one state or the next, never a truncated file. `WaitEmpty` also never reported a group as
empty on that read: an empty or partial file is an error, never `populated 0`, and `Kill`
then stops before it removes the group. So the product code is right and stays unchanged.

### Decided and built

- The test writer replaces the file whole: it writes a temporary file in the same directory
  and renames it over `cgroup.events`, as the kernel presents it.
- `TestWaitEmpty` now rewrites a busy group's file 200 times before it writes `populated 0`,
  and checks that `WaitEmpty` returned only after that last write. It waits for its writer
  before it ends.
- `TestPopulated` also pins that an empty file is an error, not an empty group.
- The only other test writer of `cgroup.events`, in `TestStopIsBounded`, writes once before
  any reader starts, so it cannot race and stays as it is.

### Proof

On the Linux test host, with the new test and the old truncating writer, `TestWaitEmpty`
failed 47 of 50 runs (`has no populated line`). With the fix it passed 50 of 50, and the
whole package passed 50 runs. No root was needed. On macOS the package passes 50 runs with
`-race`.

## Close removes what it made (2026-12-01)

### Asked

After every run on a Linux test host the empty parent cgroup `ahto-sandbox` stayed behind,
and so did the provider's empty base and jails directories. Removing them needed root, so an
operator needed sudo to clean up after a peer. `Provider.Close` should remove the parent
cgroup when it is empty after the sandboxes are gone, and the jails and base directories it
made when they are empty, without racing a new provider that takes the same base. Anything
not empty is left and reported, never forced.

### Found

`Close` destroyed the live sandboxes and released its three locks (the base's `.lock`, the
parent cgroup directory, the uid range), and removed nothing. Each `Destroy` removes its own
jail and child cgroup, so after the last one the parent cgroup and the jails directory are
empty. The locks are taken in one order (base, cgroup, uids), each with `LOCK_NB`, so a
second provider fails rather than waits.

The race to close: a new provider opens the base's `.lock` (or the cgroup directory), the
closing one removes it, and the new one then locks an inode that is no longer at that path.
Two providers would then each hold "the" lock.

### Decided and built

- `New` notes whether the base directory existed. `Close`, after destroying the live
  sandboxes and still holding every lock, runs `tidy`: it removes the parent cgroup, then
  the jails directory, then (only when `New` made the base) the base's `.lock` and the base,
  each only when empty, in the reverse of the lock order. It never removes a non-empty
  directory: what stays is named in the error (`left in place, not empty: ...`). Only then
  does it release the locks.
- The uid lock file is shared by every provider on the host and stays.
- Every taker checks after its lock that the locked file is still the one at the path
  (`stillAt`: device and inode of the open file against an `lstat` of the path). A provider
  that opened the lock file or the cgroup before `tidy` removed it gets "removed by a
  provider that closed meanwhile; try again" instead of a lock on a removed inode.
- Tests (no root; the package's fake cgroup root): `TestCloseRemovesWhatItMade` (all three
  go, and a second provider can claim the same base and close again),
  `TestCloseLeavesWhatIsNotEmpty` (a stray jail and a base `New` did not make stay, and the
  error names the jails directory) and `TestLockOnARemovedCgroupIsRefused`.

### Proof

On the Linux test host, with `Close` and the lock checks as on `main`,
`TestCloseRemovesWhatItMade` failed (cgroup, jails and base "stayed after Close") and
`TestCloseLeavesWhatIsNotEmpty` failed (Close returned nil). With the fix both pass, and the
`firecracker` and `cgroup2` packages pass with `-race`. `go vet`, `gofmt -l` and
`golangci-lint` (Linux) are clean.

## The sandbox host runs alone as root (2026-12-01)

### Asked

A peer that runs dispatched runs in Firecracker needed `ahto serve` as root, because the
jailer needs root. The whole gateway (HTTP, the membership log, the model proxy, every
parser) then ran as root for the sake of one provider. Split it: one small root process owns
the provider, the gateway runs as its user and reaches the provider through a local socket,
and the root process stops and cleans up on a request from that user, so no operator needs
sudo for anything but starting it.

### Found

- No remote provider, no `SO_PEERCRED` check and no privileged helper existed in the code.
  The guest protocol (`src/sandbox/wire`) already carried exec, copy in and copy out as a
  stream of JSON lines, with unknown fields refused and every line bounded.
- The gate (`src/egress`) ran in the provider's process, and the vsock forwarder dialled it
  directly. Exec, copy and the proxy env were written once for the local sandbox.
- `Provider.New` already sweeps jails and cgroups a dead provider left (`Sweep`), and
  `Close` removes what it made (section above).

### Decided and built

- `ahto sandbox host --user <name> --jailer ... --firecracker ... --kernel ... --rootfs ...`
  runs as root and serves one user. It refuses to start when not root, and refuses a
  `--user` that is root. `ahto sandbox stop` (as that user, no sudo) asks it to stop and
  waits until it has. SIGTERM or SIGINT stop it too, and `--exit-when-idle` stops it after it
  ran no sandbox and held no connection for that long. Every stop destroys the sandboxes,
  closes the provider (its cgroup, jails and base go), removes the staged copies, the host's
  folder and the socket folder, and only then answers the stop request; the process exits 0.
- The socket's folder is made by the host as root with mode 0700, opened with `O_NOFOLLOW`,
  locked (`flock`) and checked after the lock to be the same inode at the path (`stillAt`),
  owned by root and not reachable through a folder anyone may write. The socket is made in
  it, chowned to the user and set to 0600, and only then is the folder opened to 0755. A
  folder the host left when it died (it carries the host's mark) is taken over, with a stale
  socket replaced; any other folder that was there is refused and left as it is, and
  anything else at the socket's name is refused.
- Every connection is checked with `SO_PEERCRED`: a uid other than the user's gets no answer
  and is closed, and the refusal is logged at most once a second with the number held back.
  The gateway checks the other way too: it talks only to a host whose peer uid is 0.
- The protocol is the host's own five ops (`info`, `create`, `agent`, `egress` and
  `shutdown`) in the same JSON lines, version "1", each line at most 4 KiB with unknown
  fields refused. No request names a path. `create` takes an id (checked by `ValidID`), memory,
  vCPUs, work disk size (bounded as for a local sandbox) and whether egress is on, and its
  connection becomes the sandbox's lease: `stop` and `destroy` go on the lease only, and the
  sandbox is destroyed when the lease closes. `agent` and `egress` name an id the host made
  for a lease it holds; anything else is refused.
- Streams stay streams: `agent` splices the connection to the guest agent's vsock port, so
  exec, copy in and copy out run the guest protocol end to end; `egress` connections wait at
  the host (at most 8 per sandbox) and each guest connection to the gate is spliced to one.
  The gate itself runs in the gateway (`openGate`), as for a local sandbox.
- Limits: 512 connections at once plus 4 spare ones that take only a stop, creates at 10 a second with a burst of 16, a 10 second
  deadline to read a request and write a reply, the provider's own `max_sandboxes`.
- The host runs checked copies: with `--jailer-sha256` and the like it copies each binary
  into its own folder (`O_EXCL`, `O_NOFOLLOW`, regular files only), hashes the copy and sets
  it 0555 (binaries) or 0444 (kernel and root image); a mismatch removes the copy and stops
  the start. Without a hash the path must pass `trustedPath` as before.
- The gateway uses it with `agents.dispatch.firecracker.host_socket`; `src/agent` only
  chooses that provider. `firecracker.Remote` implements `sandbox.Provider` over the socket.
- The all-root mode is gone: `ahto serve` no longer opens the provider itself. Nothing needs
  it, since starting the host takes the same one sudo that the old mode took, and keeping it
  would keep a way to run the whole gateway as root. Settings that still name the jailer's
  files get a warning that points to `ahto sandbox host`. The provider itself stays: the host
  runs it, and the live tests use it directly.
- A gateway that finds no host at its start takes no dispatched run until it restarts, so the
  host is started first (docs/agents.md says so).
- Shared code: `guest` holds exec, copy and the proxy env for both the local and the remote
  sandbox; `openGate` starts the gate for both; `lockCgroup` became `lockDir`, which the host
  also uses for its folders; `vsock.Splice` and `vsock.Throttle` are exported and reused.

### Threat model of the split

| Risk | Control | Proof |
|---|---|---|
| Another local user connects to the host | Socket 0600 owned by the user in a root 0755 folder; `SO_PEERCRED` on every connection; no answer, logged | `TestHostRefusesAnotherUser`; `TestLiveHost` (root's own connection is refused) |
| A squatter poses as the host to the gateway | The gateway refuses a host whose peer uid is not 0 and sends it nothing | `TestGatewayRefusesASquatter` (a real listener of an ordinary user; `NewRemote` and `StopHost` refused, nothing sent) |
| The gateway user asks for a path or an id outside its sandboxes | No request carries a path; unknown fields refused; ids only from the host's leases; `stop` and `destroy` only on the lease | `TestHostRefusesWhatIsNotItsUsersSandbox` |
| A symlink race on the socket folder or the host's folder | Made as root, `O_NOFOLLOW`, `flock`, same inode after the lock, owner and mode checked, no world-writable folder on the way; 0755 only after the socket is 0600 | `TestHoldDirRefusesWhatIsNotItsOwn`, `TestListenOpensTheFolderLast` |
| A path names a system folder (`--socket /run/x.sock`, `--dir /var/lib`) | A folder that was there is taken over only when it carries the host's mark; any other is refused and never chmodded, emptied or removed | `TestHoldDirTakesOverOnlyWhatAHostMade` |
| A swapped binary, kernel or image | Copies checked against a sha256, `O_EXCL`, regular files only, 0555 or 0444, at most 8 GiB; the host runs the copies | `TestStageFileChecksTheCopy`, `TestStageFileRefusesTooLarge`; `TestLiveHost` checks the provider runs the copies |
| The user's own connections fill the host | Waiting egress connections are bounded per sandbox (8) and in all (a quarter of the 512 slots); a waiter whose gateway closed it is dropped at once; 4 spare slots past the 512 take only a stop or info request | `TestHostBoundsWaitingEgress`, `TestHostKeepsRoomToStop` |
| An error tells the user what only root may see | A failed create, destroy, stop, agent dial or host stop returns a short message with an error id; the detail (jailer and Firecracker log tails, host paths) goes to the host's log under that id. Errors about the request itself are told as they are | `TestHostKeepsCreateDetailInItsLog` |
| The host is killed with sandboxes live | The next start takes over its own folders (stale socket replaced, copies staged again) and `New` sweeps the jails and cgroups left | `TestHoldDirRefusesWhatIsNotItsOwn` (takeover), `TestSweepSparesASandboxCreatedMeanwhile` and the `Sweep` tests |
| The gateway is compromised | It can create, use and destroy bounded sandboxes and stop the host, nothing else: no command runs on the host, no path or binary comes from it, and every request is bounded and rate limited | `TestHostRefusesWhatIsNotItsUsersSandbox`, `TestRemoteRunsASandboxThroughTheHost`, `TestLiveHost` |
| A stop leaves a process, cgroup or folder | Stop answers only after all is removed | `TestStopHostWaitsUntilAllIsRemoved`, `TestHostExitsWhenIdle`; `TestLiveHost` checks `/proc`, the cgroup and both folders |

The uid lock file under `/run` is shared by every provider on a machine and stays, as in the
section above.

The host serves a uid, not a process. `SO_PEERCRED` tells the user, so any process that user
runs, not only the gateway, can create sandboxes (within the bounds above), use the ones its
leases hold and stop the host. The host is as safe as that user's account: run it for a
service user that runs nothing but the gateway.

### Review follow-up (2026-12-01)

An independent security review of the split found no exploitable hole and four weaknesses,
fixed before the change leaves draft:

- **Pre-existing folders.** `holdDir` took over any root-owned folder that was there and set
  it 0700, then 0755, so `--socket /run/x.sock` or `--dir /var/lib` changed the mode of `/run`
  or `/var/lib` (and the host's stop would have emptied `bin` there). The host now writes a
  mark (`.ahto-sandbox-host`, a regular file, `openat` with `O_EXCL` and `O_NOFOLLOW`) into
  each folder it makes, and takes over a folder that was there only when it carries that mark
  as a regular file of the owner; it chmods nothing before that check. A folder left in place
  because it is not empty keeps its mark. A host that dies between making the folder and
  writing the mark leaves an empty unmarked folder, which the next start refuses with a
  message that names it.
- **Connection cap.** The 512 slots could all be held by the user's own waiting egress
  connections (8 for each of 64 sandboxes), and a waiter was not read after it was queued,
  so one its gateway had closed kept its slot. The user was then shut out of stop and agent
  calls. Now a read watches each waiter until the relay takes it (the gateway sends nothing
  before its turn, so a read that returns means it closed): the waiter is closed and its slot
  freed. All sandboxes together keep at most a quarter of the slots waiting. Four spare slots,
  taken only when the 512 are, serve only `shutdown` and `info`.
- **Error detail.** Create errors carried the jailer's and Firecracker's log tails and host
  paths to the gateway's user. A failure in the host now reaches the user as "the sandbox host
  could not create the sandbox (error ABCD2345 in its log)", and the host logs the detail with
  `error_id`. Errors about the request (a bad id, a full host) stay as they are.
- **Who is served.** The paragraph above states that the host serves a uid.

Small fixes from the same review: a staged copy is capped at 8 GiB (`stageMaxBytes`), so a
path to a huge file cannot fill the disk before its sha256 is found wrong. The other nit, that
the provider's `tidy` removes the jails folder when it did not make the base, was checked and
kept: `New` always makes the jails folder itself, so removing it when empty is right.

Folded while there: `ask` in `remote.go` is the one deadline, write and read of a request
(used by `open` and the sandbox's `stop` and `destroy`); `tidy` uses `removeEmpty` for the
base; `writeNew` makes a new file (`O_EXCL`, `O_NOFOLLOW`, mode set last, removed on error)
for both `stageFile` and the jail's `placeImage`.

### Proof (2026-12-01)

On a Linux test host (Go 1.27.4): at the base commit the new tests do not build (there is no
host, `relayFunc` is undefined). With the change, `go test -race` passes for
`./src/sandbox/...` and `./src/vsock/` as an ordinary user, three runs in a row. As root,
`TestLiveHost` passes: the host runs as root, a copy of the test binary runs as the user who
ran sudo and boots a sandbox through the host, copies a file in and out, runs a command as
uid 1000, reaches an allowed host through the gate and is refused another, leaves a second
sandbox live and stops the host. Root's own connection was refused, and afterwards no
process, cgroup or folder of the host was left. `TestLive` passes as before. `go vet`,
`gofmt -l` and `golangci-lint` (Linux and macOS) are clean.

After the review follow-up, on the same host: the new tests, built against the code before
the fixes (with the three new names stubbed), fail as expected: unmarked folders are held and
set 0700, the made folder has no mark, a copy past the cap is staged, the create error
carries the host path, a stop request on a full host is refused (broken pipe), and an eleventh
waiter is kept. With the fixes, the host, folder, stage and remote tests pass ten runs in a
row with `-race`, `./src/sandbox/...` and `./src/vsock/` pass, and as root `TestLiveHost` and
`TestLive` pass, including the check that the provider runs the staged jailer and
Firecracker. `TestHostRefusesAnotherUser` sometimes saw a broken pipe instead of EOF when the
host closed the connection before the request was written; `unanswered` now counts that too.

## Host requirements, a live-test task and the host's own binary (2026-12-04, issues 729, 733, 734)

### Asked

- 729: the docs did not say what a peer machine needs (KVM, nested virtualization,
  containers, cgroup v2, the install step), so a reader could not tell up front whether a box
  can be a peer.
- 733: the live tests (`TestLive`, `TestLiveHost`, `TestDispatchLive`) had no task. The only
  hint, `sudo -E go test`, fails where Go comes from mise: `sudo` resets `PATH` to
  `secure_path`, and `sudo -E env PATH=$PATH` makes root write into the user's Go caches.
  `TestDispatchLive` is in another package, so a `-run` on the first one skips it.
- 734: `sudo ahto sandbox host` fails with the default `~/.local/bin` install, and
  `sudo ~/.local/bin/ahto` runs, as root for its whole life, a file its user can rewrite. The
  host checked its jailer, firecracker, kernel and rootfs but not itself.

### Found

The issue reports (2026-12-04) were checked against the code: `trustedPath` is applied to the
four files and not to `os.Executable()`; `scripts/sandbox-image.sh` writes to `dist/sandbox`
and says "install them as root" without a command. A working recipe from issue 733 (build the
test binaries as the user, run them under `sudo` from the package folders) passed three
runs of three on Firecracker 1.18.0.

### Decided and built

- `docs/agents.md`: a "Host requirements" list and the `install` lines (ahto, firecracker,
  jailer, kernel, rootfs), and the host command runs `/usr/local/bin/ahto`.
- `scripts/sandbox-live.sh` and the `sandbox:live` mise task: build both test binaries as the
  user, run only them under `sudo`, from their package folders, with
  `AHTO_FIRECRACKER_LIVE=1` and the image directory. It stops with one line off Linux or
  without `/dev/kvm`. The comment on `TestLiveHost` and a "Live Firecracker tests" section of
  `docs/development.md` point at it.
- `ahto sandbox host` checks its own executable with the rule it applies to the jailer
  (`firecracker.TrustedPath`, an export of `trustedPath`) right after the root check, and
  refuses with the `sudo install` line. No second rule was written.

### Proof

On macOS (no KVM, no root): the CLI package builds and its tests pass; `GOOS=linux go vet`
of the touched packages and `shellcheck`-style `bash -n` of the script are clean. The Linux
unit test for the refusal (`TestCheckHostBinary`) runs in CI. Not proven live: the task
itself and the host's refusal on a Linux host with KVM.

## A preflight before the first run (2026-12-04, issue 728)

### Asked

`ahto doctor` checked Git, the lake and DuckDB and nothing the sandbox needs. On a host
without usable KVM everything looked fine until the first dispatched run failed at boot,
with a Firecracker log line that did not name the cause. `ahto sandbox host` started
without checking KVM either. A search of the source for `/dev/kvm` found nothing.

### Found

The provider already enforces the file rules (`trustedPath`), the `nodev` rule
(`devicesAllowed`), the uid range (`idsFree`) and the minimum version (`checkVersion`), but
only when it starts or when the first microVM boots. No code checked KVM, the CPU flag or
cgroup v2 before the jailer ran.

### Decided and built

One function, `firecracker.Preflight(Config)`, returns findings (`preflight.go`, with the
Linux-only file, nodev and uid checks in `preflight_linux.go`). It reuses `trustedPath`,
`devicesAllowed`, `idsFree`, `checkVersion` and the new `DefaultUIDBase` and
`DefaultMaxSandboxes` constants, so no rule is written twice.

- `sandbox kvm`: `/dev/kvm` exists, is a character device, opens read-write. The message
  for a missing device names `kvm_intel` or `kvm_amd`, nested virtualization and the
  container case. A non-root user who cannot open it is told root can (the host runs as root).
- `sandbox cpu`: `vmx` or `svm` in `/proc/cpuinfo` on amd64.
- `sandbox cgroup`: cgroup v2 with the `cpu`, `memory` and `pids` controllers.
- With paths set: root-owned jailer, firecracker, kernel and rootfs; both binaries at
  `MinVersion` or newer and from one release (run only after the trust check passes);
  a base directory not on `nodev`; a free uid range.

`ahto doctor` runs it inside the same `check` list (no second framework). A failed check is
a warning on a peer that sets nothing under `agents.dispatch`, and an error on one that
does, so a laptop never fails doctor. Off Linux the one line says "not available on
<os>". `StartHost` runs it before it does anything else and refuses to start with the
failed lines.

### Proof

On macOS (no KVM): the unit tests for each check, built on files the test makes, and
`TestDoctor` pass; `Preflight` reports "not available on darwin" and no problem.
`GOOS=linux go vet` of the package and its tests is clean. Not proven live: a run on a Linux
host with and without KVM (the live Firecracker tests need one).

## TestLiveHost flake: show the host's log (2026-12-09, issue 1310)

Asked: find why "firecracker root tests" sometimes fails in TestLiveHost / TestLiveHostGateway
with "the sandbox host could not create the sandbox (error TPAAUSTB in its log)".

Found: run 48183678080 (PR 1307, head 20c142c2, 2026-12-08). The gateway's first Create failed
1.48s into the gateway run; the same check passed on the next head and on two other PRs, and
PR 1307 did not touch the sandbox host. The error text is by design: `Host.shown` keeps the
backend's error (paths, jailer and Firecracker output) in the host's log and gives the gateway
only an id. The test collects that log in `syncBuf` but printed it only when it asserted on it
after a successful run, so on this failure the CI log has the id and nothing to look it up in.
The cause cannot be found from the CI log. Not ruled out: a leftover socket, tap or cgroup from
the test before it, jailer readiness timing, runner limits.

Decided: no retry, skip or longer timeout. When TestLiveHost fails for any reason, it now prints
the host's log (after the host has stopped), so the next failure names its cause.

Built: a cleanup in `live_host_linux_test.go`. Not proven live (needs a KVM host and the flake).

## Update 2026-12-10: a cap on all guests together (issue #1465)

Asked: the host capped each guest (memory.max = guest RAM + 128 MiB, cpu.max, pids.max 64) but
set no limit on the parent group, so up to 64 guests of 512 MiB (32 GiB and overhead) could run
with no total cap.

Found: `claim` in provider_linux.go made the parent group and wrote nothing to it; the host
takes its configuration from `ahto sandbox host` flags, not from the gateway's settings. Two
places computed a guest's memory.max (the jailer command and, now, the admission check); both
use `guestLimitMiB`.

Decided: two flags of the host, `--parent-memory-mib` (default 2048) and `--parent-pids`
(default 256), and no gateway setting. The security read (2026-12-10) found the first draft's
setting never reached a host started by hand with sudo (the gateway only connects to its
socket, `NewRemote`); two sources would disagree, so the flags are the one source. The host
writes them to the parent's memory.max and pids.max at start. `reserve` refuses a sandbox whose
memory.max would take the sum of the running guests' over the memory cap, or whose pids.max (64
each) would take the sum over the pids cap, with the reason `sandbox_host_full` carried over the
host socket (`hostReply.Reason`) and returned by the agent as ResourceExhausted with an
ErrorInfo. A refusal beats an out-of-memory kill. The host refuses to start when a cap is under
one default guest (640 MiB; 64 pids) and refuses an existing `--parent-cgroup` that holds
processes or a group below it with no jail of the same name under the host's jails folder
(cgroupfs holds no marker file; the jail is ahto's own proof that it made the group). Decided
2026-12-10 after the security delta check: a foreign group whose children merely have sandbox-id
shaped names (`burstable`, `besteffort`) was accepted, and Sweep killed and removed each child.
The check now runs after the cgroup lock is taken, so the group cannot change before the limits
are written. An existing group with no group below it is accepted (nothing for Sweep to kill;
what a host that died after its sandboxes ended leaves); Close removes it when empty. Sweep
killing by name alone predates this change; it now reaches only groups ahto can prove it made.
On real cgroupfs `tidy` removes no limit file and resets no limit: the group's rmdir succeeds
only when it has no process and no child. The byte math is int64. The default allows three default guests where 64 were allowed
before; the largest guest never fits by default (docs/agents.md, docs/releases/README.md). No
reload: the host reads its flags once.
RFC 0030's run-lifecycle design (PR #1464) owns the wider lifecycle and is not edited here.

Built: parentcap.go (`guestLimitMiB`, `checkParentCaps`, `admit`, `checkParentGroup`, `writeParentLimits`), the Config fields and
validation, the flags, the reason mapping in src/agent/sandboxed.go, docs/agents.md. Tests run on
the Mac against a fake cgroup directory; not proven on a live host.

## Update 2026-12-11: the jail check waits for the VMM to exec (study 0070)

With `--new-pid-ns` the jailer's parent exits while its child may not yet have chrooted, dropped its ids and exec'd, so the check in `boot` once saw the jailer, root, and refused (run 48717213476). `jailPID` now waits (5 ms steps, bounded by the boot context and 2 s) until the cgroup's one process runs the jail's Firecracker file, then requires all four uids and gids to be the jail's id and the supplementary groups empty or only that id; a mismatch of the running VMM refuses at once and the jail is destroyed; two processes are refused; the deadline error names the exe last seen. TestLive repeats create and destroy 20 times. Built: jail_linux.go (`jailPID`, `jailLook`, `procExe`, `procStatus`, `procRoot`). Not proven live. The decision is ADR 0077.

## Update 2026-12-11: follow-ups to #1475 (sandbox exec)

Asked: four loose ends after #1475. Found and decided, each with its test:

- The live host tests could skip unseen. `sandbox.yml` checked only TestLive and TestLiveHost.
  It now runs `scripts/sandbox-live-check.sh` on the root run's log: TestLive, TestLiveHost,
  TestLiveHostParentCap and TestLiveHostKilledSweep must print a top-level PASS, and a SKIP or a
  missing line fails the job. TestLiveHostCapGateway is the child TestLiveHostParentCap starts as
  the user, so run alone it skips by design; its PASS is the one the parent echoes into the log
  (an indented line), and only that one is required. Proved by `sandbox-live-check-test.sh`
  (task `sandbox:live-check:test`, in ci/checks.json) on fixture logs. Not proven: a run on the
  Linux runner (the firecracker root tests of this PR's checks are the first).
- `killAll` ignored a failed cgroup.kill write. It now returns that error, then waits at most
  `killWait` for the parent group to empty (`cgroup2.WaitEmpty`, the helper Kill uses) and returns
  an error when a process is left. `shutdownWithin` logs it and its returned error says the kill
  failed instead of "killed". A group that is gone is a clean stop. Tests:
  `TestKillAllReportsWhatFailed` (plain files for cgroupfs, no root) and the stop test
  `TestHostStopGivesUpAtTheBound` with a failing backend kill.
- The disk bound was checked in `create`, before `reserve` took its lock, so two creates could
  both pass. The check is now `host.admitDiskLocked`, called by `reserve` under `h.mu`, and
  counts each live guest's whole work disk (its `workMiB`, not the blocks written so far; a guest
  still booting has written none). `admitDisk` is gone (one implementation). Tests:
  `TestReserveDiskBoundHoldsUnderConcurrency` (two concurrent reserves, small bound: one
  admitted) and `TestReserveAdmitsDisk`.
- `$/.github/workflows/windows.yml` in `release.yml` was NOT changed: ADR 0008 (Note 2026-12-03)
  records it as the deliberate self-repository form GitHub added on 2026-07-30, chosen because
  zizmor flags the `./` form; it is not a typo, and releases using it passed on 2026-12-11. The
  stale `go get go@1.27.4` line of atlas/roles/go-engineer.md now reads 1.27.5, the pin in
  mise.toml (go.mod says `go 1.27`).

The root-cause study is atlas/studies/0068.

## Update 2026-12-16: a local run as its own user (agents.run_as)

A local CLI run (not a microVM) can start its program as another user, `agents.run_as`
(`AHTO_AGENTS_RUN_AS`), so the program has its own home and cannot read the gateway's keys,
write token or sessions. It refuses root, the gateway's own uid or gid and a home that is not a
clean absolute path, and a failed switch refuses the run instead of falling back (ADR 0080,
`src/agent/runas.go`). This is the weaker, same-container sibling of the sandbox provider: it
protects files, not the network. In the claude image the ahto binary carries file
capabilities for the switch, so it is `root:ahto 0750` and the agent user is outside group
ahto and cannot start it; `/data` is 0711 (passable to reach the agent's home, not listable).
The agent still reaches the gateway API on loopback (Study 0065).

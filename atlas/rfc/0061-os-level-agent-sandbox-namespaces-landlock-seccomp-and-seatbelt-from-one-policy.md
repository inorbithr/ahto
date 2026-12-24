---
kind: rfc
number: 61
title: An OS-level agent sandbox, namespaces with Landlock and seccomp on Linux and Seatbelt on macOS, from one policy
status: draft
date: 2026-12-16
public: false
summary: "Extends RFC 0028. A local agent run (the claude and codex programs started on the machine that serves the request) gets two layers: layer 1 is the separate Unix user of ADR 0080 (agents.run_as, PR 1411); layer 2 is an OS sandbox the ahto binary sets up itself. On Linux that is user, mount, pid, net, ipc and uts namespaces, Landlock for the file system (the worktree read and write, the toolchain read only, nothing else), a seccomp filter and no_new_privs, with the network namespace reaching the world only through the egress gate in src/egress. Inside Docker without extra privileges the namespaces are not available, so the default there is Landlock, seccomp, no_new_privs and the run user; what it cannot do is listed. On macOS a per-run Seatbelt profile (sandbox-exec) is generated from the same policy. Windows has no native sandbox and runs agents on a Linux peer. One sandbox.Policy type feeds every provider (namespace, seatbelt, the existing Firecracker), is set under agents.os_sandbox, and GetInfo names the active sandbox as a capability. Every program an agent runs is written to the run table as an exec event with the interpreter, the script path, its sha256 and its content. The sandbox's only way out is ahto's own gateway: model API calls go to the gateway's model route (egress.Passthrough with the caller's own login, filtered by WASM functions on the wazero runtime of RFC 0007; designed in the model route RFC, to follow), the run's MCP calls go to the gateway's MCP route with the run's own credential, and every other allowed host goes through the CONNECT gate (egress.Gate) with its host allow list and public-address check; the run never gets local or loopback trust on the gateway. Decided 2026-12-16: the namespace provider is the default local provider, Firecracker stays the opt-in provider for other people's work."
---

## Problem

RFC 0028 gave ahto one sandbox interface and one provider, a Firecracker microVM. It needs Linux
with KVM and a root-run sandbox host, so it cannot serve the places agents run most:

- a gateway in a container (no `/dev/kvm`, no root, no jailer);
- the desktop apps, which run the claude and codex programs on the owner's own Mac;
- a laptop without KVM.

There a run is still a local child process (RFC 0028 "Update 2026-12-16", ADR 0080): it can read
every file its user can, reach every address the machine reaches, and start any program. PR 1411
fixes the first half of that for files the gateway owns (a separate user, so the gateway's node
key, write token and sessions are out of reach). Study 0065 (2026-12-09, in PR 1411) lists what it
leaves open: the agent still reads and writes everything its own user can, it still reaches the
gateway API on loopback as a trusted caller, and it reaches the whole internet. The Claude CLI has
a sandbox of its own for its Bash tool (`Task.Sandboxed`, `src/agent/claude.go`); it covers one
program's one tool and not codex, not hooks, not MCP servers and not what a script spawns, and
ahto cannot observe or report it.

This RFC adds the missing middle: an OS sandbox ahto builds around the whole agent process
tree, with no dependency beyond the one binary (ADR 0008), the same policy on every OS, and a
log of everything the agent ran.

## What exists, and what this reuses

| Existing | Where | Used for |
|---|---|---|
| `sandbox.Provider`, `Sandbox`, `Capabilities`, `Spec`, `ExecRequest`, `Event`, `Env`, `CleanPath` | `src/sandbox/sandbox.go`, `src/sandbox/env.go` | the interface the new providers implement; nothing is renamed |
| Firecracker provider, guest agent, jailer launcher, uid range, cgroup tracking | `src/sandbox/firecracker`, `src/sandbox/guest` | stays the provider for hostile code; its `Spec.Egress` becomes part of the policy |
| `egress.Gate` (CONNECT proxy, per-run token, host and port allow list, public addresses only), `egress.Mux`, `egress.Passthrough` | `src/egress/gate.go`, `egress.go`, `public.go`, `passthrough.go` | the sandbox's way out is the gateway: the Gate carries every allowed host except the model API, `Mux` serves the MCP route beside it, and `Passthrough` is the base of the model route (the model route RFC, to follow, designs it: the caller's own login, WASM filters on the RFC 0007 runtime). `egress.Route` and `NewHandler` (a per-run credential proxy) are not the model path of this design |
| `src/vsock` forwarder | `src/vsock` | the microVM's route to the gateway's sandbox listener; the namespace provider uses a unix socket instead (below) |
| Run user (`agents.run_as`) | PR 1411: `src/agent/runas*.go`, `src/internal/procgroup/runas_unix.go` | layer 1; the sandbox starts the program as this user |
| Run table and events, `runs.Patch.Commands` | `src/runs`, `src/agent/sandboxed.go` (the `Bash` command list, `maxCommands`) | the activity log below extends them |
| `childenv` allow-list environment | `src/internal/childenv` | the sandboxed program's whole environment |
| `agents.dispatch.egress_hosts`, `egressName` | `src/agent/settings.go`, `src/agent/dispatch.go` | the host list of the policy |
| `buildinfo.Declare`, `Capabilities`, and PR 1730 (`protocol.Options.Features`, ADR 0082) | `src/buildinfo`, `cli/settings.go` | how GetInfo names the active sandbox |
| `procgroup`, `cgroup2` | `src/internal/procgroup`, `src/internal/cgroup2` | process-group kill and, where writable, cgroup limits |

Overlap found while writing this (to be resolved, not duplicated):

- `Task.Sandboxed` and `sandboxSettings` in `src/agent/claude.go` turn on the Claude CLI's own
  sandbox. Under this RFC `Task.Sandboxed` stays as it is for the CLI's tool-level sandbox; it is
  not a provider. When the OS sandbox is active the CLI's own sandbox is left off (running one
  inside the other fails on the CLI's own namespace use and adds nothing ahto can report).
  Corrected 2026-12-23: on macOS sandboxes do not nest, so an agent's own sandbox setting does
  not start inside ours. This was seen with the own sandboxes of both claude and codex.
- `localrun.go` (`LocalSandbox`, `NewLocalRunner`, `ErrNoSandbox`) runs a local run in the
  Firecracker provider. It is the same path with a different provider; the new providers plug
  into `sandbox.Provider` and `LocalRunner` is reused, not copied.
- PR 1411 edits this RFC's parent (RFC 0028) with a short run-user section. This RFC links it and
  does not repeat it.
- No other open PR on 2026-12-16 designs an OS sandbox, Landlock, seccomp or Seatbelt (checked
  against every open PR's changed files and titles).

## Decision (2026-12-16)

1. Two layers. Layer 1: the run user (ADR 0080), built on, not redesigned. Layer 2: an OS
   sandbox, chosen per host by the policy's `provider` (default `auto`).
2. The namespace provider is the default local provider on Linux, Seatbelt on macOS.
   Firecracker (RFC 0028) stays for dispatch to a peer and for code that must be treated as
   hostile. The namespace provider is a boundary against a mistaken or prompt-injected agent and
   its tools, not against a kernel exploit; this RFC says so wherever it matters.
3. One `sandbox.Policy`, one place in settings, one report in GetInfo.
4. Everything an agent executes is logged with the script's hash and content.
5. Decided 2026-12-16: Firecracker stays as the opt-in provider for running other people's work
   (dispatch from a peer under RFC 0030, shared team servers). There is no new Firecracker work in
   this RFC; the namespace provider is the default for a run on the owner's own machine.
6. No new dependency: syscalls through `golang.org/x/sys/unix` and BPF assembled with
   `golang.org/x/net/bpf`, both already in `go.mod`; no bubblewrap, no libseccomp, no cgo.

## Design

### 1. The layers

```mermaid
flowchart TB
  subgraph Host["the machine or container that serves the request"]
    G["gateway: node key, write token, sessions, API"]
    GT["gateway sandbox listener: model route (RFC to follow), MCP route with the run credential, CONNECT gate with per-run token, host allow list, public addresses only"]
    subgraph L1["layer 1: its own Unix user (ADR 0080, agents.run_as)"]
      subgraph L2["layer 2: OS sandbox (this RFC)"]
        A["agent program and everything it starts"]
      end
    end
  end
  A -- "only socket it can reach" --> GT
  GT -- "model API via the model route; other allowed hosts via CONNECT" --> Net[("internet")]
  G -. "no path from the sandbox" .-x A
```

Layer 1 is what PR 1411 builds: `agents.run_as` resolves a user, refuses root and the gateway's
own uid and gid, gives it its own HOME, TMPDIR and `CLAUDE_CONFIG_DIR`, and refuses the run when
the switch fails. The sandbox starts the program as that user; it never starts it as the gateway's
user when the setting is set. Layer 2 is independent: with `run_as` empty it still works (on a
desktop the user is the owner's own, and the sandbox then is the only boundary, which the report
says), and layer 1 still works without layer 2 as today. Setting `os_sandbox.mode: require` with
`run_as` empty on a gateway that serves other people is refused at start-up (a run user is
required there, same reason as ADR 0080).

### 2. The policy: one type for every provider

New in `src/sandbox` (no new package; `Spec` and `Provider` stay as they are):

```go
// Policy is what a sandboxed program may do. Everything not listed is denied.
type Policy struct {
	Version  int      // 1; a provider refuses a version it does not know, and a stored policy is never read as a newer one
	Read     []string // absolute paths, read only: the toolchain, system libraries, the CA bundle
	Write    []string // absolute paths, read and write: the worktree, the run's own TMPDIR and HOME
	Hide     []string // paths inside Read or Write that stay unreadable; see "Who enforces Hide"
	Egress   []string // hosts the CONNECT gate allows, as in Spec.Egress (RFC 0028); the model API is not here, it goes through the model route
	Ports    []uint16 // gate ports; empty is 443
	Gateway  bool     // the run may reach the gateway's MCP route (the run's own credential); never the API
	Procs    int      // most processes and threads, 0 is the provider's default
	MemoryMB int      // 0 is no limit where the provider cannot enforce one
	WallSec  int      // run time bound, 0 is the run's own
}
func (p Policy) Validate() error // absolute, clean (CleanPath), no overlap Hide and Write that widens, no "/" in Write
```

Added 2026-12-23: **a path in `Read` that lies inside a path in `Write` is read only there.** It
narrows the write, and no `Write` path may lie inside it. This is how the git hooks and config of
item 3 in section 11 stay read only inside a writable worktree or git folder. The `landlock`
provider cannot enforce it, for the reason under "Who enforces Hide" (Landlock only allows, it
cannot carve a hole out of a subtree it granted).

- A path is checked with `sandbox.CleanPath`; a symlink is resolved once when the policy is built
  (`filepath.EvalSymlinks`) and the resolved path is the one that is allowed, so a policy can never
  name a link that later points elsewhere. A path that does not exist is refused, not created.
- `Validate` refuses `/` and the user's whole home in `Write`, any path under the gateway's data
  folder and under the node key's folder (the layer 1 files), and a `Read` that contains `/proc`
  or `/sys` wholesale (see "Escapes").
- `Spec` (RFC 0028) gains `Policy *Policy`. The Firecracker provider reads `Egress` from it and
  ignores the path lists (the microVM has its own disk); that keeps one source for the host list.
- Defaults come from one function, `DefaultPolicy(task Task, goos string)`, in `src/agent`:
  `Write` is `Task.Dir` (the worktree), `<run>/tmp` and `<run>/home`; `Read` is the toolchain
  (`/usr`, `/lib`, `/lib64`, `/bin`, `/sbin`, `/etc/ssl/certs`, `/etc/resolv.conf` is not
  included, `/opt` entries named in settings) and, on macOS, `/System`, `/Library`, `/usr`,
  `/bin`, `/private/etc/ssl`. the git hook and config files are protected in every mode and on every provider, not only
  for `Task.Isolated` (section 11, item 3), because an agent that writes a hook can make the
  owner's later git commands run its code outside any sandbox.
- Added 2026-12-23: in a linked git worktree a commit writes to the repository's common git folder
  (`worktrees/<name>/index.lock`, `objects`, `refs`), so it fails when only the worktree is
  writable. `DefaultPolicy` puts that folder into `Write`, found from the worktree's `.git` file
  and its `commondir` file, never by running git.

**Who enforces Hide.** Landlock only allows: a rule can grant a subtree but cannot carve a
hole out of one it granted, and granting a directory's children one by one gives no create,
remove or rename in that directory, which breaks `rm`, `mv`, atomic saves, `git checkout` and
`git commit` (`index.lock`, `ORIG_HEAD`, `packed-refs`) and npm lockfile rewrites; granting create
and remove on `.git` would let a hook be renamed. So on the `landlock` provider (Docker default)
the worktree, `.git` included, gets full rights and `Hide` is not enforced: the provider reports
`hide: partial`, and hook protection is claimed only by the providers that can enforce it. The
`namespace` provider enforces `Hide` by mounts (a read-only or empty bind over the path, which
cannot be renamed or removed while mounted), and Seatbelt by a `deny` placed after the allows.
The report names which providers enforce it (`agent-sandbox.hide`). This loosens section 11 item
3 on the landlock provider only; the narrowest compensation is a check at run end (item 3) that
rebuilds the config from an allow-list and restores the hooks folder, behind `safeGit` and a crash-safe check, and alerts the owner. `mode: require` on a
gateway that serves other people refuses `hide: partial` and points to the namespace provider. A non-isolated run on the owner's own checkout under the landlock provider cannot keep its config read only: it reports `hide: partial` and the run page says the config may change during the run. The config snapshot, the allow-list rebuild and the `safeGit` lock (item 3) apply to any config file the provider cannot make read only, whatever the kind of run, not only to an isolated worktree's.

Where it lives in settings (`src/agent/settings.go`, with a line each in `.env.example`, which the
existing `TestEnvExampleMatchesCode` checks):

```yaml
agents:
  os_sandbox:
    mode: auto          # off | auto | require; default off in phase 1, auto from phase 4
    provider: auto      # auto | namespace | seatbelt | firecracker
    read: []            # extra read-only paths, besides the defaults
    write: []           # extra writable paths
    egress_hosts: []    # extra hosts through the CONNECT gate, besides toolchain_hosts
    toolchain_hosts: [default]  # the default list below; [] turns it off
    net: gate           # gate | none (none: no network at all; a claude run cannot reach the model route)
    extra_write: []     # owner-only, see "Owner override"
    extra_read: []
    # AHTO_AGENTS_OS_SANDBOX_MODE, AHTO_AGENTS_OS_SANDBOX_PROVIDER, ...
```

Corrected 2026-12-23: `extra_read` and `extra_write` are left out. `read` and `write` are
already the machine owner's own settings, so one pair is enough. `provider` also takes
`landlock`.

`off` changes nothing for existing installs (the same rule PR 1411 follows). `auto` uses the best
provider the host can run and says which in GetInfo and in the run's first event. `require`
refuses a run when none can run (never falls back silently), and is what a gateway serving other
people should set. A task may ask for less than the settings allow (a smaller `Read`/`Write`, fewer
hosts), never more, the same rule `agents.dispatch.egress_hosts` already applies to a dispatched
run (`egressAllowed`).

**Owner override.** The policy defaults are not widened by a task, a peer or a caller of the
API. Only the owner of this machine may widen it: a verified owner identity (the local-run rule of
`src/agent/service.go`, which a sign-in-off gateway meets only through the machine's own owner
credential), never a caller that is merely on loopback or a local socket, in two ways: the settings keys `extra_read` and
`extra_write`, or per run with `ahto agent run --allow-write <path>` and `--allow-read <path>`.
Each is checked by `Validate` like any path (so it can never name the gateway's folders or `/`).
Every widening is logged twice: in the run's first event (the full policy after widening, each
extra path marked `owner`) and in an audit row of the identity audit log (who, which run, which
path, when). A run that carries a widening is marked in the run table (`policy_widened`).

**An `auto` mode that finds no provider is loud.** If `mode: auto` and no provider can run,
the gateway emits an `agent-sandbox: none` event as the first event of the run, logs a warning at
start-up and at each run, and the `agent_sandbox_active` monitor (section 9) goes red. `auto`
never applies on a gateway that serves other people (identity on, or more than one member):
there an unusable provider means the run is refused, exactly as `require`. So `auto` can run
unsandboxed only on a single-owner machine, and only with the loud event.

**Model route: its authentication.** The model route is the only way model traffic leaves the
sandbox, so its own rules are part of this design (the model route RFC, to follow, must carry
them and must land before Phase 2):

- It is a route on the sandbox listener, separate from the gateway API, with its own per-run
  token. The key the program starts with is that token; the listener checks it on all three
  routes (model, MCP, CONNECT) and swaps in the caller's login only on the gateway side. The
  provider login never enters the run.
- A path allow-list: only the model API's message paths, no other RPC of the gateway or of the
  upstream; a fixed upstream host; the client's own auth headers removed; redirects to another host
  not followed.
- A per-run budget, in tokens or requests; a request past it is refused and the run's event says
  so.

**Default toolchain hosts.** A policy that reaches the model route only breaks `npm install`,
`go mod download`, `pip install`, `git fetch` and WebFetch. `toolchain_hosts: [default]` names
a list, on port 443, that the CONNECT gate allows: `registry.npmjs.org`, `proxy.golang.org`,
`sum.golang.org`, `pypi.org`, `files.pythonhosted.org`, `index.crates.io`, `static.crates.io`,
`github.com`, `api.github.com` (for `gh`), `codeload.github.com`, `objects.githubusercontent.com` and
`raw.githubusercontent.com`. The owner may empty or extend it, and `egress_hosts` adds to it.
Any other host is refused by the gate, plainly including a WebFetch to a site not named, and the run's event says
which host. Phase 0 must pass its toolchain fetch steps (below) with this list before `auto`
becomes the default. Git over ssh needs port 22, which the gate does not carry; remotes are
https in v1, and a push needs a credential the sandbox does not hold (Follow-ups).

### 3. Linux, native: namespaces, Landlock, seccomp

The ahto binary re-executes itself as a hidden shim, `ahto agent-shim` (not in `--help`, not in
docs/commands.md; refuses to run unless its first argument is a one-time token the parent put in
the environment and an inherited file descriptor holds the policy). One binary, ADR 0008: nothing
else is installed. The parent starts the shim with `exec.Cmd` and `SysProcAttr.Cloneflags`:

```
CLONE_NEWUSER | CLONE_NEWNS | CLONE_NEWPID | CLONE_NEWNET | CLONE_NEWIPC | CLONE_NEWUTS
```

with uid and gid maps that map the run user (layer 1) to itself, and `GidMappingsEnableSetgroups`
false. The shim, which is PID 1 of the new pid namespace and so also the init that reaps, does in
this order, and exits with a non-zero status that the parent reports as `sandbox_setup_failed` if
any step fails (never runs the program half-confined):

1. **Mounts.** `mount(MS_REC|MS_PRIVATE)` on `/` so nothing propagates out. Build a new root in a
   tmpfs: bind each `Read` path read only (`MS_BIND|MS_RDONLY|MS_NOSUID|MS_NODEV`, remounted to
   apply the flags), each `Write` path read and write with `MS_NOSUID|MS_NODEV`, a fresh `/tmp`
   (tmpfs, size from the policy), a minimal `/dev` (null, zero, full, random and urandom bound from the host; no host
   tty and no `/dev/shm` shared with the host; the run's own fresh pty is attached under `/dev/pts`,
   and the shim calls `setsid`, section 11 item 2), and a new `/proc` mounted in the new pid
   namespace with `hidepid=2` where allowed. Then `pivot_root` and unmount the old root. A path
   in `Hide` is replaced by an empty read-only bind of `/dev/null` (file) or an empty tmpfs (folder).
2. **Network.** The new net namespace has only `lo`, brought up by `ioctl(SIOCSIFFLAGS)`. The
   shim starts the egress bridge here: a goroutine that listens on `127.0.0.1:3128` inside the
   namespace and copies each connection to the gate through a unix socket the parent passed as an
   inherited descriptor (the descriptor is the path; there is no file name in the sandbox to
   connect to). What is on the other end is the gateway's sandbox listener, with three routes
   behind the one bridge port: the model route (the claude and codex base URLs point at it; the
   gateway calls the model API with the caller's own login and WASM functions filter the traffic;
   the model route RFC, to follow, designs it, and this RFC assumes only that it is a path on the
   gateway); the MCP route (below); and the CONNECT gate, the per-run `egress.Gate` with its host
   allow list, per-run token and public-address check, for every other allowed host, with a
   `Listen` on a unix socket instead of a vsock forwarder. The run's `HTTPS_PROXY`/`HTTP_PROXY` is
   `http://ahto:<token>@127.0.0.1:3128` as in RFC 0028 and opens the CONNECT gate only. The program
   holds no model credential: the gateway adds the caller's own login on its side. None of the
   routes gives the run local or loopback trust (section 11, item 1). This is a unix-socket sibling
   of the vsock design, not a second egress implementation: the bridge is the guest agent's 3128
   listener moved into the shim (the two share one function in `src/sandbox/guest`, moved to
   `src/sandbox` so both use it).
3. **Process limits.** `prctl(PR_SET_NO_NEW_PRIVS, 1)`, `prctl(PR_SET_DUMPABLE, 0)`,
   `RLIMIT_NPROC`, `RLIMIT_CORE=0`, `RLIMIT_FSIZE` from the policy, and when cgroup v2 delegation
   exists for the user (`src/internal/cgroup2` already finds the writable subtree), a cgroup with
   `memory.max`, `pids.max` and `cpu.max`. Without delegation these are not claimed: the report
   says `limits: rlimit`.
4. **Landlock.** `landlock_create_ruleset` with the highest ABI the kernel reports (queried with
   `LANDLOCK_CREATE_RULESET_VERSION`), handling every file access right the ABI knows, then one
   rule per `Read` path (read, execute where it holds programs) and per `Write` path (read, write,
   remove, make, truncate), `landlock_restrict_self`. With ABI 4 or newer (Linux 6.7) it also
   handles `CONNECT_TCP` and `BIND_TCP` and allows connect only to the bridge port; with ABI 6
   (Linux 6.12) the abstract unix socket and signal scopes. The ABI reached is part of the report.
   Landlock inside a user and mount namespace is belt and braces: the mounts remove what the
   program should not see, Landlock stops it from re-mounting or reaching what is left. A kernel
   without Landlock still gets the mounts; the report says `fs: mount-ns` and not `landlock`.
5. **seccomp.** A filter built with `golang.org/x/net/bpf` and loaded with
   `seccomp(SECCOMP_SET_MODE_FILTER, SECCOMP_FILTER_FLAG_TSYNC)`; the architecture is checked in
   the first instruction and anything but the native ABI (x32, ia32 compat) is killed. Default
   action `SECCOMP_RET_ERRNO(EPERM)` for the denied list, `KILL_PROCESS` for the escape list.
   Allowed is "what a build tool needs" (the list is a Go table in the one file
   `src/sandbox/seccomp_linux.go`, kept as data with a test that every entry is a known
   syscall for the architecture). Denied or killed: `ptrace`, `process_vm_readv/writev`, `kexec_*`,
   `mount`, `umount2`, `pivot_root`, `chroot`, `setns`, `unshare` and `clone` with a
   namespace flag, every `clone3` (it returns `ENOSYS`, section 11 item 8), `pidfd_getfd`, `kcmp`, `process_madvise`, `open_by_handle_at`, `name_to_handle_at`, `bpf`, `perf_event_open`,
   `userfaultfd`, `keyctl`, `add_key`, `request_key`, `io_uring_*`, `personality`, `reboot`,
   `swapon/off`, `init_module`, `finit_module`, `delete_module`, `acct`, `quotactl`, `settimeofday`,
   `clock_settime`, `ioperm`, `iopl`, `lookup_dcookie`, `fanotify_init`, `mount_setattr`,
   `move_mount`, `open_tree`, `fsopen`, `fsconfig`, `fsmount`, `fspick`; `socket` is allowed for
   `AF_UNIX` (inside the namespace only), `AF_INET` and `AF_INET6` stream only (datagram, raw and ICMP ping sockets are denied in every mode without a net namespace, section 11 item 4), and denied
   for `AF_NETLINK` except `NETLINK_ROUTE` read, `AF_PACKET`, `AF_VSOCK`, `AF_ALG`, `AF_KEY`,
   `AF_RDS`, `AF_TIPC` and raw sockets. `io_uring` is denied on purpose: it bypasses
   per-syscall filters and has been the source of many kernel bugs.
6. **Fork, drop and run.** The shim stays PID 1 (it keeps the bridge and reaps, with
   `PR_SET_DUMPABLE` 0) and forks the target (section 11 item 12). The target closes every
   descriptor but 0, 1, 2 and the bridge's, sets its limits, clears the ambient and bounding
   capability sets (the user namespace makes the run user root in its own namespace only so it can
   mount; this step drops the capabilities before the program starts, and `no_new_privs` keeps them
   from coming back), applies Landlock and seccomp, and `execve`s the program with the env from
   `childenv`. The seccomp notification descriptor goes to the parent before the target runs.

The shim exists to make steps 1 to 6 happen in the child, in one place, before any agent code
runs: Go cannot run code between `fork` and `exec` safely, which is why the shim is a re-exec and
not a `SysProcAttr` hook.

**The setcap binary, groups and `no_new_privs`.** In the claude image (PR 1411) the ahto binary is
`root:ahto 0750` with file capabilities `cap_setuid,cap_setgid,cap_chown`, and the agent user is
not in group `ahto`. Each of the following is a test in phase 2. The binary's path is not in
`Read` or `Write`, so the sandboxed program cannot execute it (it cannot start the shim again or
any `ahto` command). The parent, which holds the file capabilities, starts the shim as the run
user: it forks with `Credential{Uid, Gid}` set to the run user and runs a copy of its own binary held
in a `memfd` (`fexecve`), because the run user cannot open the file by path and, more
importantly, because an exec of the setcap file would hand the shim the file capabilities: the
memfd copy has none. The shim also drops any inherited capability before anything else. A user namespace `uid_map` for a uid other than the writer's own needs
`CAP_SETUID` in the parent namespace: the parent has it as a file capability, the shim does not,
and the parent writes `/proc/<pid>/uid_map` for the run user to itself only after the child is
cloned. Where the parent lacks that capability the namespace provider is `unavailable` and the
landlock provider is used. `no_new_privs` makes file capabilities inert for every program the
shim execs, so the program cannot regain `setuid` through the binary or any other file; the shim
sets it after the mounts and before the program, not before its own setup. With the container's
`no-new-privileges` the parent's own file capabilities are already inert and layer 1 refuses
runs (Study 0065); the sandbox adds no new failure mode there.

What the parent still does: starts the shim, holds the gate, collects events, reads the exit
status, and tracks the tree through the pid namespace (a `kill` of the shim, which is PID 1,
takes the whole namespace; no pid is ever signalled by number, the same rule RFC 0028 follows with
cgroups). The fallback where the user namespace cannot be created is the landlock provider, and a plain
`procgroup` only under `mode: off` or `auto` on a single-owner machine, and only with the downgrade
reported (section 11 item 10).

#### How the agent reaches the gateway's MCP

The per-run credential that limits an MCP route to one repository already exists:
`runCredential` in `cli/mcpheaders.go` mints a session for the run, readable on one repo, with a
ttl and a revoke func; `src/agent/sandboxed.go` (`mcpRoute`, `egress.Mux`) already puts it behind
a host-side route for a microVM run, so the credential never enters the guest. The sandbox does
the same and invents nothing new:

- The MCP route is the MCP half of the `egress.Mux` handler the parent already builds for a
  microVM run, served through the same bridge beside the model route. `Mux` matches a prefix and
  does no path cleaning today (`src/egress/egress.go`), so the route cleans the path first and
  refuses `..`, `%2e%2e` and other encodings, other routes and other hosts (test below); the agent's MCP config points at
  `http://127.0.0.1:3128/<mcpPrefix>` and the host-side handler adds the run's credential. The
  token is not in the sandbox's environment, an argument, a file or an inherited descriptor;
  nothing inside needs it. The shim's environment holds only the gate token for `HTTPS_PROXY`,
  which opens the gate and nothing else.
- Through the net namespace this is one more path on the one bridge port. On the Docker provider
  the route is on the gate's loopback port (the one port Landlock ABI 4 allows).
- A local run that uses the owner's saved MCP servers (today `privateMCPConfig` in
  `src/agent/claude.go`) loses them under the sandbox: only ahto's own MCP, read on the run's
  repository, is configured, unless the owner lists servers by name in `os_sandbox.mcp_servers`:
  a remote server needs its host in the policy's hosts, and a local (stdio) one runs inside the
  sandbox with the policy's paths. Each listed server is logged in the run's first event.
- Tests (`_linux_test.go`, inside the sandbox as the run user): the environment, `/proc/self/environ`,
  argv and every readable file contain no run credential, no `--member` value, no node key bytes,
  no write token and no owner session; a connection to the gateway's API port fails; a call on a
  second repo through the MCP route is refused (the credential reads one); the node key and the
  owner session paths give `ENOENT` or `EACCES`.

### 4. Linux inside Docker, the common gateway deployment

Docker's default profile refuses what steps 1 and 2 need: `unshare`, `clone` with `CLONE_NEW*` and
`mount` need `CAP_SYS_ADMIN`, which the default capability set withholds, and `no-new-privileges`
or a user-namespace-restricted host blocks the rest. The default therefore must not need
`--privileged`, `--cap-add SYS_ADMIN` or a custom seccomp profile. The provider probes at start-up
and uses the strongest set that works:

| Layer | Works in a default Docker container? | Needs |
|---|---|---|
| Run user (ADR 0080) | yes | file capabilities `cap_setuid,cap_setgid,cap_chown` on the binary, as PR 1411 builds; fails closed under `--cap-drop ALL` or `no-new-privileges` (Study 0065) |
| `no_new_privs`, `RLIMIT_*`, `PR_SET_DUMPABLE` | yes | nothing |
| Landlock file system (ABI 1, Linux 5.13) | yes, if the host kernel has it and Docker's seccomp profile allows the three `landlock_*` syscalls | to be verified in phase 0 on the Docker versions we support; if blocked, the probe reports it and the only fix is a profile entry, which is the one allowed extra |
| Landlock TCP connect rule (ABI 4, Linux 6.7) | yes, same conditions | host kernel 6.7 or newer |
| seccomp filter (self-applied) | yes: a process can add a filter to itself, and a second filter only narrows | nothing; it stacks on Docker's own |
| User, mount, pid, net, ipc, uts namespaces | no | `CAP_SYS_ADMIN` or an unconfined seccomp profile. Offered as an opt-in (`provider: namespace` with the container started with `--cap-add SYS_ADMIN --security-opt seccomp=<ahto profile>`), never the default |
| cgroup limits | only with delegation | `--cgroupns=private` and a writable subtree; else rlimits only |

So in a default container the provider is called `landlock` and it provides: the run user, the
file system limited to the policy by Landlock (the worktree read and write, the toolchain read
only, everything else, including `/data`, the node key, the other users' homes and `/proc/<other>`
of other users, denied by the kernel), `no_new_privs`, and the seccomp deny list. The network is
the part that is weaker, and the RFC says exactly how:

- With Landlock ABI 4 or newer, TCP `connect` is allowed only to the bridge port on loopback.
  Because the sandbox has no network namespace the bridge is the gateway's sandbox listener itself
  (model route, MCP route and CONNECT gate on one port), listening on a loopback port that is not the gateway's API port. The sandbox cannot reach the
  gateway's API port or any other port: this closes the loopback hole of Study 0065 for the run
  (a gateway with sign-in off still treats a loopback socket as the machine, the sandbox just
  cannot open one to that port). Residual: another process in the container that listens on the
  gate's port number on another address is reachable, and a TCP connection on the allowed port to
  an address that is not the gate goes through (the rule is by port, not address). The gate's port is
  chosen at random per run and listens on one address; the residual is a service on the same port
  number on a non-loopback address of the host, which the egress gate's own public-address check
  does not cover because the connection never reaches it. Reported, not fixed (Follow-ups).
- With Landlock before ABI 4 (a kernel older than 6.7) the kernel cannot restrict the network. The
  filter cannot read a `sockaddr` (BPF cannot dereference the pointer), so seccomp cannot do
  it either. In that case the provider offers two choices through `os_sandbox.net`: `gate`
  (default; the run gets the proxy variables and the filesystem limits, and GetInfo says
  `net: advisory`, so a program that ignores the proxy still reaches the network and the gateway's
  loopback), or `none` (seccomp denies `socket(AF_INET*)`; the program cannot reach the model route, so
  a claude run fails, which is why it is not the default). Honest
  consequence: on an old kernel in a default container the network is not contained, and the
  report says so.
- Pathname unix sockets are open to `connect` under every Landlock ABI released at the time of
  writing for sockets the user can open by permission; abstract sockets need the scope of ABI 6.
  The container's own sockets (the Docker socket, if mounted) are protected by file permission
  and by not being mounted; a deployment that mounts the Docker socket into the gateway is
  outside what any sandbox here can help with, and the documentation says so.

### 5. macOS: Seatbelt

Desktop apps run the agent programs natively on the owner's Mac. The provider `seatbelt`
generates a profile string per run from the same `Policy` and starts the program with
`/usr/bin/sandbox-exec -p <profile> -D WORKTREE=... -- <program>` (the profile on the command
line, not a file, so nothing is left on disk and nothing can be swapped between write and use):

```scheme
(version 1)
(deny default)
(import "system.sb")                         ; the minimum a process needs to run
(allow process-exec* (subpath "/usr/bin") ...)            ; from Policy.Read where it holds programs
(allow file-read* (subpath "/System") (subpath "/Library") (subpath "/usr") (subpath "/bin") ...)
(allow file-read* file-write* (subpath (param "WORKTREE")) (subpath (param "RUN_TMP")))
(deny  file-read* file-write* (subpath (param "HIDE_0")) ...)   ; Policy.Hide, after the allows
(deny  network*)
(allow network-outbound (remote ip "localhost:<gate port>"))     ; the gate; nothing else
(allow network-outbound (literal "/<gate unix socket>"))
(allow sysctl-read) (allow mach-lookup (global-name "com.apple.system.logger")) ; named, not "allow all"
```

- Deny by default; worktree read and write; the system read only; network only to the gate, which
  is the one place the gateway's own address and the model API are reachable (the model API
  through the model route, the gateway's MCP through the run's MCP route, and no host by address). Hosts come from the policy, as on Linux; Seatbelt filters IP and port, not names, so
  names are enforced by the gate and Seatbelt only by "the gate's port".
- Paths are resolved with `EvalSymlinks` and given to the profile as parameters (`-D`), never
  pasted into the profile text, so a path with a quote or a paren cannot change the profile. Each
  value is `Validate`d as in section 2.
- macOS has no pid or mount namespace, no seccomp and no Landlock: a process the sandbox allowed
  can `ps` the machine and can send signals to the owner's other processes of the same user. The
  report says `fs: seatbelt, net: seatbelt, proc: none`. The run user (layer 1) is optional on a
  Mac; with `agents.run_as` empty the profile is the only boundary, and a process inside it can
  still use any Mach service the profile allows, which is why the Mach lookups are a named list.
  Corrected 2026-12-23: on macOS 27.0.1 signals can be limited to the same sandbox
  (`(deny signal)(allow signal (target same-sandbox))`), so a profile with these two rules
  does not let the program signal processes outside it.
  Before asking about new addresses is turned on, the profile must also keep the program from
  listing processes (see "The real asker: a plan", R9): the `(allow sysctl-read)` above and the one
  in `system.sb` are too wide for that, and R8 narrows the Mach services.
- **Deprecation, honestly.** Apple's man page marks `sandbox-exec` deprecated (not removed); the underlying Seatbelt/SBPL mechanism is what App Sandbox and
  Apple's own daemons use, is unchanged through the macOS versions we run, and Apple ships
  `sandbox-exec` in the base system. There is no public replacement for a command-line, per-process
  profile: App Sandbox needs a signed app with entitlements, not an arbitrary child. So we use it
  and plan for it to break: (1) the provider runs a self-test at start-up and per macOS
  version (a profile that denies a write, and one that allows it) and reports `seatbelt: broken`
  instead of running unsandboxed; (2) `mode: require` then refuses runs; (3) the fallback is a
  Linux peer: the agent run is dispatched over the ahto P2P network to a peer with the namespace or
  Firecracker provider (RFC 0030), which already exists; (4) the app can also offer a Docker
  Desktop or Linux VM path later (Follow-ups). The profile language is documented only by
  examples in Apple's own system profiles (`/System/Library/Sandbox/Profiles`); the generator
  uses only constructs those profiles use, and the self-test is the guard against a change.
  This deprecation status was not re-checked against a macOS release on 2026-12-16 beyond the
  facts above; see Not proven live.

### 6. Windows

No native equivalent is built. There is no unprivileged per-process file system and network
boundary comparable to namespaces or Seatbelt that the single binary can set up (AppContainer
needs package identity and a capability SID set per process, and a restricted token does not
confine the network). An agent for a Windows user runs on a Linux machine, the owner's or a
teammate's, reached over the ahto P2P network with the existing dispatch (RFC 0030): the desktop
app on Windows sends the run to a peer, the peer's provider is namespace or Firecracker, and the
run table on the caller shows it. `mode: require` on Windows therefore means "dispatch only";
a local run is refused with a message that names the setting and the peer option.

### 7. How GetInfo says which sandbox is active

PR 1730 (ADR 0082) already makes `capabilities` the sorted union of `buildinfo.Capabilities()`
and `protocol.Options.Features`, filled in `cli/settings.go` from the same `Settings` value the
gateway is built from. This RFC adds names to that list and nothing else (a capability is never
removed or re-meant, ADR 0082):

- `agent-sandbox` is present when a provider is active and would be used for a run now.
- `agent-sandbox.<provider>`: `namespace`, `landlock`, `seatbelt` or `firecracker`.
- `agent-sandbox.fs.<kind>`: `landlock-abi<N>`, `mount-ns`, `seatbelt`, `none`.
- `agent-sandbox.net.<kind>`: `netns-gate`, `landlock-port`, `seatbelt-gate`, `advisory`, `none`.
- `agent-sandbox.user` when layer 1 is active.
- `agent-sandbox.require` when `mode` is `require`.

They are words of letters, digits, `-` and `.`; the first set follows the existing capability
syntax (`p2p.phone` already uses a dot), so no rule changes. The names are computed once at
start-up by the provider's probe (the same probe that decides `auto`), not on each call, so
`GetInfo` stays at its current cost and no hot path changes. An app that wants a sentence reads
the same names; the run's first event (`runs.KindState`, phase `starting`) carries the full probe
result (kernel, Landlock ABI, which steps failed and why) so a user can see why a run is `advisory`.
A gateway that cannot run any provider and has `mode: require` names none and refuses runs; it
does not claim a sandbox it does not have.

### 8. The activity log: every script an agent runs

Today the run table keeps, for a sandboxed run, a list of at most 200 Bash command strings clipped to
`maxCommand` (`runs.Patch.Commands`, built from the `tool_call` events in
`src/agent/sandboxed.go`). That says what the agent asked a tool to do, not what ran: a
`python -c "<body>"` is clipped, `python build.py` does not say what `build.py` held, and a program
started by a program is not seen at all. The log is extended, not replaced:

- **A new run event kind `exec`** (`runs.KindExec`, next to `KindPatch` and `KindState` in
  `src/runs`), one row per program the sandbox saw start, in order, with `seq` as every event has.
  Its fields are in the existing event JSON (no new table, so RFC 0033's `run_events` view shows it
  with no change):
  `pid` (inside the sandbox), `ppid`, `cwd`, `argv` (each element clipped to 4 KiB, at most 64
  elements), `exe` (the resolved path), `interp` (the interpreter when `exe` is one of the known
  interpreters `python*`, `node`, `bun`, `deno`, `ruby`, `perl`, `sh`, `bash`, `zsh`, `lua`, `php`),
  `script` (the path when the first non-option argument is a file), `inline` (the body when the
  interpreter's `-c`, `-e` or `--eval` flag, or stdin from `-`, gave it), `sha256` (of the
  script file's bytes, or of the inline body), `size`, `content` (the script text, UTF-8 only, up to
  64 KiB; longer keeps the first 64 KiB with `truncated: true` and the hash of the whole), and
  `source` (`sandbox` when the provider saw it start, `agent` when only a tool_call said so, the same
  distinction `sandbox.Event.Source` already makes for guest versus host).
- **Linux providers.** The seccomp filter returns `SECCOMP_RET_USER_NOTIF` for `execve` and
  `execveat` only (every other allowed syscall stays at `RET_ALLOW`, so the cost is on `exec`, not
  on the hot syscalls). The supervisor is the parent (the gateway side), never the shim: a shim
  that supervises its own tree would block on its own `execve`. The shim loads the filter with
  `SECCOMP_FILTER_FLAG_NEW_LISTENER` and sends the listener descriptor to the parent over a unix
  socketpair with `SCM_RIGHTS` before it execs; the parent runs one goroutine per run that reads
  notifications. A notification's pid is in the listener's pid namespace, which is the parent's
  own, so the parent sees the program's host pid and reads the target's `argv` from the notification and `/proc/<pid>/mem` on the host `/proc`, and opens the script as the run user (section 11 item 5); no translation is needed (the `NSpid` line is read only
  to log the in-sandbox pid). Reading another process's memory needs `PTRACE_MODE_ATTACH`
  access, which the parent gets only through the same fsuid switch as section 11 item 5 (a read
  the run user itself could make); `no_new_privs` on the target limits the target, not who may
  read it. Under Yama `ptrace_scope` 3, or where the parent is not the target's ancestor with scope 1,
  the read fails and the event is logged with `source: agent` and `content: unavailable`, not
  dropped. The parent checks the notification id before and after
  (`SECCOMP_IOCTL_NOTIF_ID_VALID`) and answers `CONTINUE`. A multi-threaded program can change its
  `argv` between the read and the continue; that is a known limit of user notification (it is a
  log, not an access decision, and every `exec` is also decided by Landlock and the mounts
  regardless). The log says the content is "what the supervisor read at the time of the call".
  The notification descriptor needs `no_new_privs` and no `CAP_SYS_ADMIN`, so it works in Docker
  (to be proven, see Not proven live).
- **macOS.** Corrected 2026-12-23: the kernel's sandbox log drops lines under load, so it is no
  complete exec log. Seatbelt cannot log allowed operations. The Mac log is built from the agent's own tool
  events: the existing `tool_call` for `Bash`, `Write` and `Edit` is parsed in
  `src/agent/sandboxed.go` today only for Bash command text (`p.commands`). That code moves to a
  small function that both the Linux and macOS paths call, and it extends to: an inline body is
  logged in full (up to 64 KiB, not clipped to `maxCommand`); a command that starts an
  interpreter on a path inside `Policy.Write` gets that file read and hashed when the `tool_call`
  arrives (event `source: agent`); the `Write` tool's content is hashed and kept by path, so a later
  `python x.py` links to the content last written to `x.py`. A program started by a program on a
  Mac is not seen; the report says `exec-log: tool-calls`. (EndpointSecurity would see it and
  needs a signed system extension with an Apple entitlement; out of scope.)
- **Secrets.** The content passes the existing scrubber (`sandboxRun.scrub`, the one used for tool
  output) before it is stored, and the event says `scrubbed: n` when it changed anything. A script
  that holds a secret the scrubber misses is stored as the agent wrote it: the log is as private as
  the run table, which is the admin-only view of RFC 0033.
- **Storage.** Events in the run table as now; a script body over 64 KiB is not kept, only hashed.
  Identical scripts are one hash many times (the hash is the key a person searches by). No new
  store, no second log.
- **Reading it.** `ahto agent runs <id> --execs` and the `run_events` SQL view (RFC 0033) show the
  rows; the Ahto Term run page lists them under the tool calls, with the hash and the text. A person
  can answer "what exactly ran" by reading the row, and "did the same script run twice" by the hash.

#### What a normal run needs

A policy that is too tight breaks the agent and teaches people to turn it off, so the default
`Read` and `Write` are derived from this table and the phase 0 run below checks each row.

| Need | Linux | macOS (Seatbelt) |
|---|---|---|
| Process info | `/proc/self`, `/proc/meminfo`, `/proc/cpuinfo` and `/proc/stat` (read only, provided by the provider's own `/proc` mount or a narrow Landlock rule on the Docker provider; `Validate` refuses `/proc` as a policy path, so these are never policy entries) (a new `/proc` on the namespace provider; Landlock cannot hide other pids, so the Docker provider relies on the kernel denying other users') | `sysctl-read` on a named list |
| Devices | `/dev/null`, `zero`, `full`, `random`, `urandom`, `/dev/pts` for the run's pty, and on the namespace provider a private tmpfs `/dev/shm` of the run's own (browser tests need it); the Docker provider and Seatbelt do not provide one, since `/dev/shm` is shared there, and report `shm: none` | `/dev/null`, `/dev/urandom`, `/dev/tty` (the run's own terminal) and the path of the run's own pty, by literal path; no `/dev/tty*` pattern (see "The real asker: a plan") |
| Identity and name files | `/etc/passwd`, `/etc/group`, `/etc/hosts`, `/etc/nsswitch.conf`, `/etc/ssl/certs`, `/etc/gitconfig` read only; not `/etc/shadow`, not `/etc/resolv.conf` (names resolve at the gate) | `/etc` read, `/private/etc/ssl` |
| The claude and node install | the CLI's install dir and the node runtime read and execute; the CLI's config dir (`CLAUDE_CONFIG_DIR`, in the run user's home) write | the same; `/usr/local` and `/opt/homebrew` read for a Homebrew toolchain |
| Caches | `~/.cache`, `~/.npm`, `GOCACHE`, `GOMODCACHE` in the run's own home or a policy path; a shared cache read only | the same, plus the run user's `~/Library/Caches` |
| Git | worktree, the git binary and its exec path, `/etc/gitconfig`, the user's `.gitconfig` read; `.git` as in "Who enforces Hide" | the same |
| Toolchains | `/usr`, `/lib`, `/lib64`, `/bin`, `/sbin`, `/opt` entries named by the owner | `/usr`, `/bin`, `/System`, `/Library`, `/opt/homebrew` |
| Sign-in store | none; the program holds no model credential (the gateway adds the caller's own login on the model route) | Keychain not allowed. The claude program signs in through the Keychain today, so the sandboxed run does not sign in at all: it starts with the per-run token as its key and the model route as its base URL, the same as on Linux. Phase 0 checks that the program starts and answers that way under the Seatbelt profile; if it does not, the macOS provider reports `broken` and `securityd` stays out of the profile. If TLS verification needs it, `com.apple.trustd` alone is listed (it does not read keychain items) |
| Temp | the run's own `TMPDIR` | the same |

**Phase 0 acceptance run, per OS.** For Linux (the namespace and landlock providers, in and out
of Docker) and macOS, the phase 0 PR runs the real programs inside the candidate policy: the
claude program doing a read and an edit in a throwaway repository, `git status`, `git checkout`
and `git commit`, `rm` and `mv` of worktree files, `go build ./...` on this repository,
`npm install` and `npm test` on a small project, `go mod download` and a `git fetch` over https
through the default toolchain hosts. It fails
loudly: a step that fails prints the path or syscall that was denied (the probe runs the step
with a debug flag that logs the `EPERM` and `EACCES` the shim and the notification path can
see), the probe result says `fails: <step>`, and the provider reports `broken` instead of running
with a policy that does not work. The phase does not close until all steps pass on every
row of the matrix. `io_uring` is denied, so the phase also checks that node (libuv) falls back
to its thread pool when `io_uring_setup` returns `EPERM` (to be confirmed against the node
versions the CLI ships; libuv is believed to use io_uring only when asked).

### 9. Threat model

What each layer is meant to stop, and what stays open. "Run user" is layer 1; "Landlock", "mounts",
"netns" and "seccomp" are the parts of layer 2.

| Escape or abuse | Run user | Mounts (netns provider) | Landlock | seccomp | netns or Seatbelt net | What stays open |
|---|---|---|---|---|---|---|
| Read the node key, write token, sessions, other users' files | stops, by file mode | stops: not mounted | stops | | | a mode mistake on a path in `Read` or `Write`; `Validate` refuses the gateway's folders |
| Write outside the worktree | | stops | stops | | | the worktree itself and the run's TMPDIR are writable by design |
| Symlink in the worktree to `/etc`, `~/.ssh`, `/data` | | the link resolves inside the new root, where the target is absent or read-only | Landlock checks the resolved file, not the link, so it is denied | | | a link to something in `Read` is readable (it already was) |
| `.git/hooks` or `.git/config` written by the agent, run later by the owner's git outside the sandbox | | | | | | hooks and `info` are read only on the namespace provider and Seatbelt, config keys that run code are removed at run end, and the landlock provider reports `hide: partial` (section 11 item 3); the Makefile, package scripts, `.envrc` and editor task files stay writable and are the residual, recorded by the exec log. The log shows the write |
| `/proc/<pid>/mem`, `/proc/self/root`, `/proc/<pid>/environ` of the gateway | stops (other uid) | stops: new pid namespace, new `/proc` | `/proc` not in `Read` for the Docker provider | | | in the Docker (no pid ns) provider the process list is visible; environ of other uids is denied by the kernel, of the same uid is not (so layer 1 matters) |
| `ptrace` another process of the same user | | stops: pid ns | | stops (denied) | | the macOS provider has no pid namespace: a process can signal the user's other processes. Run user helps there. Corrected 2026-12-23: signals can be limited to the same sandbox on macOS 27.0.1 (section 5) |
| Mount tricks: bind a path back, `mount` a new fs, `open_by_handle_at` to reach a file outside | | stops (private mount propagation; mounting needs a capability the shim dropped) | | stops (`mount`, `open_by_handle_at`, `fsopen` denied) | | a kernel bug in a syscall the filter allows |
| New user namespace inside to get capabilities again | | | | stops: `unshare`/`clone` with `CLONE_NEWUSER` denied; `no_new_privs` | | |
| Unix socket to the gateway or a sibling (a pathname socket, the Docker socket) | file mode | stops: not mounted | pathname connect is not covered by Landlock before newer ABIs; the mount is what stops it on the netns provider | | Seatbelt denies unlisted `network*` | on the Docker provider, a socket the user may open and that is reachable at a path in `Read` or `Write` stays reachable; do not put one there. Abstract sockets: ABI 6 scope, else open |
| Gateway API on loopback | | stops: its own net ns | ABI 4 stops by port | | stops by deny | no ABI 4 and no netns (Docker on an old kernel): open, reported `advisory` |
| Direct internet, a reverse shell, a raw socket | | stops: no route, only the bridge | ABI 4 stops by port | raw and netlink sockets denied | stops | residual noted for the Docker provider above |
| DNS | | stops: no resolver in the namespace; names are resolved by the gate on the host (or, for the model API, by the model route), which refuses private and own addresses (`src/egress/public.go`) | | without a net namespace seccomp refuses `AF_INET` and `AF_INET6` `SOCK_DGRAM` and `SOCK_RAW`, so no UDP resolver (section 11 item 4) | Seatbelt denies | in the advisory case a program that ignores the proxy can still resolve names over TCP to a resolver it can reach |
| Data out through an allowed host | | | | | | the model route and the allowed hosts carry whatever the agent sends; the sandbox does not read content (the model route's WASM filters, designed in its own RFC, may). The gate's per-run token and host list control the CONNECT path. Content also comes in through allowed hosts (a package from `toolchain_hosts` may be hostile); the exec log is the record |
| Fork bomb, memory or disk exhaustion | | | | `RLIMIT_NPROC`, `RLIMIT_FSIZE` | cgroup where delegated | memory is unbounded without cgroup delegation; tmpfs size is bounded |
| Side channels, speculative execution, a kernel exploit | | | | | | not in scope: same kernel; Firecracker (RFC 0028) is the answer for hostile code |
| The agent edits the shim or the binary | stops: not writable, not in `Write` | stops | stops | | | |
| A TOCTOU on `exec` content in the log | | | | | | the log is a record of what the supervisor read; known limit |

Principles the table follows, each tied to something already in the code: the policy resolves
symlinks once and allows the resolved path; paths are `CleanPath`ed; the environment is the whole
`childenv` list, nothing inherited; a failed setup step refuses the run, as `agents.run_as` does;
and the report names what is not enforced instead of claiming it.

**Monitors the built thing needs** (to be defined in the implementation PRs, each with a test that
fails when it breaks):

- `agent_sandbox_setup_failed_total{provider,step}` and a check that it is zero in steady state;
- `agent_sandbox_active` gauge per provider, and a monitor that fires when the provider that
  `mode: require` named is not the one running;
- the probe result as a monitor: Landlock ABI below the minimum the policy needs, seccomp load
  failure, a missing delegated cgroup, Seatbelt self-test failing;
- `agent_sandbox_denied_total{kind}` from the shim: Landlock and seccomp denials where the kernel
  reports them (audit is not available in a container; the shim counts `EPERM` returns it can see
  through the notification path only for exec, so the monitor covers exec denials and setup, not
  every denial; say so in the dashboard);
- exec events per run and the largest script size, so a run that suddenly starts hundreds of
  programs is visible.

**Seccomp default action.** The filter is an allow-list: the default action is
`SECCOMP_RET_ERRNO(EPERM)`, so a syscall the table does not name is denied and a new kernel
syscall stays denied until it is added. `KILL_PROCESS` is used only for the escape list
(`ptrace`, `mount`, `setns`, `unshare` and the others named above) and for a foreign
architecture. The table is per architecture (amd64 and arm64) and is data in one file.

**Shared code with the Firecracker provider.** `src/sandbox/firecracker/jail_linux.go` has
helpers the namespace provider needs: `TrustedPath` (already exported; it checks the toolchain
paths and the shim's own path are not writable by others), and `cgroupPIDs` and `procStatus`
(track and kill a tree by cgroup). The provider imports `TrustedPath` and moves `cgroupPIDs` and
`procStatus` into `src/internal/cgroup2`, which Firecracker then calls too: one implementation,
no copy.

**CI runners.** The existing `ci.yml` jobs run on `ubuntu-latest`. Landlock, user namespaces and
seccomp notification on that runner are not proven; the Linux tests that need them run on a
Linux host (the repository's heavy-test rule), and a CI job is added only once phase 0 shows the
runner supports them, with a skip that names the missing feature (never a silent pass). macOS
tests need a `macos-latest` job, a workflow change that goes through its own audit PR; until
then they run on a Mac by hand and the PR says so.

### 10. Rollout, performance, benchmark

**Order.** Linux first (the gateway and the Docker image), then macOS, then the Windows-to-peer
message. Default `off` until phases 1 to 3 are proven, then `auto`; `require` is a setting for a
gateway that serves other people from the day it exists.

**Cost.** Targets: sandbox setup under 5 ms for the namespace provider and under 2 ms for the
Landlock-only provider over a plain `fork`+`exec` (no image to boot, unlike the microVM's 209 ms),
no measurable cost on the program's syscalls except `execve` (one notification round trip, target
under 50 microseconds each), and no cost on file reads and writes (Landlock is a per-open check, a
few percent of an `open` and none on `read`/`write`; seccomp is a short BPF program, tens of
nanoseconds a syscall). Memory: the shim's resident size, which is the gateway binary's pages
(shared with the parent, copy on write) plus the bridge's two buffers; target under 20 MiB RSS each,
measured. A gateway with many runs holds one shim per run.

**How it is benchmarked** (all on a Linux host, not the Mac, per the repository's rule for heavy
tests; the macOS provider on a Mac for the numbers that apply to it):

- a Go benchmark in `src/sandbox` over the existing `Provider` interface, `Create` plus `Exec` of
  `/bin/true` for: no sandbox, `run_as` only, landlock, namespace; ns/op, B/op, allocs/op
  against the same benchmark on main;
- a syscall microbenchmark inside the sandbox (a tight loop of `getpid`, `open`+`close` of a
  worktree file, `read` of 1 MiB, `fork`+`exec` of `/bin/true`) against the same run outside:
  ns per call, with seccomp on and off to separate its cost;
- an end-to-end build task (`go build ./src/...` in the worktree) wall time and CPU, sandbox
  against none, five runs, median and spread;
- the exec-log cost: a script that starts 1000 children, with and without `USER_NOTIF`;
- RSS and goroutine count per shim, and a soak under `-race` that starts and stops 200 runs and
  shows goroutines and heap back to baseline (the owner's rule for anything with a data path).

If a number misses its target the decision here is revisited before the default changes from `off`.

### 11. Hardening requirements

These are requirements on the design above; each has a test in the test plan.

1. **The gate's path to the gateway never carries local trust.** The agent reaches ahto's MCP
   and the model route through the gateway's sandbox listener, which forwards to the gateway. A forward that arrives over loopback or a
   local unix socket would be taken by the gateway as "this machine" (the local-caller rules in
   `src/protocol/http.go`: the share-list exemption, listing repositories, the write path Study
   0065 describes with sign-in off). So the forward uses a dedicated listener, or a field on the
   caller that only the gate sets, that never grants local, loopback or machine-owner trust and
   carries only the run's own credential (the one `runCredential` minted, reading one repository).
   A sandboxed run is refused `ListRepositories` and an unshared repository, with sign-in on or off.
2. **Own terminal for every run.** The run gets a fresh pty pair owned by the shim or the gateway;
   the shim calls `setsid` so the program has no controlling terminal of the owner's; the host's
   `/dev/tty` is never bound; seccomp denies `ioctl` with `TIOCSTI` and `TIOCLINUX` by argument (the
   request number is in a register, so this is filterable). macOS: a fresh pty and `setsid`, and
   the profile denies `file-ioctl` on terminal devices other than the run's own.
3. **Git hooks and config: read only where it can be enforced, otherwise rebuilt from an
   allow-list, with no outside git running meanwhile.**
   - *Read only.* On the namespace provider and Seatbelt, bind or deny-write `<gitdir>/hooks`,
     `<commondir>/hooks`, `<commondir>/info` and, for each submodule, `.git/modules/*/hooks`;
     `objects`, `refs`, the index and HEAD stay writable. A run that is not isolated, on the
     owner's own checkout, also keeps `<commondir>/config`, `<gitdir>/config.worktree` and
     `.git/modules/*/config` read only; `git branch -u`, `git push -u` and `git remote add` then fail
     there, which is the price of the owner's own checkout (use an isolated worktree for them).
     An isolated linked worktree may write its config (the git commands above write it by lock
     file and rename, which a bind-mounted file does not allow).
   - *Allow-list rebuild.* For a config that may be written, the parent snapshots it at run start;
     at run end it rebuilds the file as the snapshot plus only these changes:
     `branch.<name>.remote`, `.merge`, `.rebase`; `remote.<name>.url`, `.fetch`, `.pushurl` (https
     only); and `push.default`. Every other key returns to its snapshot value (this covers filters,
     diff and merge drivers, textconv, `sequence.editor`, `core.attributesFile`, `protocol.ext`,
     `uploadpack`/`receivepack` commands, `alias.*` and `core.hooksPath`, which a deny-list would
     miss), key and section names are compared case-insensitively, and an `include` or `includeIf`
     is refused. Each dropped key becomes an event. Repository attribute files that name a driver
     (`.gitattributes`) are worktree content like a Makefile: not rebuilt, listed in the residual.
   - *Hooks on the landlock provider* cannot be made read only (see "Who enforces Hide"). The run
     start records the whole hooks folder (`<gitdir>/hooks`, `<commondir>/hooks` for a linked
     worktree and every `.git/modules/*/hooks`, the same set as the read-only list above) in a snapshot kept in the run folder (listing, file
     types, modes and digests); the run-end check removes extra files and restores modes and
     contents.
   - *Parsing, not running git.* The strip and the restore read and write the files themselves and
     never run git. The restore never follows a symlink: it compares the git directory's device
     and inode with the start stat and refuses if they changed, and it writes by temp file and
     rename inside a directory descriptor opened with `openat2` (`RESOLVE_NO_SYMLINKS`) under the
     run user's fsuid, as in item 5.
   - *Every exit path, and a crash.* The check runs on every way a run ends (finish, cancel,
     error, kill) and, at gateway start-up, for every run folder whose snapshot says it did not end
     cleanly. A detection raises an alert to the owner, not only a run event.
   - *No outside git meanwhile.* Between run start and a clean check, git run by anyone else in the
     run's worktree could execute a config key or a hook the run planted. So every git call the
     gateway or the terminal app makes on a run's worktree goes through one `safeGit`: `-c
     core.fsmonitor=false -c core.hooksPath=/dev/null`, no pager, no external diff or textconv,
     `GIT_CONFIG_NOSYSTEM=1`, and no `GIT_EXTERNAL_DIFF`; or through a library that never executes
     anything. `safeGit` refuses a worktree whose check is still pending (a worktree lock in the
     run folder). The run page tells the owner not to run git in this worktree until the run ends,
     because a git the owner starts by hand is outside `safeGit`. The `-c` flags do not neutralise
     `filter.*` drivers, so what protects is the pending-check refusal: it stays a refusal, never
     a warning.
   - Residual, stated: build files (`Makefile`, package scripts), `.envrc`, `.gitattributes`
     drivers and editor task files in the worktree stay writable and run later with the owner's
     rights; the exec log is the record. Hook installers (`husky`, `pre-commit install`) fail on
     the namespace provider, by design.
4. **Network without a net namespace is port-limited, so close the rest.** Landlock's TCP rule is
   by port only and has no UDP or ICMP rule. In every mode without a net namespace seccomp
   refuses `SOCK_DGRAM` and `SOCK_RAW` for `AF_INET` and `AF_INET6` and the ICMP ping sockets
   (names resolve at the gate, so the program needs none), and GetInfo says `net.landlock-port`, not
   a gate kind, because the gate's port reaches any host on that port. `mode: require` on a
   gateway that serves other people refuses a run whose network is `landlock-port` or `advisory`
   and says to use the namespace provider or Firecracker.
5. **The exec log reads only what the run could read.** A supervisor with the gateway's rights
   must not become a deputy that reads a file the run could not. The script is opened with
   `openat2` (`RESOLVE_IN_ROOT | RESOLVE_NO_SYMLINKS | RESOLVE_NO_MAGICLINKS`, or `RESOLVE_BENEATH`
   per policy root) from a thread that has switched its filesystem uid and gid to the run user's
   (`setfsuid`, `setfsgid`), then the real path is checked to lie under `Read` or `Write`.
   Otherwise the event says `content: not_readable_by_run` and has no hash. macOS: `O_NOFOLLOW` and
   a `realpath` check. Build notes: (a) `setfsuid` and `setfsgid` are per thread, so the read runs
   in a goroutine that calls `runtime.LockOSThread` and never unlocks it, so the thread exits with
   the goroutine; without `CAP_SETUID` the switch fails and the result is `not_readable_by_run`
   (fail closed). (b) `/proc/<pid>/root` is opened after the fsuid switch; that works with no
   `CAP_SYS_PTRACE` and only for a dumpable target, and a non-dumpable target logs
   `not_readable_by_run`, which is acceptable. The gateway holds no `CAP_SYS_PTRACE`; `argv` is taken from the
   notification where the kernel gives it and from `/proc/<pid>/mem` only under the access rule
   above. The limit stays: a multi-threaded program can change its `argv` after the read.
6. **Concurrent runs under one uid.** Without a pid namespace (the Docker provider, macOS) two runs of
   one uid can read each other's `/proc/<pid>/environ` and signal each other. Either each
   concurrent run has its own uid (`agents.run_as: pool:<prefix>`, a pool of users) or one run at a
   time runs per user. The gate token and any credential go by descriptor or a file in the run's own
   folder, not by environment. Where Landlock ABI 6 exists its signal and abstract-socket scopes are
   on. `Validate` refuses `/proc` in `Read` and `/tmp`, `/var/tmp` and `/dev/shm` in `Write`.
7. **macOS rules, listed and self-tested.** Signals and process information are allowed only for
   the run's own children. No allowed rule, including anything `system.sb` imports, may reach
   `launchservicesd`, `lsd`, the Apple-events service, the pasteboard service, `SecurityServer` or
   `securityd`; this tightens the table in "What a normal run needs": the Keychain row becomes
   "not allowed" (the run holds no credential at all, see "Model route"). The start-up self-test
   checks that these fail: reading the user's ssh folder, a socket to a public address, a UDP
   send, `open -a`, `osascript` talking to Terminal, a pasteboard write, a signal to another
   process; and that a write inside the worktree succeeds.
8. **`clone3` is `ENOSYS`.** Its flags are in a struct the filter cannot read, so every `clone3`
   returns `ENOSYS` and the C library falls back to `clone`, whose flags are filtered. `pidfd_getfd`,
   `kcmp` and `process_madvise` are denied.
9. **No mount-time symlink swap.** The shim opens each policy path with `openat2` and
   `RESOLVE_NO_SYMLINKS` as `O_PATH`, compares device and inode with the stat taken at policy time,
   and mounts from the descriptor (`open_tree` and `move_mount`, or `/proc/self/fd/N`). Run folders
   are made fresh per run under parents the gateway owns.
10. **Fallback order and visibility.** Where the host restricts unprivileged user namespaces
   (recent Ubuntu does by default) the order is namespace, then landlock, then plain process group
   (only when `mode` is `off` or `auto` on a single-owner machine). Every downgrade appears in the
   run's first event and in GetInfo.
11. **Unix-socket trust is by peer credential.** Wherever the gateway listens on a unix socket it
   checks `SO_PEERCRED` against the gateway's and the owner's uids (reuse the helper in
   `src/sandbox/firecracker/peercred_linux.go`); a run uid never gets local trust; the socket mode
   is 0600.
12. **The shim forks the target.** It does not `exec` into it. The shim stays PID 1 of the
   namespace with `PR_SET_DUMPABLE` 0, runs the bridge and reaps, forks the target (which sets
   its limits, Landlock and seccomp, then `execve`), and the seccomp notification descriptor is
   handed to the parent before the target runs. Step 6 of section 3 reads accordingly.
13. **Consent text for the peer fallback.** When a run falls back to a Linux peer (macOS without a
   working Seatbelt, Windows), the worktree is sent to another machine. The run's consent text
   says so before the run starts, and the run table records the peer.

## Alternatives considered

- **bubblewrap or firejail.** Rejected: an external dependency, which the one-binary rule (ADR
  0008) forbids, and bubblewrap itself needs unprivileged user namespaces that Docker's default
  profile denies (Study 0065 rejected it for the same reason).
- **Only Landlock and seccomp everywhere, no namespaces.** Simpler, works in Docker, but cannot
  hide `/proc`, cannot give the network a place that has no route, and on kernels before 6.7 cannot
  restrict TCP at all. Kept as the Docker default, not the whole design.
- **Always a Firecracker microVM.** The strongest boundary, already built, but needs KVM and a
  root host; not available in the common container or on a Mac (Study 0065). It stays the answer
  for hostile code.
- **A container per run.** Needs the Docker socket or a second container (Study 0065, option 2),
  which hands the gateway the power to start anything. Not rejected for good: it is the "agent in a
  second container" route and fits the same `Provider` interface later.
- **Rely on the CLI's own sandbox (`Task.Sandboxed`).** One program, one tool, not observable,
  not for codex. Kept as it is, left off when the OS sandbox is on.
- **gVisor.** A second large dependency and runtime, needs the same privileges for its default
  platform in a container. Not worth it for a local run.

## Phases

0. **Probe and acceptance run.** `src/sandbox` probe (kernel, Landlock ABI via `landlock_create_ruleset`, seccomp,
   user namespace, cgroup delegation, the macOS self-test) with no behaviour change, its result
   in the run's first event and the capabilities. Run on the Docker versions we support to settle
   the Landlock-in-Docker question in the table above.
1. **Policy and settings.** `sandbox.Policy`, `DefaultPolicy`, `agents.os_sandbox`, `.env.example`,
   the GetInfo names (after PR 1730 merges), the `exec` event kind with the agent-reported source
   (works on every OS, no sandbox needed).
2. **Landlock, seccomp and the run user (Linux, Docker default).** Needs the model route RFC to have landed. The `landlock` provider and the
   shim; `no_new_privs`; the exec user-notification log.
3. **Namespaces (Linux native).** Mounts, net namespace, the bridge, cgroup limits.
4. **Seatbelt (macOS).** Profile generator, self-test, the tool-call exec log.
5. **Default `auto`**, docs, the Windows-to-peer message.

## Phase 0 built (2026-12-18)

The probe is in, with no behaviour change: no run uses a sandbox, and `GetInfo` names no
`agent-sandbox` capability, because section 7 says `agent-sandbox` and its children mean an
active provider and a capability is never re-meant (ADR 0082). Phase 1 adds the names when a
provider is active.

**API shape.** `src/sandbox.Probe(Options) *Report` (cached, one lock and no allocation after the
first call; `Run` is uncached). A `Report` holds `os`, `arch`, `kernel`, `probed_at` and `items`;
an `Item` holds `name`, `status` (`ok` or `missing`), `value` and `reason`. Items on Linux:
`landlock` (ABI from `landlock_create_ruleset` with `LANDLOCK_CREATE_RULESET_VERSION`), `seccomp`
(`prctl(PR_SET_SECCOMP, FILTER, NULL)`: `EFAULT` means the mode exists), `userns` (a child that
clones into a new user namespace; the sysctls explain a refusal), `cgroup2` (the unified
hierarchy mounted and this process's own group writable), `container` (`ok` means inside a
container: `src/internal/container`, now also behind `buildinfo.InstalledBy`); on macOS `seatbelt`
(`/usr/bin/sandbox-exec` runs `/usr/bin/true` under `(version 1)(allow default)(deny network*)`);
on every OS `firecracker` (`firecracker.Availability`, which is `Preflight` as one item: KVM, CPU
flag, cgroup v2, the configured binaries). It is exposed as `BaseService.GetSandbox`
(`GET /v1/base/sandbox`, `NEED_READ`, MCP tool `base_get_sandbox`; a public gateway answers a caller who is not a signed-in person an empty response, and a
signed-in person the names and statuses without the kernel and the reasons; probe children start
from `/bin/true` or `/usr/bin/true` with an empty environment) and as `ahto sandbox probe [-o json]`. Warm-up runs in a goroutine at `ahto serve`.

Update 2026-12-19 (issue 1885): `probed_at` in the `GetSandbox` reply is always UTC (RFC 3339 with `Z`), like the other timestamps; it was in the host's local zone. Probe metadata only, no hot path.

**Not done here.** The probe result in the run's first event (`runs.KindState`, phase `starting`,
`agent.State`) is left to phase 1: that event is sent for every run, sandboxed or not, and in
phase 0 it would show a probe for a run that uses none. It needs a field on `agent.State`.

**Found (2026-12-18).** Linux 6.14 (Ubuntu), amd64: Landlock ABI 6, seccomp filter, user
namespaces ok, no cgroup delegation for an ordinary login session, not in a container, no
Firecracker binary named. The same binary inside a default `ubuntu:24.04` container (Docker
28.3.2, default seccomp profile, root): Landlock ABI 6 and seccomp ok, so the Landlock syscalls
are allowed by that default profile on that kernel (settles the first "not proven" row for this
one Docker version and kernel; older Docker versions and kernels are still to run); user
namespaces refused (the profile blocks `clone(CLONE_NEWUSER)`), cgroup v2 not writable, `/dev/kvm`
absent. macOS 27 (arm64): `sandbox-exec` exists and runs `/usr/bin/true` under the self-test
profile (not deprecated away on this release); no Landlock, no namespaces.

## Phase 1 built (2026-12-23)

The policy and the question for the start line, with no program sandboxed: the Seatbelt profile
comes next, the Linux providers after it. With `agents.os_sandbox.mode: off`, the default, nothing
changes for anybody.

Diagram: art-53f08b00ed34e84e0bbd (artifacts/diagrams/agent-sandbox-phase-1-policy-settings-sandbox-command.json)

- `src/sandbox`: `Policy` (`PolicyVersion` 1), `Policy.Resolve` (refuses a relative, unclean or
  missing path and resolves links, once) and `Policy.Validate(protected...)`, which also refuses
  the data folder and the folders the caller names, `/proc`, `/sys`, the whole home, the temporary
  folders as a whole in `Write`, and `Hide` outside `Read` and `Write`. `Confiner` is the
  `Provider` that answers a start line (`Start`), and `CapabilityNames` the only source of the
  section 7 names, from the active provider.
- `src/agent`: the settings `agents.os_sandbox` and `DefaultPolicy(settings, task, run, goos)`.
  An empty run folder is a terminal tab: the task's folder is writable and there is no run folder.
- `src/internal/gitdir`: finds a repository's git folders from its files; the syncer's reader
  moved here. `DefaultPolicy` follows a `.git` file only when it names a linked worktree's git
  folder that points back, so a submodule checkout or a separate git folder is refused for now.
- `ahto sandbox command --worktree <dir> [--policy <file.json>] --output json -- <program> <args>`
  answers `argv`, `env`, `provider`, `fs`, `net`, `proc` and `policy_version`. No provider is
  built, so outside tests it fails and prints no start line. `GetInfo` answers as before.

**What git runs or follows.** `DefaultPolicy` looks at every writable folder that is a
repository, the run's own and those of `write` and `--policy`, in every mode. In each of its git
folders (the common one, the worktree's own, each linked worktree's and each submodule's)
`hooks`, `info`, `config`, `config.worktree` and `commondir` are held, and `gitdir` of a linked
worktree's: a `Read` path where there is one, a `Policy.Sealed` name where there is none. A
provider must refuse to make, write, move or remove a sealed name, and these names are the ones
to refuse to create or write. One exception stands: the common `config` of an isolated linked
worktree (below).

- *A name that is a link* is held by its own name, so that it cannot be swapped, and by what it
  leads to, through every link on the way. A link to nothing seals the place it names. Hooks kept
  elsewhere through a link are a normal layout: held, not refused.
  A link with a name before a `..` (`x/../y`) is refused: the system follows `x` first, so where it
  leads can change.
- *A submodule of any name* is held. No folder under `modules/` is skipped for being called `objects`,
  since a file beside it that would say what it is can be the program's own.
- *A folder with only a file `HEAD`* is not a repository and is not refused.

A provider must also keep *the folders above* a held name. A read-only or sealed path keeps
nothing when a folder between it and the `Write` path can be renamed or replaced: with `.git`
moved away, a new `.git` holds other hooks. So `.git` itself, and every folder from the `Write`
path down to a held name, cannot be renamed, removed or replaced. A mount namespace refuses the
rename of a folder that holds a mount; a Seatbelt profile needs its own `deny` for each of these
folders. A git folder made after the policy was built (a submodule or worktree added by the run)
is not covered.

**Protected paths.** No policy reaches the data folder, the node's key folders and files, any
file or folder a setting names (the lake, the task, run and debug databases, secret and key files,
adapter files), a file named by an `AHTO_*_FILE` variable or `AHTO_CAS_DIR`, or ahto's saved
settings file, there yet or not. They come from one walk over the settings
(`cli/sandbox_protected.go`): a setting named `file`, `path` or `dir`, or ending so, is protected
unless listed as naming no file (a URL path), and a test fails on a setting in neither list. The
certificates a setting names (`protocol.tls.cert_file`, a peer's `ca_file`) are public and often lie
in a folder every program reads, such as `/etc/ssl`: a policy may read them and may not write them. A
file that is also named as a key is not read. Links are followed: a path is judged by itself and
by the file it ends at, and no policy writes the folder of a link on the way, as another link there would
change what is read (`onTheWay` in `src/sandbox/policy.go`). A
`--config` file and a folder given only as a command flag are not covered.

**Temporary folders.** No policy writes the whole of `/tmp`, `/var/tmp`, `/dev/shm` or the
caller's `$TMPDIR` (on macOS a folder under `/var/folders` that all programs of the user share).
A run writes a folder of its own below them.

**Residual.** A repository added inside a repository as a gitlink, with no entry under
`modules/`, keeps its own `.git` in the worktree. `git status` run by the owner in the parent
looks into it and runs that repository's `core.fsmonitor`. No list of paths stops this: the run
can make such a repository anywhere it may write. Git commands run on a tree an agent wrote need
`-c core.fsmonitor=false` or a sandbox.

`DefaultPolicy` leaves the common `config` writable for an isolated linked worktree only, as
section 11 item 3 says. The allow-list rebuild at run end that guards it is not built: a
provider must not start such a run before it is.

**Left out.** The exec event kind (section 8) and the `agent.State` field for the probe in a
run's first event; `Spec.Policy`; the owner override per run (`--allow-write`, `--allow-read`);
refusing `require` with an empty `agents.run_as` at start-up; every provider.

## Asking the owner before a new address (2026-12-23)

Built in the gate (`src/egress/gate.go`, `ask.go`); no second proxy. Off by default: `Gate.Ask` is
nil and nothing changes. No sandbox turns it on yet, and the only `Asker` is a test double.

Diagram: art-d33a92512324ff0a3c4b (artifacts/diagrams/sandbox-gate-asks-the-owner-before-a-new-address.json)

With asking on, a host or a port the lists do not allow raises a question instead of a 403. These
targets are refused without one:

- an address the gate never dials: private, loopback, link-local, metadata, the host's own, and the
  address a cloud uses for its host services (`168.63.129.16`, a public address);
- a name that can only be local: one label, or ending in `.localhost`, `.local`, `.localdomain`,
  `.internal`, `.intranet`, `.corp`, `.home`, `.lan`, `.home.arpa`, `.in-addr.arpa` or `.ip6.arpa`;
- a name whose last label starts with a digit, since it may be an address written another way;
- a target that is neither a name nor an address.

**Interface.**

- `Asker.Ask(ctx, Question) (yes bool, err error)` blocks until the owner answers or `ctx` ends, at
  `Until` or when the gate closes. It returns as soon as `ctx` ends.
- A question the owner dismisses is a no (`false, nil`), not an error. An error means nobody
  answered. The error `ErrNotShown`, plain or wrapped, means nobody saw the question. Any other
  error counts as a person asked: only a clear "nobody saw it" leaves the target open, since what
  is unclear has to lead to fewer questions, not more.
- `Question` holds the ask id, run id, program, pane id (optional, passed by whoever starts the run;
  never a pane's secret token), the project folder's name, host, port, the reason, first asked, the
  tries so far and valid until. No resolved address, and never a path, query, header or body.
- When the host and the port are both new, the reason names both.
- The asker shows the full host name, its end included. It shows an `xn--` name as written, never as
  the letters it stands for, and marks a very long or random-looking label.

**Rule: the sandboxed program cannot ask in the gate's name, give an answer or read one.** The
asker lives in the gate's process, outside the sandbox. Its channel and key never appear in the
program's environment, files or open descriptors, and the proxy port carries no way to answer.
`TestAskProxyPortCannotAnswer` covers the port (other methods get 405, the question stays open) and
the proxy URL, the one thing the environment gets. Files and descriptors depend on the real asker
and the provider; their test comes with them.

**What is dialled.** No name that is not listed reaches the DNS before a yes: the program chooses
the name, so a lookup of `<secret>.attacker.example` would deliver the secret by itself. The
question is by name. After a yes the name is looked up like a listed one, at each request, with the
same address check and the recheck at the dial. A lookup that fails keeps the yes. A name that
resolves to an address the gate never dials is refused at that try only. A yes covers that name and
port, not a name below it.

**Limits.**

- One question per host and port while it is open or answered. An IP address is one target however
  it is written.
- An owner's yes or no holds for the run.
- A target nobody answered for is asked about once more, no sooner than 5 minutes after it was
  first asked, and after that never again in the run. Without this a program that keeps trying
  would raise a question every 10 minutes through a night (46 in 8 hours at a try a minute).
- A question nobody saw (`ErrNotShown`, for example because the asker's list is full) is not one of
  those two: the target waits its 5 minutes and stays askable, however often this happens
  (`TestAskNotShownUsesUpNoQuestion`). The other limits below still count it.
- At most 3 questions open in a run, 10 in the gate's process, 20 different host and port pairs a
  run may raise, and `MaxTunnels` requests waiting. Every limit is checked before a question is
  raised: past one, the request is refused and nobody is asked.
- Also at most 20 questions shown in a run, a second question about the same target counted,
  besides the 20 pairs. Past it nobody is asked (`TestAskLimits`).
- A waiting request holds no tunnel slot.
- The end of a run does not wait for the asker. An answer that comes after it changes nothing, and
  the question counts as open until the asker returns.

**What the program sees.** While the question is open: `503 ahto asked a person; try again before
<time, UTC>`, in the status line and the body, with `Retry-After: 30`. After a no:
`403 ahto asked a person, who said no`. When nobody answered and a new question is not yet due:
`403 ahto asked a person and got no answer; it may ask again after <time, UTC>`, and after the
second question `403 ahto asked a person twice and got no answer; it does not ask again in this
run`, only when a person was asked twice. After a question nobody saw: `403 ahto could not ask a
person; it may try again after <time, UTC>`. A try that is
refused while its question is still open is not decided, so it is not told to `Decided` and is not
in a run's list of refused hosts.

**Wait.** `Asking.Wait`, 12 s by default; the question stays open 10 minutes, and a yes in that time
lets the next try through. Measured 2026-12-23 on macOS 27 (arm64) against a local proxy that never
answers the `CONNECT`, one run each:

| Client | Gives up on the `CONNECT` answer after | Shows the refusal text |
| --- | --- | --- |
| pip 26.3.1 | 15 s an attempt, 6 attempts, 98 s in all | yes |
| Go 1.27.5 `net/http`, default client | 60 s | yes |
| curl 8.7.1 | 300 s | only with `-v` |
| git 2.56.1 (`ls-remote`, https) | 300 s | no, only 503 |
| Node 26.15.1 `fetch`, `NODE_USE_ENV_PROXY=1` | 301 s | no, only 503 |
| Python 3.14.11 `urllib` | not within 330 s | yes |
| `requests` (the copy inside pip) | not within 330 s | yes |

Not measured: `httpx`, a separately installed `requests`, any client on Linux. A client with its own
total timeout may give up sooner. The number proposed for the setting is **45 s**: under Go's 60 s
with room to spare, far under curl, git, Node and Python. pip gives up each attempt at 15 s, but its
tries share one question, so a yes should reach a later one (inferred, not measured against the
gate). 12 s is under every measured limit and stays the default until Term's asker shows how fast
an answer comes back.

curl, git and Node do not show an agent the text, so whoever turns asking on also tells the agent,
in its instructions, that a 503 from the proxy may mean a person was asked and to try again.

**How long a yes lasts.** For the run. "Always" would add the host and port to the settings' list; it
is only described here, not built.

**Residual.** The names a program asks for are shown to the owner and written to the log, so a yes
to an odd long name is itself a way out. The asker shows the full name, its end included.

## The real asker: a plan (2026-12-23)

Of this section, step 2 ([below](#step-2-built-the-launcher-2026-12-23)) and step 3
([below](#step-3-built-the-gate-the-channel-and-the-hold-2026-12-24)) are built; the providers are
not. No channel and no launcher was written before this text had a
security review, and asking stays off until every rule that applies to the platform has its test.
Until then the only `Asker` is the test double. Each rule names the test that will hold it. R1 to
R7, R11 to R25 are for the launcher and the channel; R8 to R10 are conditions for the Seatbelt
provider too. What only a run on macOS can show is marked unproven: no sandbox was run for this
text.

Diagram: art-09650593f8f88088bdac (artifacts/diagrams/sandbox-gate-with-a-real-asker-plan.json)

Two processes of ahto run outside the sandbox for one run. The **gate** (`ahto sandbox gate`, new)
is the proxy and holds the channel. The **launcher** (new) stands between the terminal and the
program. The one who starts the run (the tab app) starts the gate, asks `ahto sandbox command` for
the start line and lets the tab run it, so the program is not a child of the gate.

### The launcher and the terminal

| Rule | Test |
| --- | --- |
| R1. The argv that `ahto sandbox command` answers starts ahto's launcher, never a provider's program such as `sandbox-exec` itself. The launcher runs outside the sandbox. | With a stand-in provider: `argv[0]` is the running ahto and no provider program is `argv[0]`. |
| R2. The launcher makes a fresh pty pair. The program runs in a new session (`setsid`) with that pty as its controlling terminal; it gets no descriptor of the tab's terminal. The launcher copies bytes and the window size between the two. | Under a test pty, the program's session and terminal differ from the launcher's, and it holds only descriptors 0, 1 and 2. |
| R3. The answer says that the run has a terminal of its own (a new field, `terminal: "own"`). The tab app refuses to start a run whose answer does not say it. | The answer carries the field exactly when the argv starts the launcher. The refusal is the tab app's test. |

### How a run ends

| Rule | Test |
| --- | --- |
| R4. On every end the launcher can see (the program exits; `SIGHUP`, `SIGINT`, `SIGTERM`; the tab closes) it first stops every process of the run, those that called `setsid` or were reparented included. R22 says how it knows. | A program that leaves a detached child behind: after the launcher returns, the child is gone. |
| R5. Only then does it close the pty, clean up the tab's terminal (R21, R6) and restore its old modes with `TCSAFLUSH`, which throws away unread input in the same step, so nothing arrives between a flush and the restore. While a process of the run lives, the terminal is not given back. | Bytes typed to a program that does not read them never reach the next reader of the outer terminal. |
| R6. A program can make the outer terminal answer a query, and the answer arrives as input. A status query is no marker: its answer (`ESC[0n`) is the same for everyone, so a program can leave old ones behind. After the last output the launcher sends three mode queries `ESC[?<n>$p` with random numbers that name no known mode, and reads and discards until the three answers come back to back and in order, with a time limit. | A program that sends many status and mode queries and exits, on a test terminal that answers late: nothing is left for the shell. |

| Rule | Test |
| --- | --- |
| R21. Before the queries of R6 the launcher ends any half-sent control sequence, with `CAN` and then `ST`, so its query is not swallowed. It then turns off what the program may have left on in the outer terminal: the alternate screen, mouse and focus reports, bracketed paste, application cursor and keypad keys, the keyboard protocol, synchronized output, the scroll region, the character set; and it shows the cursor. | A program that stops inside an OSC, DCS or CSI sequence: the query is still answered. A program that turns each of these on and is killed: each is off afterwards. |
| R22. The launcher checks from outside the sandbox that no process of the run is left, and says so on the terminal when it cannot tell. A helper inside the profile is in the same sandbox as the program, which can kill it, so the helper's word is not the proof. | A program that kills the helper and leaves a detached child: the launcher reports the child gone only if it is, and otherwise says it cannot tell. Unproven on macOS. |
| R23. A helper that signals every process it may signal first proves that signal 0 to a known process outside the run is refused (`EPERM`, not merely no such process). That process belongs to the same user, best the launcher itself: a process of root always answers `EPERM`, also without a sandbox, and would prove nothing. If it is not refused, it signals nothing: under a wrong profile that signal would end the owner's session. | With a stand-in that allows the signal, nothing is signalled. On the platform, two runs with the same profile text do not count as one sandbox: each is refused signal 0 to the other. Unproven. |

With `SIGKILL` none of this runs (below).

What the answers to R6 rest on, read and not run: alacritty_terminal 0.26 answers a mode query for
an unknown number with that number (`ESC[?<n>;0$y`). The number has 16 bits and larger ones are
capped at 65535, which is why there are three of them and 65535 is not used. Its parser (vte 0.15)
leaves a half-sent sequence on `CAN`, but carries out an unfinished OSC as it stands instead of
dropping it; the program could have finished it itself. A terminal that does not answer the query
(others were not checked) runs into the time limit, and a late answer can then reach the shell.

How R4 is met differs. On the namespace provider, ending the process-id namespace ends every
process in it. On macOS there is no such namespace, and a child that calls `setsid` leaves the
process group. There, ahto's own small parent as the first process inside the profile may help: at
the end it signals every process it may signal (R23), which the profile limits to the same
sandbox. It cannot be the proof (R22). Worth trying for that: one `launchd` job per run, on the
expectation that a child cannot leave the job's coalition. Neither is proven. `kill -9` of the
launcher skips R4, R5, R6 and R21: the pty closes and the program gets `SIGHUP`, but typed input is
not flushed and the terminal's modes are not restored.

### What the program reaches and reads

| Rule | Test |
| --- | --- |
| R7. The program may open `/dev/tty` and its own pty by literal path, and no other terminal device; no `ioctl` on another terminal. | Golden profile: no `/dev/tty*` pattern. On the platform: opening the outer terminal fails. |
| R8. On the network it reaches its own run's gate port and nothing else, the ports of other gates and other loopback services included. No name lookup leaves the machine. Each Mach service the profile ends up with, those `system.sb` brings in included, is checked one by one and denied unless the run needs it (`cfprefsd`, for one, serves other programs' settings, and its shared memory is allowed there too). `system.sb` allows the lookup of every XPC service only for a profile compatible with version 1, so the profile uses a newer version or, after the import, denies `(xpc-service-name-prefix "")`; the self-test decides. | From inside: a second listener on loopback cannot be reached; a lookup of a made-up name sends nothing out; a lookup of each listed Mach service that is not needed is refused. Unproven on macOS. |
| R9. It cannot read the process list of the machine, nor the arguments, environment or descriptors of a process outside the run. On macOS these come through `sysctl` (`kern.proc`, `kern.procargs2`), so R12 does not cover them; after the import of `system.sb` the profile denies `sysctl-read` for names starting `kern.proc`, denies `process-info*`, and then allows `process-info*` for the process itself. | From inside: the launcher, the gate and a marker process are not listed and cannot be read, by `kern.proc` and by `kern.procargs2`. Unproven on macOS; the provider's self-test decides. |
| R10. The file named by `--policy` lies outside the project and every folder the run may write, after links are followed, and no link on the way to it sits in such a folder. It is opened once; the checks are made on that open file and the policy is read from it. | A policy file in the project, and a link to one, are refused; so is a file swapped after the open (the opened one is read). A hard link made in the project to a readable file outside is refused or cannot be written through. |
| R11. The starter names folders the run is closed out of. They are applied after the policy file: a policy path equal to or inside one is refused, and one inside a listed folder is hidden. A policy file cannot open them. | Table test of the built policy. |
| R12. The port and password of a gate travel in the environment, never in an argv, of `ahto sandbox command` and of the launcher. The one who starts the run sets them in the started process's environment; nobody types them, since `HTTPS_PROXY=... ahto ...` in a shell would put the password on the screen and into its history. | The answer's argv and the line the tab runs hold no password; the command has no flag that takes one. |
| R24. The start line is run without a shell. Where a shell cannot be avoided, every argument is quoted. `argv[0]` is the full path of the ahto binary the tab app trusts. | Folder and file names holding `$(...)`, backticks, quotes, spaces and a newline: nothing of them runs, and they arrive unchanged. |

The namespace provider gives R8 and R9 through its own network and process-id namespaces and its
own `/proc`. On macOS, reading Apple's `system.sb` (macOS 27.0.1) shows why R8 and R9 need their
own lines: it has an unrestricted `(allow sysctl-read)` (as the sketch in section 5 does), allows a
list of Mach services with `cfprefsd` among them, and for a profile of `(version 1)` allows the
lookup of any XPC service by name. What the later deny rules take back of this is unproven.
The Landlock-only provider inside Docker restricts by port, not address, and leaves
`/proc` readable, so **asking stays off there**. On macOS R8 is a rule for the one loopback port,
and R9 asks the profile to deny process listing and process information outside the sandbox. That
is not proven; if the provider's self-test can still read the list, asking stays off.

A terminal of its own also means that what a program pushes into its terminal's input reaches only
its own run, never a shell. On macOS the profile cannot make pty pairs for the program (that would
need the pattern R7 removes), so programs that open their own, such as a terminal multiplexer, do
not work inside.

### The channel

| Rule | Test |
| --- | --- |
| R13. The channel is the gate's standard input: one end of a connected pair, whose other end only the starter holds. It has no name, port or token to connect to. The proxy port carries none of it. | The gate opens no listener but the proxy; `TestAskProxyPortCannotAnswer`. |
| R14. One gate per run. It starts no child process and marks the channel's descriptor close-on-exec. | A descriptor listing of a child started in a test shows no channel. |
| R15. Messages are JSON objects, one per line, at most 2 KB, in both directions. A line the reader cannot read, an empty one included, is dropped; only a line longer than 2 KB ends the channel. A type or field the reader does not know is ignored. | Table and fuzz test of the reader: an empty line, half a line followed by a whole one, and a long line. |
| R16. Only the two ends speak. The only outside text the gate sends is the host: the characters `a-z 0-9 - _ .`, or a number address, whole, an `xn--` label never decoded. No program, tab or project name is sent. | Encode test with hostile names; the message type has no such field. |
| R17. The gate never waits for the other side. Writes go through a bounded queue. When it is full only a `tries` message may be dropped. `ask`, `open` and `end`, and every other type, are never dropped: the channel ends when one of them does not fit. No request, and no lock a request needs, waits on a write. | `synctest`: a peer that never reads; requests are answered in the usual time, `tries` are dropped, and the channel ends at the first `ask`, `open` or `end` that does not fit. |
| R18. Once the channel has ended, a new question is refused at once without asking and open ones end as not answered. While the launcher holds the gate (R25), a yes already given stays and listed hosts work as before. Without that hold, the end of the channel ends the gate. | Close the pair with a question open, with a hold and without one. |
| R19. An answer counts once: each id takes the first answer, a second one, an unknown id and an answer after the question ended change nothing. An answer is written before the other side calls it sent. | Table test with a test peer. |
| R20. Nothing of the channel is in the program's environment, files or open descriptors. The launcher never receives it. | From inside: `env` and `/proc/self/fd` (Linux) show none of it. |
| R25. The gate ends with the run, not with the tab: the launcher holds one connection to the gate, and when it closes, however the launcher ended, the gate closes every tunnel and stops. The hold is proven with a second random value that the launcher gets and the program never does, since the program can reach the port (R8). The launcher makes its hold before the program starts and takes the value out of the program's environment; a second hold is refused, so the value is worthless afterwards, even to a program that could read the launcher's environment. Until the hold is there the gate reaches no host and asks nothing. A gate that gets no hold within a short time ends. On `end`, sent or received, the gate refuses every request at once and closes every open tunnel, also while the launcher still holds it: a run that is ending has no use for an open tunnel, and the gate takes nothing more from the program between the end and the stop of its processes. Bytes the gate had handed to the system before the end may still arrive. When the launcher reports that no process of the run is left (R22), the gate ends and frees the port. When the launcher cannot tell, or goes without a report, the gate closes all tunnels, keeps the port and refuses everything until the tab closes. | Close the hold with the report: the gate is gone and its tunnels are closed. Close it without one: the tunnels are closed, the port stays taken and refuses. A hold without the value, and a second hold, are refused. After `end`, with the hold still open, a listed host is refused, open tunnels are closed and a `CONNECT` that was being dialled ends closed. A channel lost without `end` keeps the tunnels. |

Messages from the gate: `hello` (protocol version, the port and password the start line needs,
the value for the launcher's hold (R25), whether "always" can be kept), `ask` (id, host, port, reason, seconds left, tries), `tries`, `end`
(the run or the time is over), `open` (the answer to `sync`) and `kept` (an
"always" was saved). Messages to the gate: `answer`, `closed`, `full` (the question cannot be shown
now), `sync` (send the open questions again, after a restart) and `end`.

The version rule (2026-12-24). A receiver that does not know the `version` in `hello` shows no question and ends the
channel, so the gate refuses the address. A field that changes what a question means needs a new version. A field a
receiver may leave out without the question meaning something else may be added to the same version.

`open` is one message that lists every question still open, and it is sent also when there is none.
It fits into the 2 KB of R15 because at most 3 questions are open in a run and a host has at most
253 characters. ahto holds that limit of 3 itself, whatever the other side does; a test at the
longest names will hold the size.

The reason in `ask` is one of three: the host is not allowed, the port is not allowed, or both.

The answers:

| Answer | Effect |
| --- | --- |
| run | yes for this run |
| always | yes for this run, and the pair is added to the project's list; where the gate said it cannot keep, it counts as run |
| no | refused for the run |
| `stop` | refused, and no further question is raised in the run: open ones end as not answered. What was already allowed stays allowed |
| `closed` | no answer, and never ask about this target again in the run |
| `full` | nobody saw it: `Ask` returns `ErrNotShown`; it uses up no question about the target, which is asked again after 5 minutes at the earliest (built in the gate) |
| none in time | no answer; asked once more after 5 minutes at the earliest, then no longer (built) |

`Asker.Ask` then returns which of these it was, not a `bool`, with an error of its own for
`closed`, next to `ErrNotShown`.

**The per-project list.** "Always" is stored in ahto's own settings, which a run cannot write,
under the project's resolved root as `host:port` pairs, never in a file of the project. The starter
tells the gate the root; the gate reads the list at its start. The gate's separate host and port
lists do not express a pair, so it needs that first. Until then `hello` says "always" cannot be
kept. Test: a list file inside the project changes nothing; a pair allows that pair only.

**Limits.** The run's limits stay. One gate per run means one run cannot use up another's open
questions.

**Without a channel** (a shell, CI, ssh, the gateway's container) `Gate.Ask` stays nil and a target
that is not listed is refused at once, as today. Test: the existing gate tests.

**What this does not close.** The old port is kept only when needed (R25). Known limit: once the
tab has closed, the port is free again, and a process left behind that R22 could not see can reach
whatever later listens on it. The program learns from the refusal text whether a person answered. A
process of the same user outside the sandbox can read a gate's password from a process's
environment or memory. A yes to a long or odd name is itself a way out (above).

### Platforms, decisions, steps

- **macOS only:** stopping processes without a process-id namespace (R4, R22, R23); the terminal
  device rules (R7); the profile rules for the one port, Mach services and process listing (R8, R9);
  no pty pairs for the program.
- **Linux only:** the namespaces that give R4, R8 and R9; the Landlock-only provider keeps asking
  off; the descriptor check through `/proc` (R20).
- **Proposals for the owner, none decided:**
  1. Asking stays off wherever R8 or R9 is not proven, the Landlock-only provider included.
  2. No sandboxed tab at all on macOS without R2 and R4 to R7, with R21 to R23.
  3. "Always" is not in the first release.
  4. A real asker waits 45 s (12 s is built).
  5. The macOS proofs run on a throwaway macOS machine, such as a hosted CI runner, never on the
     owner's Mac. Whether such a runner can run them is not checked.

As separate pull requests, each after the one before:

1. Ask once more after no answer, a question nobody saw not counted, and this plan.
2. The launcher, `terminal` in the answer, the `--policy` place and the closed folders, with a
   stand-in provider (R1 to R6, R10 to R12, R21 to R24).
3. `ahto sandbox gate`, the channel and the launcher's hold, against a test peer (R13 to R20, R25).
   A security review passes it before a real peer connects.
4. The providers: Linux namespaces, then Seatbelt, with R4, R7 to R10, R22 and R23 proven on each.
5. Turning asking on, proven end to end with the tab app.
6. Later, if wanted: the per-project "always" list.

## Step 2 built: the launcher (2026-12-23)

Built after the plan's review: `src/sandbox/launch`, the hidden command `sandbox launch`, the field
`terminal` in the answer of `sandbox command` and the checks on the `--policy` file. No provider and
no channel are built, no sandbox was run, and no user reaches any of it: the only providers are
stand-ins in test files, and with none `sandbox command` answers no argv and `sandbox launch` fails
before it makes a pty, dials a gate or starts a program (`TestSandboxLaunchRefused`). No setting,
flag or variable adds a provider.

Diagram: art-2fd8687332bef001a820 (artifacts/diagrams/sandbox-launcher-step-2.json)

| Rule | What is built | Held by, run on Linux unless said |
| --- | --- | --- |
| R1, R24 | The start line is the running ahto, its `--env`, `--config` and `--lake`, `sandbox launch --worktree <dir> [--policy <file>] --` and the program's argv. No shell. | `TestSandboxStartLineRuns` |
| R2 | A fresh pty; the program leads a new session with it as controlling terminal and gets descriptors 0, 1 and 2. Bytes and the window size are copied. | `TestProgramHasItsOwnTerminal`, `TestWindowSize` |
| R3 | `terminal: "own"`. The tab app's refusal is not built here. | `cli` tests, on macOS too |
| R4 | The launcher is a child subreaper. On the program's exit, `SIGHUP`, `SIGINT`, `SIGTERM`, `SIGQUIT` or a closed terminal it sends `SIGHUP` and `SIGTERM`, waits, then stops and kills every descendant until it has no child. | `TestDetachedChildren`, `TestEndedBySignal`, `TestTerminalClosed` |
| R5, R6, R21 | Then it ends a half-sent sequence, turns the modes off, asks three mode queries, reads until their answers or 2 s, and restores the modes with a flush. | `TestHostileOutput`, `TestUnreadInput`, against the test's own small terminal parser |
| R7 | The policy carries the pty's path (`Terminal`) for the provider. No profile exists. | nothing yet |
| R10 | The file is opened once, without blocking, and must be a regular file under 1 MiB with one name, outside the project and every folder the run may write; the checks are made on the open file. | `TestSandboxPolicyPlace`, on macOS too |
| R12 | The gate's address and password and the hold value come from the environment; no flag takes them. | the command's flags |
| R22 | With no proof that every process is gone the launcher says so on the terminal and does not report "clear". On macOS it has no proof: it ends the process group only. | the Linux proof by `TestDetachedChildren`; the macOS warning is untested |
| R25 | The launcher's side. It reads `AHTO_SANDBOX_HOLD` and removes it from its environment, then sends `GET /ahto/hold HTTP/1.1` with `Authorization: Bearer <value>` to the loopback address in `HTTPS_PROXY`, and starts the program only after `200`. It writes `clear` and a line break before closing when no process is left, and closes without it otherwise. The gate's side is step 3. | `TestHold`, `TestHoldOfARun`, `TestLauncherKilled`, against a test peer |

Not built in this step: R11 (folders the starter closes) and R23 (there is no helper). Both move to
step 4, with the provider that needs them.

The launcher builds the policy again from the settings when the tab runs the line, so a setting
changed in between applies.

The copy between the two terminals is the hot path, one `read` and one `write` per chunk of at most
32 KiB. `BenchmarkPass` on a Linux host (AMD 3960X): 2.1 us per 32 KiB chunk without a pty, 14 us
per 1 KiB chunk through one (the write that fills the pty included), 0 B and 0 allocations in both.
There is no earlier figure: `main` has no launcher.

Limits, beyond those of the plan: the proof covers the launcher's descendants, so a process started
for the program by one outside the run is not seen. A killed launcher runs none of R4 to R6 and
R21; a program that ignores `SIGHUP` then lives on, and the hold ends without "clear". A terminal
that does not answer the mode queries costs 2 s at the end and a line saying its modes are not
restored. How a real terminal treats the half-sent sequences and the queries is not proven by the
test's parser.

## Step 3 built: the gate, the channel and the hold (2026-12-24)

Built: the hidden command `sandbox gate`, the channel and the gate's side of the hold, against a
test peer. No provider and no real peer are built and no sandbox was run. With no provider the
command fails before it opens a port or touches its standard input (`TestSandboxGateCommand`), so
no user reaches any of it. It reuses the gate, the asking, the limits and the token check of the
run's proxy.

Diagram: art-2fd8687332bef001a820 (artifacts/diagrams/sandbox-gate-step-3.json)

| Rule | What is built | Held by, run on macOS |
| --- | --- | --- |
| R13 | The channel is standard input. It must be one end of a pair of unix sockets; a file and a pipe are refused. The gate opens one listener, the proxy's. | `TestSandboxGateChannel`; the one listener by reading the code |
| R14 | The gate takes a close-on-exec copy of the descriptor, closes standard input and starts no child process. | `TestSandboxGateChannel` reads the flag; no child's descriptors are listed |
| R15 | One JSON object a line, 2 KB and its newline. A line that cannot be read, and an unknown type, field or answer, change nothing. A longer line, and the end of the stream, end the channel. | `TestChannelAnswers`, `TestChannelTooLongLineEndsIt`; `FuzzChannelLine` on its seeds only |
| R16 | The messages have no field for a program, tab or project name. The one outside text is the host, which has passed the gate's name check. | `TestChannelSendsOnlyTheHost` |
| R17 | One writer and a queue of 32. A question has at most one `tries` waiting. A full queue drops a `tries`; any other message that finds no room ends the channel. | `TestChannelPeerThatDoesNotRead`, `TestChannelSync` |
| R18 | A lost channel ends the asking: open questions end as not answered, new ones are refused. With a hold, listed hosts, earlier yes answers and open tunnels go on. Without one the gate ends. | `TestRunChannelLostWithAHold`, `TestRunChannelLostWithoutAHold` |
| R19 | The first answer of an id counts. A later one, `stop` included, does nothing. | `TestChannelAnswers`, `TestChannelSecondAnswer` |
| R20 | The launcher is given neither the channel nor its descriptor. | nothing yet |
| R25, the hold | `hello` carries a hold value of 256 random bits, apart from the proxy password, compared in constant time by the check the password uses, and written to no log, error or answer. `GET /ahto/hold` takes it and refuses the password; a second hold is refused, and so is one after `end`. Before the hold every `CONNECT` is refused with 503, nothing is asked. A gate with no hold after 30 s ends. Each gate makes both values anew, so those of an ended run open nothing at the next gate on the same port. | `TestRunHoldValue`, `TestRunOneHoldOfMany`, `TestRunNothingBeforeTheHold`, `TestRunPortUsedAgain`, `TestRunNoHoldAfterEnd`, `TestRunWithoutAHold` |
| R25, a closed hold | With "clear" the gate ends and frees the port, open tunnels closed. Without it, it closes every tunnel, refuses everything, sends `end` and keeps the port. | `TestRunHoldClear`, `TestRunHoldLost`, `TestRunOnlyClearFreesThePort` |
| R25, `end` | Sent or received: new requests are refused first, then open tunnels are closed, and a dial in flight ends closed. The gate sends `end` only after that. The port is freed only on "clear". | `TestRunEndReceived`, `TestRunEndSent`, `TestRunEndWhileDialling` |

Each behaviour in the last three rows, and those of R17, R18 and R19, was taken out of the code
once, and the named test then failed. The constant-time comparison is not measured by a test.

The kept port is given up when the gate's process is signalled, or when the channel closes after
the hold was lost. A channel that was already lost by then does not free it. A channel that the
gate itself ends in that state, for a line too long or a full queue, frees it too.

Not built in this step: a real peer, the providers, the message `kept` and the "always" list
(`hello` says it cannot keep), and R20 seen from inside a sandbox.

The hot path is a request for a listed host. Step 3 adds no lock, clock read or allocation to it.
`BenchmarkGateOpen` on macOS (Apple M4 Pro), medians of 6 runs, before and after: 54.6 us against 55.3 us
measured in the same sitting (53.3 us in an earlier one), 23640 B and 297 allocations in all of them.

Unproven, beyond the above: nothing was run inside a sandbox, so R20 and the port rule of R8 rest
on the providers; what the kernel had already taken into a socket's buffers when a tunnel is closed
may still be delivered (about 0.5 MB on one tunnel to a host that reads late, measured on macOS;
not measured on Linux); a yes that arrives in the same instant as the end of the channel may be
dropped, which refuses; the 30 s of R25 is a choice, the rule says only "a short time".

## Test plan

Grouped, targeted, as the repository's rules ask; heavy ones on a Linux host.

- Policy: table tests for `Validate` (relative path, `..`, symlink target outside, `/`, gateway
  folder, overlap), `DefaultPolicy` per OS and per task, a fuzz test for the profile generator
  (any path text yields a profile that parses and never changes shape), a golden test for the
  Seatbelt profile.
- Linux, each as a `_linux_test.go` run as the run user: write outside the worktree fails; read of
  `/data`, the node key and another user's file fails; a symlink to `/etc/shadow` and to the
  gateway folder fails; `ptrace` of a sibling fails; `mount`, `unshare` and `open_by_handle_at`
  kill the process with `SIGSYS` (the escape list of section 3 step 5) and `io_uring_setup`
  returns `EPERM`; a new user namespace fails; `/proc/1/environ` of the gateway is
  not readable; connect to the gateway's API port fails (ABI 4 and netns variants); a connect to
  the bridge works and a connect through it to a host outside the list is refused by the gate; DNS
  from inside fails; a fork bomb stops at `RLIMIT_NPROC`; a setup step that fails (policy names a
  missing path, Landlock unavailable under `require`) refuses the run and starts nothing.
- Docker: the same tests inside a throwaway container with the default capabilities and default
  seccomp profile, for Landlock-only; the result table in Study form with the Docker and kernel
  versions; and the same container with `--cap-drop ALL` and `no-new-privileges` to check the
  failure is closed.
- Exec log: `python -c`, `python x.py`, `sh -c`, a script that spawns a script; the row has the
  right hash and content, an oversize script is hashed only, a script with a planted secret is
  scrubbed, and a shebang script names its interpreter. On macOS: the tool-call path.
- macOS: the self-test, a profile that denies a write outside the worktree, allows the
  worktree, denies a connection to the gateway port, allows the gate's.
- Hardening (section 11), each a test: a sandboxed run is refused `ListRepositories` and an
  unshared repository through the gate's path; a run's pty cannot inject into the owner's
  terminal (`ioctl TIOCSTI` and `TIOCLINUX` return `EPERM` by argument, no `/dev/tty` of the
  host is reachable, the run is in its own session); a write to `.git/hooks/*` and `info/` fails on the namespace
  provider in a plain checkout and in a linked worktree, while `git commit`, `git checkout`, `git
  branch -u`, `git push -u` and `git remote add` still work; a denied config key written during a
  run is removed and recorded at run end, and a hook changed on the landlock provider is restored
  and recorded; a datagram, raw and ICMP socket fail without a net namespace; the exec
  log gives `content: not_readable_by_run` and no hash for a script the run user cannot read, for a
  symlink out of the policy and for `/proc/<pid>/root` tricks; two concurrent runs cannot read
  each other's `environ` or signal each other; the Seatbelt self-test cases in section 11 item 7;
  `clone3` returns `ENOSYS` and `clone` still works; swapping a policy path for a symlink between
  policy time and mount time fails the run; every downgrade appears in the first event and
  GetInfo; a connection to the gateway's unix socket from a run uid is refused by `SO_PEERCRED`.
- Egress: a CONNECT to the gateway's own address (every interface address) and to 169.254.169.254
  is refused by the gate; the model route refuses a missing or another run's token, a path outside its
  allow-list, a request past the budget and a redirect to another host.
- Git: `safeGit` run against a worktree whose check is pending is refused; with a planted
  `core.fsmonitor`, `core.hooksPath`, a filter and a textconv driver, none runs under `safeGit`; the
  allow-list rebuild keeps a `branch -u` and drops everything else (mixed-case key names, `include`);
  a symlink swapped in for the git directory refuses the restore; a killed run and a gateway
  restart leave the hooks folder restored (extra hook removed, mode restored) and an alert raised.
- MCP route: a request through the bridge whose path is `..`-prefixed, percent-encoded
  (`%2e%2e`, `%2f`), doubly encoded, on another route (the model route or the gate's own paths), or
  with another `Host`, reaches nothing but the MCP handler or is refused.
- Capabilities: `GetInfo` names for each provider and for `off`, and a settings test that a
  capability is absent when the sandbox cannot run (the check PR 1730 adds).
- Performance and memory: the benchmarks above, with pprof heap (inuse and alloc) and CPU
  tops and the soak under `-race` in the implementing PR's Proof.

## Open questions for the owner

These are proposals, not decisions:

1. Keep `mode` at `off` by default until phases 1 to 3 are proven. Recommendation: then `auto`
   on a single-owner gateway, per OS, once Phase 0 passes there, and refused (as `require`) on
   shared gateways.
2. Advisory network (proxy variables only, reported as `advisory`) inside a default Docker
   container on a kernel without Landlock ABI 4. Recommendation: the advisory gate only on
   single-owner gateways with sign-in on, refused elsewhere, with `os_sandbox.net: none` as the
   strict option.
3. The seccomp allow table is a design draft; a reviewed table comes with phase 2.

## Not proven live

Nothing in this RFC has been built or run. Specifically unproven: that Landlock's three syscalls are
allowed by the default seccomp profile of the Docker versions in use, and from which kernel; that the
`exec` user notification works under a default Docker profile as the table says; that a user namespace
plus Landlock stack as described loads in that order on the supported kernels; the cost numbers
(they are targets); the current deprecation status and behaviour of `sandbox-exec` on the macOS
release in use (the text above is from Apple's published man page and system profiles as known on
2026-12-16 and was not re-run on a Mac for this RFC); Docker Desktop on a Mac (a Linux VM, so it is the
Docker provider there, not Seatbelt). The seccomp allow and deny lists are the design, not a reviewed
list: phase 2's PR carries the reviewed table.

## Follow-ups

- A way for a sandboxed `git push` to authenticate (and ssh remotes through port 443) without putting a credential in the sandbox.
- Write the model route RFC and link it here (this RFC assumes only that the route is a path on the gateway).
- Resolve the residual of the Docker provider's port-only TCP rule (a per-run gate on a unix
  socket needs a Landlock ABI that covers pathname socket connects, or a netns).
- A container provider (an agent container beside the gateway, Study 0065 option 2) behind the same
  `Provider` interface.
- A Docker Desktop or Linux VM path for the Mac app if `sandbox-exec` stops working.
- EndpointSecurity-based exec log on macOS, if the app is ever signed with the entitlement.
- Windows: re-check AppContainer when the single binary can carry a package identity.
- Move the guest agent's 3128 bridge function into `src/sandbox` (phase 3) and delete the copy in
  `src/sandbox/guest`; report any other duplicate of the proxy bridge found on the way.
- Record the allowed and denied syscalls and the Landlock ABI as docs in `docs/agents.md` when
  phase 2 ships.
- After PR 1411 merges, link this RFC from its RFC 0028 section; after PR 1730 merges, add the
  capability names to `docs/commands.md`.

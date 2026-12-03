---
kind: study
number: 30
title: "Probe spike: how a Go line probe fires without a pause"
status: done
date: 2026-11-30
public: false
summary: "Spike for PRD 0005 chunk 3. Delve's ptrace mode stops the service about 2 ms on every hit and is ruled out. eBPF uprobes fire without a whole-process pause but cost about 0.9 µs per hit, run only on Linux with CAP_BPF/CAP_PERFMON or root, crash Go on a uretprobe, and can read only the values the optimizer kept. Guarded probe sites placed at build time work on macOS and Linux with no privileges, cost about 2 ns for five sites when off, and read every in-scope variable. Build the SDK path first; keep eBPF as a later Linux backend."
---

# Probe spike: how a Go line probe fires without a pause

## Question

PRD 0005, chunk 3, asks for three kinds of line probe in a running Go service:

- a snapshot of the locals;
- a logpoint;
- a record.

The probe must never pause the service. It must never run code or change a variable.

Three ways were compared:

1. eBPF uprobes;
2. an agent built on Delve;
3. probe code placed at build time.

For each one, this spike asks five questions:

- Does it run on macOS dev machines and on Linux servers?
- Does it need root or CAP_BPF?
- What does it cost, and does it pause the service?
- Can it read locals at any line?
- Is it safe?

The limits are the ones from study 0028: 2 live probes, 5 hits, 30 minutes, depth 3, 16 KB, and strings of 256 B.

## How it was tested

**Machine.** An Apple M4 Pro running macOS (Darwin 27.0.0) with Go 1.27.4, darwin/arm64.

**The Linux VM.** Linux runs in colima's VM: Linux 6.8.0-117-generic, aarch64.

- Docker could not reach the colima socket at first, because the socket file was stale.
- `colima restart` fixed it. That restart is the only change made outside the scratchpad.

**Containers.** Every third-party tool ran only inside a throwaway container. These were Delve 1.27.2 (`go install ...@latest`), bpftrace 0.17.0 (Debian apt) and binutils. The image was `golang:1.27-bookworm`. colima does not share `/private/tmp`, so the files went into the container through a pipe:

```sh
cd atlas/studies/0030-probe-spike
tar -c run.sh svc | docker run --rm -i --privileged golang:1.27-bookworm \
  bash -c 'mkdir /spike && tar -x -C /spike && bash /spike/run.sh'
# run2.sh and run3.sh the same way
```

**The test service.** `svc/main.go` is our own code. One goroutine calls `work(i, o)` as fast as it can and times each call. `work` is noinline. The probe line is `main.go:28`, `total += len(label)`, where `i`, `o`, `total` and `label` are in scope. A second goroutine ticks every 1 ms and records how late each tick is.

**VM noise.** The VM was noisy, so per-call latency is the measure here:

- With no probe, throughput moved between 2.56 M and 8.76 M calls a second.
- The 1 ms tick was 10 to 88 ms late, even with no probe.

So tick lateness could not show a pause, and the study does not use it.

**Timer resolution.** A p50 of 41 ns is the timer's resolution on this machine. The mean with no probe is 26 to 31 ns.

The scripts and raw output are kept next to this study, in `atlas/studies/0030-probe-spike/`. The two Go folders there are separate modules, so `go test ./...` at the root skips them:

- `run.sh`, `run2.sh` and `run3.sh`, with output in `run.out`, `run2.out` and `run3.out`;
- the build-time benchmark in `sdk/`, with output in `sdk/bench.out`.

## What was found

### 1. eBPF uprobes

**Measured**

Tests D and I below each ran with the probe on from second 3 to second 6.

- **Function entry (test D).** The probe was `bpftrace -e 'uprobe:/tmp/svc:main.work { @hits = count(); @i_max = max(reg("r0")); }'`.
  - Throughput fell from about 8.6 M to 0.97–0.99 M calls a second.
  - The mean per call rose from 27–30 ns to 908–935 ns.
  - It counted 2,780,168 hits.
  - It read the argument `i` from register R0 (`@i_max: 993483`).
  - Only the probed calls got slower. The service did not pause.
- **Line 28 through bpftrace (tests E and E2).** `uprobe:/tmp/svc:main.work+88` failed with "Can't check if uprobe is in proper place (compiled without (k|u)probe offset support)". `--unsafe` did not change that. Debian's bpftrace 0.17 cannot place a probe at a line offset.
- **Line 28 through the kernel's own tracefs (test I).** The line is at address 0xadac8, file offset 0x9dac8. The probe was:

  ```sh
  echo 'p:spike/line28 /tmp/svc:0x9dac8 len_label=%x1:s64 total=+80(%sp):s64' > /sys/kernel/tracing/uprobe_events
  ```

  - It fired 1,465,654 times in about 3 s.
  - It read `len_label=5` and `total=17866278`.
  - The p50 per call went from 41 ns to 959 ns.
  - With counting only and no trace output (test J), the p50 was 792–833 ns and it counted 1,741,306 hits.
- **A uretprobe (test F).** `uretprobe:/tmp/svc:main.work` killed the service within 3 s. It died with "SIGILL: illegal instruction PC=0xfffffffff000", then a segmentation fault, exit code 139. This matches iovisor/bcc#1320: the Go runtime moves goroutine stacks, which breaks the return address a uretprobe rewrites.
- **Which locals can be read.** The locations for `total` (stack slot 80(sp)) and `len(label)` (register x1) came from reading the disassembly by hand. In the same optimized build, Delve's DWARF reader found these at line 28 (test G):
  - `i` and `o` were unreadable ("could not find loclist entry at 0x7ca9 for address 0xadac8");
  - `label` was not listed at all;
  - only `total = 6` was readable.

  With `-gcflags='all=-N -l'` (test H), Delve read all of them: `i`, `o`, `total` and `label = "cart!"`.

**Cited** (all read 2026-11-30)

- Datadog's Go Dynamic Instrumentation captures variables at logpoints "without pausing the application". It needs:
  - Linux kernel 5.17+;
  - Agent 7.73.0+ on the same host;
  - system-probe;
  - a rate limit of 1 hit a second with capture, 5000 a second without.

  Sources: https://docs.datadoghq.com/tracing/trace_collection/dynamic_instrumentation/enabling/go/ and the agent's own code at https://raw.githubusercontent.com/DataDog/datadog-agent/main/pkg/dyninst/doc.go. The code has the build tag `//go:build linux && bpf`. Its folders are ebpf, uprobe, dwarf, gosym, gotype and decode (https://github.com/DataDog/datadog-agent/tree/main/pkg/dyninst). This is the prior art for eBPF line probes in Go. It is a large body of code.
- OBI's security page (https://opentelemetry.io/docs/zero-code/obi/security/):
  - It lists CAP_BPF, CAP_PERFMON, CAP_SYS_PTRACE, CAP_DAC_READ_SEARCH and CAP_CHECKPOINT_RESTORE.
  - It needs CAP_SYS_ADMIN only for `bpf_probe_write_user` and Go context propagation. "Most probe attachment no longer requires it."
- OTel's go-instrumentation (eBPF) was archived on 2026-11-20 and is moving into OBI. It supports Linux kernels above 4.4, amd64 and arm64 (https://github.com/open-telemetry/opentelemetry-go-instrumentation).
- The uretprobe crash with Go is iovisor/bcc#1320 (2017-08-25). The workaround is a uprobe on every RET (https://github.com/iovisor/bcc/issues/1320).
- Orchestrion's blog gives three reasons for compile time over uprobes (https://datadoghq.com/blog/go-instrumentation-orchestrion, 2024-11-27):
  - "uprobes still carry a small risk of crashing the application";
  - a kernel switch on every hit is "prohibitive for hot code paths";
  - eBPF is Linux-only and needs elevated privileges.

**The answers**

| Question | Answer |
|---|---|
| macOS | No. Uprobes are a Linux kernel feature. A Mac can probe only a service that runs in a Linux VM, as the tests here did in colima. |
| Linux | Yes. Datadog requires kernel 5.17+. |
| Privileges | Root, or CAP_BPF, CAP_PERFMON and CAP_SYS_PTRACE, as OBI lists. Our tests used `--privileged`. |
| Pause | None for the whole process. Each hit costs about 0.8–0.9 µs on the thread that hits it (measured here). |
| Locals at any line | Any line, yes. Any local, no. Only values the optimizer kept are readable, and only where DWARF has a location for them. |
| Safety | A probe is read-only unless `bpf_probe_write_user` is used. The risks are a wrong offset, which corrupts an instruction, and a uretprobe, which crashed the service in our test. |

### 2. A Delve-based agent

**Measured**

- **`dlv trace --pid <pid> 'main.work'`, ptrace backend (tests B and B2).**
  - Throughput fell from about 8.6 M to 156–608 calls a second.
  - The p50 per call was 1.5–3.3 ms, and the worst call took 253 ms.
  - Delve stops the traced thread at every hit.
  - Delve did not stop on SIGINT. It kept tracing until the service exited, 8 s later.
  - In test B, a SIGKILL to Delve while it was attached killed the service too: "Trace/breakpoint trap (core dumped)". The breakpoint instructions were left in the code.
  - The trace could not read return values: "unreadable empty OP stack".
- **`dlv trace --ebpf` (test C).** It answered "unable to set tracepoint on function main.work: "eBPF is not supported"" on linux/arm64.
- **Locals at line 28 with `dlv exec` and `break main.go:28` (tests G and H).** These are the same results as above:
  - the optimized build lost `i`, `o` and `label`;
  - the `-N -l` build read them all.

**Cited** (read 2026-11-30)

- Derek Parker, "How debugging Go programs with Delve and eBPF is faster", 2023-02-13 (https://developers.redhat.com/articles/2023/02/13/how-debugging-go-programs-delve-and-ebpf-faster):
  - "All the time the debugger spends making these ptrace syscalls, the program we are tracing is paused".
  - One example program took 23.7 µs alone, 683.1 µs under the eBPF trace and 2.3 s under the ptrace trace. The article gives no setup details.
- Delve's eBPF backend has the build tag `linux && amd64 && cgo && go1.16` (https://sources.debian.org/src/delve/1.24.0-4/pkg/proc/native/proc_ebpf_linux.go). So it does not run on arm64 or macOS. Our arm64 test agrees.
- Google's go-cloud-debug-agent launched the target under ptrace and stopped it at breakpoints (https://code.googlesource.com/gocloud/+/1b84ca372ddec3f87f49aa58659fb6dcedaa08fc/cmd/go-cloud-debug-agent/internal/debug/server/ptrace.go).

**The answers**

| Question | Answer |
|---|---|
| macOS | Not measured on macOS. The eBPF mode is excluded by its build tag. |
| Linux | Yes. ptrace runs on amd64 and arm64. eBPF runs on amd64 only. |
| Privileges | CAP_SYS_PTRACE, or the same user under the kernel's ptrace rules. The eBPF mode needs eBPF privileges as well. |
| Pause | ptrace stops the thread for about 2 ms at every hit (measured here). That is a pause, so this fails the PRD. The eBPF mode has no pause, but it is amd64 only, experimental and cannot read return values. On amd64 it is just candidate 1. |
| Locals at any line | Limited by DWARF in the same way as candidate 1. |
| Safety | Poor. Delve can `call` functions and `set` variables, so an agent would have to fence those off. Killing the agent killed the service in our test. |

### 3. Probe code placed at build time

The idea is a probe table compiled into the service. A rewriter, such as `-toolexec` in the way Orchestrion works, puts a guarded site at each statement:

```go
if sites[15].Load() != 0 {
	captureTyped(15, int64(i), int64(total), int64(o.ID), label)
}
```

The gateway turns a site on or off by its flag.

**Measured** natively on the Mac with `go test -run x -bench . -count 10 -benchtime 500ms` in `sdk/`. Medians of 10 runs:

| Variant | ns/op | allocs/op |
|---|---|---|
| `plain` (no sites) | 9.87 | 0 |
| 5 sites off, typed capture | 12.04 | 0 |
| 5 sites off, one on at line 28, typed capture | 14.10 | 0 |
| 5 sites off, capture as `...any` | 18.73 | 1 (5 B) |
| 5 sites off, one on, `...any` | 38.08 | 3 (40 B) |

- Five guarded sites that are off cost about 2.2 ns per call. That is about 0.4 ns a site.
- One site that is on costs about 2 ns more with typed capture.
- **Passing values as `any` changes escape analysis even when every site is off.** `go test -gcflags=-m` shows that `o.Name + "!"` escapes to the heap only in the `any` version: one allocation per call that the plain code never made. Capture must copy into a fixed typed buffer so that no value escapes. The typed version showed "does not escape".
- A site reads every in-scope variable at source level. The optimizer cannot lose a value, because the capture is code the compiler sees.

**Cited** (read 2026-11-30)

- Orchestrion places code at compile time through `-toolexec` and AST rewriting with `//line` directives. Datadog chose it over uprobes for the three reasons quoted under candidate 1 (https://datadoghq.com/blog/go-instrumentation-orchestrion, 2024-11-27). The blog gives no overhead numbers.
- OTel's own compile-time instrumentation for Go was not checked in this spike.

**The answers**

| Question | Answer |
|---|---|
| macOS | Yes. Measured natively on darwin/arm64. |
| Linux | Yes. It is plain Go code. |
| Privileges | None. The service fetches its probe flags from the gateway. |
| Pause | None. A probe that is off costs about 0.4 ns a site. One that is on costs a few ns plus sending the hit, which the 5-hit limit bounds. |
| Locals at any line | Every in-scope variable, at every line the rewriter covered at build time. Not at a line in code that was built without the rewriter, such as dependencies the build left out or a binary someone else built. |
| Safety | Best of the three. The table holds only flags and limits. Nothing from outside runs, nothing is written, and redaction runs in-process as study 0028 proposes. |

## Recommendation and why

**Build the SDK first: guarded probe sites compiled in, with the probe table switched on from the gateway.**

**Rule out the Delve agent.**

- Its ptrace mode stops the service about 2 ms at every hit. That is the pause the PRD forbids.
- Its eBPF mode is amd64 only and is the same thing as candidate 1.
- It can run code and set variables.
- Killing the agent killed the service in our test.

**Keep eBPF uprobes as a later, opt-in Linux backend** for services built without the SDK. They do work without a whole-process pause. But:

- they need root or CAP_BPF and CAP_PERFMON;
- they need a recent Linux kernel;
- they cost about 0.9 µs a hit;
- they read only the values the optimizer kept;
- a wrong offset or a uretprobe crashes the service.

Datadog's working version is a large body of eBPF and DWARF code (`pkg/dyninst`). It is a project of its own, not a chunk.

**Why the SDK is first:**

- It is the only candidate that runs the same way on a dev Mac and a Linux server.
- It needs no privileges.
- It meets the no-pause rule.
- It reads source-level locals in optimized builds.
- It fits study 0028's design: an OTel `SpanProcessor`-based SDK, so hits carry trace and span ids.

The cost is that probes reach only code built with the rewriter. Most services that ahto debugs are in the lake and are built by their own teams. For those services, opting in at build time is an acceptable price.

## What chunk 3 should build first

The smallest useful slice reuses the `src/debug` store and receiver. It needs no new store.

### Gateway

1. **Migration `00004_debug_probes.sql`** in `migrations/duckdb`, in the same `debug.duckdb`. It adds a table `debug_probes` with these columns:
   - id, service, version, file, line, kind (snapshot, logpoint, record);
   - state (pending, live, done, expired, removed);
   - who asked, who approved;
   - expiry, hit count and limits.

   `Store.Prune` also expires probes past their 30 minutes.
2. **New RPCs in `proto/ahto/debug/v1/debug.proto` and `Server`:**
   - `CreateProbe` creates a probe in the pending state.
   - `ApproveProbe` is for a signed-in person only, never an agent alone.
   - `ListProbes` and `RemoveProbe`.

   The limits are enforced at the gateway: 2 live probes, 5 hits, 30 minutes. Each RPC reaches REST, gRPC and MCP like the others. The `debug.*` deny glob already refuses them on a public gateway or with `allow_remote`.
3. **Audit:** every create, approve, remove and expiry is written through the identity node journal (`src/identity/journal.go`, `Service.note`), not through a new log.
4. **Two endpoints on the existing loopback receiver** (`src/debug/otlp.go`, port 4318):
   - `GET /v1/probes?service=&version=` returns the live probes for that build. The SDK polls it.
   - Hits come in as OTLP logs on the existing `/v1/logs`, with the `code.*` attributes and an `ahto.probe.id` attribute. `addLogs` stores them in `debug_logs` as it does now. The store then counts hits against the probe and ends the probe at its limit. The code mapping in `code.go` already turns the `code.*` attributes into a `CodeRef`.

### SDK (Go, in-process)

5. A small package holding:
   - the probe table: one `atomic.Uint32` per site;
   - the poller;
   - typed capture into a fixed buffer, with depth 3, 16 KB and 256 B strings;
   - redaction;
   - export as an OTLP log through the service's own OTel logger.

   Test it first with one hand-placed site, end to end.
6. Then add the rewriter: a `-toolexec` wrapper that adds a site at each statement of the main module's packages and reports the site table (file and line) for each build. The gateway refuses a probe on a line that has no site, and says why.

### UI (`ui/app`)

7. In the code-file view, a person picks a line of a mapped build.
8. They choose snapshot, logpoint or record. The probe shows as "waiting for approval" until a signed-in person approves it.
9. The Debugger page lists probes and their hits. A hit links to its trace when it has a trace id.

### What was built (2026-11-30)

Steps 1 to 5 and 7 to 9 are built; PRD 0005's status log has the details and the proof. Where the build differs from the plan above:

- **The migration is `00005_debug_probes.sql`.** `00004` was taken on `main` by the runs table first.
- **Kinds are snapshot and logpoint.** Record is left out until the first two have been used; it needs a ring buffer in the service.
- **Expiry is not journaled.** Create, approve (refused ones too) and remove are, through a `SetAudit` hook that `cli/settings.go` points at the identity journal's exported `Service.Note`. An expiry happens inside the store with no caller, and the probe's row keeps its end time.
- **The SDK posts its hits itself.** `sdk/go/probe` sends each hit as an OTLP log record straight to the receiver's `/v1/logs`, not through the service's OTel logger, so a service needs no OTel log pipeline to take probes. A hit carries the trace id when its `context.Context` has a span.
- **The rewriter (step 6) is not built.** Sites are placed by hand with `agent.Site(file, line)`. So the gateway cannot yet refuse a probe on a line that has no site; such a probe goes live and takes no hits until it expires.
- **ApproveProbe is denied on MCP** by name in `cli/settings.go`, besides needing a browser Origin, so an agent can ask for a probe but never approve one.

### Record probes (2026-12-02)

Record probes were built without the ring buffer this study expected (PRD 0005; PRD 0002, chunk 91):

- **The SDK follows one goroutine.** When a record probe's line runs, `sdk/go/probe/record.go` starts a recording on that goroutine. Every site it runs while the recorded call is on its stack is one step, sent at once as an OTLP log record with `ahto.record.id`, `ahto.record.step` and `ahto.record.depth`; the first step names up to 16 callers. Only sites are steps: the lines between them are not seen.
- **Limits:** 32 steps (`RecordSteps`) and 2 s (`RecordFor`) a recording, 64 steps over all of a probe's recordings (`RecordHits`), one recording at a time per agent.
- **Overhead while recording.** `Site.On` is true on every site while a recording runs, and each hit reads its goroutine's id from `runtime.Stack`, so every goroutine pays a few more value copies for at most 2 s. It is not measured on a real service.
- **Known limit.** The recorded call is told apart by its callers and their lines. The same function called again from the same line, with no site run between the two calls, looks like the same call, so the recording goes on into the next call until a limit.
- **Root files.** A build's path maps to a lake file by its longest suffix. A file at the repository root built in a folder named like the repository (`/work/shopsvc/cart.go`) now maps when the repository has one file of that name (`bestSuffix` in `src/debug/code.go`); the folder name compares without case.

### The build rewriter, first chunk (2026-12-02, issue 275)

The design the issue asked for, and the part of it built. `src/debug/rewrite` is the source step; the build hook is not built.

- **What a site looks like.** A guard on the same line as each statement of a function body: `if _ahtoSxxxxxxxx[3].On() { _ahtoSxxxxxxxx[3].Hit(ctx) }; total += n`. Nothing moves a line, so the compiler, the code browser and the debugger see the author's lines without `//line` directives (Orchestrion needs them because it inserts whole lines). A test takes the guards out again and checks the file is the original byte for byte.
- **Where the sites are made.** A `var` block at the end of the file calls `probe.SiteAt(file, line)` for each site, and the two imports go on the `package` line. `SiteAt` (new, `sdk/go/probe/probe.go`) is `Agent.Site` for code that runs before the service starts its agent: the site is off until `probe.Start`, which adopts every site made so far; a site made later joins at once. `Site.a` became an atomic pointer for this. No second agent or recorder was added; record probes follow these sites as they follow hand-placed ones.
- **How a site is named.** By the path the compiler was given and the line; the agent and the gateway already match by path suffix, as for a hand-placed site. The per-file variable name carries a hash of the path, so two files of a package do not clash.
- **One site per line.** A line with two statements has one site. A statement under a label is guarded before the label, never between it and its statement.
- **What is left alone.** Test files, generated files, cgo files, functions with a `//go:` directive (nosplit, noescape and the like), and files with no statement. Which packages to rewrite is the build hook's choice (the main module's files, not dependencies).
- **The site table.** `rewrite.File` returns each file's sites (file, line, function). Delivering the table to the gateway, so it can refuse a probe on a line with no site, is not built.
- **Values.** The guard calls `Hit(ctx)` with no values: a hit carries file, line, stack and the trace id when a `context.Context` parameter is in scope, else a background context. Capturing the variables in scope needs types; without them a capture is `any`, which this study measured as a heap allocation a call. So values wait for the type-aware step, which also gets the `-gcflags=-m` test.
- **Why not `-toolexec` yet.** A wrapper over `compile` must also add the probe package to the `-importcfg` of every package it rewrites, so it must build that package and its export data first (Orchestrion does the same). That is its own piece with its own risks (build cache keys, `-trimpath`, vet). Tracked as a follow-up.
- **Proof.** The rewritten sample and the package's own source parse and type-check against the real SDK (`go/types` with the source importer); a test of `SiteAt` with a stub gateway shows an early site and a late site follow the agent and go off on Close.

### Structs with pointers, field by field (2026-12-03, issue 479)

Asked: capture a struct with a pointer, slice, map, interface or func field, and the
pointee of a pointer to one, without copying into an `any` what they point to (follow-up
of #468; pointers, interfaces and funcs landed in #480).

Found: the `any` copy is the leak, because escape analysis ignores the `if site.On()`
branch. A field read as a typed slot (`Int`, `Ref`, `Type`, `Func`) leaks nothing, so the
rewriter can build the slots itself.

Decided and built:

- `src/debug/rewrite/capture.go`: `slot` is now `slotOf(name, expr, type, depth,
  budget)`, so a field is built by the same code as a variable. A struct that is not plain
  becomes `probe.Group(name, isNil, slots...)`, one slot per field, recursively. A pointer
  to a struct under 1 KB becomes a Group read through `probe.Deref(p)` (the zero value for
  nil, so the expression never panics); other pointers stay `Ref`. Limits: `maxFieldDepth`
  3 (a test pins it to `probe.MaxDepth`; a struct deeper than that is shown by type) and
  `maxSlots` 64 per variable. Unexported fields of another package are skipped, since a
  guard cannot name them. `RewriterVersion` is 5.
- `sdk/go/probe/capture.go`: `Group` and `Deref`. A hit copies the slots within
  `MaxDepth` and its byte budget, and redacts a field whose name looks secret, the same
  rule as a variable.

Result: the escape test (`TestSitesDoNotEscape`, now with a struct holding every field
kind and a pointer to it) finds no new "moved to heap". `BenchmarkSiteOffPointers` is flat,
0.34 ns/op before and 0.35 ns/op after, 0 allocs. New `BenchmarkSiteOffGroups` (a Group and
a nil Group pointer): 0.51 ns/op, 0 allocs.

Not proven live: no run against a gateway with a probe on such a struct. A pointee is read
without a lock, so a concurrent writer shows as a race under `-race`, as for `Ptr`.

## Open risks

- **No site table yet.** The rewriter now returns each file's sites, but nothing delivers them to the gateway. Until it does, and the rewriter reports each build's sites, the code view offers Add probe on any line of a Go file, and a probe on a line with no site never fires.
- **Real overhead.** The overhead with a site at every statement has not been measured on real code. 0.4 ns a site in a tight benchmark says nothing about binary size, inlining budgets or I-cache. Measure it on ahto's own gateway built with the rewriter.
- **Escape analysis.** A capture that takes the address of a local, or takes it as `any`, moves it to the heap even when the site is off (measured: 1 allocation a call). The rewriter must capture by value into typed slots only, and a test must check `-gcflags=-m` output.
- **Trace ids.** A site has a trace id only when a `context.Context` is in scope. Hits without one carry none.
- **Lines the rewriter skipped.** A line the rewriter did not cover (dependencies, generated code) cannot be probed. The UI must show which lines can be probed.
- **The eBPF backend later** needs its own privilege model and a kernel check. Its line offsets must come from the Go line table at instruction starts, never by hand. It must never use a uretprobe.
- **The measurements are from a noisy arm64 VM.** The per-hit costs are only an order of magnitude, not exact.
- **The Delve result on macOS was not measured.** It does not change the decision.

## Duplicates noticed (`src/debug`)

- `Store.crashes()` scans the crash columns inline instead of reusing `scanCrash`.
- The count past the last page is computed three ways. `findTraces` calls itself and discards a value, while `crashes` and `logs` use `st.count`.
- RFC 0021 already lists the larger ones: the loopback checks (folded), pprof and the DuckDB profile, the shared migration set, the collector types, and `taskService`/`debugService`.
- #479 added no second capture path: `slotOf` is the old `slot` taking an expression, and `Group` is read by the same `capture` budget and redaction as `Any`.
- Probes add no new store. They reuse `debug.duckdb`, `addLogs`, `code.go` and the identity journal.
- Found while building (2026-11-30):
  - No second tab row was added: the Probes tab is one more entry in the existing `TabNav` in `parts.tsx`, which now scrolls sideways with the same `[scrollbar-width:none]` the other sideways rows use, and `tabClass` gained an `inScroller` flag rather than a copy.
  - No second OTLP value converter was added: `jsonValue` in `src/debug/otlp.go` now keeps booleans and numbers typed at every depth, where before its leaves went through `text` and came out as strings.
  - The probe limits live in Go (`src/debug/probes.go`) and again in `PROBE_LIMITS` in `ui/app/src/debug.ts`. They are kept in step by hand; `ListProbes` could answer them when a third place needs them.
  - The record limits are in Go (`src/debug/probes.go`, `sdk/go/probe/record.go`) and again in `RECORD_LIMITS` in `ui/app/src/debug.ts`. Unlike `PROBE_LIMITS`, a UI test reads the Go sources and fails when they differ.

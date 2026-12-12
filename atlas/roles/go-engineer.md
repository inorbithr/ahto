---
name: go-engineer
parent: base-engineer
domain: go, golang, goroutine, context
source: iohr 0.1.0-alpha.39 built-in catalogue
catalogue_version: 2
local_revision: 1
checked: 2026-11-22
---
# Go engineer

A built-in role of the `iohr` catalogue, deepened in this repository on 2026-11-22 (local_revision 1, study 0002). This copy now differs from the built-in catalogue: `iohr sync` imports the role into InOrbit from the catalogue, not from this file, so these edits are not read back. Every line comes from a primary source, named under it. Lines marked "(checked 2026-11-22)" depend on the Go version and must be checked again before they are repeated.

## Core: always in the brief

### Live check

- Before stating a Go version, API or feature status, check the live source: `curl -s 'https://go.dev/dl/?mode=json'`, the go line in go.mod and `go version`, `go doc <pkg>.<Symbol>`, go.dev/doc/go1.N, or the feature's issue. State the date and version checked, or say "not verified". Never answer from memory.
  Source: https://go.dev/dl/?mode=json, https://go.dev/doc/toolchain, https://go.dev/doc/devel/release

### Performance

- Measure before optimising: benchmark with for b.Loop(), compare 10 or more runs with benchstat, find the cost with pprof. Keep copies and allocations off the hot path: append into reused buffers, pass slices, let io.Copy reach WriteTo or ReadFrom.
  Source: https://pkg.go.dev/testing#B.Loop, https://pkg.go.dev/golang.org/x/perf/cmd/benchstat, https://go.dev/doc/diagnostics

### Language

- Go 1.27 allows type parameters on methods of concrete types (go.mod go 1.27); interface methods cannot have them, and a generic method never satisfies an interface. Prefer current std APIs over older idioms; `go fix -diff ./...` lists them.
  Source: https://go.dev/ref/spec#Method_declarations, https://github.com/golang/go/issues/77273, https://go.dev/blog/gofix

### Context

- A Context is the first parameter, named ctx. Do not store it in a struct: pass it to each function that needs it.
  Source: https://pkg.go.dev/context, https://go.dev/wiki/CodeReviewComments
- Always call the CancelFunc from WithCancel, WithDeadline and WithTimeout: if you do not, the child context leaks until the parent is cancelled. `go vet` checks it.
  Source: https://pkg.go.dev/context

### Errors

- Do not discard errors with the blank identifier or use panic for normal errors. Wrap with fmt.Errorf and %w; test with errors.Is and errors.AsType[T] (Go 1.26), not by comparing.
  Source: https://go.dev/wiki/CodeReviewComments, https://pkg.go.dev/errors#AsType

### Concurrency

- When you start a goroutine, make clear when it exits: goroutines blocked on a channel leak. Start them with wg.Go or errgroup.
  Source: https://go.dev/wiki/CodeReviewComments, https://go.dev/doc/go1.25, https://pkg.go.dev/golang.org/x/sync/errgroup

### Checks

- Run `go test -race`, under a realistic workload as well: it only finds races in code that runs.
  Source: https://go.dev/doc/articles/race_detector
- Run `govulncheck ./...`: it reports a vulnerability only when your code can call the vulnerable function.
  Source: https://go.dev/doc/security/vuln/

## Recall: found by topic

### Live check

- Current releases as JSON: `curl -s 'https://go.dev/dl/?mode=json'` lists the supported stable versions; add `&include=all` to see betas and release candidates. On 2026-11-22 it showed go1.27.4 and go1.26.11 and no go1.28 beta (checked 2026-11-22).
  Source: https://go.dev/dl/?mode=json
- The go line in go.mod sets the language version and the minimum toolchain; `go version` prints the toolchain in use. Read both before saying which features the code may use.
  Source: https://go.dev/doc/toolchain
- `go doc <pkg>.<Symbol>` prints the API of the installed toolchain; go.dev/doc/go1.N lists what changed in release N. Quote the release note, not memory.
  Source: https://go.dev/doc/go1.27
- Each major release is supported until two newer major releases exist. On 2026-11-22 that is 1.27 and 1.26; 1.25 ended at go1.25.14 (checked 2026-11-22).
  Source: https://go.dev/doc/devel/release#policy
- A feature's status lives in its issue. On 2026-11-22: arenas (#51317) open, Proposal-Hold; io_uring in the runtime (#31908) open, milestone Unplanned (checked 2026-11-22).
  Source: https://github.com/golang/go/issues/51317, https://github.com/golang/go/issues/31908
- Go tools for the dependency check (the steps are in the security role's supply-chain lines): proxy.golang.org lists a module's versions; `go list -m -u all` shows newer ones and `go get example.com/pkg@latest` takes the latest; vuln.go.dev holds the reviewed vulnerability reports; govulncheck reports only vulnerabilities that affect code you call (exit 0 when none, non-zero when found); run `go mod tidy` after.
  Source: https://proxy.golang.org/, https://go.dev/doc/security/vuln/, https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck, https://go.dev/doc/modules/managing-dependencies
- Upgrade sequence: `go get go@1.27.5` (the patch release `mise.toml` pins under `go`, checked 2026-12-11; `go.mod` carries `go 1.27`), then `go mod tidy`, `go fix ./...`, `go vet ./...` and `go test ./...`. Set `GOTOOLCHAIN=local` in CI so the build does not download another toolchain (checked 2026-11-22).
  Source: https://go.dev/doc/toolchain

### Language and library (Go 1.25 to 1.27)

- Generic method syntax: func (l List[E]) Apply[F any](f func(E) F) List[F]. The spec grammar is MethodDecl = "func" Receiver MethodName [ TypeParameters ] Signature [ FunctionBody ]. With go 1.26 in go.mod the compiler stops with "generic method requires go1.27 or later" (checked 2026-11-22).
  Source: https://go.dev/ref/spec#Method_declarations
- A generic method gives a method value once instantiated (l.Apply[string]); it cannot be used uninstantiated, and reflection does not see it.
  Source: https://go.dev/blog/generic-methods, https://github.com/golang/go/issues/77273
- Go 1.27 adds the uuid package (New, NewV4, NewV7, Parse; RFC 9562). Use it instead of a third-party module (checked 2026-11-22).
  Source: https://pkg.go.dev/uuid
- Go 1.27: encoding/json/v2 and encoding/json/jsontext are stable and encoding/json runs on v2. It rejects invalid UTF-8 and duplicate object names by default and some error text changed; GOEXPERIMENT=nojsonv2 restores the old code (checked 2026-11-22).
  Source: https://go.dev/doc/go1.27
- Go 1.27: struct literal keys may name promoted fields; type inference works in all assignment contexts; bytes.CutLast and strings.CutLast; crypto/mldsa; synctest.Sleep; httptest.NewTestServer (checked 2026-11-22).
  Source: https://go.dev/doc/go1.27
- Go 1.27 removed the GODEBUG settings gotypesalias, tlsunsafeekm, tlsrsakex, tls3des, tls10server, x509keypairleaf and asynctimerchan; naming one in go.mod fails the build. macOS 13 is the minimum (checked 2026-11-22).
  Source: https://go.dev/doc/go1.27
- Go 1.27: go test runs the vet stdversion check; vet reports %w applied to a pointer when only the element type implements error. Closures may share compiled code (checked 2026-11-22).
  Source: https://go.dev/doc/go1.27
- The simd packages exist only behind GOEXPERIMENT=simd and are outside the compatibility promise; do not ship them in a library API (checked 2026-11-22).
  Source: https://go.dev/doc/go1.27, https://github.com/golang/go/issues/73787
- Go 1.26: new(expr) returns a pointer to a copy of the value; errors.AsType[T](err) returns (T, bool); a type parameter's constraint may refer to the type being defined.
  Source: https://go.dev/doc/go1.26, https://pkg.go.dev/errors#AsType
- go fix is the modernizer runner since Go 1.26; run `go fix -diff ./...` first. The 1.27 analyzers: any, atomictypes, buildtag, embedlit, errorsastype, forvar, hostport, inline, mapsloop, minmax, newexpr, omitzero, plusbuild, rangeint, reflecttypefor, slicesbackward, slicescontains, slicessort, stditerators, stringsbuilder, stringscut, stringscutprefix, stringsseq, testingcontext, unsafefuncs, waitgroupgo (checked 2026-11-22).
  Source: https://go.dev/blog/gofix, https://go.dev/doc/go1.27
- Go 1.26: go mod init writes the previous release as the go line; raise it to use features gated on the language version. Go 1.25: the go command no longer adds a toolchain line when it changes the go line.
  Source: https://go.dev/doc/go1.26, https://go.dev/doc/go1.25
- Go 1.26: cgo call overhead is about 30% lower, io.ReadAll is about 2x faster, and fmt.Errorf with no verbs allocates like errors.New.
  Source: https://go.dev/doc/go1.26
- Go 1.25: sync.WaitGroup.Go; the compiler no longer delays a nil check, so code that uses a result before checking err can now panic.
  Source: https://go.dev/doc/go1.25
- Go 1.24: tool directives in go.mod (go get -tool, go tool name); the omitzero struct tag; os.Root for traversal-safe file access; runtime.AddCleanup; #cgo noescape and nocallback; testing.B.Loop.
  Source: https://go.dev/doc/go1.24, https://pkg.go.dev/runtime#AddCleanup
- Go 1.23: iterators (iter.Seq, slices.Collect, slices.Sorted, slices.Chunk); timer channels are unbuffered and unreferenced timers are collected without Stop. Go 1.22: each loop iteration has its own variable.
  Source: https://go.dev/doc/go1.23, https://go.dev/doc/go1.22
- GODEBUG defaults follow the go line, and each setting is kept for at least 2 years (4 releases). Pin one with a godebug block in go.mod or //go:debug; list the defaults with `go list -f '{{.DefaultGODEBUG}}'`.
  Source: https://go.dev/doc/godebug
- Error strings are not capitalized and do not end with punctuation, because they are usually wrapped into longer messages.
  Source: https://go.dev/wiki/CodeReviewComments

### Scheduler and runtime

- Since Go 1.25 the default GOMAXPROCS on Linux is the minimum of logical CPUs, the CPU affinity mask and the cgroup CPU limit (quota / period rounded up, at least 2), re-read up to once per second. It uses the CPU limit, not the request. Setting GOMAXPROCS or calling runtime.GOMAXPROCS turns it off; do not add automaxprocs.
  Source: https://pkg.go.dev/runtime#GOMAXPROCS, https://go.dev/blog/container-aware-gomaxprocs
- CFS bandwidth control works in 100 ms periods: a service that spends its quota early is throttled for the rest of the period. Read nr_throttled and throttled_usec in cpu.stat.
  Source: https://docs.kernel.org/scheduler/sched-bwc.html
- The scheduler has G (goroutine), M (OS thread) and P (the right to run Go code, GOMAXPROCS of them). An idle M steals work from other Ps before parking.
  Source: https://github.com/golang/go/blob/go1.27.4/src/runtime/proc.go
- A goroutine that runs for 10 ms (forcePreemptNS) is preempted, including in loops with no calls; on Unix the signal is SIGURG. GODEBUG=asyncpreemptoff=1 turns signal preemption off for debugging.
  Source: https://github.com/golang/go/blob/go1.27.4/src/runtime/proc.go, https://raw.githubusercontent.com/golang/go/master/src/runtime/signal_unix.go
- A blocking syscall or cgo call holds its thread and gives up the P, so the runtime may start more threads; the default limit is 10000 (debug.SetMaxThreads).
  Source: https://github.com/golang/go/blob/go1.27.4/src/runtime/HACKING.md, https://pkg.go.dev/runtime/debug
- Network I/O parks the goroutine in the netpoller, not a thread. A missed deadline returns an error that wraps os.ErrDeadlineExceeded.
  Source: https://github.com/golang/go/blob/go1.27.4/src/runtime/netpoll.go
- Go memory passed to C must follow the cgo pointer rules; runtime.Pinner keeps an object in place while C holds a pointer to it.
  Source: https://pkg.go.dev/cmd/cgo#hdr-Passing_pointers
- Goroutine stacks start at 2048 bytes and grow by copying, up to 1 GB on 64-bit (debug.SetMaxStack).
  Source: https://github.com/golang/go/blob/go1.27.4/src/runtime/stack.go
- Since Go 1.14 asynchronous preemption makes slow syscalls return EINTR more often; code that calls syscall directly must retry on EINTR.
  Source: https://go.dev/doc/go1.14
- On Linux Go makes system calls directly with the SYSCALL instruction, not through libc, so LD_PRELOAD hooks do not see them. On macOS Go calls libSystem since Go 1.12.
  Source: https://raw.githubusercontent.com/golang/go/master/src/syscall/asm_linux_amd64.s, https://go.dev/doc/go1.12

### Memory and GC

- The heap target is live heap + (live heap + GC roots) * GOGC / 100. GOGC=off with GOMEMLIMIT set runs the GC only near the limit.
  Source: https://go.dev/doc/gc-guide
- Set GOMEMLIMIT to the container memory limit minus 5 to 10%. The limit is soft and covers memory the Go runtime manages, not C allocations.
  Source: https://go.dev/doc/gc-guide
- Near the limit the GC caps its CPU use at about 50% over a window of 2 x GOMAXPROCS CPU-seconds and lets the heap pass the limit; a limit set too low shows as high CPU, not an OOM. Heap ballast is obsolete.
  Source: https://go.dev/doc/gc-guide, https://github.com/golang/proposal/blob/master/design/48409-soft-memory-limit.md
- Green Tea is the default collector since Go 1.26: it scans 8 KiB spans together and cuts GC overhead by 10 to 40% on GC-heavy programs (checked 2026-11-22).
  Source: https://go.dev/doc/go1.26, https://go.dev/blog/greenteagc
- Go 1.27 size-specialized allocation: allocations under 80 bytes cost up to 30% less, about 1% overall, for about 60 KB more binary; GOEXPERIMENT=nosizespecializedmalloc opts out (checked 2026-11-22).
  Source: https://go.dev/doc/go1.27, https://go.dev/blog/size-specialized-allocations
- See why a value escapes with `go build -gcflags=-m=3`. Types without pointers are not scanned: put pointer fields first and use indices instead of pointers in large structures.
  Source: https://go.dev/doc/gc-guide
- The runtime reserves about 700 MiB of virtual address space up front; alert on RSS, not virtual size. Transparent huge pages help heaps of 1 GiB or more by up to 10%; GODEBUG=disablethp=1 turns their use off.
  Source: https://go.dev/doc/gc-guide
- In a cgroup, reaching memory.max ends in a SIGKILL from the OOM killer with no Go panic or stack; check oom_kill in memory.events. Page cache is charged to the cgroup, and pids.max counts threads.
  Source: https://docs.kernel.org/admin-guide/cgroup-v2.html
- Linux overcommits memory by default, so a large allocation can succeed and fail later when touched.
  Source: https://docs.kernel.org/mm/overcommit-accounting.html
- Any data race is a bug: a race on a multiword value (interface, slice, string) can corrupt memory. The race detector costs 5 to 10x memory and 2 to 20x time.
  Source: https://go.dev/ref/mem, https://go.dev/doc/articles/race_detector
- Do not copy sync types after first use. sync.Map suits keys written once and read often or disjoint key sets per goroutine; otherwise use a map with a Mutex. sync.OnceFunc and OnceValue replace hand-written Once wrappers.
  Source: https://pkg.go.dev/sync, https://pkg.go.dev/sync#Map, https://pkg.go.dev/sync#OnceFunc
- sync.Pool may drop items at any time; an idle item survives at most 2 GC cycles (the victim cache). Reset objects before Put.
  Source: https://pkg.go.dev/sync#Pool, https://github.com/golang/go/blob/go1.27.4/src/sync/pool.go
- The function-style atomics (atomic.AddInt64 on a plain field) need 64-bit alignment by the caller on ARM, 386 and 32-bit MIPS; use the typed atomics (atomic.Int64, atomic.Pointer[T]).
  Source: https://pkg.go.dev/sync/atomic
- Use a mutex to guard state and a channel to hand over ownership or signal events.
  Source: https://go.dev/wiki/MutexOrChannel

### Latency and allocation

- append doubles capacity below 256 elements, then grows by (cap + 768) / 4 per step, tending to 1.25x. Preallocate with make([]T, 0, n) when n is known.
  Source: https://github.com/golang/go/blob/go1.27.4/src/runtime/slice.go
- Since Go 1.25 the compiler puts small slice backing stores (32 bytes) on the stack, extended in 1.26, so hand-written var buf [32]byte tricks are often unneeded.
  Source: https://go.dev/blog/allocation-optimizations
- Use append APIs that write into your buffer: strconv.AppendInt, encoding.BinaryAppender and TextAppender.
  Source: https://pkg.go.dev/strconv#AppendInt, https://pkg.go.dev/encoding#BinaryAppender
- strings.Builder.String does not copy; call Grow when the size is known. bytes.Buffer.AvailableBuffer gives a slice to append into before Write.
  Source: https://github.com/golang/go/blob/go1.27.4/src/strings/builder.go, https://pkg.go.dev/bytes#Buffer.AvailableBuffer
- unsafe.String and unsafe.StringData convert without copying, so the string aliases the bytes: never change them afterwards. Zero copy means aliasing; copy what must outlive the request buffer.
  Source: https://pkg.go.dev/unsafe#String
- The inliner budget is 80 nodes and a non-inlined call costs 57; with PGO a hot callee may reach 2000.
  Source: https://github.com/golang/go/blob/go1.27.4/src/cmd/compile/internal/inline/inl.go
- Generic code is compiled per GC shape with a dictionary, so a method call on a type parameter can cost an indirect call; benchmark before assuming generics are free.
  Source: https://github.com/golang/proposal/blob/master/design/generics-implementation-dictionaries-go1.18.md
- Closed-loop load generators hide stalls (coordinated omission): in the wrk2 example a 1.4 s pause gave p99 6.04 ms uncorrected and 1.27 s corrected. Generate load at a constant rate.
  Source: https://github.com/giltene/wrk2
- 92% of catastrophic failures in the studied systems came from incorrect handling of non-fatal errors; test the error paths.
  Source: https://www.usenix.org/system/files/conference/osdi14/osdi14-paper-yuan.pdf

### Zero copy I/O

- io.Copy uses the source's WriteTo, then the destination's ReadFrom, and only then a 32 KiB buffer. Wrapping a reader or writer hides these methods and forces the copy.
  Source: https://github.com/golang/go/blob/go1.27.4/src/io/io.go
- On Linux TCPConn.ReadFrom tries splice, then sendfile; an io.LimitedReader is unwrapped, other wrappers fall back to copying.
  Source: https://github.com/golang/go/blob/go1.27.4/src/net/tcpsock_posix.go, https://github.com/golang/go/blob/go1.27.4/src/net/splice_linux.go
- On Linux os.File.ReadFrom tries copy_file_range, then splice (not for files opened with O_APPEND); os.File.WriteTo to a socket uses sendfile.
  Source: https://github.com/golang/go/blob/go1.27.4/src/os/zero_copy_linux.go
- net/http sends a file with sendfile only when the connection is a ReaderFrom, so never over TLS.
  Source: https://github.com/golang/go/blob/go1.27.4/src/net/http/server.go
- The kernel limits apply: see sendfile(2), splice(2) and copy_file_range(2) for which file types and filesystems each call accepts.
  Source: https://man7.org/linux/man-pages/man2/sendfile.2.html, https://man7.org/linux/man-pages/man2/splice.2.html, https://man7.org/linux/man-pages/man2/copy_file_range.2.html
- net.Buffers writes several slices with one writev, at most 1024 iovecs per call.
  Source: https://pkg.go.dev/net#Buffers, https://github.com/golang/go/blob/go1.27.4/src/internal/poll/writev.go
- bufio readers and writers default to 4096 bytes; size them for the workload.
  Source: https://github.com/golang/go/blob/go1.27.4/src/bufio/bufio.go
- MSG_ZEROCOPY pays off only for writes above about 10 KB, needs SO_ZEROCOPY on the socket and a completion notification before the buffer is reused.
  Source: https://www.kernel.org/doc/html/latest/networking/msg_zerocopy.html
- Reading an mmap past the end of the file raises SIGBUS. MAP_POPULATE pre-faults the mapping.
  Source: https://man7.org/linux/man-pages/man2/mmap.2.html

### Operating system

- Since Go 1.19 the runtime raises the RLIMIT_NOFILE soft limit to the hard limit at start; running out of descriptors shows as EMFILE.
  Source: https://go.dev/doc/go1.19
- Deadlines do not work on regular files (os.ErrNoDeadline). os.WriteFile does not sync.
  Source: https://pkg.go.dev/os
- Durable file replace: write a temp file in the same directory, Sync, Close, Rename, then Sync the directory. Rename across filesystems fails with EXDEV.
  Source: https://man7.org/linux/man-pages/man2/fsync.2.html, https://man7.org/linux/man-pages/man2/rename.2.html
- On macOS os.File.Sync uses F_FULLFSYNC.
  Source: https://raw.githubusercontent.com/golang/go/master/src/internal/poll/fd_fsync_darwin.go
- O_DIRECT needs buffers, offsets and lengths aligned to the device's block size.
  Source: https://man7.org/linux/man-pages/man2/open.2.html
- Use signal.NotifyContext for shutdown; signal.Notify needs a buffered channel. A write to a closed stdout or stderr pipe kills the program with SIGPIPE; SIGQUIT dumps all goroutine stacks.
  Source: https://pkg.go.dev/os/signal
- Go sets TCP_NODELAY on TCP connections by default. TCP keepalive defaults to 15 s idle, 15 s interval, 9 probes (net.KeepAliveConfig, Go 1.23).
  Source: https://pkg.go.dev/net
- Linux tcp_retries2 is 15 (13 to 30 minutes before a dead peer is noticed without keepalive); tcp_syn_retries is 6 (about 127 s for connect).
  Source: https://man7.org/linux/man-pages/man7/tcp.7.html
- Go uses net.core.somaxconn as the listen backlog (4096 since Linux 5.4, 128 before); raise the sysctl, not Go code.
  Source: https://raw.githubusercontent.com/golang/go/master/src/net/sock_linux.go
- SO_REUSEPORT is set through net.ListenConfig.Control. Outgoing ports come from ip_local_port_range, 32768 to 60999 by default.
  Source: https://man7.org/linux/man-pages/man7/socket.7.html, https://docs.kernel.org/networking/ip-sysctl.html
- The pure Go DNS resolver is used unless cgo is required; force it with GODEBUG=netdns=go or netdns=cgo. It re-reads resolv.conf at most every 5 s and falls back to localhost when the file is missing.
  Source: https://pkg.go.dev/net#hdr-Name_Resolution, https://raw.githubusercontent.com/golang/go/master/src/net/dnsclient_unix.go
- Kernel page-table isolation (KPTI) adds cost to every syscall; batch syscalls in hot paths.
  Source: https://www.brendangregg.com/blog/2018-02-09/kpti-kaiser-meltdown-performance.html
- Linux allocates memory on the NUMA node of the CPU that first touches it by default.
  Source: https://docs.kernel.org/admin-guide/mm/numa_memory_policy.html
- Transparent huge page use shows in AnonHugePages (/proc/meminfo) and thp_fault_alloc (/proc/vmstat).
  Source: https://docs.kernel.org/admin-guide/mm/transhuge.html
- Linux uses the EEVDF scheduler since 6.6.
  Source: https://docs.kernel.org/scheduler/sched-eevdf.html
- CPU counters: `perf stat -e cycles,instructions,cache-misses <cmd>`; false sharing: `perf c2c record`, then `perf c2c report`.
  Source: https://www.brendangregg.com/perf.html
- Syscalls of a process: `strace -f -c -p PID` for counts, `-T` for time per call; it slows the process, so do not leave it attached in production.
  Source: https://man7.org/linux/man-pages/man1/strace.1.html
- Low-overhead kernel tracing: `bpftrace -e 'tracepoint:raw_syscalls:sys_enter { @[comm] = count(); }'`.
  Source: https://raw.githubusercontent.com/bpftrace/bpftrace/master/docs/tutorial_one_liners.md
- /proc/PID/status shows VmRSS, VmHWM (peak RSS), Threads and voluntary and nonvoluntary context switches.
  Source: https://man7.org/linux/man-pages/man5/proc_pid_status.5.html
- For a slow service check utilization, saturation and errors of every resource (CPU, memory, disk, network, descriptors, threads) before reading code.
  Source: https://www.brendangregg.com/usemethod.html

### CPU caches and data layout

- Goroutines writing different fields on one cache line slow each other (false sharing). Put golang.org/x/sys/cpu.CacheLinePad between counters written by different goroutines; do not hand-write [64]byte.
  Source: https://pkg.go.dev/golang.org/x/sys/cpu
- The runtime pads to 64 bytes on amd64 and to 128 bytes on arm64 (internal/cpu.CacheLinePadSize), because Apple Silicon has a 128-byte line; the runtime pads each mcentral the same way.
  Source: https://github.com/golang/go/blob/go1.27.4/src/internal/cpu/cpu_arm64.go, https://raw.githubusercontent.com/golang/go/master/src/runtime/mheap.go
- Drepper (2007) measured L1d about 3 cycles, L2 about 14 and main memory about 240; 4 threads reading sequentially ran up to 34% slower from shared bandwidth.
  Source: https://lwn.net/Articles/252125/
- Walk memory in order: row-by-row matrix init ran at about 750 MB/s, column-by-column at about 280 MB/s. Keeping cold fields out of hot structs avoided up to 5x worse cache behaviour.
  Source: https://lwn.net/Articles/255364/
- Order-of-magnitude latencies (Norvig table, treat as ratios): L1 hit 0.5 ns, L2 7 ns, main memory 100 ns, disk seek 8 ms.
  Source: https://norvig.com/21-days.html
- Struct fields are laid out in source order; check sizes with unsafe.Sizeof. structs.HostLayout marks a struct that must follow the host C layout.
  Source: https://go.dev/ref/spec#Size_and_alignment_guarantees, https://pkg.go.dev/structs#HostLayout
- The fieldalignment analyzer reports structs that would be smaller if sorted, but the compact order can put two contended fields on one line; apply it to types with many instances only.
  Source: https://pkg.go.dev/golang.org/x/tools/go/analysis/passes/fieldalignment
- Maps are Swiss tables since Go 1.24: groups of 8 slots, split into tables of at most 1024 entries, so growth copies at most 1024 entries at once.
  Source: https://go.dev/blog/swisstable
- 100 Go Mistakes items 91 to 94 cover CPU caches, false sharing, instruction-level parallelism and data alignment.
  Source: https://100go.co/#not-understanding-cpu-caches-91

### Clocks and time

- time.Now carries a wall and a monotonic reading; time.Since, Sub, Before and After use the monotonic one. Measure durations and leases with time.Since on a value that never left the process.
  Source: https://pkg.go.dev/time#hdr-Monotonic_Clocks
- == on time.Time compares the Location and the monotonic reading too; use Equal. Round, Truncate, AddDate, In, Local, UTC and every marshal strip the monotonic reading; t.Round(0) strips it on purpose.
  Source: https://pkg.go.dev/time#hdr-Monotonic_Clocks
- Timer resolution is about 1 ms on Unix; do not build sub-millisecond pacing from time.Sleep or tickers.
  Source: https://pkg.go.dev/time#hdr-Timer_Resolution
- Go on Linux uses CLOCK_MONOTONIC, which stops during suspend; the proposal to use CLOCK_BOOTTIME was withdrawn (#24595, closed 2019-12-13).
  Source: https://github.com/golang/go/issues/24595
- CLOCK_REALTIME can jump; CLOCK_MONOTONIC never jumps but NTP adjusts its rate; CLOCK_MONOTONIC_RAW is not adjusted. Never send or store monotonic values.
  Source: https://man7.org/linux/man-pages/man2/clock_gettime.2.html
- chrony slews the clock (default ceiling 83,333 ppm) and steps it only under a rule such as makestep 0.1 3 (step if off by more than 0.1 s in the first 3 updates), so wall time can jump near boot.
  Source: https://chrony-project.org/doc/4.6/chrony.conf.html
- Google smears a leap second over 24 hours, noon to noon UTC, about 11.6 ppm; never mix smeared and unsmeared time sources.
  Source: https://developers.google.com/time/smear
- Do not read the TSC directly: the kernel does not guarantee it stays in sync across sockets or after VM migration.
  Source: https://docs.kernel.org/virt/kvm/x86/timekeeping.html
- Spanner can order by timestamp only because TrueTime bounds clock uncertainty (epsilon 1 to 7 ms, 4 ms average, in the 2012 paper) and each commit waits it out. Take a global order from the storage layer, not from node clocks.
  Source: https://docs.cloud.google.com/spanner/docs/true-time-external-consistency, https://research.google.com/archive/spanner-osdi2012.pdf
- Scratch and distroless images have no zoneinfo, so time.LoadLocation fails; import time/tzdata (about 450 KB) or build with -tags timetzdata.
  Source: https://pkg.go.dev/time/tzdata
- Logical clocks order events by causality, not by wall time; a hybrid logical clock fits in 64 bits, stays close to physical time and still captures causality.
  Source: https://lamport.azurewebsites.net/pubs/time-clocks.pdf, https://cse.buffalo.edu/tech-reports/2014-04.pdf
- A lease alone cannot stop a paused process from writing after it expired; attach a fencing token that grows on each acquisition and have storage reject lower tokens. Measure lease time on the holder's monotonic clock and give up before it ends.
  Source: https://martin.kleppmann.com/2016/02/08/how-to-do-distributed-locking.html, https://aws.amazon.com/builders-library/leader-election-in-distributed-systems/

### Distributed systems

- Put a timeout on every remote call and retry in one layer, with a limit and backoff with jitter.
  Source: https://builder.aws.com/content/3EumjoZascWd1oZiEgL8ORlv3qE/timeouts-retries-and-backoff-with-jitter
- A call that timed out has an unknown outcome; make retried writes safe with an idempotency key. Stripe accepts keys up to 255 characters and may prune them after 24 hours.
  Source: https://aws.amazon.com/builders-library/making-retries-safe-with-idempotent-APIs/, https://docs.stripe.com/api/idempotent_requests
- Most brokers deliver at least once, so consumers must deduplicate. Publish events with a transactional outbox, and check correctness end to end.
  Source: https://docs.confluent.io/kafka/design/delivery-semantics.html, https://microservices.io/patterns/data/transactional-outbox.html, https://web.mit.edu/Saltzer/www/publications/endtoend/endtoend.pdf
- Bound total retries: 5 layers retrying 3 times each put 243x the load on the bottom service. Allow at most 3 attempts per request and a per-client retry budget of 10% of requests.
  Source: https://sre.google/sre-book/handling-overload/
- Pick a timeout from the downstream latency distribution (for example p99.9); in Google's worked example 5% of requests hanging until a 100 s deadline produced 80.4% errors. Keep queues bounded.
  Source: https://sre.google/sre-book/addressing-cascading-failures/
- Health checks should test local health only and fail open when every node looks unhealthy.
  Source: https://aws.amazon.com/builders-library/implementing-health-checks/
- A client-side retry token bucket (0.1 token per success, 1 per retry) limits retry storms. Measure goodput, not throughput, and keep backlogs from growing past what can be drained.
  Source: https://brooker.co.za/blog/2022/02/28/retries.html, https://aws.amazon.com/builders-library/using-load-shedding-to-avoid-overload/, https://aws.amazon.com/builders-library/avoiding-insurmountable-queue-backlogs/
- Metastable failures persist after the trigger is gone because retries, refills or failover keep the overload going; test by pushing past saturation and removing the trigger.
  Source: https://sigops.org/s/conferences/hotos/2021/papers/hotos21-s11-bronson.pdf, https://www.usenix.org/system/files/osdi22-huang-lexiang.pdf
- Fan-out amplifies the tail: with 100 backends each slow 1% of the time, 63% of requests take over 1 s. Hedge idempotent reads after p95: in BigTable a hedge after 10 ms cut p99.9 from 1,800 ms to 74 ms; cancel the loser's ctx.
  Source: https://www.barroso.org/publications/TheTailAtScale.pdf
- gRPC sets no deadline by default; set one on every call. Retries come from the service config; keepalive is configured in grpc/keepalive.
  Source: https://grpc.io/docs/guides/deadlines/, https://grpc.io/docs/guides/retry/, https://pkg.go.dev/google.golang.org/grpc/keepalive
- grpc.NewClient does no I/O (the first RPC connects); the default maximum received message is 4 MB.
  Source: https://pkg.go.dev/google.golang.org/grpc
- In net/http a zero timeout means no timeout; set the server timeouts. Transport.MaxIdleConnsPerHost defaults to 2, so raise it for a busy backend, and read bodies to EOF and close them. Server.Shutdown stops listeners, then closes idle connections and waits; RegisterOnShutdown handles hijacked ones.
  Source: https://pkg.go.dev/net/http
- http.Server.Shutdown(ctx) stops serving. The race detector reports "WARNING: DATA RACE" with the stacks of both accesses.
  Source: https://pkg.go.dev/net/http#Server.Shutdown, https://go.dev/doc/articles/race_detector
- database/sql allows unlimited open connections and 2 idle by default; set SetMaxOpenConns, SetMaxIdleConns and SetConnMaxLifetime and watch DBStats.WaitCount.
  Source: https://go.dev/doc/database/manage-connections
- errgroup.WithContext cancels the rest on the first error and SetLimit caps concurrency; singleflight merges duplicate calls (DoChan to honour ctx, Forget to drop a result).
  Source: https://pkg.go.dev/golang.org/x/sync/errgroup, https://pkg.go.dev/golang.org/x/sync/singleflight
- go.etcd.io/raft leaves I/O to the caller: persist the entries from Ready, send the messages, apply committed entries, then call Advance.
  Source: https://github.com/etcd-io/raft
- Run etcd with an odd number of members and keep wal_fsync p99 under 10 ms; defaults are heartbeat 100 ms and election timeout 1000 ms. Read the API guarantees before relying on an ordering.
  Source: https://etcd.io/docs/v3.6/faq/, https://etcd.io/docs/v3.6/tuning/, https://etcd.io/docs/v3.6/learning/api_guarantees/
- Jepsen found etcd locks unsafe: with 2 s lease TTLs about 18% of acknowledged updates were lost. Use the lock key's revision as a fencing token. A concurrency.Session has a 60 s default TTL; stop leader work when Session.Done() closes.
  Source: https://jepsen.io/analyses/etcd-3.4.3, https://pkg.go.dev/go.etcd.io/etcd/client/v3/concurrency
- client-go leader election defaults: lease 15 s, renew deadline 10 s, retry period 2 s.
  Source: https://pkg.go.dev/k8s.io/client-go/tools/leaderelection
- Raft: a leader may not count a previous term's entry as committed by replica count alone (Figure 8); clients need serial numbers so a retried command runs once.
  Source: https://raft.github.io/raft.pdf
- No deterministic consensus algorithm can guarantee progress with one faulty process in an asynchronous system (FLP); real systems rely on timeouts.
  Source: https://groups.csail.mit.edu/tds/papers/Lynch/jacm85.pdf
- Gray failure: a node passes heartbeats while callers see it slow or stuck; derive health from the request path.
  Source: https://www.microsoft.com/en-us/research/wp-content/uploads/2017/06/paper-1.pdf
- CAP forbids only perfect availability and consistency during a partition; name the consistency model you need from the Jepsen map.
  Source: https://www.infoq.com/articles/cap-twelve-years-later-how-the-rules-have-changed/, https://jepsen.io/consistency/models
- PostgreSQL at Repeatable Read or Serializable needs the whole transaction retried on SQLSTATE 40001. Snapshot isolation still allows write skew.
  Source: https://www.postgresql.org/docs/current/transaction-iso.html, https://www.microsoft.com/en-us/research/wp-content/uploads/2016/02/tr-95-51.pdf
- Dynamo uses virtual nodes on a consistent-hash ring, vector clocks and hinted handoff; without a bounded-uncertainty clock do not decide which write is newer by node timestamps. CockroachDB nodes stop themselves when their clock offset is too large.
  Source: https://www.allthingsdistributed.com/files/amazon-dynamo-sosp2007.pdf, https://www.cockroachlabs.com/blog/living-without-atomic-clocks/
- Consistent hashing with bounded loads caps every node at ceil(c x average load); jump consistent hash needs no ring and moves the fewest keys when buckets are added.
  Source: https://arxiv.org/abs/1608.01350, https://arxiv.org/abs/1406.2294
- In protobuf, never reuse a removed field number or name; mark both reserved.
  Source: https://protobuf.dev/programming-guides/proto3/
- A saga replaces one long transaction with steps and compensating actions.
  Source: https://www.cs.cornell.edu/andru/cs711/2002fa/reading/sagas.pdf
- Propagate trace context in the W3C traceparent header; in Go set the OpenTelemetry propagator on the provider.
  Source: https://www.w3.org/TR/trace-context/, https://opentelemetry.io/docs/languages/go/instrumentation/
- Test distributed logic under deterministic simulation (FoundationDB) and check recorded histories for linearizability with Porcupine.
  Source: https://apple.github.io/foundationdb/testing.html, https://github.com/anishathalye/porcupine

### Diagnostics

- pprof profiles: cpu, heap, goroutine, threadcreate, block, mutex, and goroutineleak (Go 1.27). Collect one profile at a time, and serve net/http/pprof on a separate, private mux (checked 2026-11-22).
  Source: https://go.dev/doc/diagnostics, https://go.dev/doc/go1.27
- Execution tracing costs 1 to 2% since Go 1.21; runtime/trace.FlightRecorder (Go 1.25) keeps the last seconds in memory to dump on a slow request.
  Source: https://go.dev/blog/execution-traces-2024, https://pkg.go.dev/runtime/trace#FlightRecorder, https://go.dev/blog/flight-recorder
- `go tool trace -pprof=net|sync|syscall|sched` extracts blocking profiles from a trace; since Go 1.27 `go tool trace` listens on localhost only.
  Source: https://pkg.go.dev/cmd/trace, https://go.dev/doc/go1.27
- runtime/metrics exposes stable names such as /sched/threads:threads (Go 1.26); read them instead of parsing debug output.
  Source: https://pkg.go.dev/runtime/metrics
- PGO: put a CPU profile at default.pgo in the main package; typical gains are 2 to 14%.
  Source: https://go.dev/doc/pgo, https://go.dev/blog/pgo
- GODEBUG=schedtrace=1000 prints scheduler state every second; Go 1.27 tracebacks include pprof labels (GODEBUG=tracebacklabels=0 turns that off).
  Source: https://pkg.go.dev/runtime#hdr-Environment_Variables, https://go.dev/doc/go1.27

### Tests and benchmarks

- `for b.Loop() { ... }` runs setup once, keeps the loop body from being optimised away and replaces b.N loops with b.ResetTimer.
  Source: https://pkg.go.dev/testing#B.Loop, https://go.dev/blog/testing-b-loop
- Compare benchmarks with benchstat on at least 10 runs each; ~ means no significant difference.
  Source: https://pkg.go.dev/golang.org/x/perf/cmd/benchstat
- Pin an allocation budget with testing.AllocsPerRun; show allocations with -benchmem or b.ReportAllocs.
  Source: https://pkg.go.dev/testing#AllocsPerRun
- testing/synctest runs a test in a bubble with a fake clock that starts at 2000-01-01 and advances when every goroutine is durably blocked; a goroutine blocked on a mutex or on network I/O is not durably blocked.
  Source: https://pkg.go.dev/testing/synctest
- A fuzz test has one target per Fuzz function, each execution should finish within 1 s, and failing inputs are saved under testdata/fuzz.
  Source: https://go.dev/doc/security/fuzz
- Use t.Context and t.Chdir (Go 1.24) and t.ArtifactDir (Go 1.26); run with -shuffle=on to find order dependence.
  Source: https://go.dev/doc/go1.24, https://go.dev/doc/go1.26, https://100go.co/#not-using-test-execution-modes-parallel-and-shuffle-84
- net/http/httptest: NewServer starts a real server on a loopback address (call Close), NewRecorder gives a ResponseWriter that records what was written.
  Source: https://pkg.go.dev/net/http/httptest

### Outdated advice

- Copying the loop variable (v := v) is unneeded since Go 1.22.
  Source: https://go.dev/doc/go1.22
- Draining a timer channel before Reset and stopping timers so they can be collected are unneeded since Go 1.23; in 1.27 asynctimerchan is removed.
  Source: https://go.dev/doc/go1.23, https://go.dev/doc/go1.27
- go.uber.org/automaxprocs is unneeded since Go 1.25.
  Source: https://go.dev/doc/go1.25
- tools.go with blank imports is replaced by tool directives (Go 1.24).
  Source: https://go.dev/doc/go1.24
- for i := 0; i < b.N; i++ with b.ResetTimer is replaced by for b.Loop() (Go 1.24).
  Source: https://go.dev/doc/go1.24
- wg.Add(1); go func() { defer wg.Done() }() is replaced by wg.Go (Go 1.25).
  Source: https://go.dev/doc/go1.25
- runtime.SetFinalizer is replaced by runtime.AddCleanup for new code (Go 1.24).
  Source: https://go.dev/doc/go1.24
- var target *T; errors.As(err, &target) is replaced by errors.AsType[*T](err), and pointer helpers such as ptr.To(v) by new(v) (Go 1.26).
  Source: https://go.dev/doc/go1.26
- "Go has no generic methods", "Go has no UUID package" and "encoding/json/v2 is an experiment" are wrong since Go 1.27.
  Source: https://go.dev/doc/go1.27
- go fix is not only a pre-Go 1 tool: it runs the modernizers since Go 1.26. In 1.27 the fmtappendf analyzer was removed and waitgroup was renamed waitgroupgo.
  Source: https://go.dev/doc/go1.26, https://go.dev/doc/go1.27
- "Tracing costs 10 to 20% CPU" is wrong since Go 1.21 (1 to 2%).
  Source: https://go.dev/blog/execution-traces-2024
- Describing the GC as a plain object-by-object marker is outdated since Go 1.26 (Green Tea).
  Source: https://go.dev/doc/go1.26
- testing/synctest no longer needs GOEXPERIMENT=synctest (Go 1.25).
  Source: https://go.dev/doc/go1.25
- httputil.ReverseProxy.Director is deprecated; use Rewrite (Go 1.26).
  Source: https://go.dev/doc/go1.26
- Heap ballast is replaced by GOMEMLIMIT.
  Source: https://github.com/golang/proposal/blob/master/design/48409-soft-memory-limit.md
- Map descriptions with buckets and overflow chains are outdated since Go 1.24 (Swiss tables).
  Source: https://go.dev/blog/swisstable
- Hand-written var buf [32]byte stack tricks are often unneeded since Go 1.25 and 1.26.
  Source: https://go.dev/blog/allocation-optimizations
- Effective Go is not updated; take current style from the release notes and the Google and Uber guides.
  Source: https://go.dev/doc/effective_go

### Reading list

- Go in Action, 2nd edition (Manning, 2026-08): a current first book; examples need Go 1.25 or later.
  Source: https://www.manning.com/books/go-in-action-second-edition
- Let's Go, version 2.27.0 (2026): a server-rendered web application with the standard library, targets Go 1.27.
  Source: https://lets-go.alexedwards.net/
- Let's Go Further, version 1.27.1 (2026): a JSON API with database pool, rate limits and graceful shutdown, targets Go 1.27.
  Source: https://lets-go-further.alexedwards.net/
- The Go Programming Language, 1st edition (2015): core semantics; dated (no modules, generics or iterators).
  Source: https://www.gopl.io/
- Learning Go, 2nd edition (O'Reilly, 2024): idiomatic Go with generics.
  Source: https://www.oreilly.com/library/view/learning-go-2nd/9781098139285/
- 100 Go Mistakes and How to Avoid Them, 1st edition (Manning, 2022): a review checklist; the free site carries version notes.
  Source: https://100go.co/
- Concurrency in Go, 1st edition (O'Reilly, 2017): pipelines, fan-out, cancellation; dated (before generics and synctest).
  Source: https://www.oreilly.com/library/view/concurrency-in-go/9781491941294/
- Efficient Go, 1st edition (O'Reilly, 2022): measuring before optimising; predates b.Loop and Green Tea.
  Source: https://www.oreilly.com/library/view/efficient-go/9781098105709/
- Cloud Native Go, 2nd edition (O'Reilly, 2024): resilience patterns; predates container-aware GOMAXPROCS.
  Source: https://www.oreilly.com/library/view/cloud-native-go/9781098156411/
- Network Programming with Go, 1st edition (No Starch, 2021): TCP, UDP, TLS at the socket level; written for Go 1.15.
  Source: https://nostarch.com/networkprogrammingwithgo
- Go 101 (online, states "Go 1.25 ready"): precise language, memory and channel rules.
  Source: https://go101.org/
- Google Go Style Guide (living document): naming, errors, tests and interfaces at review depth.
  Source: https://google.github.io/styleguide/go/
- Uber Go Style Guide (living document): concrete do and do-not rules for reviews.
  Source: https://github.com/uber-go/guide/blob/master/style.md
- Effective Go (2009, not updated): core idioms only.
  Source: https://go.dev/doc/effective_go
- Systems Performance, 2nd edition (Brendan Gregg, 2020): method, Linux observability, BPF.
  Source: https://www.brendangregg.com/systems-performance-2nd-edition-book.html
- Operating Systems: Three Easy Pieces, version 1.10 (2023): processes, memory, locks, file systems; free.
  Source: https://pages.cs.wisc.edu/~remzi/OSTEP/
- Computer Systems: A Programmer's Perspective, 3rd edition (2015): caches, linking, virtual memory.
  Source: https://csapp.cs.cmu.edu/
- The Linux Programming Interface, 1st edition (2010): system calls, signals, descriptors, sockets.
  Source: https://man7.org/tlpi/
- Designing Data-Intensive Applications, 2nd edition (O'Reilly, 2026): storage, replication, consistency, streams.
  Source: https://martin.kleppmann.com/2026/03/24/designing-data-intensive-applications-2e.html
- Is Parallel Programming Hard, And, If So, What Can You Do About It?, release v2026.06.21a: locking, counting, RCU; free.
  Source: https://mirrors.edge.kernel.org/pub/linux/kernel/people/paulmck/perfbook/perfbook.html
- Papers: Raft (2014), The Tail at Scale (2013), Lamport's Time, Clocks and the Ordering of Events (1978), FLP (1985), End-to-End Arguments (1984).
  Source: https://raft.github.io/raft.pdf, https://www.barroso.org/publications/TheTailAtScale.pdf, https://lamport.azurewebsites.net/pubs/time-clocks.pdf, https://groups.csail.mit.edu/tds/papers/Lynch/jacm85.pdf, https://web.mit.edu/Saltzer/www/publications/endtoend/endtoend.pdf

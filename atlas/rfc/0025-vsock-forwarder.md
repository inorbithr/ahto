---
kind: rfc
number: 25
title: A host-side vsock forwarder for agents in a microVM
status: accepted
date: 2026-11-30
public: false
summary: "Package src/vsock runs a Forwarder: for a Firecracker vsock device's uds_path and a map of guest port to loopback TCP address, it listens on <uds_path>_<port> for each port and splices every connection it accepts to the mapped address. A guest with no network device reaches the listed host services and nothing else. Sockets are 0600, or 0660 with an explicit Group for a jailed Firecracker, in a directory that gives others no access; sockets are chowned, chmodded and removed through a descriptor of the checked directory; stale sockets are replaced and other files refused, connections are capped and end when idle, and Close or the end of the context removes every socket and waits for every goroutine. Dial does the host-initiated CONNECT/OK handshake. No VM launch, no guest side, no wiring yet."
---

## Problem

Agent runs will later execute inside a Firecracker microVM with no network device. The
only way out of such a VM is vsock. The host already has the services a guest should reach:
the credential Route of RFC 0022 (an HTTP reverse proxy on 127.0.0.1) and, once it lands,
a CONNECT gate with a host allow list. Something on the host has to connect the two: take
a guest's vsock connection and hand it to one of those 127.0.0.1 addresses, and refuse
everything else.

## Design

### How Firecracker exposes vsock to the host

Firecracker's vsock device is "hybrid": the guest sees `AF_VSOCK`, the host sees `AF_UNIX`
sockets. The device is configured with a `uds_path`.

- Guest to host: a guest connection to host CID 2, port P makes Firecracker connect to the
  Unix socket `<uds_path>_P` (P in decimal). If no such socket exists, no one listens on
  it, or its backlog is full, the guest gets a reset.
- Host to guest: the host connects to `uds_path` itself and sends `CONNECT <port>\n`. When
  the guest accepts, Firecracker answers `OK <hostport>\n`, where `<hostport>` is the vsock
  port given to the host end. If nothing listens in the guest, Firecracker closes the
  connection.
- Guest ports from 2^30 up to 2^31 are kept for the host end of host-initiated
  connections; a guest connection to one of them is always refused.

### The Forwarder (`src/vsock`)

```go
type Config struct {
	UDSPath     string            // the device's uds_path; port P listens on UDSPath + "_P"
	Group       int               // gid that may connect too: sockets 0660 in it; 0 means 0600
	Chroot      string            // the jail's <chroot_dir> on the host, under the jailer
	Ports       map[uint32]string // guest port -> loopback host:port
	MaxConns    int               // open at once over all ports; 0 means 64
	IdleTimeout time.Duration     // no byte either way for this long ends it; 0 means 5 min
	DialTimeout time.Duration     // the dial to the target; 0 means 10 s
}

func Start(ctx context.Context, cfg Config) (*Forwarder, error)
func (f *Forwarder) Paths() map[uint32]string // port -> socket path
func (f *Forwarder) Close()                   // idempotent; also runs when ctx ends
func PortPath(udsPath string, port uint32) string

func Dial(ctx context.Context, udsPath string, port uint32) (net.Conn, error)
```

`Start` checks everything before it binds anything:

- At least one port; no port in Firecracker's reserved range, and not `0xFFFFFFFF`
  (`VMADDR_PORT_ANY`).
- Every target is `host:port` with a loopback host (`src/internal/loopback.Host`:
  `localhost` or a loopback IP) and a port from 1 to 65535. `192.0.2.1:80`,
  `example.com:443`, `:80` and a bare `127.0.0.1` are refused.
- Every socket path fits a Unix socket address: `len(sun_path) - 1` bytes, which is 103 on
  macOS and 107 on Linux. A longer path is refused with its length and the limit. The
  path measured is the one Firecracker connects to: `<uds_path>_P`, or with `Chroot` the
  path inside the jail, `/<dir>/<name>`. `listen` measures again the path it binds, which
  on Linux is `/proc/self/fd/N/<name>`. A host path longer than the limit is fine when
  neither of those is.
- `Group` is not negative, and `Chroot` comes with `Group`.
- The directory of `uds_path` is opened once (`O_DIRECTORY|O_NOFOLLOW`) and that
  descriptor is checked: it belongs to this user and gives others no access at all
  (`mode & 0007 == 0`). Without `Group` it gives its group no access either (0700). With
  `Group` it has that group, lets the group enter it, and lets the group write only
  together with the sticky bit (0750 or 01770).
- With `Chroot` (the jail layout, chunk 2): the directory's parent is `Chroot` itself
  (same device and inode), `Chroot` has group `Group`, the directory has mode 01770, and
  the system has `/proc/self/fd` (Linux).

Then one socket per port, in port order, every step relative to the directory descriptor:

- An entry already at the name is left alone unless it is a socket of this user's with
  one link (`fstatat` without following links). A socket of another user's, a hard link,
  a regular file, a directory or a symlink is refused and kept. A socket that answers a
  connect is in use and refused. One that does not is stale: if the entry is still the
  one probed (same device and inode) it is removed with `unlinkat`.
- The probe follows no path on Linux: it opens the entry with `O_PATH|O_NOFOLLOW`, checks
  it is the entry seen, and connects through `/proc/self/fd/M`. Elsewhere it checks that
  the directory's path and the entry's path (`lstat`) still name what was seen, then
  connects by path (see "What the jail can still race" below).
- The socket is bound through `/proc/self/fd/N/<name>` on Linux, which reaches the checked
  directory even if its path now names something else. Elsewhere it is bound through the
  directory's path, and `Start` refuses to go on if that path stops naming the checked
  directory before or after the bind.
- After the bind the path check runs again. If it fails, the listener is closed and the
  socket the bind made in the checked directory is removed, if it is there.
- Then `fstatat` without following links must find a socket of this user's with one link
  at the name. Only this user can make that, so it is the socket just bound. Only then is
  it chowned to `Group` (`fchownat` with `AT_SYMLINK_NOFOLLOW`) and set to 0660, or set to
  0600. The chmod is `fchmodat` with `AT_SYMLINK_NOFOLLOW`. Linux honours that flag only
  through `fchmodat2` (Linux 6.6 and later); on an older kernel `x/sys` returns
  `EOPNOTSUPP` and the chmod runs without the flag. That is safe because the entry was
  just found to be this user's socket, and in a directory this user owns, with the
  sticky bit when others may write it, only this user or root can replace it.
- If any port fails, the ports already bound are closed and their files removed before
  `Start` returns the error. Every removal (here and in `Close`) is `unlinkat` and only
  of a socket of this user's.

Each port has one accept loop. A connection takes a slot (one of `MaxConns`, shared by all
ports) or is closed at once. It then dials its target with a `net.Dialer` whose
`ControlContext` checks the resolved address is loopback again, so a name that resolves
elsewhere is refused at the socket. Then `splice` runs.

`splice` copies both ways. A direction that reaches end of file half-closes the writer on
the other connection, so a reply still in flight gets through. A direction that fails closes
both. One timer watches the time of the last read that moved a byte; when nothing moved
either way for `IdleTimeout` it closes both, which also frees a write blocked on a peer
that stopped reading. Only the timer's callback re-arms it, so the two directions never
race on it.

Every connection logs, through `zerolog.Ctx(ctx)` as `src/egress` does, the port, the
target, a `decision` (`forwarded`, `refused` at the cap, `dial_failed`) and, when it ends,
`bytes_up`, `bytes_down` and the time it took. No payload byte is logged. The two
warnings a guest can cause in bulk, `refused` at the cap and `dial_failed`, are each held
to one line per second. The next line that gets through carries `suppressed`, the number
held back since the last one. The `forwarded` line is one per connection that got a slot,
so `MaxConns` and the idle timeout bound it.

`Close` closes the listeners, removes their socket files with `unlinkat` on the directory
descriptor (the listeners do not unlink by path), closes the descriptor, closes
both ends of every open connection and waits for the accept loops and connection goroutines.
A watcher started by `Start` calls `Close` when the context ends.

### Dial

`Dial` connects to `uds_path`, writes `CONNECT <port>\n` and reads the reply one byte at a
time up to the newline, so the guest's first bytes stay in the connection. The reply must
be `OK <number>\n`; anything else, a close, or a reply over 32 bytes is an error that names
the port but not the bytes. Without a deadline on the context the handshake gets 10
seconds. It is small, and it is how a health check will reach a guest service.

Firecracker makes `uds_path` as the jail's uid, in a directory the jail can write, so
`Dial` trusts no path there. On Linux it opens the directory with
`O_PATH|O_DIRECTORY|O_NOFOLLOW`, opens `uds_path` in it with `O_PATH|O_NOFOLLOW`, checks
with `fstat` that it is a socket with one link, and connects through `/proc/self/fd/M`. A
symlink, a hard link or a directory symlink is refused, and nothing can be swapped in
after the check. Elsewhere it checks the directory and the socket with `lstat` and
connects by path.

### What the jail can still race

Two connects go by path off Linux, because only Linux has `O_PATH` and `/proc/self/fd`:
the stale-socket probe in `Start` and the connect in `Dial`. Whoever can rename entries in
the socket directory can swap a socket in between the check and the connect. In the
forwarder's own directory that is only this user, root, or whoever can rename the
directory itself in its parent (the sticky bit keeps the group out). Without `Chroot` the
parent is the operator's to protect. In `Dial` the jail can do it. What it wins is a connect to
a socket of its choice that the forwarder's user may reach; the probe then closes it at
once and sends nothing, and `Dial` sends `CONNECT <port>\n`. Firecracker, and therefore
the jail, runs only on Linux, where neither race exists. `Chroot` stays Linux-only for
the same reason.

### Platforms

Firecracker runs on Linux only. The package code is behind `//go:build unix` (it needs
`golang.org/x/sys/unix` for the descriptor calls and `sun_path` for the length limit), so it
builds and tests on macOS and Linux, and builds for the other Unix systems Go supports.
What differs by system sits in two files: `socket_linux.go` (`O_PATH` and `/proc/self/fd`)
and `socket_other.go` (`lstat` and the path). `doc.go`, `splice.go` and `throttle.go`
carry no tag, so `GOOS=windows go build ./src/vsock` builds a package with no exported
API instead of failing.

## Chunk 1 (2026-11-30)

### Asked (2026-11-30)

Build the host-side forwarder that maps guest vsock ports to the host's local egress
services, so a guest with no network device reaches them and nothing else. Loopback
targets only, 0600 sockets in a directory the caller owns, stale sockets replaced but no
other file, cleanup on Close and on the end of the context, a connection cap, an idle
timeout, no goroutine leaks, logs without payload. Keep splicing one small function so it
can later be folded with the CONNECT gate's. Optionally a host-initiated `Dial`. No VM
launch, no guest side, no wiring into a run.

### Found

- Firecracker `docs/vsock.md`, read 2026-11-30 at
  `https://github.com/firecracker-microvm/firecracker/blob/main/docs/vsock.md` (last changed
  in commit `454a9e84e7075faf1f8e58914c993ec52e87d57c`, 2026-11-24):
  - Host-initiated: "connect to that Unix socket, then send a connect command, in text
    form, specifying the destination AF_VSOCK port: "CONNECT PORT\n". Where PORT is the
    decimal port number". On success Firecracker sends "OK PORT\n", "where PORT is the
    vsock port number assigned to the host end. If no one is listening, Firecracker will
    terminate the host connection." The example answer is `OK 1073741824`.
  - Guest-initiated: Firecracker "tries to forward the connection to an AF_UNIX socket
    listening on the host, at /path/to/v.sock_PORT ... If no such socket exists, no one is
    listening on it, or its accept backlog is full, a connection cannot be established,
    and a VIRTIO_VSOCK_OP_RST packet will be sent back to the guest." The guest connects to
    host CID 2.
  - "Ports in the range [2^30, 2^31) ... are reserved for host-side ports of host-initiated
    connections. Guest connection requests to a port in this range are always rejected
    ... so host AF_UNIX sockets must not listen at /path/to/v.sock_PORT with PORT in this
    range."
  - Firecracker caps vsock connections plus host sockets waiting for a connect command at
    1023 in total.
- The repository on main (2026-11-30, `ead819c`): no vsock code, no Unix socket listener,
  no splice or bidirectional copy helper. `git grep` for `vsock`, `"unix"`, `ListenUnix`,
  `CloseWrite` and `io.Copy(` found one-way copies only (into a hash, a file or
  `io.Discard`) and one `CloseWrite` in `src/p2p/sync.go`, a single half-close in a sync
  protocol, not a copy loop. Nothing to fold in.
- `src/internal/loopback` has `Host` and `Addr`. `Addr` accepts an address with no port,
  so the config check splits the target first and uses `Host`; the dial check uses
  `Addr` on the resolved `ip:port`.
- PR #112 (`feat/egress-connect-allowlist`, open on 2026-11-30) adds a CONNECT gate in
  `src/egress/gate.go` with its own `gate.splice` and `gate.pipe` (deadlines and
  half-close). It is not merged, so this package does not depend on it or copy it.

### Decided

1. One socket per mapped port and no socket for any other port. Firecracker resets a guest
   connection to a port with no socket, so the allow list is the set of files.
2. Targets must be loopback, checked twice: by name or IP at `Start`, and at the socket
   after resolution. The forwarder is a bridge to local services, never a way out.
3. Defaults match the CONNECT gate's (64 connections, 5 minutes idle, 10 seconds to dial),
   so the two pieces of the egress path behave alike.
4. A stale socket is replaced only after a connect to it fails. A live one belongs to
   someone else (another forwarder for the same VM) and is refused.
5. The idle timer is one `time.AfterFunc` per connection that re-arms itself from an atomic
   last-read time, instead of a read deadline per call: one timer, no reset per read, and
   it also ends a write that blocks forever.
6. `Close` blocks until every goroutine has returned, as `egress.Server.Close` does, so a
   caller can tear down the VM's directory right after it.
7. The directory check (owner and no group or other write) is what keeps another user from
   swapping a socket between bind and chmod. A 0700 directory also keeps them from
   connecting in that moment. Chunk 2 replaces this rule: it allowed a 0755 directory,
   which let others connect in that moment.

### Built (2026-11-30)

- `src/vsock/doc.go`: the package comment.
- `src/vsock/forward.go`: `Config`, `Start`, `Forwarder.Paths`, `Forwarder.Close`,
  `PortPath`, the checks, the listener and the per-connection forward.
- `src/vsock/splice.go`: `splice`, the one copy loop.
- `src/vsock/dial.go`: `Dial` and the handshake.
- `src/vsock/forward_test.go`: the tests below.

### Proof (2026-11-30)

`go test -race -count=3 ./src/vsock` passes on macOS (arm64). The same tests, built with
`GOOS=linux GOARCH=amd64 go test -c`, pass three times on a Linux x86_64 host. Every test
uses a short directory under `/tmp`, because `t.TempDir` on macOS is too long for a socket
path.

- `TestForwardReachesAnHTTPServer`: an HTTP client that dials `<uds>_52` posts 300 KB to an
  `httptest` server on 127.0.0.1 and reads it back. The socket is a socket with mode 0600.
  The log has the port, the target, `decision`, `bytes_up` and `bytes_down`, and no byte of
  the payload.
- `TestHalfCloseLetsTheReplyFinish`: a client writes 100 KB, half-closes, and still reads
  all 100 KB back from an echo server.
- `TestUnmappedPortHasNoSocket`: no file for port 53, and none at `uds_path` itself.
- `TestStartRefuses`: no path, no ports, `192.0.2.1:80`, `example.com:443`, `:80`, a bare
  `127.0.0.1`, port 0, a reserved port, `0xFFFFFFFF`, a 120 byte name, a missing directory,
  a 0777 directory. Nothing is left in the directory.
- `TestStaleSocketIsReplaced`: a socket file with no listener is replaced and forwards.
- `TestOtherFilesAreRefused`: a regular file at a port's path is refused and kept, and the
  port bound before it is removed; a socket a running forwarder holds is refused as in use
  and keeps working.
- `TestConnectionCap`: with `MaxConns: 2`, two connections forward, a third is closed at
  once, and a new one forwards after one of the first closes.
- `TestIdleTimeout`: with 300 ms, a connection that moves a byte every 100 ms stays open
  for 800 ms, and a quiet one is closed in that time.
- `TestCloseCleansUp`: for `Close` (called twice) and for the end of the context, an open
  connection is closed, both socket files are gone and the goroutine count returns to where
  it was before `Start`.
- `TestDialHandshake`: against a fake listener, `OK 1073741824\n` followed at once by guest
  bytes gives a conn that starts at the guest bytes; a close with no reply, a reply that is
  not `OK <port>` and a missing socket are errors.
- The half-close and idle tests were checked to fail on purpose: with `splice` closing both
  ends at the first end of file, `TestHalfCloseLetsTheReplyFinish` fails; with the idle
  timer never closing, `TestIdleTimeout` fails.
- `GOOS=windows go build ./src/vsock` and `GOOS=linux go build ./src/vsock` build.
  `mise run lint` reports no issue and `mise run test` passes.

### Not done

- The guest side: an agent in the VM that dials host CID 2 on the mapped ports (for
  example a small proxy behind `HTTPS_PROXY`, or the CLI's base URL pointed at a local
  relay).
- Launching Firecracker: the VM config with `uds_path`, the kernel and root file system,
  the jailer.
- Wiring into an agent run: one forwarder per run, with the Route and the gate as its
  targets, closed when the run ends.
- One splice for both packages. `vsock.splice` (`src/vsock/splice.go`) and the gate's
  `gate.splice`/`gate.pipe` (`src/egress/gate.go`, PR #112) do the same job. Once #112 is
  merged they should become one helper (for example in `src/internal`), with the idle
  timeout as a parameter.

Ownership under the jailer, listed here at first, is built in chunk 2.

## Chunk 2 (2026-11-30)

### Asked (2026-11-30)

Review of the draft PR found three holes:

1. Under the Firecracker jailer, Firecracker runs as another uid and gid and cannot connect to
   a 0600 socket owned by the forwarder's user. Add a group option (a numeric gid, 0 meaning
   owner only) that gives the sockets 0660 to that group and nothing broader, and decide how
   the jail reaches `<uds_path>_PORT` inside its chroot.
2. Between bind and chmod a socket has the mode the umask gives it. Close that window without
   touching the umask: the directory gives others no access; with a group it is this user's,
   has that group and no group write; without a group it gives the group no access.
3. CI's `secrets` job fails on the pull request.

### Found

Firecracker's jailer (`docs/jailer.md`, last changed 2026-11-09 in commit `f7d5d33c`, read
2026-11-30):

- "`--uid` and `--gid` specify the uid and gid the jailer switches to as it execs" Firecracker.
- It creates `<chroot_base>/<exec_file_name>/<id>/root`, called `<chroot_dir>`. "Nothing is
  done if the path already exists".
- It changes the ownership of `<chroot_dir>` (not recursively) to `<uid>:<gid>` "so that
  Firecracker can create its API socket there", then drops privileges to that uid and gid.
- Paths in the Firecracker config "must be valid relative to a jailed Firecracker".
- Inputs, "including ... any resources placed inside the jail root directory", are trusted;
  "It is the operator's responsibility to ensure that these paths and their parent
  directories have appropriate ownership and permissions".

Firecracker's vsock document (`docs/vsock.md`, last changed 2026-11-24 in commit `454a9e84`,
read 2026-11-30): "Once the microvm is started, Firecracker will create and start listening on
the AF_UNIX socket at `uds_path`", and a guest connection to port 52 "will get forwarded to
`./v.sock_52`", next to `uds_path`.

So the jailed Firecracker, as the jail's uid and gid, needs to create `uds_path` in the same
directory where the forwarder's `<uds_path>_PORT` sockets live, and to connect to them. The
jail's uid owns `<chroot_dir>`, so it can rename or replace anything directly in it,
including a directory the forwarder checked.

The window: chunk 1 accepted a directory that others may enter (for example 0755). Between
`bind` and `chmod` the socket has mode 0777 minus the umask, so another user could connect in
that moment. Chunk 1's own test used a 0755 directory without noticing.

The `secrets` job: `mise run secrets` ran `gitleaks git .`, which scans every ref the checkout
has. CI checks out with `fetch-depth: 0`, which fetches every branch, so the job scanned other
open branches too. The finding was the sample `Sec-WebSocket-Key` from RFC 6455 in a test on
another branch (a false positive), in a commit that is reachable neither from `main` nor from
this branch. This branch and its merge with `main` scan clean.

### Decided

1. `Config.Group` is a gid. 0 keeps chunk 1's 0600. A gid makes each socket 0660 with that
   group, and nothing broader. Under the jailer it is the `--gid` given to the jailer, and it
   should be a group only the jail uses, because every member can reach the mapped ports.
   This user must be a member of it, or root, to give sockets to it.
2. The directory rules, checked on an open descriptor of the directory: it belongs to this
   user and gives others no access. Without `Group` it gives its group no access either. With
   `Group` it has that group and lets the group enter it. Together these close the window:
   until the chmod, only this user, and the group when one is set, can reach the socket.
3. With `Group`, group write is allowed only with the sticky bit (01770). This is a
   deliberate step past the request's "no group write": Firecracker must create `uds_path` in
   the same directory as the forwarder's sockets, so a jailed Firecracker needs write access
   there. With the sticky bit set, only a file's owner, the directory's owner or root may
   remove or rename an entry, so the jail can add `uds_path` but cannot touch the
   forwarder's sockets. A group-writable directory without the sticky bit is refused.
4. The jail layout (`Config.Chroot`): the operator, as root, creates the socket directory
   directly in `<chroot_dir>`, for example `<chroot_dir>/vsock`, owned by the forwarder's
   user, with group `Group` and mode 01770. Firecracker's `uds_path` is then
   `/vsock/v.sock` inside the jail (the jail sees `<chroot_dir>` as `/`), and the forwarder's
   `UDSPath` is `<chroot_dir>/vsock/v.sock` on the host. With `Chroot` set, `Start` checks
   that the directory's parent is `Chroot` itself (by device and inode), that `Chroot` has
   group `Group` as the jailer leaves it, and that the directory has mode 01770.
5. Everything after the check goes through the directory's descriptor, because the jail's
   uid owns `<chroot_dir>` and can swap the directory for a link between the check and any
   later use of its path. Stale sockets are examined with `fstatat` and removed with
   `unlinkat`; sockets are chowned with `fchownat` and chmodded with `fchmodat`; `Close`
   removes its sockets with `unlinkat` instead of letting the listener remove them by path.
   The bind itself has no descriptor-relative call in Go, so on Linux it goes through
   `/proc/self/fd/N/<name>`, which reaches the checked directory whatever its path names now.
   On systems without that, the bind goes by path and `Start` fails if the path stops naming
   the checked directory just before or just after the bind.
6. `Chroot` needs `/proc/self/fd`, so it is refused off Linux. Firecracker runs only on
   Linux, so this costs nothing real; outside a jail the path check of decision 5 suffices,
   because only this user can change a directory it owns that its parent protects.
7. The `secrets` failure came from another branch's history, not this one. `main` now has
   an allow rule for the RFC 6455 sample key (#115), and this branch has it through a
   merge of `main`. Scoping the scan to the history behind `HEAD` is its own pull request
   (#118, RFC 0015), so this branch does not change `mise.toml`.

### Built (2026-11-30)

- `src/vsock/forward.go`: `Config.Group` and `Config.Chroot`; `Start` opens the directory with
  `O_DIRECTORY|O_NOFOLLOW` and checks it (`checkDir`), finds the `/proc/self/fd` path for it
  (`entryDir`), and binds each port through it (`listen`). `sameDir` is the path check for
  systems without `/proc`. `Close` removes the sockets with `unlinkat` and closes the
  descriptor. The package now uses `golang.org/x/sys/unix`, already a dependency of the
  module.
- `src/vsock/dir_test.go`: the directory rules, the jail layout, the swap tests, and a test
  that runs a child as another uid.

### Proof (2026-11-30)

- macOS (arm64): `go test -race -count=1 ./src/vsock/` passes. The test that runs a child as
  another uid skips (it needs root on Linux); the jail layout test checks that `Chroot` is
  refused off Linux.
- A Linux x86_64 host, with a cross-built test binary: every test passes as a normal user
  and as root. As root, `TestJailUserConnects` runs a child as uid 65534 with the jail's
  gid: it connects and round-trips, creates `uds_path` next to the forwarder's sockets,
  and cannot remove or rename them. The same child with another gid gets "permission denied" on connect.
- CI runs the tests as root from a build cache only root may enter, so the child could not
  start there ("fork/exec ...: permission denied"). The test now copies its binary to a
  directory the jail's uid may enter; run from a 0700 directory as root on the Linux host,
  the old test fails that way and the new one passes.
- Each fix was checked to fail without it, on both systems unless noted:
  - The old directory rule (no group or other write) back in place: the `TestDirectoryLayout`
    cases for 0750, 0710, 0701 and 0704 without `Group` fail.
  - No chown and mode 0600 with `Group`: the accepted `Group` cases and the jail layout fail;
    on Linux as root `TestJailUserConnects` fails ("the jail's gid could not use the port").
  - `Close` removing by path: `TestCloseRemovesOnlyItsOwnSockets` fails on macOS (it removes
    the decoy's file). On Linux it passes even so, because the socket was bound through
    `/proc`, which is a second guard.
  - No `/proc` bind and no path check: `TestBindStaysInTheCheckedDirectory` fails on both;
    on Linux as root the jail layout and `TestJailUserConnects` fail too.
- `go vet`, `gofmt -l` and `golangci-lint` report nothing. The package builds for Linux,
  macOS, FreeBSD, OpenBSD, NetBSD, DragonFly, Solaris, illumos, AIX, Android and Windows.
- `mise run secrets` and `gitleaks git --log-opts="origin/main..HEAD"` report no leaks.

### Not done (2026-11-30)

- One splice for both packages. PR #112 was merged into `main` on 2026-11-30, and this
  branch has it through a merge of `main`, so `vsock.splice` (`src/vsock/splice.go`) and
  `gate.splice`/`gate.pipe` (`src/egress/gate.go`) now sit side by side. Folding them into
  one helper is still a separate change; it is the only duplicate found in chunk 2.
- The launcher that creates `<chroot_dir>/vsock` before the jailer starts, with the guest
  side and the wiring listed in chunk 1.

## Chunk 3 (2026-11-30)

### Asked (2026-11-30)

A security review of the draft PR at `88a094b` found seven problems. Each must be closed in
this PR with a test that fails on `88a094b` and passes after:

- A. Off Linux with `Group`, the chown and the chmod after the bind could follow a symlink
  planted at the socket's name.
- B. The stale-socket probe connected by path, so it could follow a symlink to another
  socket, and it would probe and remove a socket of another user's.
- 3. `Dial` connected to `uds_path` by path, following symlinks, in a directory the jail
  can write.
- 4. A guest could fill the log: every connection over the cap and every failed dial wrote
  one warning.
- 5. When the path check after the bind failed, the socket the bind made stayed behind.
- 6. The length check measured the host path, not the path that is bound (on Linux,
  through `/proc/self/fd/N`) or the path Firecracker connects to inside the jail.
- 7. This RFC had two sections named "Chunk 2".

### Found

- `golang.org/x/sys` v0.50.0 (the module's version, read 2026-11-30), `unix/syscall_linux.go`:
  `Fchmodat` with flags calls `fchmodat2`; when that returns `ENOSYS` and the flags are
  `AT_SYMLINK_NOFOLLOW` or `AT_EMPTY_PATH` it returns `EOPNOTSUPP`. `fchmodat2` came in
  Linux 6.6 (October 2023, `fchmodat2(2)`). The plain `fchmodat` syscall has no flags
  argument and always follows a symlink. macOS and the BSDs take `AT_SYMLINK_NOFOLLOW`
  in `fchmodat` directly.
- The sticky bit on a directory (`unlink(2)`, `rename(2)`; POSIX `unlink`, read
  2026-11-30): an entry can be removed or renamed only by its owner, the directory's
  owner, or a privileged process. So in the forwarder's 01770 directory, a socket of this
  user's at a name stays that socket until this user or root removes it.
- `open(2)` (Linux man-pages 6.9, read 2026-11-30): `O_PATH|O_NOFOLLOW` on a symlink opens
  the link itself, and `fstat` on it reports a link. A socket opened with `O_PATH` can be
  reached through `/proc/self/fd/N`; a `connect` to that path reaches the socket the
  descriptor holds, with no lookup of the original name.
- A hard link to another user's socket has that user's owner, but a hard link to a socket
  of this user's elsewhere is still this user's. Refusing a link count above one closes
  that case too.
- In the repository, `src/identity` holds a per-second limiter with a suppressed count
  inside its journal type. It is not separable from that type, so it could not be reused
  here.

### Decided

- A, 5. After the bind, and after the second path check, `fstatat` without following
  links must find a socket of this user's with one link at the name before the chown and
  the chmod. Only this user can create one, so it is the socket just bound. The chmod
  passes `AT_SYMLINK_NOFOLLOW` and, on a kernel older than 6.6, runs without it; the
  check just before makes that safe (see the Design). When the second path check fails,
  the socket at the name in the checked directory is removed if it is this user's.
- B. The probe and the removal touch only a socket of this user's with one link. On
  Linux the probe pins the entry with `O_PATH|O_NOFOLLOW`, checks device and inode, and
  connects through `/proc/self/fd/M`. Elsewhere it checks the directory and the entry by
  `lstat` and connects by path. The removal happens only if the entry is still the one
  probed.
- 3. `Dial` opens the directory and the socket with `O_PATH|O_NOFOLLOW` on Linux and
  connects through `/proc/self/fd`; elsewhere it checks both with `lstat`. The race that is
  left off Linux is written in the Design ("What the jail can still race"); it does not
  exist where Firecracker runs. `Chroot` stays Linux-only.
- 4. A small `throttle` (one line per second per kind, with a count of the lines held
  back) gates the two warnings. The log level and the fields stay the same, with a new
  `suppressed` field.
- 6. `check` measures the path Firecracker uses; `listen` measures the path it binds.
- 7. The second "Chunk 2" was a stale copy of the first and was removed; this section is
  chunk 3.

### Built (2026-11-30)

- `src/vsock/forward.go`: `notSocket`, `notOwnSocket`, `ownSocket`, `removeOwn`,
  `chmodEntry`; `listen`, `clearStale` and `probe` as described; `fits` and the new
  measure in `check`; the two `throttle` fields on `Forwarder`; test hooks
  (`testHookAfterBind`, `testHookBeforeProbe`, `testByPath`) that are nil or false outside
  tests.
- `src/vsock/socket_linux.go` and `src/vsock/socket_other.go`: `pinSocket`, `procFD` and
  `dialSocket` per system.
- `src/vsock/throttle.go`: the per-second throttle.
- `src/vsock/dial.go`: `Dial` uses `dialSocket`.
- Tests: `TestChmodReachesOnlyTheBoundSocket` (A), `TestStaleProbeFollowsNoLink` and
  `TestStaleSocketOfAnotherUserIsKept` (B), `TestDialFollowsNoLink` (3),
  `TestWarningsAreRateLimited` (4), `TestFailedCheckAfterBindRemovesTheSocket` (5),
  `TestChrootPathIsMeasuredWhereItIsUsed` (6).

### Proof (2026-11-30)

Every new test was run against the code of `88a094b` with only the test hooks added, on
macOS (arm64) and on a Linux x86_64 host (kernel 6.14) as a normal user and as root:

- A: "the link's target was changed: -rw-rw----" (the chmod went through a planted link
  to a file outside the directory).
- B: "the probe connected through the link to another socket (1 times)"; as root on Linux,
  "Start replaced another user's socket".
- 3: "Dial through a symlink / hard link / directory symlink succeeded" for all three, and
  the other socket was reached 3 times.
- 4: "51 lines with 0 suppressed" for both the cap and the failed dial.
- 5: "the refused bind left its socket".
- 6: a valid jail layout was refused: the host path is 133 bytes on macOS (limit 103) and
  134 on Linux (limit 107), although the path inside the jail is short.

With the fix, `go test -race -count=1 ./src/vsock` passes on macOS, and the cross-built
test binary passes every test on the Linux host as a normal user and as root, including
`TestJailUserConnects` and `TestStaleSocketOfAnotherUserIsKept`. The chmod with
`AT_SYMLINK_NOFOLLOW` goes through `fchmodat2` there. The fallback for kernels older than
6.6 was not run on such a kernel.

### Not done (2026-11-30)

- The duplicates named in chunk 2 stay for their own change: `vsock.splice` and
  `gate.splice`/`gate.pipe` (`src/egress/gate.go`), and the slot, `track`, `untrack` and
  close-all pattern that `Forwarder` repeats from `gate.go`. The new `throttle` and the
  limiter inside `src/identity`'s journal are a third pair.
- The launcher and the guest side listed in chunk 1.

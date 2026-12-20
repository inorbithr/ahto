---
kind: rfc
number: 37
title: A signed snapshot of what a node uses, for the proof page
status: draft
date: 2026-12-01
public: false
summary: "A running `ahto serve` can answer one snapshot of what it uses: CPU, memory and disk, for the process and for the machine, measured over a short window and never estimated. The node signs the exact bytes with its key in its default network, over a domain prefix of its own. The operator writes the snapshot to a file with `ahto node stats -json`, and the site's proof page reads that file, as it reads the bench file. No public endpoint serves it: the RPC has P2PService's access rules. A field the platform cannot measure is left out, never zero. The signature proves the numbers are unchanged since that node signed them, not that the machine measured honestly. Docs only until this RFC is reviewed."
---

# A signed snapshot of what a node uses, for the proof page

## Asked (2026-12-01)

The site's proof page shows what ahto costs and how fast it answers, from the bench file. It
should also show what a node uses to run: CPU, memory and disk. The scope agreed for this RFC:
a small RFC first, docs only; a signed per-node snapshot; read by the proof page; no code until
the RFC is reviewed.

## What exists (read 2026-12-01, main at 588135c)

- **No resource numbers anywhere.** `BaseService.GetInfo` answers the version, commit, Go
  version, OS, architecture, start time, listen address and surfaces. `WatchStatus` streams the
  same. Nothing reports CPU, memory or disk, and nothing named StatsService or `/v1/stats`
  exists.
- **`src/perf`** reads `runtime/metrics` for the allocations of a span. It is for benchmarks,
  not for a running node.
- **The proof page reads a file, not a node.** `bench history report -json` writes
  `ahto.bench.history/v1`, and a bench run redirects it straight to the site's
  `bench/latest.json` ([RFC 0031](0031-a-history-benchmark-against-plain-git.md), "The site's file"). No script sits in
  between, and the site never calls a node.
- **The node key.** Each network has its own ed25519 node key (`p2p.LoadKey`,
  `p2p.Ed25519`). `ahto ui` signs a sign-in challenge with the default network's key
  (`cli/ui.go`, `nodeKey`; `identity.SignKeyChallenge`), and an invite signs over its own domain
  prefix, `ahto/p2p-invite/v1` ([RFC 0034](0034-organizations-on-a-node.md)), so one signature
  cannot pass for another.
- **Access rules to copy.** P2PService shows addresses and peer IDs, so with sign-in on only an
  admin may call it, with sign-in off only a caller on loopback, and a public gateway without
  sign-in does not serve it (`docs/p2p.md`). DebugService refuses every call on a public gateway
  or one that takes remote clients.
- **Where ahto stores data.** `lake.dir`, `tasks.path`, `runs.path` and `debug.path`, all under
  ahto's data folder by default (`docs/configuration.md`).
- **Dependencies.** `golang.org/x/sys` is already a direct dependency (`Getrusage`, `Statfs`,
  `Sysctl`). `prometheus/procfs` is only indirect. There is no gopsutil.

## Decision

1. **One document, `ahto.node.stats/v1`, made by the running `ahto serve`.** Only the serving
   process has the numbers that matter; a CLI process measuring itself would report its own
   start-up. The CLI asks the gateway on the same machine and writes what it answers.
2. **The proof page reads a file**, the same way as the bench: `ahto node stats -json >
   stats/latest.json` on the node, then the site reads it at build. No node serves stats to the
   public, and the site never calls a node.
3. **The node signs the exact bytes it sends**, with its key in its default network (the key
   `ahto ui` already uses), over the domain prefix `ahto/node-stats/v1`. The document carries
   the signed body as a string, so no reader has to rebuild canonical JSON to check it.
4. **Measured or absent.** Every number comes from the OS or the Go runtime at the time in the
   document. A field the platform cannot measure is left out, never zero, never estimated, and
   never a placeholder. The site shows "not measured on this OS" for it.
5. **No new dependency.** `golang.org/x/sys` and the standard library cover Linux and macOS.
   Other platforms answer the fields they can and leave the rest out.

The trade-off: a file read at build time is not live. The proof page shows when it was
measured. A live public endpoint would show more, and would also tell anyone the size, load and
free disk of the machine. That is not worth it for a page of evidence.

No protocol between nodes changes, so by [RFC 0036](0036-formal-specs-for-protocols.md) this
RFC needs no TLA+ spec.

## Design

### The RPC

`GetNodeStats` on DebugService, REST `GET /v1/debug/node/stats`, read only. Its access is
P2PService's, not DebugService's looser rule:

- with sign-in on, only an admin; a member gets `PERMISSION_DENIED`;
- with sign-in off, only a caller on loopback;
- a gateway with `public: true` or `protocol.allow_remote` and no sign-in does not serve it, and
  `GetInfo` names it in `denied_rpcs`.

Input: `window_seconds`, 10 by default, from 1 to 60. The call reads the counters, waits the
window, reads them again, and answers. A second call while one waits shares that wait instead
of starting another.

### The document

```json
{
  "schema": "ahto.node.stats/v1",
  "body": "{\"measured_at\":\"2026-12-01T15:00:00Z\",...}",
  "fingerprint": "9f2c...",
  "key": "01...",
  "signature": "base64..."
}
```

`key` is the node's log key in hex (`p2p.KeyV2`), the same form the sign-in credential uses.
`signature` is the ed25519 signature over SHA-256 of `ahto/node-stats/v1\n` followed by the
bytes of `body`. The document names no network and no peer ID: `verify` derives the peer ID
from `key` when it needs one, and the fingerprint is the network's public check value. `body`
is JSON:

| Field | What it is | Source |
|---|---|---|
| `measured_at`, `window_seconds` | the end of the window, UTC to the second, and its length | clock |
| `build` | `version`, `commit`, `go_version`, `os`, `arch`, `started_at` | what `GetInfo` answers |
| `cpu.logical` | logical CPUs | `runtime.NumCPU` |
| `cpu.process_seconds` | user and system CPU seconds of `ahto serve` since it started | `Getrusage` |
| `cpu.process_cores` | CPU the process used over the window, in cores (1.0 is one core busy) | two `Getrusage` reads |
| `cpu.load_1m` | the machine's one-minute load average | `/proc/loadavg`, `vm.loadavg` |
| `memory.go_bytes` | memory the Go runtime holds from the OS | `runtime/metrics`, `/memory/classes/total:bytes` |
| `memory.heap_live_bytes` | live heap | `runtime/metrics` |
| `memory.peak_rss_bytes` | the process's peak resident memory (KiB on Linux, bytes on macOS, sent as bytes) | `Getrusage` |
| `memory.machine_bytes` | the machine's memory | `/proc/meminfo`, `hw.memsize` |
| `memory.machine_available_bytes` | memory free for new work; Linux only | `/proc/meminfo` `MemAvailable` |
| `disk.stores` | bytes on disk per store, by fixed name: `lake`, `tasks`, `runs`, `debug` | a walk of each store |
| `disk.filesystem_bytes`, `disk.filesystem_free_bytes` | the size and free space of the filesystem that holds `lake.dir` | `Statfs` |

No path, host name, user name, address or repository name goes into the body: stores are named
by their setting, not their folder. The walk of a store stops after 2 s and that store is left
out; the answer says which stores timed out.

### The command

- `ahto node stats` prints the snapshot as a table; `--json` prints the document;
  `--window 10s` sets the window. It calls the gateway on the same machine, the way `ahto ui`
  does.
- `ahto node stats verify <file>` checks the schema, the domain prefix and the signature, and
  prints the fingerprint and the peer ID it derives from the key. With `--fingerprint`, it also refuses a document
  from another network. On a node in that network, it also checks that the key is a live member
  of the membership log at `measured_at`.

### What the proof page shows

The site's repository builds this, not this one. It reads `stats/latest.json`, checks the
signature at build, and fails the build if the check fails. It publishes the measured time, the
build, each field it found, the network's fingerprint and "signature checked at build". It
never publishes the file itself, the key or a peer ID: P2PService shows a peer ID only to an
admin or loopback, and a public page should not undo that. An absent field reads "not measured on this OS". Over 30 days
old, it says how old. The demo's operator writes the file; nobody else deploys there.

## Chunks, each with its grouped tests

1. **The snapshot and the RPC.** Proto on DebugService, a small `src/nodestats` package, the
   access rules. Tests: the access table (admin, member, loopback, remote, public); a snapshot on
   the test machine has every field its OS supports and none it does not; a body changed by one
   byte fails the check; a signature over the invite prefix fails; the window is clamped; two
   calls at once share one wait; no path or host name appears in the body; the document
  carries no network name and no peer ID.
2. **`ahto node stats` and `verify`, and the docs.** A section in `docs/debugger.md` and the
   document's schema. Tests: the command against a real `serve` on port 0 writes a document that
   `verify` accepts; `verify` refuses a changed body, another fingerprint and another schema.
3. **The proof page** (the site's repository): it reads the file and checks it at build.

## Built: chunk 1 (2026-12-01)

- **What landed.** `GetNodeStats` on DebugService and `GET /v1/debug/node/stats`, the
  `src/nodestats` package (Linux, macOS, and a fallback that leaves out what it cannot read),
  and the access rules above. Every chunk 1 test in the list is in the PR, plus the full access
  table through a real gateway with sign-in on and off.
- **Where it differs from the text above.**
  - The fingerprint is the bare hex that `p2p` already answers for a network, with no `sha256:`
    prefix, so it matches what every other surface shows.
  - A node with no network key answers `UNAVAILABLE` (HTTP 503), and so does a gateway with no
    p2p server (`serve --stdio`, `mcp-tools`).
  - Which stores timed out is `disk.timed_out`, inside the signed body, so a reader cannot be
    told a smaller list than the node measured.
  - A store that is one file (not a folder) is measured with one `stat`, not walked.
- **An access-control change.** With sign-in on, a public or remote gateway used to deny
  DebugService with the glob `debug.*`. It now denies each DebugService method by name except
  `GetNodeStats`, which the admin-only rule guards instead. DebugService has no streaming
  methods, so no method escapes the list; a test lists them.
- **Duplicates found, left for their own change.** Domain-prefixed signing existed in three
  places (the invite, the sign-in challenge and this snapshot); the fold below joins two of them.
  `src/perf` reads `runtime/metrics` with an unexported helper; `nodestats` reads its two
  metrics directly rather than export it.

## Built: one domain signer (2026-12-01)

- **What landed.** `p2p.SignDomain(k, domain, msg)` signs SHA-256 of the domain followed by the
  message with any log key (ed25519, P-256, ML-DSA-65), through the same `sign` the membership
  log uses. `p2p.VerifyDomain` and `p2p.DomainDigest` go with it. The snapshot's `Build` and
  `Verify`, `identity.SignKeyChallenge` and the sign-in verifier now call them. No signature
  changes: a test pins one ed25519 signature made the old way.
- **A bug it fixed.** `SignKeyChallenge` with a P-256 device key answered an ASN.1 (DER)
  signature, which the verifier refuses, so such a key could not sign in through it. It now
  answers `r || s` with the low `s`, as the log does. The new test fails on the old code.
- **The seven domains**, and why five stay where they are:

  | Domain | Where | Through `SignDomain` |
  |---|---|---|
  | `ahto/signin/v2\n` | `identity.SignContext` | yes |
  | `ahto/node-stats/v1\n` | `nodestats.Domain` | yes |
  | `ahto/p2p-invite/v1\n` | `cli` invite | no: raw ed25519 over the bytes with the CA key, not a digest |
  | `ahto/members/v1\n` | `p2p` log v1 | no: part of the log's stored format |
  | `ahto/members/v2\x00` | `p2p` log v2 | no: part of the log's stored format |
  | `ahto/person/v1\n` | `identity` invites | no: a hash, never signed |
  | `ahto-poc` | `identity.PossessionContext` | no: only verified here; the browser signs it |

- **The guard.** A test in `cli` lists all seven and fails if one equals or begins another, so a
  message signed under one domain cannot pass under another. `p2p` pins its two unexported log
  domains so that list cannot drift.

## Built: chunk 2 (2026-12-01)

- **What landed.** `ahto node stats` asks the gateway on this machine for `GetNodeStats`, checks
  the answer with `nodestats.Verify` like any saved file, and prints a table or, with `--json`,
  the signed document. `--window` takes whole seconds from 1 to 60; anything else is refused
  before the call. A field the OS cannot measure prints as "not measured", a store walk that
  stopped prints as "timed out".
- **Sign-in.** The command asks over loopback with no session first. Only a 401 makes it sign in
  as the node's owner, the way `ahto ui` does; a 503 (no key, no p2p server) is shown as the
  handler's own message. `callProto` now returns a typed `gatewayError` with the status, so the
  fallback reads the status instead of matching text.
- **`ahto node stats verify <file|->`** checks the schema, the domain and the signature, and prints
  `signature`, `fingerprint`, `peer` (derived from an ed25519 key; other key types print none)
  and `measured_at`. `--fingerprint` refuses a document from another network, ignoring case.
  Standard input is read up to 1 MiB.
- **Reuse, not copies.** The table formats bytes with `perf.ByteSize` (exported for this) rather
  than a second formatter, and the command verifies with `nodestats.Verify` rather than its own
  check.
- **Docs.** `docs/debugger.md` has a "Node stats" section (the document, who can ask, what
  verify proves and what it does not); `docs/commands.md` lists the command.
- **Deferred.** The live-member check (on a node in the same network, refuse a key that was not
  a member of the log at `measured_at`) is not built: it needs the log's history by time, which
  the CLI cannot read without a running node. It comes with chunk 3 or its own change.
- **Proof.** Grouped CLI tests through a real gateway, with sign-in on and off; five mutations
  (the 401 condition, the fingerprint compare, skipping `Verify`, fractional windows, `keyPeer`
  answering none) each fail them.

## Risks

- **A signature is not honesty.** It proves the bytes are unchanged since the holder of that
  key signed them. An operator who runs a changed binary can sign anything. The proof page says
  "signed by this node", never "verified usage". Proving honest measurement needs attested
  hardware, which is not in this plan.
- **The numbers describe the machine.** Size, load and free disk help an attacker size a
  target. Only an admin or loopback can read them, and the operator chooses to publish the
  file. Nothing names the host, its paths or its addresses.
- **One key, two uses.** The node key also signs sign-in challenges and log entries. The domain
  prefix keeps a stats signature from passing as either, and chunk 1 tests that.
- **Platforms differ.** Linux and macOS report peak memory in different units, and macOS has no
  `MemAvailable`. The units are fixed in the code and tested; the missing field is left out.
- **The disk walk costs time** on a large lake. It runs only when asked, and stops at 2 s per
  store.
- **A stale file.** The page shows how old the snapshot is.
- **Identity on a public page.** The key identifies the node, and a peer ID follows from it.
  The page shows neither, only the fingerprint and the check result, so a reader trusts the
  site's build check instead of checking the signature themselves. Publishing the key so
  anyone can check it would be a separate decision, with its own review.

## Built: verify checks membership at measured_at (issue 287)

**Asked.** `ahto node stats verify` proved the signature but not that the key belonged to a
live member of the network when the figures were measured. Issue 287 asked for a membership
query by time, `verify` using it when a node is reachable, and a plain statement when none
is.

**Found (2026-12-02).**
- Membership lives in two logs. The v1 `Log` holds hash-chained entries with a time each. The
  v2 `LogV2` is what identity networks (`authority.member`) use, with entry times that never go
  back. `Log.Members()` and `Snapshot.Admits` answered only "now".
- For an identity network `GetSelf` and `ListNetworks` gave no fingerprint, because only the v1
  log reported one, while the stats document carries the v2 genesis hash. A fingerprint match
  needs both to agree.
- Open draft PR 335 adds `ListMembers` and `WatchPeers`, both about now.

**Decided.**
- Replay the held entries up to the time, with the same apply the live view uses, instead of a
  second reader: `Log.MemberAt` (v1) and `LogV2.SnapshotAt` with `Snapshot.AdmitsAt` (v2).
  Entries were verified when they came in, so the replay checks no signature. Expiry is judged
  against the asked time, not the clock.
- One new read-only RPC, `GetMemberAt` (`GET /v1/p2p/networks/{network}/members/{peer_id}/at`),
  admin only like the rest of P2PService. It has its own messages and defines no `Member`, so
  it does not clash with 335. If `ListMembers` later wants a time, it can take the same `at`.
- `verify` refuses on an answer from the log (never named, revoked, or expired by then). With
  no node reachable, no node in that network, or an error from the node, it keeps its old
  answer and prints `membership:  not checked (reason)`, so a reader never mistakes a skipped
  check for a passed one. The gateway is the one on this machine (`--listen`), reached the same
  way `node stats` reaches it.
- `Node.Self().Fingerprint` now falls back to the v2 genesis hash (`LogV2.Fingerprint`, which
  the identity service uses too), so `ListNetworks` names identity networks and verify can find
  the network by the document's fingerprint.

**Built.** The RPC and messages, `Log.MemberAt`, `LogV2.SnapshotAt`, `Snapshot.AdmitsAt`,
`Node.LogV2`, the `verify` check, and tests: a key revoked before `measured_at` is refused, a
key live then and revoked later verifies, a key measured after its revoke or before its admit
is refused, a key the log never named is refused, and with no node reachable `verify` says
membership was not checked.

## Built: a member node keeps the identity log's genesis (2026-12-19, issue 1851 part 3)

**Asked.** `ahto p2p network` prints `sign-in fingerprint` on the node that founded the
network and said "not kept on this node" on a member, so a member could not show the
fingerprint a sign-in challenge names.

**Found.** The reader, `signInFingerprint` in `cli/p2p_members.go`, loads the genesis file
(`Settings.GenesisPath`, `<authority dir>/genesis`) that `ahto p2p ca init` writes on the
founder. A member never has that file: its identity log lives only in the authority group's
files (the raft store and the spill file under `<authority dir>/raft`), which a running
gateway holds open. The genesis is on the member, in the group's files, but no reader may
open them while the gateway runs, so the fix is on the write side.

**Decided.** One reader, one file, one format. When a member's log first holds an entry
(the genesis arrives by sync, through the group's FSM), `LogV2.KeepGenesis` writes the
genesis entry to `GenesisPath` in the log file form (one u32-framed entry: a log of one
entry, which `LoadLogV2` reads and whose `Fingerprint` is the hash of entry 0). The file is
written with `atomicfile` (temp plus rename) and only if it is absent. A file that already
starts with the same genesis is kept as it is (the founder's); one that starts with another
is refused with an error that names both, and is left untouched. Nothing on the wire
changes. `founding` reads the same file on a restart; a one-entry genesis on a member is
harmless there, because the group only commits a founding log whose head matches its own.

**Cost.** Once per log, not per entry: the `OnChange` hook costs one atomic load per
commit after the first, and the first publish starts one goroutine that reads entry 0,
reads the file once, and writes it at most once.

**Not proven live.** The sync is exercised by appending the founder's entries to a member
log (the call the FSM makes), not through a running two-node raft group.

**Follow-up (2026-12-19, issue 1878 items 1 and 2).** A genesis refused because another is on
disk is logged once per process (`sync.Once` in `keepGenesis`); the refusal already stopped the
hook (`KeepGenesis` answers true with the error), the once now also covers a failed read of
entry 0. `TestKeepGenesisLogsARefusedGenesisOnce` pins it. `TestMemberRestartKeepsGenesisAndFoundsNothing`
restarts a member that kept the genesis: `founding` opens no guardian and makes no guardian
directory, and the group commits nothing, because the group's log is longer than the one-entry
genesis (`Group.found` needs the log to be a prefix of the founding log); the founder's restart
is the control, where the group does commit. Item 3 (`ca` required on an `authority.member`
entry) is not built: `ahto p2p ca init` validates the config before the CA exists, so the
requirement would break the founding step; see the next section.

## A member entry without a ca warns at start (2026-12-20, issue 1878 item 3)

**Found.** `authorityMember` accepts `authority.member: true` with no `ca` (and no CA key on the node), so the log is built without a CA and the node trusts the first founding record it sees. `Validate` must keep accepting that entry, because `ahto p2p ca init` runs against it before the ca exists.

**Decided.** No change to `Validate`, and no refusal to start. `authorityMember` logs one warning per network at start when the CA it ends up with is empty (a node that holds the CA key derives it, so it does not warn). `ahto p2p network` has no warnings list, so no new surface is added. Study 0132.

## Not in this plan

- A public stats endpoint, a stream, or a history of snapshots over time.
- A Prometheus or OpenTelemetry metrics export.
- Per-repository or per-query costs; the bench reports cost per question.
- Windows numbers beyond what the standard library gives.
- Hardware attestation of the measurement.

## Fingerprint on a node with two logs (2026-12-19, issue 1851)

On an identity node that also holds a v1 log, the document's `fingerprint` is the invite and membership one (`Node.fingerprint`), the one ListNetworks answers and `--fingerprint` compares with, not the sign-in fingerprint. See ADR 0093 and study 0127.

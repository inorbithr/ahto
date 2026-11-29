---
kind: rfc
number: 13
title: "One content-addressed store and peer fetch, with a shared Go build cache first"
status: proposed
date: 2026-11-26
public: false
summary: "A local content-addressed store (src/cas) plus a signed action cache, shared between the members of one network over a libp2p stream, with a GOCACHEPROG helper as an ahto subcommand as its first client; peers fetch in one round trip with a manifest prefetch, and only members with the builder role may sign bindings."
---

## Problem

Asked (owner, 2026-11-26, study 0019 gaps 4 and 5): build machines on one network should share
Go build outputs, so a cold build costs about as much as a warm one. Study 0019 and the R&D
session's experiments 0001 to 0003 (all 2026-11-26) gave the evidence:

- A cold engine build takes 17.85 s, a warm one 0.54 s (0001, medians, n=5). The wall time is
  1.01 times the critical path, so more cores do not help; a cache hit does.
- 0002 (one Mac, the store on 127.0.0.1, delay injected per get, so no LAN claim): a cold build
  through the store takes 21% of a local cold build, byte-identical in all 25 builds. At 0, 2,
  10 and 20 ms of delay it is 12, 17, 40 and 63%: about 2,400 gets one after another, 908 MB.
  The link is never cached.
- 0002 security findings: go does not check the file at `DiskPath`; a hash check on bodies does
  not stop a poisoned action-to-output binding; a remote store is a code-injection path into the
  binary.
- 0003 (same setup): one round trip per get plus a prefetch from a manifest keyed by commit,
  platform, toolchain and flags keeps a cold build flat as delay grows.

  | Delay | Per-key gets (base) | One round trip + 32-wide prefetch | 128-wide |
  |---|---|---|---|
  | 2 ms | 3.37 s | 3.25 s | 3.11 s |
  | 10 ms | 8.93 s | 2.79 s | 3.51 s |
  | 20 ms | 14.72 s | 3.51 s | 2.91 s |

  The base is 4.4 times slower at 20 ms than at 2 ms, the prefetch 1.08 times. Every build has
  the same binary sha256, 0 verify failures. Cause: in-flight lookups are bounded by `-p`, and
  the base needs two round trips per get. Not checked: a real LAN, and prefetch waste when a
  build drifts from its manifest.

## What exists (read on main at 8f14aad, 2026-11-26)

| Cache | Where | Key | Eviction |
|---|---|---|---|
| Per-manifest answers | `src/source/source.go:220`, type `src/source/cache.go:37` | request string | LRU, 1024 |
| Kept answers | `src/source/source.go:116` | commit or snapshot key | LRU, 256 |
| Time-lapse pieces | `src/source/source.go:220`, `lapse_arrow.go:71` | lapse key | LRU, 16 |
| REST ETag | `src/source/cache.go:142` | sha256 of version, lake id, URI | none (HTTP validator) |
| Function output | `src/function/cache.go:41` | function, module sha256, input, args | none until Close, memory only |
| Builtin batches | `src/function/builtin.go:358` | request key | FIFO, 256 |
| File listing | `src/filelist/filelist.go:127` | sha256(repo, at)[:16] | newest 8 files |

- Most of these key on queries, not content. Only the file listing and function output caches
  are derived data keyed by inputs, so only they fold onto the store.
- Duplicates: two LRU types (`lru` in `src/source/cache.go`, `batchCache` in
  `src/function/builtin.go`) and three "sha256, hex, truncate" key helpers (`source/cache.go:142`,
  `filelist/filelist.go:127`, `function/run.go:365`). The R&D session is folding each pair into
  one, behaviour unchanged, as a branch for review.
- `src/p2p` (libp2p v0.52.0) runs TCP, optional QUIC, noise and tls, yamux, a connection gater,
  a resource manager and one stream protocol, `/ahto/<network>/members/1.0.0` (`sync.go:21`),
  that swaps a CA-signed membership log. Peer identity is the node key (`key.go`). There is no
  DHT, no bitswap and no content fetch.

## Design

### Two namespaces

- **Store (CAS):** a blob by `sha256(bytes)`, written once. A reader always hashes what it reads.
- **Action cache:** `actionID -> outputID` plus size, time and signer. It is a claim, not a fact,
  so it is signed. Bazel's remote execution API makes the same split (`ContentAddressableStorage`
  and `ActionCache`, remote_execution.proto, read 2026-11-26).

### Go API, `src/cas`

`Has(ctx, digests) -> missing`, `Get(ctx, digest) -> io.ReadCloser`, `Put(ctx, r) -> digest`,
`Bind(ctx, key, digest, sig)`, `Lookup(ctx, keys) -> bindings`. The local tier is a directory
(`cache/cas/ab/<sha256>`, written to a temp file and renamed). The peer tier implements the same
interface, so a caller sees one store. The shared digest helper lives here.

### Peer fetch

- A stream protocol `/ahto/<network>/cas/1.0.0`, registered beside the members protocol.
- A get is one round trip: a request carries many digests, the answer is a frame per blob
  (length, bytes) or a miss. `Lookup` answers up to N action IDs in one frame. 0003 shows this
  is required, not optional.
- Prefetch: a manifest of a build's action IDs, keyed by commit, platform, toolchain and flags,
  fetched 32 to 128 wide before go asks.
- Peer choice: the peers the membership log lists, ordered by recent success. No DHT and no
  bitswap.
- Identity: the libp2p peer ID over the secure channel ahto already runs. The gater already
  admits members only, so only members reach the handler.
- The store never goes over the gateway: the gateway has no authentication, so the store is
  served over libp2p only.

### Signed bindings

- A builder signs `(actionID, outputID, size)` with its libp2p identity key.
- A client takes a binding only when the signer has the role `builder` on its entry in the
  membership log (`src/p2p/members.go`) and the signature verifies. Anything else is a miss and
  is never forwarded. One signed log decides who may sign; there is no separate grant list.
- The helper checks a blob's hash before it returns `DiskPath`, because go does not.
- Two honest builders may sign different outputs for one action: the first binding wins, the
  conflict is logged, never overwritten. A builder that signs a wrong output loses the role.

### Limits and failures

- Local tier: a byte cap (a setting, default 20 GB), least recently used, whole blobs. A binding
  whose blob was evicted is a miss. A build's blobs stay pinned until go closes them.
- A peer serves only what it holds and never fetches for another peer.
- A tampered blob is a miss and the peer is scored down. A slow peer gets a deadline, then a
  second peer, then a local build: a fetch never costs more than a compile. No peers means local
  only; a build never fails because the network is down. One fetch per digest at a time; a peer
  caps streams through the existing resource manager. A full disk drops the put and counts it.

### Privacy

The protocol is registered per network, and a network is one organization (RFC 0008), so code
does not leave its members. Nothing is announced and there is no global index. Fetching across
organizations is out of scope until signed grants exist; a per-repository allow list is open.

## Decided (ahto session, 2026-11-26)

- The builder role is a field on the membership log entries, not a separate grant list.
- No DHT. Add one only if a measured need shows up.
- `src/cas` stays a cache. The lake keeps owning its files.
- The helper ships as an `ahto` subcommand inside the one binary, not a separate binary.
- The store is served over libp2p only, never over the gateway.

## Phases

| Phase | What | Gate |
|---|---|---|
| 1 | `src/cas` local tier, the digest helper, the GOCACHEPROG helper as `ahto` subcommand | passes 0002's five tests; the engine binary is byte-identical |
| 2 | `/cas/1.0.0` stream with batched get and lookup, manifest prefetch | two real machines at LAN RTT: a cold build at 25% of local cold or less |
| 3 | Signed bindings and the builder role | a binding from a non-builder is refused; a forged one fails; revoke drill |
| 4 | File listings, then function outputs, onto the store | outputs unchanged; the caches table shrinks |
| 5 | Prefetch on a pushed commit (backlog 0008) | an experiment, not a promise |

Prior art for phase 1 (read 2026-11-26): tailscale/go-cache-plugin (BSD-3-Clause, S3) and
vearutop/gocacheprog (MIT, local daemon, preload, batched misses). The protocol is
`cmd/go/internal/cacheprog` (`get`, `put`, `close`); `DiskPath` must stay a local file until
`close`.

## Phase 1, built (2026-11-26)

What went in, one commit each: `digest.Reader` and `lru.Oldest` (the two pieces a byte-bounded
store needs from the existing helpers); `src/cas` (the store); `src/cas/gocacheprog` and
`ahto cas gocacheprog` (the protocol and the subcommand).

- **Store.** `<dir>/cas/ab/<sha256>` blobs, `<dir>/ac/ab/<key>` bindings (the file holds the
  64-hex output digest), `<dir>/tmp/` for writes. Every write is a temp file renamed into place.
  The body of a put is hashed as it is written and refused if it is not the digest asked for;
  every read hashes the file again, and a blob that fails is removed and is a miss
  (`ErrCorrupt`), never a wrong answer. The first binding for a key wins; a second, different
  digest is `ErrConflict` and counted, the same digest is a no-op, and a binding whose blob is
  gone is a miss that may be bound again. `Open` clears `tmp/`, indexes blobs by file time (a
  hit touches it, so recency survives a restart), drops bindings with no blob and evicts down
  to the cap.
- **Cap.** Least recently used first, by bytes (`lru.Cache` with `Oldest`, no second LRU).
  A pinned blob is never evicted: a put hands out its blob pinned, and the helper holds the pin
  until go sends `close`, which is the protocol's rule for `DiskPath`.
- **Helper.** `ahto cas gocacheprog --dir DIR [--max-bytes N] [--stats FILE]` (env
  `AHTO_CAS_DIR`, `AHTO_CAS_MAX_BYTES`). Stdout carries only the protocol; logs go to stderr.
  It is a plain subcommand that does nothing unless invoked: ahto has no opt-in tag pattern for
  commands, and `serve` does not touch it.
- **Local equivalents of the remote tests.** Round trip through the store; a tampered or
  truncated body is a miss and is rebuilt by the next put; a wrong OutputID is refused on put
  and leaves nothing behind; a key is written once; a corrupt file on disk is a miss. Tests are
  in `src/cas` (including a `-race` test with 16 goroutines under a tight cap) and
  `src/cas/gocacheprog` (the protocol over pipes), plus `cli/cas_test.go` end to end.
- **Gate, measured on this machine (2026-11-26).** The engine built three ways from one tree
  (`-tags=duckdb_arrow -trimpath`, output deleted before each build): plain `go build`, cold
  with the helper (fresh GOCACHE, empty store), warm with the helper (second fresh GOCACHE,
  filled store). The three binaries have the same sha256. Cold 28.8 s (plain 23.0 s): 1466
  gets, all misses, 3601 puts (2500 distinct blobs, 909 MB). Warm 2.6 s: 2467 gets, 2466 hits,
  1 miss, 1 put. Single run each, not a benchmark; the cold run pays the helper's write cost.
  The helper is the engine binary, because the `ahto` front only execs the engine.
- **What the gate does not say.** The engine now links the new subcommand, so it is not
  byte-identical to the engine of the commit before; the gate holds between builds of one tree.

Duplicates found (read 2026-11-26), none moved in phase 1 (phase 4 moves them): the in-memory
`lru.Cache` is the only LRU (function batches use it). Three places hash with `sha256.New`
and write parts by hand where `digest.Tagged` would do: `source/posture.go` (advisory table
digest), `crawl/crawl.go` (snapshot id), `lake/seen.go` (`FileVersionID`, a stable id, so
changing it changes ids). Content-keyed caches that phase 4 would put on the store:
`filelist` (listing key), `source/cache.go` (ETag), `function/run.go` and `function/builtin.go`
(function output and batch keys).

## Not built and not verified

- Phase 1 is built (see "Phase 1, built" above); phases 2 to 5 are not.
- No result on a real network: every number above is loopback with injected delay. Phase 2's
  gate needs a second machine.
- Prefetch waste when a build drifts from its manifest is not measured.
- Whether builds are byte-identical across different hosts is not checked (R&D experiment 0004).
- Default byte cap and retention are a starting value, not measured.
- The cold-build cost of the helper (28.8 s against 23.0 s plain) is one run; the helper
  writes each blob through a temp file and a hash, and was not tuned.
- Eviction under a real build's working set is not tried: the gate ran with the 20 GB default.

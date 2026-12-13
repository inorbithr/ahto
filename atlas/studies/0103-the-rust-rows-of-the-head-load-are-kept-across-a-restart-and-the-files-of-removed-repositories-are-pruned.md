---
kind: study
number: 103
title: The Rust rows of the head load are kept across a restart and the kept files of removed repositories are pruned
status: built
date: 2026-12-13
public: true
summary: "The head load derived the Rust rows of every repository again on each start; they are now kept in warm/rust-<hash>.bin, keyed by repository, snapshot, head tree, lake schema and format version, and read back in a few milliseconds. The same change removes the kept files of repositories the lake no longer holds."
---

# What was asked

Issue 1429: the Rust rows of the head load (123 to 215 ms on the ahto repository, more than the graph,
the chain and head_reach together) were derived again on every start; keep them across a restart.
Issue 1430: prune kept files of repositories removed from the lake's warm folder. The brief asked to reuse
the commit graph snapshot file (`graphcache.go`) and its format, naming and write path.

# What was found

- 2026-12-13: `graphcache.go` does not exist on main. The change that would have added it (#1431) was closed,
  not merged, and its kept-file helper was carried by a second change (#1441) that was parked and closed on
  2026-12-10 because the derive had become cheaper (#1460, the derive reads only the tree's own Rust files).
  So there is no commit graph snapshot to reuse; the one kept-file helper from #1441's branch
  (`perf/warm-rust-rows-1429`) is the only kept-file code, and it is what this change reuses. No second
  mechanism was added. If the commit graph is kept later, it is a second `keptKind` next to `rustKind`.
- Where the rows come from: `rustAll` in `src/query/rustmod.go`, called by `WarmRust` in the head load
  (`warmHeads`, `src/source/source.go`) and lazily by `exported_api`. Duplicate: none; the lazy path and the
  warm-up share `rustAll`, and the row cache (`rustFull`) is the one place both read.
- The rows depend on the head tree's files and the parse of its `.rs` files, and `rustHiddenFor` answers
  "ready" only when every `.rs` file is parsed. A file is written only when ready.
- Measured on the Mac, 2026-12-13, this repository crawled alone into a scratch lake, `ahto serve` with
  query memory 2 GiB and search memory 512 MiB, `source: head load steps` line (ms):

| start | rust | rust_count | rust_derive | head load `took` |
| --- | --- | --- | --- | --- |
| first, no kept file | 190.7 | 74.0 | 102.9 | 376.7 |
| second, kept file | 7.5 | 0 | 0 | 317.3 |
| third, kept file deleted | 80.5 | 12.6 | 62.3 | 199.1 |

  One run each; the first start also pays a cold page cache. The `took` column moves with the other steps
  (chain, head_reach), which this change does not touch.

# What was decided

Keep the rows in `<lake>/warm/rust-<16 hex of the repository id>.bin`, one file per repository, with a
header of magic, format version (`rustFileVersion`), lake schema version, repository id and snapshot id,
then the head tree id and the (path, item) rows, and a CRC32 over all of it. Written through a temporary
file and a rename; a crash's `*.tmp` older than an hour is removed at the first write. A file that is
missing, short, damaged, or written for another format, schema, repository, snapshot or tree is ignored and
the rows are derived and written again, never served half. The validity key is therefore
(repository, snapshot, head tree, lake schema, format version). A change to the derive SQL that changes the
rows without moving a snapshot needs `rustFileVersion` raised; this is the one manual step and is stated in
the code comment on `rustKind`.

`Engine.PruneKept(keep)` runs after the Rust warm-up (`warmHeads`) and removes regular files named
`<kind>-<16 hex>.bin` whose hash matches no repository of the manifest (nor of another lake) that is not
removed, nor one of the ids the caller still serves. Links, folders and other names stay.

Zero copy on the load path: the kept body is read once and held as one string; each row field is a slice of
it, so reading 20,000 rows costs 11 allocations instead of 40,013 (the first version copied every field).

# What was built

`src/query/keptfile.go` (layout, write, read, prune), `src/query/rustmod.go` (`rustKind`, `WarmRust` reads
the file first, `rust_kept` and `rust_save` steps), `src/query/query.go` (counters), `src/source/source.go`
(prune after the Rust warm-up). Tests: `TestRustRowsKeptAcrossRestart` (second start derives 0 times and the
rows are equal; a moved snapshot derives again; flipped, truncated, empty, old-version, other-schema and
foreign files are derived and rewritten), `TestPruneKeptRemovesOnlyRemovedRepositories`, and
`BenchmarkReadRustFile` (20,000 rows: 699 µs, 2.32 MB, 11 allocs, 28.6 million rows/s; the per-field copy
version 920 µs, 2.33 MB, 40,013 allocs).

# What stays unproven

The demo's large repositories were not measured here; on the demo the derive was about 17 s of a 36 s head
load after #1460, and the number to expect is that step going to the time to read the files. The next
restart's `head load steps` line decides it. A changed derive without a raised `rustFileVersion` would keep
old rows until the snapshot moves.

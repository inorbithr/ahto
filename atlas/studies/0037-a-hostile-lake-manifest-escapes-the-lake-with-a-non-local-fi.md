---
kind: study
number: 37
title: A hostile lake manifest escapes the lake with a non-local file path
status: running
date: 2026-12-01
public: false
summary: "A red-team of ahto's lake-reading path found that decodeManifest validated a manifest's checksum, format and lake id but never that the file names it lists are local, so a hostile lake with a File.Path of ../../../x.parquet escaped the lake dir and had read_parquet open an arbitrary file the ahto user can read, outside the os.Root the manifest itself is read through; the fix rejects any non-local name at decode."
---

## The question

The loopback write-gate red-team (study 0036) closed the unauthenticated-write gap. A second
pass asked a narrower question about the read path that is reached *after* a lake is trusted
enough to open: once the gateway opens a lake and reads its manifest, can the manifest's own
contents make the query engine read a file outside the lake? A lake can arrive from a peer or
be pointed at a directory on disk, so its manifest is attacker-controlled input.

## What we believed

A lake manifest is a JSON document with a self-referential SHA-256 checksum. We believed the
checksum, plus the format and lake-id checks in `decodeManifest`, were enough to treat the
manifest as safe to act on, and that the `os.Root` the manifest file is read through confined
every later file access to the lake.

## Method

Read the lake-reading path end to end against the current `main`: `decodeManifest`
(`src/lake/manifest.go`), `Manifest.names`/`Files`, `absPaths`, and the `read_parquet` call
sites (`relationOf`/`readParquetOf`, `src/lake/query.go`). Traced how a file name in the
manifest becomes a path the query engine opens. Confirmed the gap with a unit test that builds
a manifest with a traversal path and a *valid* checksum (so the existing checks pass) and
decodes it.

## Result

The checksum proves integrity, not authenticity. It is computed over the manifest's own fields
with the checksum blanked, so anyone holding the lake can set any file names and recompute a
matching checksum. `decodeManifest` validated the checksum, the `format` and the lake id — and
nothing about the file names.

Each name the manifest lists (every table file's `path`, every `seen` value, returned by
`Manifest.names`) is later turned into a path by `absPaths`:
`filepath.Join(dir, filepath.FromSlash(f))`, with no containment check, and handed to DuckDB's
`read_parquet`. The manifest *file* is read through an `os.Root` sandboxed to the lake, but the
data files `read_parquet` opens are plain absolute paths — not through that root. So a manifest
whose `path` is `../../../etc/x.parquet`, or an absolute `/etc/x.parquet`, makes the query
engine open a file outside the lake. Any file the ahto user can read and that parses as parquet
(or whose read error leaks its existence) is reachable by handing the gateway a crafted lake.
This bypasses the lake boundary the `os.Root` was meant to enforce.

Impact is read of arbitrary local files in the ahto user's reach, gated on getting a hostile
lake opened — lower than the study-0036 write gap (which needed no lake at all), but on the
same theme: a control that confines one access path (`os.Root` on the manifest file) while a
sibling path (`read_parquet` on the data files) is left open.

## What it means

Integrity is not authenticity: a checksum a hostile party can recompute proves only that the
bytes were not mangled in transit, never that the names inside are safe. Every name a manifest
lists is used to open a file, so every name must be constrained before the manifest is acted
on, at the one place the manifest is parsed.

## What was built (2026-12-01)

`decodeManifest` now rejects any name in `Manifest.names()` that is not local — absolute, or
climbing out with `..` — using `filepath.IsLocal(filepath.FromSlash(name))`, before the
manifest is returned. A non-local name fails the whole decode with a clear error, so no later
path ever escapes the lake. The gate is one loop at the single parse site; `absPaths` and the
`read_parquet` callers are unchanged. `src/lake/lake_test.go`
(`TestManifestRejectsNonLocalPaths`) proves it: three non-local names (`..`-relative,
absolute, and a non-local `seen` value) are refused and a local-only manifest still decodes;
removing the gate fails the test (fail-before / pass-after). The threat-model note is in
RFC 0004 ("Paths in a manifest"); the decision is ADR 0025.

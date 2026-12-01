---
kind: adr
number: 25
title: Reject non-local file paths in a lake manifest
status: accepted
date: 2026-12-01
public: false
summary: "decodeManifest rejects any manifest file name that is not local (absolute or climbing out with ..) with filepath.IsLocal, so a hostile lake cannot make read_parquet open a file outside the lake directory, which the manifest's checksum alone does not prevent."
---

## Context

A lake manifest is a JSON document guarded only by a self-referential SHA-256 checksum. The
checksum is computed over the manifest's own fields with the checksum blanked, so a hostile
lake can set any file names and recompute a matching one: the manifest is integrity-checked,
not authenticated. `decodeManifest` validated the checksum, the format and the lake id, but
never the file names. Every name a manifest lists (each table file's `path`, each `seen`
value) is later joined onto the lake directory by `absPaths` and opened by DuckDB's
`read_parquet`. The manifest file is read through an `os.Root` confined to the lake; the data
files `read_parquet` opens are not. Study 0037 confirmed that a `path` of `../../../x.parquet`
or an absolute path escapes the lake and reads an arbitrary file the ahto user can read. See
RFC 0004, "Paths in a manifest".

## Decision

`decodeManifest` rejects any name in `Manifest.names()` that is not local, with
`filepath.IsLocal(filepath.FromSlash(name))`, before the manifest is returned. A non-local
name — absolute, or climbing out with `..` — fails the whole decode with an error naming the
path. The check lives at the single parse site, so no later path (`absPaths`, `read_parquet`)
can escape the lake; those call sites are unchanged.

## Consequences

- Easier: the lake boundary holds on the read path as the `os.Root` on the manifest file
  already intended; a hostile or malformed lake is refused at parse, not part-way through a
  query; one gate, not a check at each `read_parquet` caller.
- Harder: a manifest that legitimately needed a non-local name could not be written — but none
  does; every lake file lives under the lake directory by construction, so the constraint
  matches how lakes are built. `filepath.IsLocal` also rejects a bare empty name and reserved
  names on Windows, which a valid manifest never uses.

## Status log

- 2026-12-01: opened with `iohr atlas new`.
- 2026-12-01: accepted; gate built and tested in the same PR (`TestManifestRejectsNonLocalPaths`).

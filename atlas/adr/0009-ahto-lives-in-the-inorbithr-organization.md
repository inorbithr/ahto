---
kind: adr
number: 9
title: ahto lives in the inorbithr organization, and the Go module path follows it
status: accepted
date: 2026-11-27
public: false
summary: "The owner transferred the repository from a personal account to the inorbithr organization on 2026-11-27. The Go module path, the protobuf go_package options, the update check and the docs now name github.com/inorbithr/ahto; records of earlier events keep the old name."
---

## Asked

Owner, 2026-11-27: the repository is being transferred to another owner, and once it is,
everything has to point at the new repository. The UI session changes the `ui/` side; this
record covers the rest.

## Found (2026-11-27)

- `gh api repos/0x19/ahto` now redirects to `inorbithr/ahto`, which is private.
- 228 Go files imported `github.com/0x19/ahto/...`. The module path also appeared in
  `go.mod`, in the `go_package` option of all 7 `.proto` files, in `proto/buf.gen.yaml`
  (`module=` for both Go plugins), and in the embedded descriptor set `src/pb/descriptor.binpb`.
- `src/base/update.go` asked `api.github.com/repos/0x19/ahto` for the latest release.
- `README.md`, `docs/adapters.md`, `docs/getting-started.md` and RFC 0001 named the old path.
- No build script, CI workflow or mise task named it. The release ldflags set `main.version`
  only.
- `.github/CODEOWNERS` names the owner's personal account. That account still owns the code
  in the new organization, so it was left as it is.
- Atlas records of earlier events (RFC 0005's 404 check on 2026-11-24, PR `0x19/ahto#12`,
  studies 0002, 0003, 0007 and 0017, PRD 0002) name the old repository because that is what
  was true then.

## Decided

1. **The module path is `github.com/inorbithr/ahto`.** A Go module path has to match the
   repository it is fetched from, or `go install` and other modules importing it fail. GitHub
   redirects clones, but the Go toolchain refuses a module whose `go.mod` names a different
   path.
2. **Generated code is regenerated, not edited.** `src/pb/*.pb.go` and `descriptor.binpb`
   carry the `go_package` option inside length-prefixed descriptor bytes, so a text
   replacement would corrupt them. `mise run proto` rebuilt them from the changed `.proto`
   files.
3. **History is not rewritten.** Documents that record what happened before 2026-11-27 keep
   the old name. ADR 0007 point 4 now says so.
4. **The local checkout's `origin` points at `https://github.com/inorbithr/ahto.git`.** The
   deploy script clones from that URL, so deploys follow it.

## Built (2026-11-27)

- `go.mod`, every Go import, the 7 `.proto` files and `proto/buf.gen.yaml` changed to the new
  path; `mise run proto` regenerated `src/pb`.
- `UpdateAPI` in `src/base/update.go` asks `api.github.com/repos/inorbithr/ahto`.
- `README.md`, `docs/adapters.md`, `docs/getting-started.md` and RFC 0001 name the new path.

## Proof (2026-11-27)

- `go build ./...` and `gofmt -l .` are clean; no file outside `ui/` and the dated records
  names `0x19/ahto`, and `descriptor.binpb` holds no `0x19`.
- `go test ./...` passes on every package. `cli` passes with the project's `-tags=duckdb_arrow`
  from `mise.toml`; run without the tag, `TestFunctionCommand` fails because it needs Arrow.
- `mise run proto:check`, `tidy:check`, `fmt:check`, `vet`, `lint`, `lint:plain` and
  `lint:noir` pass.
- `lint` first found 6 issues in `src/agent` (commit b7c3b6e, before the move). They were
  fixed in the same commit: the two `tb.Close` errors are discarded on purpose, the duplicated
  character test in `codex.go` and `mcp.go` became one `bareChar` helper, the MCP server
  command now runs with the run's context (so a cancelled run stops it), and the two G204
  notes say the commands come from the operator's config.

## Consequences

- Other modules that imported `github.com/0x19/ahto` (outside this repository) have to change
  their imports.
- The `ui/` side (the UI's links to the repository) is changed in the UI's own commit.

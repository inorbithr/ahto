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

## Deployed (2026-11-27)

- The owner pushed c609296. The first `ci` run on it failed before any step ran: the job image
  is named after the repository (`ghcr.io/inorbithr/ahto/ci:main`), and that image did not exist
  until the `ci-image` workflow of the same push had built it. No code failed.
- `mise run ci` on c609296 locally: every check and the static build passed (380 s).
- The demo was deployed from a clean clone of the pushed commit, backend only: no file under
  `ui/` changed since 79f8455, so the served UI and its bundle stayed byte for byte the same.
  A UI build of c609296 was still made and searched: no `inorbithr/ahto`, no `0x19`, no
  `pages.dev`; the docs lines that name the repository are all inside private blocks.
- After the restart: the service reports c609296, `/v1/base/update` still answers 403, all
  6 repositories are listed, and no API answer (info, repositories, `llms.txt`, OpenAPI)
  names the repository. The restart cancelled the scheduled syncs running at that moment
  (the nodejs/node sync had already published; php-src and rust had not started); the next
  schedule runs them again.
- Found, not caused by the move: `source: repository stats` logs `sql: database is closed`
  when a new manifest replaces the one a stats read was using (38 times in 3 days before
  this deploy). The failed read is dropped and retried on the next call, so a visitor at most
  sees one answer without the activity figures.
- ahto.dev needed no change: its source lives in a separate repository and it links to no
  repository.

## Consequences

- Other modules that imported `github.com/0x19/ahto` (outside this repository) have to change
  their imports.
- The `ui/` side (the UI's links to the repository) is changed in the UI's own commit.

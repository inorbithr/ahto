---
name: ahto-ci
description: How ahto's GitHub CI is built, why it is slow, and how to read a red run. Use when CI is slow or failing, before changing .github/ or mise ci tasks, or when someone asks why a PR is waiting.
---

# ahto CI

- Workflow: `.github/workflows/ci.yml`. It has one job, `check`, on ubuntu-latest:
  1. checkout with `fetch-depth: 0`;
  2. mise-action;
  3. restore the Go cache (`~/go/pkg/mod`, `~/.cache/go-build`, `~/.cache/golangci-lint`), keyed on `hashFiles('go.sum','mise.toml')` plus the commit (`github.sha`), falling back by prefix to the newest entry;
  4. `go build ./...`, then `mise run ci`;
  5. save the cache under that per-commit key, even when a gate fails.
- `mise run ci` runs vet, lint, test, test:plain, vuln, mod:verify and the rest (see `mise.toml`). GOFLAGS is `-mod=readonly -tags=duckdb_arrow`.
- The tree-sitter grammars without a usable Go binding (Solidity, Cairo, FunC, Noir, Circom, Sway) are vendored C in `third_party/treesitter/<name>` and compile with cgo in every gate; `mise run grammars [name]` refreshes them from upstream (network), then regenerate the goldens with `AHTO_TS_UPDATE=1 go test ./src/parse/ -run TestTreeSitterLanguages`. Lint and gitleaks pass on them, so nothing excludes them (checked 2026-11-26).
- Noir's grammar is GPL-3.0 and ahto is Apache-2.0 (ADR 0006, 2026-11-26): it compiles only with `-tags noir` (`src/parse/treesitter_noir.go`). No release build sets the tag. `mise run test:noir` and `lint:noir` (both in `check`) cover that build. Pass the tag on the go command line: mise.toml's env sets GOFLAGS, so a GOFLAGS from the shell is ignored.
- Read a run with `gh run list --repo 0x19/ahto --limit 5`, `gh run view <id> --repo 0x19/ahto --log-failed`.
- Who edits what: the ahto agent (Go, `.github/`, `mise.toml`) owns CI files. Send it your change instead of editing them yourself.

## Why a run takes about 10 minutes (measured 2026-11-26)

| Task | Time |
|---|---|
| vet | about 8 min |
| test | about 10 min |
| lint | about 10 min |
| vuln | about 1.5 min |

- **The cache was frozen until 2026-11-26.** The key was only `go.sum` plus `mise.toml` and the save step skips on an exact hit, so the cache stayed as first written (2026-11-25, about 977 MB) and every edit to Go code was rebuilt from scratch. Since 5ea9279 the key ends in the commit, so each run saves what it built and the next run restores it (`atlas/rfc/0001-how-ahto-is-built.md`, "CI cache refreshed on every run"). The timings above are from before that fix. If runs are still slow, check that the restore step names the previous commit's key.
- **Tests always rerun.** `-count=1` turns off Go's test result cache. The `-race` build of every package, the cgo DuckDB included, now comes from the saved cache; the warm-up `go build` doesn't use `-race`, so it doesn't help with that.
- **The slowest packages.** cli 80.6 s, src/adapters/parquet 24.8 s, src/advisory 7.1 s.
- **A red main makes every PR red.** Check main's last run before blaming a PR.

## Local edit loop (measured 2026-11-26)

- Writing DWARF is about half of the engine's link: a real code edit relinks in about 6.7 s with it, 3.1 s without (`atlas/studies/0019-distributed-go-compilation.md`, backlog 0009).
- `go run` (the `mise run` tasks) and `go test` already link without DWARF. `scripts/build.sh` uses `-s -w`. `scripts/dev-all.sh` uses `-ldflags=-w`. A hand `go build` of the engine should add `-ldflags=-w` unless a debugger needs the binary.
- `-linkmode=external` does not help. Do not put `-w` in GOFLAGS: an IDE or dlv under the mise env would lose its debug info.

## `ahto check` (proposed, not built)

- On the last 60 main commits, 82% of package checks had unchanged inputs: the package's folders, the folders it imports, `go.sum` and `mise.toml`. Those checks could reuse the stored verdict.
- The plan is in `atlas/studies/0018-ci-speed-and-ahto-check.md`. Only CI on main writes shared verdicts; PRs read them.

Keep this file current: when the workflow, tasks, or timings change, update it in the same PR.

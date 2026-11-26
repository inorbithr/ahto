---
name: ahto-ci
description: How ahto's GitHub CI is built, why it is slow, and how to read a red run. Use when CI is slow or failing, before changing .github/ or mise ci tasks, or when someone asks why a PR is waiting.
---

# ahto CI

- Workflow: `.github/workflows/ci.yml`. It has one job, `check`, on ubuntu-latest:
  1. checkout with `fetch-depth: 0`;
  2. mise-action;
  3. restore the Go cache (`~/go/pkg/mod`, `~/.cache/go-build`, `~/.cache/golangci-lint`), keyed on `hashFiles('go.sum','mise.toml')`;
  4. `go build ./...`, then `mise run ci`;
  5. save the cache.
- `mise run ci` runs vet, lint, test, test:plain, vuln, mod:verify and the rest (see `mise.toml`). GOFLAGS is `-mod=readonly -tags=duckdb_arrow`.
- Read a run with `gh run list --repo 0x19/ahto --limit 5`, `gh run view <id> --repo 0x19/ahto --log-failed`.
- Who edits what: the ahto agent (Go, `.github/`, `mise.toml`) owns CI files. Send it your change instead of editing them yourself.

## Why a run takes about 10 minutes (measured 2026-11-26)

| Task | Time |
|---|---|
| vet | about 8 min |
| test | about 10 min |
| lint | about 10 min |
| vuln | about 1.5 min |

- **The cache is frozen.** The save step skips on an exact key hit, so the cache stays as it was first written (2026-11-25, about 977 MB) until `go.sum` or `mise.toml` changes. Every later edit to Go code is rebuilt from scratch. It is *not* "saved only when a run passes".
- **Tests always rerun.** `-count=1` turns off Go's test result cache, and `-race` rebuilds everything, the cgo DuckDB included. The warm-up `go build` doesn't use `-race`, so it doesn't help.
- **The slowest packages.** cli 80.6 s, src/adapters/parquet 24.8 s, src/advisory 7.1 s.
- **A red main makes every PR red.** Check main's last run before blaming a PR.

## `ahto check` (proposed, not built)

- On the last 60 main commits, 82% of package checks had unchanged inputs: the package's folders, the folders it imports, `go.sum` and `mise.toml`. Those checks could reuse the stored verdict.
- The plan is in `atlas/studies/0018-ci-speed-and-ahto-check.md`. Only CI on main writes shared verdicts; PRs read them.

Keep this file current: when the workflow, tasks, or timings change, update it in the same PR.

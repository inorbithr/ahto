---
kind: adr
number: 6
title: ahto is Apache-2.0, Noir only behind a build tag
status: accepted
date: 2026-11-26
public: false
summary: "ahto is licensed Apache-2.0 so companies can adopt it, and the GPL-3.0 Noir grammar is compiled only with the build tag noir, which no release build sets, so the binaries ahto ships hold no GPL code."
---

## Asked

- 2026-11-26: the owner asked whether a GPL-3.0 grammar is fine when ahto ships as a binary
  through `brew install ahto`.
- The owner then decided: "Apache because we want enterprise in".

## Context

- Until this ADR, ahto had no LICENSE file.
- ahto parses eight smart-contract languages with tree-sitter grammars (RFC 0004, section on
  grammar licences, read from each upstream LICENSE on 2026-11-26):
  - Solidity, Circom, FunC and Tact are MIT.
  - Cairo, Sway and Move are Apache-2.0.
  - Noir (hhamud/tree-sitter-noir) is GPL-3.0.
- What GPL-3.0 means for ahto:
  - Shipping a binary (Homebrew, release downloads) is distribution.
  - A binary with a GPL-3.0 grammar linked in is a GPL-3.0 work as a whole.
  - Running it as a network service (the public demo) is not distribution under plain GPL-3.0,
    but `brew install ahto` is.
- Why GPL-3.0 does not fit the goal:
  - Companies adopt Apache-2.0 tools without legal review.
  - Many have policies that block GPL-3.0 binaries.
  - Apache-2.0 also carries an explicit patent grant.
- The Go dependencies were checked on 2026-11-26: 147 modules linked by `go list -deps ./...`,
  each module's LICENSE file read.
  - None is GPL, LGPL or AGPL.
  - One is MPL-2.0: `github.com/libp2p/go-yamux/v5`. MPL-2.0 is file-level copyleft and may be
    combined into an Apache-2.0 binary. Its files must stay under MPL-2.0, with their source
    available. We use the module unmodified from the public Go proxy, so this holds.
  - The rest are MIT, BSD, Apache-2.0 or ISC style.

## Decision

- ahto is Apache-2.0.
  - The root `LICENSE` is the canonical text. Its sha256 starts with cfc7749b96f63bd3, the same
    as apache.org's LICENSE-2.0.txt and the copies in the Go module cache.
  - `NOTICE` names the project and lists each third-party grammar with its licence.
- Noir is parsed only in a build with `-tags noir`. Without the tag:
  - `.nr` files are still detected as Noir (`src/parse/languages.go`).
  - They are not parsed into symbols, the same as any language without a grammar.
- No release build sets the tag (`scripts/build.sh`, `scripts/deploy.sh`, mise.toml's GOFLAGS).
  Homebrew and the server binary therefore hold no GPL code.

## Built (2026-11-26)

- **`src/parse/treesitter_noir.go`** (`//go:build cgo && noir`):
  - It holds the Noir grammar spec in `optionalGrammars`.
  - It also holds the Noir visitor code, moved from `treesitter_chain.go`.
  - `treesitter_nonoir.go` (`cgo && !noir`) sets `optionalGrammars` to empty.
- **`grammarSpecs()`** appends `optionalGrammars`, and the new `grammarNames()` derives the
  language list from it.
  - `treeSitterLanguages` in `treesitter.go` was a second, hand-written copy of that list. It is
    now `grammarNames()`, so the list exists once.
- **Tests:** `treesitter_noir_test.go` (same tag) adds the Noir sample and the broken-source case
  to the shared tables. The golden `testdata/treesitter/noir.txt` is unchanged.
- **mise tasks:**
  - `test:noir` runs vet and the tests of `src/parse` with `-tags=duckdb_arrow,noir`.
  - `lint:noir` runs golangci-lint with those tags.
  - Both are in `check`, so CI covers both builds.
  - The tag goes on the go command line, because mise.toml's env sets GOFLAGS and ignores a
    GOFLAGS set in the shell.

## Proof (2026-11-26)

- The default build:
  - `go test -race ./src/parse/...` passes.
  - `go list -deps ./entrypoint/engine` lists no `treesitter/noir` package.
  - golangci-lint finds 0 issues.
- The tagged build:
  - `mise run test:noir` passes, including the `TestTreeSitterLanguages/Noir` subtest.
  - `go list -tags=duckdb_arrow,noir -deps ./entrypoint/engine` lists the Noir package.
  - `mise run lint:noir` finds 0 issues.

## Consequences

- The ahto.dev demo and the brew binary stop showing Noir symbols. The production lake keeps
  the Noir rows it already has until the next reparse.
- A person who wants Noir builds ahto from source with `-tags noir`. That binary is a GPL-3.0
  work, and `NOTICE` says so.
- Ways to bring Noir into the default build later:
  - The grammar's author relicenses it under MIT or Apache-2.0.
  - A new grammar written under a permissive licence, which ahto could vendor.
- Adding any new grammar or dependency now needs a licence check first. GPL, LGPL and AGPL stay
  behind a tag, or out.

## Status log

- 2026-11-26: opened with `iohr atlas new`; accepted on the owner's decision the same day.

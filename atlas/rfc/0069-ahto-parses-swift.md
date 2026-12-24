---
kind: rfc
number: 69
title: ahto parses Swift, and which grammar it uses
status: proposed
date: 2026-12-23
public: false
summary: "ahto answers for Swift as it does for Rust. The grammar is alex-pinkus/tree-sitter-swift (MIT), pinned at the commit that holds its generated parser; a module of our own is the way on if upstream moves on without a tagged one. Built, with what is not resolved without types."
---

# ahto parses Swift, and which grammar it uses

PRD 0002. Extends ADR 0047 (each language is parsed again on its own version) and ADR 0006 (licences).

Diagram: art-b2bbb75a6a58e5499ae7 (artifacts/diagrams/ahto-parses-swift.json)

## Asked

Definition, callers, tests, impact, code tree and canvas for Swift, as for Rust. Dart follows later, on its own.
Before any code: which grammar. One new dependency only, licence fit for Apache-2.0, the generated parser in a
tagged Go module. ahto does not vendor or generate a parser without a decision.

## Study: the grammar (read 2026-12-23)

### alex-pinkus/tree-sitter-swift

| Point | Found | Source |
|---|---|---|
| Licence | MIT, fits Apache-2.0 | `LICENSE` in the module; GitHub repository API |
| Upkeep | pushed 2026-12-20, not archived; `main` at `722a65a4e1d5` (2026-12-12) | GitHub API, `git ls-remote` |
| Newest release | 0.7.3 tagged 2026-06-01; newest generated files 0.7.4, commit `82bb3a533e08` (2026-10-04) | GitHub API, `git ls-remote --tags` |
| Parser on `main` | only `src/scanner.c`; no `parser.c`, so the module at `main` does not build | module zip from proxy.golang.org; README, "Where is your parser.c?" |
| Parser in git | tag and branch `0.7.4-with-generated-files` / `with-generated-files` hold `src/parser.c` (23 MB) and the headers | module zip of that commit |
| Go module at a version tag | none. Tags have no `v` prefix, so Go can only pin a pseudo-version: `v0.0.0-20261004031734-82bb3a533e08` | proxy.golang.org `@v/list` is empty |
| Go bindings | `bindings/go/binding.go`, includes `parser.c` and `scanner.c`; its `go.mod` asks for go-tree-sitter v0.23.1, ahto's v0.25.0 wins | module zip |
| ABI | `LANGUAGE_VERSION 14`; go-tree-sitter v0.25.0 reads 13 to 15 | `src/parser.c`, `tree_sitter/api.h` |
| Behind `main` | 55 commits after 0.7.4: the precedence of operators, calls and casts (2026-11-13), line-start brackets, `try`/`await` in conditions, type names | GitHub compare `0.7.4...main` |

ahto gives the pinned version input that ends in a newline, and no file with a zero byte.

### Other sources

| Module | Licence | Version | Note |
|---|---|---|---|
| `github.com/alexaandru/go-sitter-forest/swift` | MIT | `v1.9.5`, tagged 2025-06-24 | third party's copy of alex-pinkus at `ebefe3134fba` (2025-06-23), generated `parser.c` (18 MB), ABI 14; misses every fix since |
| `github.com/tree-sitter/tree-sitter-swift` | | | archived, last push 2022-01-13 |

### What it adds

Measured 2026-12-23 on an arm64 Mac, `clang -c -O2`, the C files of 0.7.4 only compiled, nothing run; the Rust
grammar ahto has today beside it. These are object sizes and one compile each, not the linked `ahto` binary, which
is measured once a choice is made.

| | Code and tables | Compile time | Peak memory of the compiler |
|---|---|---|---|
| Swift `parser.c` + `scanner.c` | about 4.2 MB | 1.2 s | 375 MB |
| Rust `parser.c` + `scanner.c` | about 1.1 MB | 0.45 s | 136 MB |

## The choices

| | What | For | Against |
|---|---|---|---|
| A | pin alex-pinkus at the generated commit of 0.7.4 (pseudo-version) | upstream's own files, checked by `go.sum` and the proxy; ahto already pins one grammar by commit (`tree-sitter-move-on-aptos`) | not a version tag; 55 commits behind |
| B | `go-sitter-forest/swift v1.9.5` | a tagged module | a third party's copy, older than A |
| C | a module of our own that holds the parser generated from `main` | newest fixes | ahto generates and keeps a parser; one more repository |
| D | ask upstream for a version tag with generated files, and wait | clean | no date; issue 451 has been open for two years |

## Decided (2026-12-23)

A: `github.com/alex-pinkus/tree-sitter-swift v0.0.0-20261004031734-82bb3a533e08`. If upstream moves on
and still has no tagged module with its parser, the way on is C. Asking upstream (D) is a separate question.

The grammar's own Go test imports `github.com/tree-sitter/tree-sitter-swift/bindings/go`, which no version of that
module has, and `go mod tidy` looks at such tests. `third_party/tree-sitter-swift` is an empty package under that path,
in `go.mod` by a `replace`; no build of ahto has it.

Every Swift parse passes one check, `swiftInput` in `src/parse/treesitter_swift.go`, called from
`treeSitter`: a missing final newline is added in memory (line and byte positions stay those of the
file; a file that ends in one is not copied), and a file with a zero byte is not parsed and is
recorded as a syntax error, as for other files that cannot be read.

## Built

The extractor is `src/parse/treesitter_swift.go`, beside the other languages' in the same walk.

### Numbers (measured 2026-12-23, arm64 Mac)

| What | Found |
|---|---|
| `BenchmarkTreeSitter/Swift`, three runs | 12.0 to 12.1 ms an operation, 5.5 MB/s, 5.9 to 6.0 MB and 2253 to 2392 allocations |
| The other languages' benchmarks, against the base `f8f2d6053` | within their spread; Rust 4,665,905 to 4,672,439 B and 2877 to 2888 allocations an operation |
| Binary (`-trimpath -ldflags "-s -w"`) | 164,183,346 to 168,444,802 bytes, 4.3 MB more |
| Without cgo | the binary has the same size, 28,950,354 bytes |
| 327 compiling files, 8.9 MB | 32,495 symbols in 1.3 s, peak memory of the test program 101 MB |
| Hand check, 20 definitions picked at random | 20 right |
| Hand check, 20 function names, callers against a text search | all 80 call sites found; one `#selector` name is also counted as a call |

Hot paths: the parse walk runs once for each Swift file (`swiftCall` and the callee helper for each call), the
guard copies a source only when it does not end in a newline, and the query that links calls is the one the
other languages use, with the module rule added for Swift files.

### A tree without Swift (measured 2026-12-24)

The site queries get their Swift branch only when the tree holds a `.swift` file. Straight calls over the generated
repository of the benchmarks, against main with the change that narrows every table to the asked repository's files,
old and new in turns, five rounds of 20 calls each; the median and the range in ms:

| Benchmark | Before | After |
|---|---|---|
| `BenchmarkAgentTests` | 18.2 (18.0 to 18.6) | 18.4 (18.0 to 19.4) |
| `BenchmarkAgentTestsPolyglot` | 28.9 (28.8 to 30.2) | 29.3 (28.9 to 29.7) |
| `BenchmarkAgentImpact` | 22.5 (21.5 to 22.6) | 22.0 (21.2 to 25.0) |
| `BenchmarkAgentExplain` | 41.3 (41.2 to 41.4) | 41.5 (39.2 to 43.1) |

Memory is the same (0.23 to 0.29 MB a call). In a tree with Swift the branch reads the same narrowed tables as the rest:
`TestAgentAnswersDoNotDependOnTheHeadIndex` compares every tool's answers over a Swift tree too.

### The parse limit (set 2026-12-23)

Swift passes the limit of parser work that every language has (study 0148). 834 Swift files, 15.4 MB, took 13.6
checks a kB in the middle and 17.3 for 99 in 100; the limit is 2,000 and 125 a kB. A file over it, such as some
unfinished or damaged ones, is a syntax error with no rows.

### What the grammar reads with errors (counted 2026-12-23)

327 compiling files, 23 with an error node. A file is counted for a construct when rewriting that
construct removes its errors; one file can count twice.

| Construct | Files |
|-----------|-------|
| `()` written as a value (`.success(())`, `{ _ in () }`) | 17 |
| `async`, `override` or `open` used as a name | 4 |
| `;` after `?` or `?()` | 2 |
| `/*` inside a string literal | 1 |
| `#if` between cases | 0 |
| a binary operator at the start of a line | 0 |
| an unterminated string (does not compile) | 0 |
| other (not reduced to one construct above) | 2 |

A file with an error node keeps the symbols and calls read outside it.

### What a call resolves to

Names are read without types. A call links to a definition in the same file, or through an import
path, as in the other languages. The site queries also link a bare call to a top-level Swift
definition of the same module: `Sources/<Module>/`, seen from there and from `Tests/<Module>Tests/`,
and the same folder where a repository has no such layout. A method call on a value that has no plain
name (`items.map { }.first()`, `a[0].run()`, `.leaf()`) has the resolution `value` and names no
symbol.

A member read from a capitalised name (`Kind.value`, `Store.shared.x()`, `Store.open()`) is a use of
that type, so a test that only reads it is linked to it. The name is the first of the dotted path, and it
is not one of the declaration's locals or parameters. On 331 Swift files this adds 21,077 of 69,846 uses.
Of 20 picked at random, 19 were types and one was `NSApp`, a capitalised global variable of AppKit,
which stays unlinked (2026-12-23).

Not linked, because it needs types or more than one file read together:

- a call without `self` to a method that the type declares in another file, such as in an extension;
- which overload is called, and which conformance a protocol method call reaches;
- a call on `super`, which is the parent class's method;
- the type of a receiver held in a variable or a property;
- a generic initialiser written with its module (`Module.Box<Int>()`).

Visibility is read for what counts as exported, not for this link, so a `fileprivate` definition can
match a call in another file of the module.

### The container image copies the grammar's Go module (2026-12-24)

Diagram: none (one copied folder and its test, no part changed)

- Found: since the grammar's module is a local folder (`third_party/tree-sitter-swift`, a `replace` in
  `go.mod`), the image could not be built from source. `deploy/docker/Dockerfile` copied only
  `third_party/xid` before `go mod download`, and the download reads the `go.mod` of every local
  replace. The nightly agent-path run failed there. Images made from a release's archives do not build
  from source and were not hit.
- Built: the Dockerfile copies that folder too. `TestImageCopiesLocalModules` reads `go.mod` and the
  Dockerfile and names each local replace that is not copied before the download. It fails on the
  Dockerfile before this change.
- Not done: no pull request builds the image when `go.mod`, `third_party` or the Dockerfile changes.
  That is a rule of the workflow and needs the owner's yes.

### A long call chain takes a time in step with its length (2026-12-24)

Diagram: none (one test, no part changed)

Measured because `TestSwiftLongChain` went red on a busy runner. Linux server, race detector, best of three:

| Calls | Time | Bytes per call |
| --- | --- | --- |
| 60,000 | 0.96 s | 2,039 |
| 120,000 | 1.86 s | 2,043 |
| 240,000 | 3.90 s | 2,035 |
| 480,000 | 8.40 s | 2,021 |

The old test held 3.3 GB at its peak, the new one 0.35 GB. Study 0137 has the cause and the new form.

---
kind: rfc
number: 70
title: ahto parses Dart, and which grammar it uses
status: proposed
date: 2026-12-23
public: false
summary: "ahto answers for Dart as it does for Rust. The grammar is nielsenko/tree-sitter-dart v0.3.0 (MIT, tagged); UserNobody14/tree-sitter-dart is the way back if it stops being kept up."
---

# ahto parses Dart, and which grammar it uses

PRD 0002. Extends ADR 0047 (each language is parsed again on its own version) and ADR 0006 (licences).
Follows RFC 0069 (Swift) and shares its code where both need the same thing.

Diagram: art-c730a5557d8eafed60bb (artifacts/diagrams/ahto-parses-dart.json)

## Asked

Definition, callers, tests, impact, code tree and canvas for Dart, as for Swift: symbols, calls, imports
(`package:`, relative, `part` and `part of`, `show`, `hide`, prefixes), tests of `package:test` and
`flutter_test`, file roles and docs, tried on real Dart code. One new dependency only, the grammar.

## Study: the grammar (read 2026-12-23)

Sources: both repositories and the GitHub API, proxy.golang.org and sum.golang.org.

| Point | A: nielsenko/tree-sitter-dart | B: UserNobody14/tree-sitter-dart |
|---|---|---|
| Licence | MIT | MIT |
| Version | tag `v0.3.0` (2026-10-25, `4928e18ce0c6`) | no tags; pseudo-version at `0038280b774b` (2026-10-17) |
| ABI (go-tree-sitter v0.25.0 reads 13 to 15) | 15 | 15 |
| Go bindings | `go.mod` asks for go-tree-sitter v0.25.0 | `go.mod` asks for the smacker binding |
| Upkeep | repository since 2026-03, 11 stars, no open issue, 155 of 156 commits by one author | 108 stars, 20 open issues and pull requests, used by nvim-treesitter, Zed and Helix |
| Sources | `parser.c` 9.5 MB, `scanner.c` 13 kB | `parser.c` 7.4 MB, `scanner.c` 3.8 kB |
| Language | through Dart 3.13; node names follow the Dart specification | |

A third party's copy, `alexaandru/go-sitter-forest/dart` v1.9.4 (2025-03-01), is older and not considered.

### Measured (arm64 Mac, `clang -O2`, both at the commits above)

| | A | B |
|---|---|---|
| Code of the measuring program with the grammar | 1.61 MB | 1.34 MB |
| Parser compile, time and peak memory | 0.6 s, 180 MB | 1.1 s, 148 MB |
| 83 Dart files of an app: files with an error node | 0 | 0 |
| 6000 files of published packages: files with an error node | 0 | 8 |
| Time for those 6000 files | 11.6 s | 6.9 s |
| Declarations kept after one character is inserted | 99.6% | 98.7% |
| 9096 cut-off and changed files: all finish, slowest | 62 ms | 527 ms |

- A missing final newline needs no handling with either grammar.
- A file with a zero byte has a syntax error; A accepts one inside a string.
- Parser work on all these files stays under a third of the limit ahto sets on every parse, so Dart needs
  no limit of its own.

## Decided (2026-12-23)

A: `github.com/nielsenko/tree-sitter-dart v0.3.0`, pinned by tag and `go.sum`. It reads the current language
and keeps more of a damaged file.

Against A: one person writes it (155 of 156 commits), and the repository was nine months old when read. The
way back is B, with the same ABI. Its node names differ, so everything that knows a node name of the grammar
is in one file, `src/parse/treesitter_dart.go`.

## Built (2026-12-23)

- `src/parse/treesitter_dart.go` is the Dart extractor and the only file that knows the grammar's node
  names. It gives symbols (the members of an extension belong to the type it is on), calls, references,
  imports and tests. A `test()` or `testWidgets()` call whose title is a plain string is a symbol of kind
  `test`.
- Parsing goes through `parseSource`, under the one limit every language has.
- A name that starts with `_` is private to its library. Nothing else is: every other name is exported,
  except a member of an extension that has no name or a private one.
- A member read from a type name (`Store.shared`, `Kind.value`) is a use of the type, and `super.x()` is
  not the method of its own class. Both rules are shared with Swift. A closure parameter named like a type
  is the parameter, not the type.
- An import is one row per name it shows, or one row `*`. The kind is empty, `export`, `part` or `part_of`,
  and the alias is the `as` prefix.
- `src/source/agenttools.go` reads which files see a definition (`dartReachSQL`): what a library imports,
  what those files export through any chain, their parts and the files of its own library. A `package:`
  path is matched to the folder whose `pubspec.yaml` has that name. The `../` arithmetic is shared with the
  rule for relative imports (`relPath`).
- `src/filerole` gives `*.g.dart`, `*.freezed.dart`, `*.mocks.dart` and `*.pb.dart` the role `generated`,
  and `*_test.dart` the role `test`.
- Not done: `hide` is not applied, `relevant_tests` gives no test command for Dart, and a method called with no receiver in a
  subclass of another file (`grow()` for `this.grow()`) is not linked to the parent's.

## Measured on what was built (2026-12-23, arm64 Mac)

- 83 Dart files of an app, 1,114,689 bytes: no file with an error node, 3528 symbols (356 of them tests),
  parsed in 205 ms. 20 definitions looked up by hand were all right. For 20 names, ahto found 104 of the
  106 call lines a text search found; the other two are calls of a function declared inside a function,
  which is not a symbol.
- `symbol_refs` has 9961 uses on those files, 3624 of them through a member read; 20 taken at random were
  all uses of a type.
- `relevant_tests` for 20 names that tests mention gave every one of 72 test files that mention them, and
  no other.
- `BenchmarkTreeSitter`, three runs: Dart 22.4 to 23.5 ms for an operation, about 6.55 MB and 3428 allocations.
  There is no Dart line on main to compare with.
- The `ahto` binary is about 1.5 MB larger than with Swift alone.
- A type use knows the declaration around it without a climb to the root, so a deep or long expression costs
  by its number of uses (`TestDeepTypeUses`, four shapes for Dart and four for Swift).
- A cascade (`x..a()..b()`) of many thousand parts is quadratic inside the tree-sitter library. The one
  limit of parser work ends such a file, as it does for every language.

## On main with the Swift work (2026-12-25)

Diagram: art-c730a5557d8eafed60bb (artifacts/diagrams/ahto-parses-dart.json)

The branch waited for Swift (#2037), and main went on with Swift callers (#2082, #2085, #2086), the count of one use (#2084)
and a clock for the timing tests (#2083). Changed on this occasion:

- The rule that a bare name in the same folder names a definition is off for Dart. A file sees its neighbour only through an import,
  and `dartReachSQL` says which. In the app 89 of 276 such links went to a function the caller cannot see.
  For 100 pairs of a name and a file, 56 of 1,356 rows of `explain_symbol` are gone. None of the 56 callers can see that file.
- A type is also used by `Kind.on = true`, by `case Level.low` and `Level.low => 1`, and as a value: `find.byType(MyScreen)`, a list
  item, one side of `==`. Only a capital letter tells, and not when a parameter or a local has the name. 305 uses more in the app.
- The value of a top-level variable was read twice, so its calls and uses were there twice: 103 calls in the app.
- `dartReachSQL` starts at the files of the definition and walks back to who exports them. Before, it walked everything that the tree
  exports.
- `TestDeepTypeUses` and `TestDartLongChain` count their own processor time now, and `callChain` is one test helper for Swift and Dart.

Measured:

- The same app, two days later, crawled into a lake: 83 files, 1,134,136 bytes, no file with an error, 3,569 symbols (366 of them tests).
- 45 functions and methods picked at random have 123 call lines in a text search without their declarations. `explain_symbol` names 107.
  Of the other 16, 12 are later uses in a test that it names already, once per test. 4 call a function declared inside a function, which
  is not a symbol. One answer takes 136 ms (median, a Mac, a new process for each).
- `BenchmarkTreeSitter`, arm64 Mac: Dart 21.7 to 21.9 ms, 6.7 MB, 3,570 allocations. Main and the branch in turns, five runs each: Swift
  and Move are level. Tact, whose code did not change, takes 10.4 ms for 8.5 on the Mac, and 22.0 for 21.7 on a Linux server. So it is
  the Mac build only, probably where the linker puts the code; that is not proven.
- The licence list of the program (`src/licences`) holds the grammar's text without a change.

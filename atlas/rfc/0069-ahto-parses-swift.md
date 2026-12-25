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
- a call on `super`, which is the parent class's method (the stored call still names no symbol; the caller
  answers read the parent since 2026-12-24, below);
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

### Which calls are callers (2026-12-24)

Diagram: art-e91348d8aa6675615c71 (artifacts/diagrams/swift-call-links.json)

**Asked.** On a real Swift app, all of its Swift in one folder, `impact` on a small file answered 3,672
callers and 157 test files, where a text search found two other files that name its types.
`explain_symbol X.init` listed 474 callers, of which one was right (`X(...)`), and it was not among the
first five. Study 0155 has the cause.

**Found** (main at `857ce7786`, measured 2026-12-24 on Alamofire and two other public Swift packages):

- The site query linked every call with a receiver to every method of that name in any file of the
  language, and ranked a call from the same folder as `method in package`. Every `super.init(...)` was a
  caller of every `init`.
- `Type(...)` was found when asking for `Type`, not for `Type.init`.
- How an `init` is called, to decide what an unknown receiver may link:

| repository | `super.init` | `self.init` | `.init` or `type(of:)` | `value.init` | `Type.init` |
| --- | --- | --- | --- | --- | --- |
| Alamofire | 7 | 13 | 54 | 0 | 0 |
| swift-argument-parser | | 128 | 81 | 9, all on a metatype variable | 4 |
| swift-nio | 30 | 99 | 578 | 0 | 15 |

**Decided.** In the caller answers, for Swift only (the stored rows do not change, so nothing is parsed
again):

- `super` is a caller only of a method whose type is named in the calling class's inheritance clause. The
  clause is read from the references before the class's first member. With no such name, it is not linked.
- A capitalised receiver that no value of the tree is named after is that type only. `self` and `Self` are
  the caller's type or one it inherits from, and `self.init` only the caller's type.
- Any other receiver has no known type. The folder says nothing, because one folder can be a whole app, so
  the row is `method by name only`. An `init` is not linked through such a receiver: a value rarely
  constructs.
- `Type(...)`, with no receiver or a module's, is a caller of `Type`'s `init`, ranked first.
- A call with no receiver, `run()`, from another file is a caller of the method of the caller's own type, an
  extension's too, or of a type named in the inheritance clause of the caller's class. Swift reads it the same
  way: with no receiver it is `self`. No other type's method of that name is linked. See "Calls without a receiver".

**Built.** `callSitesSQL` marks the rows and `swiftCalls` reads the receiver over all of them;
`addSwiftCalls` reads types, members and inheritance names from `symbols` and `symbol_refs`. `impact`,
`explain_symbol`, `explain_change` and `relevant_tests` all go through this query. `TestSwiftCallLinks`
fails on main. Callers of other languages are the same as before; the
words and the order of their tests change, see the end of this section.

**Result on Alamofire** (every method and type asked):

- Of the 4,299 rows of the answers that were not cut, 712 are gone: 709 calls on `super` and 3
  `JSONSerialization.data`. One of them was right: `super.cleanup()` in `UploadRequest.swift` reaches a
  grandparent's method. 269 `init` calls are added, of which 6 are wrong (`Result { ... }` is the
  standard library's initialiser and is linked to the repository's extension of `Result`).
- Two independent random samples of 100 rows, judged by reading the code, had 41 wrong before and 53
  after. A sample of 100 cannot see a change of this size (only about 7 rows in 100 differ). Taking both
  samples and the whole difference together, the share of wrong rows goes from about 47% to about 43%.
  What is left is mostly calls on receivers of unknown type.
- Among the first five rows of each answer, rows from `super` calls went from 585 of 2,213 to 13 of 1,852,
  and the 13 are right.
- Cost, median of 9 runs: `impact` 65 to 86 ms became 102 to 120 ms, and `explain_symbol` 112 to 129 ms
  became 139 to 166 ms. A tree with no Swift file runs the same statement as before: the four agent benchmarks are
  within run-to-run noise of main.

**Stays unlinked or wrong.**

- A `super` call to a method of a parent outside the tree. (Methods further up, and calls in an extension: solved, see
  "Calls without a receiver".)
- A static method called on a subclass, a protocol's static called on a conforming type, and a type alias
  or a generic parameter as receiver.
- An `init` reached through `.init(...)`, `type(of:)` or a metatype variable, and `Type(...)` where the
  repository only extends a type it does not declare.
- Two types with one name cannot be told apart. A class named in a generic constraint of the inheritance
  clause counts as a parent. A trailing closure after a type name can match an initialiser of another
  shape.
- Which method a call on a value of unknown type reaches: it stays `method by name only` (a property and a parameter
  with a written type: solved, see "Values whose type is written").

**A guessed test says so, in every language.** `impact`, `explain_change` and `relevant_tests` said "calls X" of a test
also when only the name linked the call to X. Such a test now says "may call X (by name only)", and in `explain_symbol`
its row ends with "by name only". `impact` and `explain_change` listed tests by path; they now list the nearest first,
as `relevant_tests` did. A call in a Rust macro that writes tests is as near as the call itself, no longer always the
nearest. No test is added or taken away, but a cut list keeps the sure ones. `TestAGuessedTestSaysSo` holds this for Go
and Swift.

**Time on a Swift app of 721 files**, whole command with its start, median of 7: `impact` on three files 128 to 181 ms
before and 159 to 200 ms after; `explain_symbol` of an `init` by its type 148 and 192 ms, of every `init` 172 and 210 ms.

### Calls without a receiver (2026-12-24)

Diagram: art-e91348d8aa6675615c71 (artifacts/diagrams/swift-call-links.json)

**Asked.** On the same app, 40 names were compared with the source by hand (2026-12-24). The definition was right in 40 of
40. The callers were right in 31, incomplete in 5 and too many in 4. The first cause of the incomplete ones: a method
called without `self` from another file of its type.

**Found.** The parser links a call with no receiver only inside one file. The caller query linked one from another file
only when the callee is no member of a type. An extension in a second file, which is how Swift splits a large
type, therefore had no callers: a method with 5 showed 0. The same for a helper in an extension of `XCTestCase`: used in
22 test files, 2 shown.

**Built.** `swiftBareCalls` adds these rows to `callSitesSQL`. It reads the members
and the inheritance names that `addSwiftCalls` makes for the query, so nothing is stored and nothing is parsed again. The rows say `method of
its type` or `method of the parent class` and are among the nearest. `TestSwiftBareCalls` fails without the rule.

**Result.** The two names now show 5 callers and 23 rows. Over the files of a comparison of 22, 14 callers are
new; all 14 were read and are right. Four rows by name only left two answers that were cut at 500 rows, in favour of four
of the new ones. `explain_symbol` on five names, whole command, median of 7: 169 to 211 ms before, 181 to 214 ms after.

The 40 names and three more that had failed, compared again line by line, before and after this rule: 31 and 34 of 43 exact,
58 and 48 lines missing, 9 and 9 rows too many. All 10 callers added are right, none is wrong and none is gone.

**Parents further up.** Only the names in the class's own inheritance clause counted at first, so a helper in an extension of
`XCTestCase` with 30 calls showed 2: most of those test classes inherit from it through a class between. `addSwiftCalls` now
follows the clauses by name (`swa`), at most 6 levels, which also ends a cycle. It holds for a call with no receiver, for
`self` and for `super`. A level above the first counts only when no nearer class declares the method; without that, every
`super.init` would be a caller of every ancestor. An extension in another file inherits as its class does. `TestSwiftParentsUp`
has two levels, an extension, an override between and a cycle.

On the same app that helper now shows its 30 uses, and six such helpers 358 instead of 239. A use of a name with two
definitions is counted for each, as before. Of the 43 names, one has 2 callers more, both right; none is wrong. `impact` on
the 22 files gives the same rows in the same time (152 and 153 ms), and `explain_symbol` takes 154 to 165 ms against
160 to 170 ms.

**Stays unlinked.** A method that a protocol's extension gives to a type which conforms in another extension, and a method
called inside a nested type. Classes are followed by name, so two classes with one name share their parents above the
first level, and for an extension in another file at the first level too. A generic argument in the clause counts as a parent:
with `class Cell: Base<Model>`, a bare call in `Cell` can be shown as one of a method of `Model` or of its parents. Of the
2,376 clauses of the app 2 hold a generic argument, both on a struct, which this rule does not read.

### Values whose type is written (2026-12-25)

Diagram: art-65d68f22adf7a9410f60 (artifacts/diagrams/swift-value-types.json)

**Asked.** `impact` on a file of the same app named 1,004 callers, 1,002 of them by name only. The real ones, `own.move()` on a
property `lazy var own = Lines(view: self)`, stood among calls of other types' `move`.

**Found.** About 21,800 calls of a method the app declares are on one named value. The lake already holds the type of
4,031 of them: 2,898 on a property and 1,133 on a parameter. For 2,490 that type itself declares the method.

**Built.** `addSwiftValues` reads three things from the stored rows, so no file is parsed again:

- A property's type is the one written right after its name (`own: Lines`), or the initial value `Lines(...)` when that is the
  whole value. Where the use starts tells them from `[Lines]` and from a type further on. `Lines.Mode` is not `Lines`.
- A parameter's type is in the caller's signature, optional or not. A parameter hides the property of its name, also when its
  type is not read (`own: [Other]`, `own: Box.In`): then the call is by name only.
- A method of that type is a caller row `method of its type`, and one of the nearest type it inherits from
  `method of the parent class`. Both stand before the guesses.

No row is dropped, and a property declared twice counts only when both have the same type.

**Result on the app.** The calls on `own` moved from place 398 of the answer to place 3. Of the rows that moved up over 22 files, all 23
that were in both cut answers are right. Over 45 random names no place was lost, and 12 of 469 rows by name only became sure. So
the gain is large for a file reached through properties and small on average. The 43 names compared with the source stay at 34 exact.

**Time.** `impact` on three files, median of 8 alternating runs: 161, 153 and 167 ms before, 174, 170 and 179 ms after. About 5 ms read
the properties, the rest is the lookup of parents and a longer query. Reading only the types that lead to an asked method took
away about half of what it cost at first. A tree with no Swift file runs the same statement as before.

**Could be wrong, until step 1 of the next section.** A local value that hides a property of the same name was not stored, so its call was shown as a sure caller of the
property's type: `let own = Other()`, `{ own in ... }`, `for own in`, `if let own = x as? Other`. On the app a script checked 484
newly sure places of 60 method names against their functions: 11 have such a local value, all of the property's own type (read by
hand), and no wrong one was found. A property of the metatype `Lines.Type` is still read as `Lines`, since only the first name is stored.

**Not solved.** A local value (`let x = Lines()`, about 3,000 calls with a written type) needs the parser, which knows its scope. For
`let x = make()` (about 8,900) the type is the return type in the signature of `make`. Two methods told apart only by their argument
labels stay one name, because a call stores the number of its arguments. These three need a place for a
receiver's type and get their own design in this document first.

### Local values, return types and argument labels: the design (2026-12-25, steps 1 and 2 built)

Diagram: art-65d68f22adf7a9410f60 (artifacts/diagrams/swift-value-types.json)

**Asked.** What is left after "Values whose type is written": about 3,000 calls on a local value with a written type, about
8,900 on one that a call makes, and methods told apart only by their argument labels.

**Found in the code.** The parser walks a function with its locals at hand (`declared` in `src/parse/treesitter.go`), but a
Swift call was stored as `none` whether its receiver is a local or a property. `calls.resolution` already has the value
`local`, and the caller queries already read it. `calls` has no place for a receiver's type, and only the number of arguments.

**Step 1: a local is stored as a local (built 2026-12-25).** A call whose receiver starts with a local value has the resolution
`local`, and such a call gets no type from a property or a parameter of that name. `swiftLocal` in `src/parse/treesitter_swift.go`
reads a function's locals once, each with the bytes where it is seen: `let` and `var`, `if let`, `guard let`, `while let`, `for`, a
closure's parameters and captures, `catch`, the values of a `case` (in a `switch` or a condition) and a nested function's parameters.

- A value is not seen in the expression that makes it, in the `else` of its `if let` or `guard let`, or after its block.
- `if let own`, `guard let own = own` and `let own = own ?? x` are what the name already meant there, so nothing changes for the call.
- `if let own = self.own` is the property again, also inside a block where another local value has the name. When a parameter of the
  function has it, the value is stored as a local without a type, since the callers' query would read the parameter's.
- With this no way to a wrong sure caller by a hidden name is known but the ones under "Not read". `TestSwiftValueTypes` had four such
  rows before.
- 88 calls of the app are on a value that a `case` in a condition binds (`if case .leaf(let own) = v`). A `case` gives no type.
- Not read: a bare call of a local closure or a nested function, `move()`, still links by name, and so does a value at the top of a
  file. The parameter of a property's setter is not seen as a local.
- **Found on a Swift app: this step alone makes answers worse.** Of 380 sure rows for the 34 methods called on a value that hides
  another, 19 at 7 places became rows by name only, and all 7 had been right: a local value mostly has the type of the property it
  hides. No wrong row was there to remove. So steps 1 and 2 are one change.

**Step 2: the type of a local (built 2026-12-25).** One new column, `calls.receiver_type`, NULL where nothing is known:

| Source | Stored |
|---|---|
| `let x: Lines`, `let x = Lines()`, `x as? Lines` | `Lines` |
| `let x = make()`, `let x = self.make()` | `make()` |
| `let x = store.make()` | nothing at first: the type of `store` comes first |

The parser writes what stands in the source and looks nothing up, since `make` can be in another file. The query reads
`make()` from the signature of the functions of that name: the caller's own type first, then the nearest it inherits from, then those
outside any type, and only when all of that place return the same type (`swg`, `swf`). A local closure or function of the name hides them all.
A list, a closure, a tuple, a generic parameter and `some P` give nothing. Files written before have no such column and are read
by name with the newer ones, as with `imports.kind`.

Results on the app (721 files):

- 9,556 of 28,267 calls on a local value have a type, 2,505 of them through `make()`.
- `impact` on 22 files: 1,731 sure rows instead of 1,567, no place became less sure. Of 191 method names, 55 places became sure and 4 of
  the 7 above stay by name only: a closure's parameter with no written type, and values made by a chain of calls.
- 50 newly sure places picked at random were read in the source: all are right. The 43 names stay at 34 exact.
- `impact` takes 182 instead of 177 ms (median of 22 files, a Mac).
- Parsing 64 KB of the Swift sample takes 34.2 instead of 34.1 ms, which is noise (median of 7 alternating runs, a Linux server), with 2,822
  instead of 2,481 allocations. 20,000 locals of one name in one function stay in step with their number.

**Step 3: argument labels.** Not decided. A label tells `move(to:)` from `move(by:)`, and a signature holds the labels, a call
does not. First count how many rows of the caller answers name two methods of one type and one name. If they are few, this step
is dropped.

**Rejected.** A table of all locals: every reader would need a join by byte range to find the one in scope, while the parser
knows it when it reads the call. The type in `qualifier`: that column says what is written before the dot, and the readers
of other languages rely on it. Asking the Swift compiler: it needs the project to build, and ahto reads repositories that it cannot build.

**Cost.** `SwiftVersion` goes from 7 to 8, so every Swift file is parsed again once, and no other language's. The new column is NULL
for the other languages. On the app, which is Swift only, the `calls` files grow by 4.4% (1.57 to 1.64 MB).

**Done when.** For each step a test that fails before; the 43 names compared with the source lose none of their 34 exact answers;
50 newly sure places picked at random are read in the source; and the time of `impact` on the 22 files is written here.

### open and async as plain names (2026-12-24)

Diagram: none (one function, `swiftInput`, no part changed)

**Asked.** `explain_symbol` named a caller in a Swift app of 721 files "t" instead of its function.

**Found.** The grammar reads `open(…)` or `async(…)` at the start of a statement as the modifier or the effect of a
declaration. In a `switch` it then lost the class around the call: in one file 338 members had no class, and a
`let t` of a `case` became a constant from line 4 to the end of the file. Of the 43,271 symbols of the app 367 were
without their class, in 2 files.

**Built.** `swiftInput` gives the grammar another first letter for a call of these two names, `open(set)` excepted.
Names and positions are still cut from the source itself. `SwiftVersion` goes up by one, so that Swift files are parsed
again and no other language is. `TestSwiftKeywordsAsNames` holds the case.

**Result on the same app.** 29 symbols in one file are still without their class. That file holds comment marks in string
literals (`"/*"`), which the grammar takes for a comment; not solved here. In 39 files more the grammar reports a
problem at `()` as a value, such as `.success(())`; no symbol is lost there.

**Cost.** 17 ms for the 17 MB of the app, 0.2 ms before, and one copy of a file that calls one of the names (170 files).
Parsing 120 of its files: 517 to 617 ms before, 521 to 547 ms after, which is noise.

# Parsing

ahto parses the source files of the lake into tables of declarations, imports, calls, comments and syntax trees, once per distinct blob. A crawl does it after it
publishes, so the code browser, the workbench and SQL can ask what a function calls, who
imports a package or where a name is used.

## Languages

ahto parses Go with Go's own `go/parser` and every other language with a tree-sitter grammar.
The [languages table](../README.md#languages) lists them with their extensions.

The grammars are vendored under `third_party/treesitter` and compiled into `ahto`
with cgo. A build without cgo parses Go only. The Noir grammar is GPL-3.0, so the binaries
ahto ships leave it out; build with `-tags noir` to parse `.nr` files.

## Swift

The Swift grammar ([alex-pinkus/tree-sitter-swift](https://github.com/alex-pinkus/tree-sitter-swift),
MIT) is a Go module pinned to the commit that carries its generated parser. A file with a zero byte is not
parsed and is recorded as a syntax error.

- Declarations: functions, methods, initialisers, `deinit`, subscripts, properties, classes,
  structs, enums and their cases, actors, protocols, type aliases. The members of an extension
  belong to the extended type. An operator function is a function named by its operator.
- Exported means `public` or `open`; a member with no modifier in a public protocol or extension
  counts too, and so do the cases of a public enum.
- Calls are matched by name. ahto has no types, so overloads and protocol dispatch resolve to the
  first declaration of that name. A method call on a value (`xs.map(f).find(1)`, `a?.all().find(1)`)
  or on a member written without its type (`.leaf()`) has the resolution `value` and names no
  symbol. A subscript is no call.
- A member read from a capitalised name (`Kind.value`, `Store.open()`) is a use of that type,
  unless the name is a local or a parameter of the function.
- Tests: a function with `@Test`, and a `test...` method without parameters of a class in a file
  that imports XCTest.
- Some code the grammar reads with errors, for example `()` written as a value (`.success(())`) or
  `/*` inside a string literal. Such a file is marked as parsed with syntax errors and keeps what
  was read. A generic initialiser of a qualified type (`Ns.Leaf<Int>()`) is not seen as a call.

## Dart

The Dart grammar ([nielsenko/tree-sitter-dart](https://github.com/nielsenko/tree-sitter-dart), MIT)
is a Go module pinned to a tag.

- Declarations: functions, methods, getters, setters, operators, constructors, fields, top-level
  variables and constants, classes, mixins, enums and their values, extension types, named
  extensions and type aliases. The members of an extension belong to the type it is on.
- Exported means the name does not start with `_`, also for a member of a private class. The members of
  an extension without a name, or with a private one, are not exported: no other library can use them.
- Calls are matched by name. ahto has no types, so an overriding method and the one it overrides
  look alike. A method call on a value (`xs.map(f).find(1)`, `a?.all().find(1)`) has the resolution
  `value` and names no symbol.
- A capitalised name is a use of that type when a member is read from it or set on it (`Kind.value`,
  `Store.open()`, `Kind.on = true`), in a pattern (`case Level.low`) and as a value
  (`find.byType(MyScreen)`), unless the name is a local or a parameter of the function.
- A bare name reaches another file only through an import, also in the same folder. A method that a
  subclass in another file calls with no receiver (`grow()` for `this.grow()`) is not linked to it.
- Imports: `package:` and relative paths, `show`, `hide` (not applied) and `as` prefixes, `export`,
  `part` and `part of`. A `package:` path is matched to the folder whose `pubspec.yaml` has that name.
- Tests: a `test()` or `testWidgets()` call with a title written as a plain string and a body.
- Files that end in `.g.dart`, `.freezed.dart`, `.mocks.dart` or `.pb.dart` have the role
  `generated`.

## The tables

| Table | One row per |
|---|---|
| `parse_status` | source blob: parsed, parsed with syntax errors, or skipped (too large or generated), with its language and parser |
| `symbols` | declaration: function, method, type, struct, interface, variable, constant or field, with its signature, body hash and doc |
| `imports` | import of a file, with its alias |
| `symbol_refs` | identifier that uses a name, resolved to its declaration in the same file when it can be |
| `calls` | call, with its callee, how it resolved and the declaration it is inside |
| `comments` | comment, with the declaration it documents and whether it is a directive |
| `syntax_nodes` | node of the raw syntax tree; the `syntax_tree` view gives each node its index, parent and offsets |

One parse has a limit of parser work that grows with the size of the file, far above what real code
needs, and so have the rows made of a file. The work on one file over 4 KB ends after 20 seconds, on one
of up to 64 KB after 5; the slowest of 171,000 real files took 0.6 and 0.05. The memory of the parser has such a limit too, so a larger `lake.parse.max_bytes` also lets one
file take more memory. The code in a file may be nested up to 130,000 levels deep, three times the deepest
file we found in the history of large public repositories; a few forms reach the limit of memory a little earlier. A file over a limit, such as some unfinished or damaged ones, is recorded as a syntax error with no rows, and
the parse goes on with the next file.

`ahto query schema <table>` gives every column with what it means. The full design, and what
is still to come (cross-file symbol resolution), is in
[the source intelligence design document](../atlas/rfc/0004-ahto-source-intelligence.md).

## When files are parsed

A crawl parses the new source blobs after it derives the read models, and
`ahto parse [--repo]` does the same on its own. `crawl --no-parse` leaves the parse stage
out for one crawl, and `lake.parse.enabled: false` for every crawl; `ahto parse` catches up
later.

A blob is parsed once, and parsed again only in two cases:

- **Automatically, when ahto's extraction changes.** Each `parse_status` row records the
  extraction version that wrote it (the last word of `parser`, such as `v1`). When a newer
  ahto extracts more or differently, the next crawl or `ahto parse` parses every blob an
  older version parsed and drops its old rows, in the same publish. Nothing has to be
  dropped by hand.
- **On purpose, with `ahto parse --rebuild`.** It parses every source blob again, whatever
  version parsed it, and replaces its rows. Use it after a crash or an interrupted run you
  do not trust, on a lake whose parsing tables look wrong, after changing
  `lake.parse.max_bytes` or `skip_generated`, or to write the tables anew. It takes
  `--repo` (only the blobs of those repositories), `--no-syntax-nodes` and
  `--lock-timeout` like the rest of `ahto parse`.

Either way the new rows and the dropped ones are published together, so a blob never
counts twice. `ahto parse` reports how many blobs it parsed again as `reparsed`.

## Free disk space

Before each slice of a parse, ahto estimates what the slice will write and stops with an
error that names the data folder if the free space is below that estimate plus
`lake.parse.min_free_bytes` (default 1 GiB). Slices already published are kept, and a later
`ahto parse` continues.

The estimate is the slice's source bytes times the ratio your own lake measured: the bytes of
its published parse files divided by the source bytes they were parsed from, with a quarter
added as headroom. Before the lake has any parse history the ratio is 1 with `syntax_nodes`
and 0.5 without. For a sense of scale, a lake of 6,400 source files wrote 0.93 of the source
size with `syntax_nodes` and 0.23 without.

`min_free_bytes` is the one setting that loosens the check:

- A positive value is the reserve kept free beyond the estimate. A host with less than that
  free refuses to parse.
- `0` keeps no reserve: a slice is refused only when the estimate itself does not fit.
- A negative value, for example `-1`, turns the check off.

Set it in the `lake.parse` section of the configuration.

## Memory and workers

A parse runs one worker per CPU, and each worker keeps tree-sitter's C memory, which sits
outside the Go heap (`GOMEMLIMIT`) and outside DuckDB's `lake.limits.query_memory`. On a
gateway with a memory cap, such as a systemd `MemoryMax` or a container limit, that memory
adds up with the other two, so the worker count is the smaller of the CPUs and what the
memory left over by those two limits holds, at 256 MiB per worker: a 10 GiB unit with
`query_memory: 3GB` holds 15 workers, a 4 GiB host with the default `query_memory` 6. The gateway's DuckDB engine counts, the stage share does not: a stage engine runs before the workers start or after they end. `lake.parse.workers` sets the count yourself;
0, the default, derives it. When `GOMEMLIMIT` is set, the count is derived from that limit instead of the one ahto computes, so a host with `GOMEMLIMIT=4GiB` on a big machine keeps its workers. Each run logs one `parse: workers` line with the count, the CPUs, the host memory and the rule that chose it. A host without a limit, or with plenty of memory, keeps one
worker per CPU. The source bytes in flight stay bounded by `lake.parse.max_bytes`.

## Syntax trees

`ahto inspect --ast <ref>:<path>` prints the syntax tree of one file, and the `GetSyntax`
rpc of the [source service](gateway.md#the-source-service) returns it, for any language
ahto parses.

`syntax_nodes` is by far the largest parsing table, and it is on by default
(`lake.parse.syntax_nodes`). For the whole history of golang/go (191,272 distinct Go blobs,
6.90 GB of source) it is 1.04 billion rows and 3.1 GB on disk, out of 4.84 GB for all the
parsing tables, and it adds 18 to 28 s to a parse that takes 30 s without it (Apple M4 Pro,
14 cores, measured 2026-11-23). `--no-syntax-nodes` on `crawl` or `parse` leaves it out for
one run; `inspect --ast` and `GetSyntax` then parse the file again when asked, `GetSyntax`
only up to `lake.parse.max_bytes`.
`ahto storage status` shows its size.

---
kind: study
number: 148
title: One limit of parser work for every language
status: built
date: 2026-12-23
public: true
summary: "Some unfinished or damaged source files take the parser far longer than their size explains. Every tree-sitter parse now has a limit that grows with the size of the file, counted in work and not in time, with a clock behind it for large files. 14,860 real files give the same tree as before, node for node, at the same speed."
---

# What was asked

Diagram: art-599e5300fe50a610bf0a (artifacts/diagrams/ahto-one-limit-of-parser-work-for-every-language.json)

Found while reviewing the Swift parser (RFC 0069): one of its tests took three minutes. The parse of a file
must end in a time that fits its size, in every language, so that one file cannot hold up a crawl. Files that
are parsed today must give the same rows.

# What was found (2026-12-23)

- A grammar's scanner may read to the end of the file to decide on one token, and do so again for the next
  one. The time then grows with the square of the size. tree-sitter asks its caller whether to go on after
  every 100 parse operations, and none of them happens while a scanner reads.
- Error recovery in tree-sitter costs more with each token when a large part of a file is one error.
- ahto hashes the body of every symbol, so a body inside a body is hashed once more for each level.
- After the parse, ahto's own walk looked through all items of a file again for each Rust function (is there a
  `#[test]` before it?), each `mod` line and each re-exported item, and through the text between the last comment and each
  declaration. 4 MiB of very small functions took 30 s, of which the parse was under one.
- tree-sitter v0.25 keeps one flag through a reset when a parse is stopped while it balances the finished tree. The next
  parse with that parser then ends the process with a failed assertion. Nothing in ahto stopped a parse before this limit.

# What real code needs

One check is 100 parse operations or one piece of 512 bytes read. 28,500 files in 12 languages, 480 MB, each at
most 1 MB, on one Mac:

| Language | Files | Checks a kB, middle | 99 in 100 files under |
|---|---|---|---|
| C | 5,297 | 8.4 | 47.6 |
| C++ | 348 | 9.5 | 17.7 |
| Java | 440 | 7.7 | 13.6 |
| JavaScript | 6,000 | 10.9 | 28.9 |
| PHP | 202 | 9.6 | 15.8 |
| Python | 2,759 | 10.5 | 36.7 |
| Rust | 2,580 | 10.8 | 18.2 |
| Swift | 834 | 13.6 | 17.3 |
| TSX | 4,045 | 10.2 | 13.5 |
| TypeScript | 6,000 | 10.0 | 37.0 |

Move (10 files) and Tact (19) are too few to say much. The high figures are small files. The most any file took
was 9,946 checks, for 712 kB.

# What was decided

- **A count, 2,000 checks and one more for each 8 bytes** (`parseChecks`, src/parse/treesitter_c.go). That is nine times the
  most used by a large file, and no file of the 28,500 comes near it. A count gives the same rows for one blob
  on every machine; a clock would not.
- **A clock behind it, 20 seconds, only for a source over 64 KiB** (`parseTime`). It is there for error recovery, where each
  operation costs more. Real files of 1 MB take a fraction of a second. The same clock covers the copy of the tree that follows (`parseClock`): tree-sitter
  looks for the field of a node upward through hidden nodes, and a grammar can put one below the other for a long list.
- **Body hashes stop after 64 times the size of the file** (`maxHashed`). A symbol nested deeper than that has no hash.
- **A parser that was stopped is closed**, never used for another file. A parser costs little next to a file over the limit.
- **No walk over all items for one item.** A node knows its place among its siblings (`tsn.at`), re-exported items are marked
  in one pass, and a comment found too far from one declaration is not measured again for the later ones.
- A file over a limit is a syntax error with no rows, and the next file goes on. No extraction version changes: a file
  within the limits gives the rows it gave.

# What was built, and the proof

- 14,860 different real files of 11 languages, parsed the old way and the new way: every node has the same kind, place
  and field; none is over the limit. 14.6 s before, 14.1 s after.
- `BenchmarkTreeSitter`, 16 languages, five rounds in turn against main: between 1.5 % faster and 1.9 % slower, which is the spread
  of the machine; 3 or 4 allocations more for a file over 64 KiB, none for a smaller one.
- The tables of 14,242 different real files of 10 languages, before and after the walk was changed: not one row differs.
- 400,000 small functions, `mod` lines, items after a comment, or attributes: about a second each. Half as many took between
  3 s and two minutes before. The test compares two sizes and no time: four times the items take four times as long here,
  and 13.6 to 14.3 times on the code before. A first form asked for 10 s, which a CI machine with the race detector does not keep.
- The copy under the clock costs nothing that shows: 18 benchmarks, five rounds in turn, from 2.2 % faster to 1.7 % slower.
- Every small piece of the sample of each of 16 languages, repeated to 60 and 240 kB: 1,221 pieces. What
  is still far slower at 240 kB than its size explains spends that time in the parser, on a file that is one large syntax
  error or one endless expression; the clock ends it. ahto's own walk shows none.
- Tests: `TestParseStoppedAnywhere` stops one parse at each of its checks and reads another file after it (it ends the
  process on the code without the fix), `TestTablesOfManyItems`, `TestParseChecks`, `TestParseTime`, `TestCopyTreeStops`, `TestParsePieces` (names of several bytes across the border of two pieces),
  `TestBodyHashOfDeepNesting`.

# Module paths (added 2026-12-23)

**Found.** A module path is written out for each name below it, and nothing said how long one may be. The limits
above count the work of the parser, not what the walk writes.

**Decided.** A module path of more than 4,096 bytes is not kept, and neither are further ones once a file's
paths take more than 1 MiB and 16 times its size (`tsx.join`). The names below such a path have no import row;
the rest of the file is read as before. One function joins paths for all languages; four had their own.
A Rust glob use of such a path puts its scope over the limit of ADR 0051, and a call in a module of such a path gets no list of globs.

**Proof.** `TestLongPaths`: 16 shapes in nine languages, what is kept grows with the size of the file.
`TestPathAtTheLimit`: a path at the limit is kept, one byte more is not. In 181,130 Rust files of published crates
every import, symbol and call is the same as before. `BenchmarkTreeSitter` for Rust, Python, PHP, Java and Cairo, medians
of five rounds in turn against main: from 1.3 % faster to 1.2 % slower, allocations the same.

# Not covered

- Go files, which ahto reads with Go's own parser, do not pass this limit.
- The 20 seconds depend on the machine. A file that needs them has no rows on a slow one and may have some on a fast one.

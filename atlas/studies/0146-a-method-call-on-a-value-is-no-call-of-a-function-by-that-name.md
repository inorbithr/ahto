---
kind: study
number: 146
title: A method call on a value is no call of a function by that name
status: done
date: 2026-12-23
public: true
summary: "The parsers dropped what stood before the dot when it was no plain name, so xs.iter().find() was recorded as a sure call of the function find of the file or the package. impact named 96 callers of one file; 86 of them were such calls. They now have the resolution value and name no symbol."
---

Diagram: art-83e549f5e873ccff3516 (artifacts/diagrams/call-on-a-value.json)

## What was reported

On 2026-12-23 `impact` on one Rust file of 599 commits named 96 callers. The first three were "package
call of find" from files that have nothing to do with it.

## What was found

A row of `calls` keeps the name that is called and its qualifier, the plain name before the dot
(`s.rt` of `s.rt.Run()`). Before `.find` in `xs.iter().find(1)`, `xs[0].find(1)` or `"a".find(1)` there
is no plain name, so the qualifier was NULL. A bare `find(1)` also has none. From there on both were
treated the same:

- The tree-sitter languages looked the name up in the type the caller is in, in the file, and in its
  imports. They wrote `same_file` or `import`, which every reader takes as certain.
- Go wrote `none`, which `explain_symbol`, `impact`, `relevant_tests` and the page's code graph read as
  a call of the same package.

A new test with five languages showed it in every one. In ahto's own Go code 5,739 of 143,880 calls are
of this kind, and 1,789 of 18,663 in its web page.

## What was built

- `calls.resolution` has one more value, `value`: a method call on a value with no plain name. It has no
  qualifier, no import path and no symbol. The readers ask for the resolutions they know, so none of
  them changed.
- It is written for Go, for every tree-sitter language, and for calls inside a Rust macro.
- Rust, TypeScript and JavaScript blobs parse again with the next `ahto parse` (ADR 0047), because there
  a method often has the name of a function. The other languages keep their version: their blobs get
  the new value when they change, since a new version would parse every blob of a lake.

## Measured

One lake of five repositories (69 million calls), limit 500, the same questions before and after:

| Question about the Rust repository | callers before | after |
|---|---|---|
| `impact` on the reported file | 96 | 10 |
| `explain_symbol` find | 332 | 282 |
| `explain_symbol` open | 249 | 246 |
| `impact` on a file with `open` and `new` | 308 | 307 |

For three files of that repository, all 91 callers that disappeared were checked against the source: near
each named line the method is called on a value with no plain name. The parser allocates as much as before
(20,805 for one Go file, 932 for one Rust file); its time differs less than the
noise of the machine.

Parsing the Rust, TypeScript and JavaScript blobs again took 71 s, with four threads.

## What is left

- A method call on a name whose type is not known (`v.json()`) still names every method `json`. It is
  ranked last and says "by name only". Go drops it when the caller's signature shows another type; the
  other languages do not have that rule yet. Since 2026-12-24 Go also drops it for a method that is not exported when the
  caller is in another package (RFC 0007).

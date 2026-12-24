---
kind: study
number: 155
title: Every super call was a caller of every Swift method of its name
status: built
date: 2026-12-24
public: false
summary: "impact and explain_symbol listed far too many callers for Swift: a call with a receiver was linked to every method of that name, so every super.init was a caller of every init. The caller query now reads the receiver for Swift."
---

# What was asked

Diagram: art-e91348d8aa6675615c71 (artifacts/diagrams/swift-call-links.json)

On a real Swift app, `impact` on a small file answered 3,672 callers and 157 test files, where a text
search found two other files that name its types. Find why, and fix it.

# What broke and why

Read on main at `857ce7786`, 2026-12-24.

- `callSitesSQL` (`src/source/agenttools.go:648`) links any call that has a receiver, and resolution
  `local` or `none`, to every method of that name in a file of the same language
  (`src/source/agenttools.go:665`). The receiver is not read.
- A call from the definition's directory ranks as `method in package`
  (`src/source/agenttools.go:656`). A Swift app can keep all its files in one folder, so nearly every
  row ranked first.
- `super` is such a receiver, so `super.init(...)` was a caller of every `init`. RFC 0069 already said a
  call on `super` is not linked, which held for the stored call only.
- `Type(...)` names the type, so asking for `Type.init` did not find it.

# Evidence

On Alamofire, 2026-12-24, asking every method and type: of the first five rows of each answer, 585 of
2,213 came from `super` calls. A random sample of 100 rows had 41 wrong, 9 of them `super.init` to
unrelated types.

# The fix

RFC 0069, "Which calls are callers": `super` is the parent only, a type's name is that type only, an
unknown receiver is matched by name alone and never to an `init`, and `Type(...)` is a caller of
`Type.init`. `TestSwiftCallLinks` fails on main. The numbers after are in that section.

# What stays unproven

The sample was judged by reading code, not by a Swift compiler's index. The app the report came from was
not measured again. The same `super` calls in other languages are not changed here.

---
kind: rfc
number: 60
title: One picture format with a strict checker and a Mermaid subset
status: proposed
date: 2026-12-16
public: true
summary: "A picture is a small JSON object of six kinds (sequence, diagram, chart, table, page, text) that an owner's ask carries to the phone inside a hashed detail section of kind visual. src/picture is the one implementation: a strict checker that reads the bytes in place and refuses the whole picture with a typed reason, a text form for screens that cannot draw it, a reader for a safe Mermaid subset (anything else is sent as its text), and make, mask and reseal. The phone gateway runs the checker on every visual section before it forwards a detail. The terminal app and the phone are apps that call ahto; neither keeps a second copy."
---

# One picture format with a strict checker and a Mermaid subset

PRD 0013. Implements the design of the terminal app's RFC 0021, sections "One picture format with
the phone" and "Pictures in asks, phase 1" (2026-12-16), which wrote the checker, the text form and
the Mermaid reader as a specification and left them unbuilt. Extends RFC 0052 (the phone link: the
detail, its hash, `canonical`) and ADR 0081 (this package is the one copy). Not built here: the
frames that carry a page's large images by hash (issue 1723). Status: proposed; the package and the
gateway check are built in the PR that adds this document.

**In plain words.** An agent that asks the owner a question can attach a picture: a sequence of
messages, a diagram of boxes and arrows, a chart, a table, screenshots of a page, or plain words.
The phone draws it. Because the phone draws what a program sent, the format must be small, closed
and checked the same way everywhere: nothing in a picture is fetched, run or opened as a link, and a
picture that breaks one rule is refused whole, with the reason.

## Decided in the design (engineering, not owner calls)

- **One implementation.** `src/picture` is the only code that knows the format (owner rule,
  2026-12-16: ahto is the open source base; the terminal app and the phone are closed apps that call
  it). It replaces the Rust written for RFC 0021, which was never compiled and is not landed.
- **The checker reads bytes and builds nothing.** `Check([]byte)` is a scanner over the JSON as it
  arrives: no decode into values, no copy of a string unless it has escapes, a pooled scratch, so a
  picture that passes allocates nothing (numbers in the Proof). A typed `Picture` exists for
  making, masking and the text form; the typed value is written back through the same checker
  (`Make` checks what it writes), so there is no second set of rules.
- **make, mask and reseal stay in the shared core.** Masking is the gateway's own
  `internal/redact` (secret rules, control characters), given to them as a `Masker` by the picture
  service, so the terminal app does not carry a masker for pictures and the phone hub does not link
  the secret rules.
- **Where a picture travels.** A detail's `canonical` (RFC 0052) is the JSON of the terminal app's
  detail builder: `{id, kind, sections: [{title, body, kind?}], answers, ...}`. A section of kind
  `visual` has the picture's JSON as its `body`. The section sits inside `canonical`, so the hash
  covers the picture: change one word and the hash changes, and an answer signed for the old picture
  is refused. RFC 0052's "no sections" meant the proto: `PhoneDetail` has `canonical` and nothing
  else; the sections are inside it.
- **Refusal is whole.** One broken rule refuses the picture and, at the gateway, the detail.

## The format (schema 1)

Every picture has `kind` and may have `id` (at most 128 bytes), `title`, `text` (its words, shown
where it cannot be drawn) and `for` (`option_one` to `option_four`, the answer it shows). No key
outside its kind's list is taken. A key twice in one object is refused.

| kind | keys | rules |
|---|---|---|
| `sequence` | `participants` `[{id,label,icon}]`, `steps` `[{from,to,text,reply,mark}]`, `groups` `[{label,first,last}]`, `focus` `[step]` | 1 to 8 participants with unique ids; a step names two participants; step numbers run from 1 to the number of steps; a group ends where it starts or after |
| `diagram` | `nodes` `[{id,name,detail,kind,x,y,w,h,group,state,note}]`, `edges` `[{from,to,label,style,state}]`, `groups` `[{id,label,x,y,w,h}]`, `width`, `height` | 1 or more nodes with unique ids; an edge names two nodes, a node's group names a group; every size is 0 to 4000 and a box ends inside 4000; a given `width` or `height` is above 0 |
| `chart` | `type` (`bar` or `line`), `labels`, `series` `[{name,values,state}]`, `unit` | 1 to 8 series, one value (a number or null) per label; at most 400 points |
| `table` | `columns`, `rows` | 1 to 64 columns; each row as long as the columns; a cell is a text, a number, true, false, null or `{text, state}` |
| `page` | `address` (text, never a link), `shots` `[{label,width,png}]`, `changes` | 1 to 4 shots; `png` is a PNG or JPEG in standard base64 with padding (magic bytes read from the first 12 decoded bytes); `width` above 0 |
| `text` | only the common keys | `text` is required and not empty |

Caps: 400 parts in any list, a text at most 64 KB, a picture at most 1 MiB as JSON (a detail is at
most 64 KiB, which holds first), 20,000 units (a node, row, item or point each). Closed lists:
states `new changed removed asked error ok`; icons `phone mac person agent gateway db queue key web
cloud money file test app` (a participant's `icon`, a node's `kind`); edge styles `flow data event
fail call learn lease` (a renderer may draw the last three as `flow`).

### Refusals

`Check` returns a `*Refusal{Code, Field, Msg}`: `not_json`, `too_big`, `not_object`, `unknown_kind`,
`unknown_key`, `duplicate_key`, `bad_type`, `too_long`, `too_many`, `missing`, `bad_id`, `dangling`
(names a participant, node, group or step the picture does not have), `bad_value` (outside a closed
list or a range), `bad_image`, `too_many_units`, `bad_for`. The message is for a person and is also
what the agent is told.

### Text form

Written by `TextForm` (the agent's own `text` first, then the rule, cut at 64 KB with an ellipsis):

- sequence: one numbered line per step, `3. Gateway → Auth: refresh`, with `(reply)` after the
  receiver and the mark in words (a step in `focus` with no mark reads `(asked)`), then one line per
  group, `2–3: on 401`;
- diagram: one line per node (`name (detail) (state): note`), then one line per edge
  (`A → B: label (state)`);
- chart: one line per series, `name (state): Mon 3 min, Tue none`; one space stands before the unit,
  whatever spaces the unit was given with (`"ms"` and `" ms"` both read `120 ms`), and a unit of
  spaces alone is left out;
- table: the columns, then one line per row, cells joined by ` | `, a cell's state in words;
- page: the address, one line per shot (`Picture 1: phone (390 wide)`), then `- change` lines.

The sequence and diagram rules are fixed by the terminal app's RFC and its cases. The chart, table
and page rules were not in the files handed over, so they are decided here.

## Mermaid

`FromMermaid` reads a safe subset and writes a picture; it fetches nothing, runs nothing and uses no
web view. `flowchart` or `graph` (TD, TB, LR, RL, BT) becomes a `diagram` (box shapes, a cylinder
`[(..)]` is a `db`; the links `-->`, `---`, `==>`, `-.->`, `--x`, `--o`, `<-->`; labels as `|x|` or
`-- x -->`; chains and `&`; `subgraph` as groups), laid out in layers (longest path, cycles broken,
each box under its sources). `sequenceDiagram` becomes a `sequence` (participant, actor, `as`, all
message arrows, a dashed one a reply, a cross an error; `Note`; `loop alt else opt par and critical
option break` as groups; `rect`, `box`, `title`, `autonumber`, `activate`, `deactivate`).

Anything else, `click` above all, `@{}` shapes, `create`, a block or subgraph not closed, more than 8
participants, more than 400 parts, or a layout wider than 4000 points, is outside the subset: `Make`
sends the source as a `text` picture and says why, so an ask never breaks. Mermaid over 64 KB is
refused, not cut.

## Making a picture

`Make(input, forCode)`: a view tree (JSON that starts with an object) or Mermaid text; check
strictly; set or compare `for` (a picture that names another option is refused); mask every word
(control characters, secrets, URL passwords); check again; fill a diagram's `width` and `height`
when left out (the far edge plus 16, so the phone and the Mac agree); write `text`; check the JSON
that will travel. Keys of what it writes are in sorted order at every level. Names from the closed
lists and the image bytes are not masked. `Reseal(body)` is what the phone's book does with a section
body: check, mask again, write compact JSON; false when the body is not a picture (the book then
keeps it as text).

## The gateway

`PhoneHub.PublishDetail` (the one place a detail passes from the app to the phone) calls
`picture.CheckDetail(canonical)` before it forwards. A detail whose visual section is not a picture
is refused whole: the phone gets `refused: bad_picture` and the app gets `InvalidArgument` with the
reason. No second validator: the size cap and the snake-case rule that were there stay, and this is
one more check beside them.

**Fail closed.** A canonical that cannot hold a picture (it has neither the word `visual` nor a
`\u` escape) or that does not start with an object (plain text) passes as before. One that starts
with an object and might hold one is read to its end at any depth: a value that does not parse, a
key twice in the detail's `sections` or in one section (a first-key parser and a last-key parser
would read two pictures), a visual section whose `body` is not a text, or bytes after the object
refuse the detail. A phone's own JSON reader may accept what this one cannot, so what cannot be read
is not forwarded.

**Size.** The 64 KiB detail budget is enforced at the hub, on the whole detail: `PublishDetail`
refuses a `canonical` over 64 KiB (`ResourceExhausted`) before it looks at pictures, so the pictures,
their text forms and the other sections share that budget. `Make`'s `max_bytes` caps the picture
alone (default 64 KiB, at most 1 MiB).

**Who masks.** The gateway does not mask a detail, and cannot: the hash covers `canonical`, so a
changed byte breaks the hash the phone recomputes. The app that builds the detail masks, as it does
for plain section text. For pictures the app gets the masker from `PictureService.Make`, which masks
every word with the gateway's own rules before it returns the picture. `CheckDetail` checks the
format, not that a word was masked; checking masking at the hub is a follow-up if the owner wants it.

**Older apps.** A section of kind `visual` was introduced with this format: the terminal app on its
main branch has no such kind (its section kinds are `effects asked who call code facts diff text`)
and the phone app's tests send `visual` only with a picture body (a body that is not a picture is
kept as text there). No shipped sender is known to use `visual` for prose, so refusing one is not
refusing an existing use.

## The picture service

`PictureService` (gRPC and REST, `proto/ahto/picture/v1`) is the terminal app's loopback channel to
this package; the app keeps no copy of the format.

- `Make{source, for, max_bytes}` returns `{picture, text, made_by (VIEW, MERMAID, TEXT), reason,
  refusals[{code, path, message}]}`. It is whole or refused: on a refusal the answer carries the
  refusals and no picture or text (an answer, not an error). `Check{picture}` returns `{ok,
  refusals}` and masks nothing. Both are pure.
- Who may call: the same rule as the phone link. Both need the grant `phone.link` or
  `network.admin` while sign-in is on (`network.admin` alone until 2026-12-24, see the status log); a
  gateway that is public, or open to remote callers without sign-in, does not serve them
  (`picture.*` is denied). They are not MCP tools (`picture.*` is on the MCP deny list): an agent
  sends its picture through `ahto_ask` in the terminal app, which calls this service.
- The masker is passed to `picture.Make`, `Mask` and `Reseal` by the caller (the service passes
  `internal/redact`), so the checker and the phone hub do not link the secret rules.
- Masking is cautious beyond the secret rules: `internal/redact` also masks any `sk-ant-` followed
  by 8 or more of `[A-Za-z0-9_-]`, so a short or cut key is not left in text that is kept or shown.

## Performance (hot path: a detail forwarded to a phone)

`Check` allocates nothing on a picture that passes. `CheckDetail` first looks for the word `visual`
and, only when the detail has a backslash, for a `\u` escape (the only other way to write it); a
detail with neither is not walked.
Numbers are in the pull request that adds this document.

## Reuse, and the duplicates found

- Masking: `internal/redact.Text` (secscan rules, `words.Printable`, git URL redaction). No new masker.
- The base64 alphabet check and the PNG and JPEG magic bytes are read in place; no decoder is added
  (the terminal app's Rust had two decoders side by side).
- Option codes: `option_one` to `option_four` are listed in `picture.OptionCodes`. They are also the
  terminal app's answer codes and the phone's table; this package does not decide them, it only
  names them for `for`. Folding the three lists into one is a follow-up for the apps.
- ahto had no other picture, diagram or Mermaid reader in Go. `ui/app/src/diagram.ts` (RFC 0006) is
  the browser's own diagram and is not this format.

## Decisions taken while porting (the specification was silent or said both)

1. An empty `text` picture is refused (the terminal app's Rust allowed `""`): a picture that says
   nothing is no picture, and the typed form could not write it back.
2. A key twice in one object is refused (`duplicate_key`); a JSON decoder that keeps the last would
   let two readers see two pictures.
3. A key that is known but not of the picture's kind (`nodes` on a sequence) is `unknown_key`.
4. `Make` takes text: JSON that starts with `{` is a view tree, a `[` or `"` start is refused, and
   anything else is Mermaid. The Rust took a JSON value, where a number was an error.
5. Page images are checked by their alphabet, padding and first 12 bytes, not decoded in full, so a
   shot costs no allocation; the largest accepted text is one that fits a 64 KB decoded image.
6. Sizes round to one decimal in the Mermaid layout, as written.
7. The check on `Make`'s own output is the same `Check`; a masked word that breaks a reference
   (two ids masked to the same text) is refused with "no longer holds together".

## Not built here

- Page images beyond the detail cap, carried by hash in their own frames (issue 1723). Until then a
  `page` picture must fit the 64 KiB detail.
- Drawing a picture on the Mac.

## Status log

- 2026-12-16: proposed and built. Sources: the terminal app's RFC 0021 at its commit c80c03a (the two
  sections named above), its unbuilt Rust (the checker, `make`, the Mermaid reader and 240 lines of
  cases, ported to Go table tests), RFC 0052 on origin/main e5c28c14, issue 1723.
- 2026-12-16 (later): follow-up in the same PR. `PictureService` (Make, Check), the cautious `sk-ant-`
  mask in `internal/redact`, the masker passed in instead of imported, and `CheckDetail` made fail
  closed (a key twice, a value that does not parse at any depth, a visual section with no text body).
- 2026-12-22: issue 1776. A unit given as `" ms"` came out as `120  ms`, because the chart rule put
  its own space before a unit that already had one. `TextForm` now trims the unit before it joins it
  (`src/picture/text.go`). The picture's `unit` stays as given; only its
  `text` reads differently. The checker still takes both spellings: refusing one would break an agent
  that sends it. A reader that joins a value and its unit itself follows the same
  rule. Diagram: art-258a4986a87427e13be7 (artifacts/diagrams/chart-text-one-space-before-the-unit-1776.json)
- 2026-12-24: `Make` and `Check` accept `phone.link`. Asked: the terminal app ends its owner's sign-in
  after eight hours without use, and from then on no agent could draw a diagram or put a picture in a
  question, because both calls needed `network.admin`. Found: this record already said "the same rule as
  the phone link", and `phone.link` was there before the service was, but the two calls declared
  `network.admin`; no reason for the stricter choice is written down. Both calls work only on the text
  they are given and keep nothing. The terminal app's own credential holds `phone.link` already and
  sends `Make` with it when no person is signed in, so the app needs no change and no credential gets a
  new grant. Decided: both declare `NEED_PHONE_LINK`; `network.admin` still meets it. Not chosen: a
  grant of its own (one more thing to ask the owner for, with nothing gained), and no session at all (a
  need belongs to the call and not to the loopback address, so a gateway with sign-in that is open to
  remote callers would serve it to anyone). A public gateway, or a remote one without sign-in, still
  leaves `picture.*` out, and so does MCP. What a holder gains: it can have a picture made, and can see
  which of its own words are masked. Cost, timed once per case on an Apple silicon Mac: 3 to 15 ms for a
  source of 64 KiB, 0.21 s and 27 MB allocated for the largest found, a table of almost 1 MB full of
  words that look like keys. Many calls at once were not timed. Test:
  `TestPhoneLinkAloneMakesAPicture` (a holder of `phone.link` alone gets a picture made and checked, a
  reader does not, and the holder is refused every call in the catalog that needs `network.admin`).
  Diagram: art-fc485f57f88fc77fe150 (artifacts/diagrams/pictures-while-the-owner-is-signed-out.json)

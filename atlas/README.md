# Atlas: ahto

The documents about ahto, kept in the repo beside the code. Everything here is a plain
file, so it is versioned, reviewed and merged like code.

| Folder | What is in it |
| --- | --- |
| `prd/` | Product requirements: the problem and how to tell it is solved. |
| `rfc/` | Proposals for how to build something, before it is built. |
| `adr/` | Decisions that were made, and why. |
| `studies/` | Measurements, with the question asked before the result. |
| `specs/` | TLA+ specifications of the protocols, checked with `mise run spec:check` (RFC 0036, `docs/specs.md`). |
| `roles/` | The built-in InOrbit roles for this project: `security` and the engineer of its language. Each line names its source. |

A new document starts as a stub that says so in its first line. Replace its text before you
rely on it.

Add a document with `iohr atlas new prd "Title"` (or `rfc`, `adr`, `study`). It takes the
next free number.

## Numbers

`mise run atlas:numbers` (scripts/atlas-numbers.sh, part of `check`) fails when a document's
front matter `number:` differs from the number in its file name, or when two files of one kind
share a number. Seven pairs that already shared a number are allowed by name in the script
(adr 0036, rfc 0025, studies 0023, 0024, 0025, 0037, 0057): files are cited by number, so none
was renumbered. Found 2026-12-20 (#1921): RFC 0062, ADR 0084 and study 0085 carried the number
of an earlier document; no earlier check read the front matter.

## Diagrams

The same check (scripts/atlas-numbers.sh) fails when a record (prd, rfc, adr, studies) has a
dated section on or after 2026-12-21 and no diagram. A dated section is a heading or a front
matter `date:`/`updated:` field that carries an ISO date. Add a line `Diagram: art-<id>` (art-
plus 20 hex digits) or `Diagram: ![name](atlas/img/name.svg)`. Older records are skipped.

## Sync

Nothing here leaves your machine unless you run `iohr sync`. It sends the documents in
`prd/`, `rfc/`, `adr/` and `studies/` to the project's Decisions space (the one named in
`.inorbit/space`, a local folder that git ignores). A document that was changed in Decisions
since the last sync is reported and never overwritten. `iohr sync --dry-run` shows what it
would do and sends nothing.

`iohr sync` also imports the files in `roles/` into your InOrbit account (signed in
only; `--dry-run` shows what would be sent). The packs are copies of the catalogue: an edit
here is not read back, so change a role in InOrbit.

The keys `kind`, `number`, `remote_id`, `remote_version`, `remote_number` and `remote_sha`
at the top of a document are bookkeeping for sync. They are not sent.

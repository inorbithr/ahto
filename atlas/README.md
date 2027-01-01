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
| `roles/` | The roles for this project: `security` and the engineer of its language. Each line names its source. |

Add a document by copying an existing one of its kind: give it the next free number, in the file
name and in `number:`, and write its `title`, `status`, `date` and a one-sentence `summary`.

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

## Old keys

Nothing here leaves your machine. The keys `remote_id`, `remote_version`, `remote_number` and
`remote_sha` at the top of older documents are left from a tool that is no longer used; new
documents do not need them.

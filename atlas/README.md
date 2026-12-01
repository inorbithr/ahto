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
| `canvas/` | Boards, in the InOrbit canvas format (`iohr.canvas`, version 3). |
| `models/` | 3D models, in glTF 2.0. Empty for now. |
| `roles/` | The built-in InOrbit roles for this project: `security` and the engineer of its language. Each line names its source. |

A new document starts as a stub that says so in its first line. Replace its text before you
rely on it.

Add a document with `iohr atlas new prd "Title"` (or `rfc`, `adr`, `study`). It takes the
next free number.

## Sync

Nothing here leaves your machine unless you run `iohr sync`. It sends the documents in
`prd/`, `rfc/`, `adr/` and `studies/` to the project's Decisions space (the one named in
`.inorbit/space`). Canvas and 3D files stay local. A document that was changed in Decisions
since the last sync is reported and never overwritten. `iohr sync --dry-run` shows what it
would do and sends nothing.

`iohr sync` also imports the files in `roles/` into your InOrbit account (signed in
only; `--dry-run` shows what would be sent). The packs are copies of the catalogue: an edit
here is not read back, so change a role in InOrbit.

The keys `kind`, `number`, `remote_id`, `remote_version`, `remote_number` and `remote_sha`
at the top of a document are bookkeeping for sync. They are not sent.

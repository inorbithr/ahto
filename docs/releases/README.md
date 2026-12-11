# Release highlights

One file per release, named after its tag: `v0.1.5.md`. The release workflow puts the file's
text at the top of that release's notes, above the generated list of pull requests. Every
release tag needs one: the release's first job fails without it. See
[Release highlights](../development.md#release-highlights) for how to write one and
[Releases](../development.md#releases) for the rehearsal that comes before the tag.

## Known changes for the next release

Add a line here when a change alters what an operator sees; write it into `<tag>.md` when the
release is cut, then empty this list.

- `ahto` write commands that call a gateway now send an `Idempotency-Key` and try again with the same key (3 tries) when the gateway says it did not take the call; after a dropped connection they say the change may or may not have been applied and print the key to run it again with; a script can set its own with `--idempotency-key` or `AHTO_IDEMPOTENCY_KEY`. A command whose answer was applied before says `already applied; showing the first result`.

# Release highlights

One file per release, named after its tag: `v0.1.5.md`. The release workflow puts the file's
text at the top of that release's notes, above the generated list of pull requests. Start it from [`TEMPLATE.md`](TEMPLATE.md); `scripts/release-overview-check.sh` checks its shape. Every
release tag needs one: the release's first job fails without it. See
[Release highlights](../development.md#release-highlights) for how to write one and
[Releases](../development.md#releases) for the rehearsal that comes before the tag.

## Known changes for the next release

Add a line here when a change alters what an operator sees; write it into `<tag>.md` when the
release is cut, then empty this list.

None yet.

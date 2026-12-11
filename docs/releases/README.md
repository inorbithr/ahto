# Release highlights

One file per release, named after its tag: `v0.1.5.md`. The release workflow puts the file's
text at the top of that release's notes, above the generated list of pull requests. Every
release tag needs one: the release's first job fails without it. See
[Release highlights](../development.md#release-highlights) for how to write one and
[Releases](../development.md#releases) for the rehearsal that comes before the tag.

## Known changes for the next release

Add a line here when a change alters what an operator sees; write it into `<tag>.md` when the
release is cut, then empty this list.

- A sandbox host now caps all its guests together: `--parent-memory-mib` (default 2048) and
  `--parent-pids` (default 256) of `ahto sandbox host` (#1465). At the default the host admits
  three default guests (640 MiB each) where up to 64 were allowed before, and a guest of the
  largest size (8192 MiB) never fits: raise the flag. A refused sandbox has the reason
  `sandbox_host_full`. The host refuses to start with a cap under one default guest, and
  refuses a `--parent-cgroup` that exists and was not made by ahto.

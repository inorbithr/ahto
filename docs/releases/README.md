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
- A gateway with `protocol.allow_remote` on and sign-in off now asks every write for its write
  token, whatever its listen address and wherever the caller is, a caller on the same machine
  included. If `protocol.write_token` is not set, the gateway makes one at its first start and
  keeps it under its data folder; `ahto write-token` prints it (in a container: `docker exec
  <name> ahto write-token`, or `kubectl exec deploy/ahto -- ahto write-token`). Docker and Helm
  installs keep starting and take no write without it. A gateway behind a reverse proxy on the
  same machine needs the token for writes too. The web app it serves is not given the token, so
  with sign-in off a browser can read but not write; turn sign-in on for that. A request that
  carries a forwarding header (`Forwarded`, `X-Forwarded-For`, `X-Real-IP` and the like) is not
  treated as coming from this machine. `protocol.trusted_proxies` now marks a proxy address
  whose requests are never treated as local; it no longer lets anything write, so if you listed
  a proxy or bridge address to allow writes, send the write token instead. A program that builds
  the gateway itself, without the `ahto` command, refuses to start in that setup with no token
  while it offers a write.
- A gateway behind a reverse proxy must set `protocol.allow_remote`, even when it listens on
  127.0.0.1: a request that carries a forwarding header (`Forwarded`, `X-Forwarded-For`,
  `X-Forwarded-Prefix` and the other `X-Forwarded-*` headers, `X-Real-IP`, `CF-Connecting-IP`)
  is refused by a gateway without it. If the write token cannot be kept (a read-only data
  folder), the gateway logs that it is not kept and `ahto write-token` says why.

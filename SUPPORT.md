# Support policy

Which versions of ahto receive fixes, which systems it runs on, and where to ask for help.

## Versions

ahto follows [Semantic Versioning](https://semver.org). It is a preview: commands, tables
and settings can still change.

Before 1.0, only the latest release receives fixes, security fixes included. Until the
first release, that is the `main` branch. A 0.x minor release may change commands, tables
or settings; the release notes say how to move over.

The support policy from 1.0 on is set before 1.0 is released, and written here.

## Systems

| What | Supported |
|---|---|
| OS and CPU | Linux and macOS, on amd64 and arm64 (the targets of `mise run release`) |
| Git | 2.42.0 or newer |
| Building from source | the Go, Node and pnpm versions pinned in `mise.toml`, and a C compiler for cgo |

Other systems may work, but they are not tested.

## Getting help

- How to install, crawl, query and run the gateway: [README.md](README.md) and
  [docs/](docs/).
- Bugs and feature requests: [GitHub issues](https://github.com/inorbithr/ahto/issues).
- Vulnerabilities: privately, as described in [SECURITY.md](SECURITY.md).
- Contributing a change: [CONTRIBUTING.md](CONTRIBUTING.md).

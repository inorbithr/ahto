---
kind: study
number: 163
title: A Linux program built on a Mac, for tests
status: built
date: 2027-01-01
public: true
summary: "A static linux/arm64 ahto can be built on a Mac with clang and Alpine's own libraries, without a container, in about half a minute. It answers as the published program does and needs about the same memory. It is for tests only: the release stays with its own image and compiler."
---

## What was asked

A limit on memory holds only on Linux, so a change to one has to be tried there. The release
builds the Linux program in a container, which takes the memory and the time that the test itself
needs on a laptop. Can the Mac build a Linux program itself, and is that program good enough to
measure memory with?

Diagram: art-01ce817e715ed01f6aed (artifacts/diagrams/a-linux-program-built-on-a-mac-for-tests-only.json)

## What was built

![A Linux program built on a Mac, for tests only](../artifacts/diagrams/a-linux-program-built-on-a-mac-for-tests-only.svg)

1. Six packages of Alpine 3.25, aarch64: `musl-dev` 1.2.6-r9, `gcc`, `libstdc++-dev` and
   `libgcc-static` 15.2.0-r9, `linux-headers` 7.2.1-r0, `mimalloc2-dev` 2.5.2-r0, unpacked into a
   folder. Nothing is installed.
2. Each package is compared with Alpine's index: the SHA-1 of its control
   part with the index, and the SHA-256 of its data part with the `datahash` of that control part.
3. clang and lld compile for `aarch64-alpine-linux-musl` with that folder as `--sysroot` and
   `--gcc-toolchain`. `CC` and `CXX` are two small scripts that add these flags.
4. `go build` runs with the tag, the musl shim, the 8 MiB thread stack, the static link and the
   mimalloc of the release (`scripts/build.sh`), on a clean checkout, and names the version
   `0.0.0-local`, so nobody takes it for a release.

## What was found (2027-01-01)

The same commit, 662ae086 (0.2.21), as published and as built here, in containers without
network, one after the other.

**Build**: 29 s on an Apple laptop, from an empty build cache. DuckDB comes compiled with its Go module.

**Answers**: version, an empty start, a crawl and a search gave the same output but for the
version's name and the times.

**Memory**: one crawl of ahto's own main (eb98eadb, 1,802 commits, 48 MB), limit 4 GB, two runs
each, in turns:

| Program | Peak of the container | Largest anonymous memory | Time |
|---|---|---|---|
| published | 855 and 860 MB | 486 and 467 MB | 13 and 12 s |
| built on the Mac | 864 and 855 MB | 499 and 488 MB | 12 and 13 s |

The means differ by 0.2 % and 3.6 %. No process was ended for memory.

## What was decided

- It may be used to try a limit on memory, and to run a Linux program without a container build.
- It is never published and never installed for anybody. The release keeps its pinned image.
- It does not compare speed: the release compiles C and C++ with gcc, this build with clang.

## What is not known

- One small repository and two runs each. A large repository was not compared.
- The signature of Alpine's index was not checked, only that the packages match the index.
- Only arm64. amd64 would take the packages of that architecture and was not tried.
- The scripts are not in the repository. They hold this page's steps, and one test needed them.

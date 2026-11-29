---
kind: adr
number: 15
title: rs/xid is replaced by a local module with no init work
status: accepted
date: 2026-11-29
public: false
summary: "go.mod replaces github.com/rs/xid with third_party/xid, a small module of the same import path that makes the same 20-character IDs and does nothing until New is called. rs/xid ran `ioreg` in a child process at every ahto start on macOS, 14 to 24 ms of each command; the median `ahto --version` on the Mac went from 56.0 ms to 40.8 ms."
---

## Context

Owner, 2026-11-29: "we need to severely speed it up", start-up first, "as zero allocation
as possible". Study 0008 ("Package init at start-up") traced every package init of the one
binary with `GODEBUG=inittrace=1`. On the Mac the biggest single cost was
`github.com/rs/xid` v1.6.0: 14 ms on a quiet run and 24 ms on a busy one.

- rs/xid sets `machineID = readMachineID()` as a package variable, so it runs at init. On
  darwin `hostid_darwin.go` looks up `ioreg` on `PATH` and runs
  `ioreg -rd1 -c IOPlatformExpertDevice` in a child process. On linux it reads
  `/etc/machine-id`, which is cheap.
- ahto does not import rs/xid. It comes in through `github.com/mochi-mqtt/server/v2`
  v2.7.9 (the MQTT surface, `src/protocol/mqtt.go`), which calls it once, in
  `clients.go:238`: `cl.ID = xid.New().String()`, to name a client that connected with no
  client ID.
- Go runs every package init before `main`, so the cost was paid by every command, also
  the cached `ahto files` that `entrypoint/main.go` answers before DuckDB opens.

## Decision

`go.mod` has `replace github.com/rs/xid => ./third_party/xid`. `third_party/xid` is a
module with the import path `github.com/rs/xid`, written for ahto (no rs/xid code):

- `ID` is 12 bytes: a 4-byte big-endian Unix time, 5 random bytes read from `crypto/rand`
  on the first `New`, and a 3-byte counter that starts at a random value. Its `String` is
  20 characters of lower-case base32hex, the same shape rs/xid writes.
- Nothing runs at init. `New` does not allocate (its test checks this).
- Only the API mochi uses, plus `NewWithTime` and `Time` for the test, is there. When
  mochi starts using more of rs/xid the build fails, and the missing call is added here.

## Consequences

- Measured on the owner's Mac on 2026-11-29 (load average 30, 31 interleaved runs each,
  the same commit built twice with `scripts/build.sh`'s flags): `ahto --version` median
  56.0 ms before and 40.8 ms after, minimum 51.4 ms and 36.4 ms. The xid init went from
  16 ms, 27,592 bytes and 164 allocations to 0 ms, 72 bytes and 2 allocations. The sum of
  all package inits went from 35.2 ms to 16.9 ms.
- On linux (the demo server) the gain is small: rs/xid only read a file there.
- An ID is not tied to the machine any more, only to the process (its random bytes).
  mochi only needs it to be unique among the broker's clients.
- `TestMQTT` now connects with no client ID and checks the 20-character
  `AssignedClientID`, so CI runs the stand-in. The module's own test
  (`cd third_party/xid && go test ./...`) checks the encoding against `encoding/base32`,
  uniqueness and zero allocations; the root `./...` does not reach a nested module.
- Dependabot and `go get -u` no longer move rs/xid. The module is about 70 lines, so
  there is little to keep current.

## Status log

- 2026-11-29: accepted and built.

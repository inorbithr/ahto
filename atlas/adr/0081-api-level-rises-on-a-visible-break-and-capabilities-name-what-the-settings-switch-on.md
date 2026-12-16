---
kind: adr
number: 81
title: api_level rises on a visible break, and capabilities name what the settings switch on
status: accepted
date: 2026-12-16
public: true
summary: "GetInfo.api_level is one integer, 1 today, raised by one only when behavior a client such as Ahto Term can see changes (a field removed or re-meant, a call it makes changed). An added call, field or feature never raises it: it appears as a capability name instead. GetInfo.capabilities is the sorted union of what the binary registers (buildinfo.Declare) and what this gateway's settings switch on (identity, p2p.phone, p2p.phone.agents, p2p.phone.terminals), read from the one settings value the gateway was built from. The Rust SDK gets the canonical proto JSON mapping through pbjson, generated in the existing proto:sdk path."
---

## Context

Ahto Term is closed source and calls the gateway over loopback; ahto is the open backbone
(owner, 2026-12-16). Term must know before it calls whether a gateway is new enough and which
optional parts are on. RFC 0054 (accepted 2026-12-13, built in #1655) already put `api_level`
(`GetInfo` field 29) and `capabilities` (field 30) in `src/buildinfo`, with the range rule in
`docs/commands.md#ahto-version`. What was missing: capabilities were compile-time only, so a
gateway with the phone link switched off still looked the same as one with it on, and the Rust
SDK could not read or write the JSON the gateway speaks.

## Decision

1. `api_level` starts at 1 (0 means a gateway older than the field) and is raised by one only
   when behavior a client can see changes: a field removed or given another meaning, a call
   changed in a way an old client breaks on. A new call, a new field or a new capability never
   raises it: within one level fields are only added. A client names the lowest and highest level
   it was written for; below it asks the person to update ahto, above it runs and uses only the
   capabilities it knows.
2. `capabilities` is sorted and has no duplicates: the names the binary registers with
   `buildinfo.Declare` plus the ones the running settings switch on. The second part comes from
   `protocol.Options.Features`, which `cli/settings.go` fills from the same `Settings` value the
   gateway was built from (`p2p.Settings.Capabilities`, and `identity` when sign-in is served). It
   is not a second settings reader. Names so far: `version-fields`, `upgrade`, `identity`,
   `p2p.phone`, `p2p.phone.agents`, `p2p.phone.terminals`. A name never changes meaning once
   published, and a client ignores a name it does not know.
3. Rust: `sdk/rust` adds `pbjson` serde impls so the generated types read and write the canonical
   proto JSON (`apiLevel` or `api_level`, 64-bit integers as strings). `mise run proto:sdk` makes
   the descriptor set (`sdk/rust/descriptor.binpb`, `buf build`) and passes the well-known types
   to `pbjson-types`; `sdk/rust/build.rs` turns the descriptor into the impls in `OUT_DIR`. No
   generated file is edited by hand and `proto:check` covers the descriptor.

## Alternatives rejected

- Raise `api_level` for every added call or field: it would move on almost every release and
  tell a client nothing a capability name does not tell it better; RFC 0054 and the docs already
  say otherwise.
- A buf remote plugin for the serde impls (`neoeinstein-prost-serde`): it reads the prost output
  from its own working directory, which the remote sandbox does not have (it fails with
  "read ahto.agent.v1.rs: file does not exist", checked 2026-12-16).

## Consequences

- A switched-off feature is absent from `capabilities`, so Term hides it instead of calling it
  and getting `phone_link_disabled`. The list follows the settings the gateway started with; a
  hot reload that changes them is seen at the next restart.
- The generated Rust types now use `pbjson_types` for `google.protobuf` types in place of
  `prost_types` (the one with no serde impls); `sdk/rust` is `publish = false`, version 0.1.0.

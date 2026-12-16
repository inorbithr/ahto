---
kind: adr
number: 81
title: The picture format has one implementation, in src/picture
status: proposed
date: 2026-12-16
public: true
summary: "The checker, the text form, the Mermaid reader and make, mask and reseal for the pictures an ask carries to the phone live once, in src/picture. The apps that show or send pictures call ahto and keep no copy; the phone gateway uses the same checker on every visual section it forwards."
---

## Context

An agent's question for the owner can carry a picture, and the phone draws it. The first design
wrote the checker and the Mermaid reader in the terminal app's Rust, next to a copy of the format in
the phone. The owner ruled on 2026-12-16 that ahto is the open source base and the apps must not
duplicate it. Two copies of a checker drift, and the phone then draws what one of them let through.

## Decision

`src/picture` is the only code that decides what a picture is (RFC 0060). The phone gateway calls
`picture.CheckDetail` on every detail it forwards. The terminal app and the phone are callers: they
send or draw pictures and take their checking, conversion, masking and text form from ahto. A rule
changes in one place, with its test. The package takes no dependency on the apps and none on a
database, so the light build keeps building.

## Consequences

- The terminal app deletes its unbuilt Rust version and calls the package through a surface ahto
  exposes (not part of this decision).
- The phone keeps its renderer, and its own strict read of what it is handed stays as the second
  line of defence; it is not a second definition of the format.
- A change to the format is a change to RFC 0060, the package and its tests together.

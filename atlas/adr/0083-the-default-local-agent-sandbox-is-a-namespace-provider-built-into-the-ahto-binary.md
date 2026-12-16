---
kind: adr
number: 83
title: The default local agent sandbox is built into the ahto binary, namespaces with Landlock and seccomp on Linux and Seatbelt on macOS
status: proposed
date: 2026-12-16
public: false
summary: "A local agent run gets a second layer on top of its own Unix user (ADR 0080): an OS sandbox ahto sets up itself, with no bubblewrap and no other install. On Linux the default is namespaces, Landlock and seccomp; in a default Docker container, where namespaces need a capability the container does not have, it is Landlock and seccomp with the run user; on macOS a generated Seatbelt profile. All three read one sandbox.Policy. Firecracker (RFC 0028) stays the choice for hostile code. The sandbox is reported in GetInfo and every program an agent runs is logged with its hash and content. See RFC 0061."
---

## Context

RFC 0028 has one sandbox provider, a Firecracker microVM, which needs KVM and a root-run host. The
places agents run most (a gateway in a container, the owner's Mac) have neither. ADR 0080 gives the
agent its own Unix user, which protects the gateway's files and nothing else: the agent still reads
and writes everything its user can and reaches the whole network (Study 0065). The owner decided on
2026-12-16 that a second, OS-level layer is the default, with Linux first and macOS second.

## Decision

1. Layer 2 is an OS sandbox that the ahto binary builds itself. It is a provider of the existing
   `sandbox.Provider` interface; the interface and the Firecracker provider do not change.
2. Linux native: user, mount, pid, net, ipc and uts namespaces, Landlock for files, seccomp, and
   `no_new_privs`, set up by a hidden re-exec of the same binary. Network only through ahto's gateway: the model route (the model route RFC, to follow), the MCP
   route, and the CONNECT gate of `src/egress` for other allowed hosts; never local trust.
3. Linux in a default Docker container: no extra privileges asked. Landlock, seccomp,
   `no_new_privs` and the run user. Namespaces are an opt-in with `CAP_SYS_ADMIN`, never the default.
   What is not contained on an old kernel (the network) is reported as `advisory`, not hidden.
4. macOS: a per-run `sandbox-exec` profile generated from the same policy; a start-up self-test
   reports `broken` instead of running unsandboxed; the fallback is a Linux peer.
5. Windows: no native sandbox; runs go to a Linux peer over the P2P network.
6. One `sandbox.Policy` for every provider, set under `agents.os_sandbox`; modes `off`, `auto`,
   `require`; default `off` until the phases are proven.
7. GetInfo names the active sandbox through the capability list (ADR 0082), never claims one it
   does not have.
8. Every program an agent runs is a run-table event with the interpreter, the script path, its
   sha256 and its text.
9. Decided 2026-12-16: Firecracker stays as the opt-in provider for running other people's work
   (peer dispatch under RFC 0030, shared team servers); no new Firecracker work; the namespace
   provider is the default.
10. Widening the policy is owner-only and logged in the run's first event and an audit row; `auto`
   with no usable provider is loud (an `agent-sandbox: none` event and a monitor) and never
   applies on a gateway that serves other people; Landlock cannot hide a path, so `Hide` is
   enforced by mounts and Seatbelt, and by entry-by-entry grants on the Landlock provider.

Proposed, open for the owner (RFC 0061, "Open questions for the owner"): default `mode` `off`
until phases 1 to 3 are proven, then `auto` on single-owner machines per OS once Phase 0 passes
there and refused on shared gateways; an advisory network in a default Docker container only on
single-owner gateways with sign-in on, with `os_sandbox.net: none` as the strict option.

## Alternatives rejected

- bubblewrap or firejail: a dependency, against ADR 0008, and it needs user namespaces that
  Docker's default profile denies.
- Landlock and seccomp only, everywhere: no hidden `/proc`, no network namespace, no TCP control
  before Linux 6.7. Kept as the Docker default only.
- Firecracker for every run: needs KVM and root; kept for hostile code.
- A container per run: needs the Docker socket; kept as a later provider.
- The Claude CLI's own sandbox as the answer: covers one tool of one program and cannot be observed.

## Consequences

- No new install and no new dependency (`golang.org/x/sys` and `golang.org/x/net/bpf` are in `go.mod`).
- The namespace provider is a boundary against a mistaken or prompt-injected agent, not against a
  kernel exploit; the RFC's threat model says what each layer stops and what stays open.
- `sandbox-exec` is deprecated by Apple; the self-test and the Linux-peer fallback are the plan if
  it stops working.
- Supporting three providers means one probe, one policy and one log format, and a benchmark that
  decides whether the default may move from `off` to `auto`.

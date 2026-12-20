---
kind: rfc
number: 65
title: Models built into the OS, Apple's on-device model first
status: accepted
date: 2026-12-20
public: true
summary: "Some operating systems ship a small language model that apps may call offline and for free. Apple's Foundation Models framework (macOS 26 and later, Apple silicon, Apple Intelligence on) is the first, but it is Swift only and runs inside the calling process, while ahto is Go. This RFC adds no new model path: a built-in model becomes one more reroute target of the RFC 0063 model route (`models.targets`, kind builtin), shown as Built in beside Cloud, Local and Remote. The recommended bridge is a small signed Swift helper that serves an OpenAI-compatible endpoint on loopback behind a per-install token; the macOS 27 `fm` CLI is the fallback, cgo/Swift interop in ahto is rejected, and Ahto Term can host the same helper. ahto doctor and the model list report device, OS, Apple Intelligence and model-ready state. Uses are limited to short, low-stakes work (summaries, tagging, sorting, extraction) within a context of a few thousand tokens; never reasoning, code changes, decisions about people, or anything an owner has not approved. never_share stays in force and no prompt leaves the machine unless Private Cloud Compute is chosen explicitly. No use case is named yet, so the first open question is which one. Design only; no code in this PR."
---

# Models built into the OS, Apple's on-device model first

PRD 0001 (what ahto is for; no PRD of its own yet). Extends RFC 0063 (the model route and its
`models.targets`) and RFC 0022 (egress: the credential proxy). Respects RFC 0061 (the never-share list).
No ADR yet: it comes with the owner's decision. Status: draft, planning only; no code in this PR.

## Asked

2026-12-20 (owner): "plan support for this too and term itself", about models built into the operating
system, starting with Apple's on-device model (Foundation Models). No use case is named yet; question 1
below asks for it.

## What exists, and what this reuses

Read 2026-12-20 on main.

| Existing | Where | Used for |
|---|---|---|
| The model route | RFC 0063, `src/modelroute` (planned) | the one place model calls go through. A built-in model is a target of this route, not a second route |
| `models.targets` (at most 8) | RFC 0063 "Reroute" | already names "a local model server on loopback or an approved tunnel". This RFC adds a kind to that list, `builtin`. The route resolves the name; a request never names a host |
| `egress.Passthrough` | `src/egress/passthrough.go` | forwards to one fixed upstream. For a loopback helper it is the same handler pointed at a loopback address (it already allows http on loopback) |
| Local model servers | `src/agent/settings.go`: the `ollama` agent, base URL `http://127.0.0.1:11434/v1` | an OpenAI-style API on loopback, auth none. The built-in helper speaks the same dialect, so one client path serves both |
| `ahto doctor` | `cli/doctor.go`: `doctor()` returns `[]check` | where availability is reported (one more `check`, no new command) |
| The never-share list | RFC 0061, `p2p.Shares.Barred` | asked by the route before any forward; it applies to a built-in target as to any other |
| Per-run tokens | `egress` token helpers (RFC 0022) | the helper's token is minted and compared the same way |
| Ahto Term's local model list | Term's `ahto_local_models` tool (Term's own repository) | the models Term already shows and offers to agents. Term's side adds the built-in model as one more entry of this list, not a second list |

No code for a built-in model exists: a grep of `atlas` and `src` for "local model", "models.targets"
and "ollama" finds only the RFC 0063 reroute paragraph and the `ollama` agent driver. This RFC adds no
second local-model implementation; the built-in helper is another loopback OpenAI-style server.

Duplicates found while writing: none new. The helper must not grow its own never-send list, token
store, request log or limits; those stay in the route.

## Facts about the OS models

Read 2026-12-20. Apple's documentation pages for the framework render with JavaScript and returned only a
title; the facts below come from the Apple pages that did return text, named in each row. A fact marked
"not verified" could not be read on an Apple page.

### Apple

| Fact | Source (read 2026-12-20) |
|---|---|
| On-device model: 3 billion parameters, each quantized to 2 bits; runs on-device, data stays private, works offline, does not increase app size; on macOS, iOS, iPadOS, visionOS | WWDC25 session 286, developer.apple.com/videos/play/wwdc2025/286 |
| Built for summarization, extraction, classification, content generation, tag generation, entity extraction and topic detection; "not designed for world knowledge or advanced reasoning"; tasks should be broken into smaller pieces | WWDC25 session 286 |
| Runs only on Apple Intelligence-enabled devices in supported regions. `SystemLanguageModel.default.availability` is `available` or `unavailable(reason)`. The reasons (device not eligible, Apple Intelligence not enabled, model not ready) are not on a page I could read; verify against the SDK | WWDC25 session 286 (the two cases); reasons not verified |
| Tool calling (arguments must be Generable; tools are attached when the session starts) and guided generation (constrained decoding guarantees the structure) | WWDC25 session 286 |
| The instructions-over-prompts rule helps against prompt injection "but is by no means bullet proof"; do not put untrusted input in the instructions | WWDC25 session 286 |
| The framework is Swift (the API is `SystemLanguageModel` and `LanguageModelSession`); the core framework is open source and runs wherever Swift runs, including Linux servers (the open-source part is a framework, not the on-device model) | WWDC26 session 241, developer.apple.com/videos/play/wwdc2026/241 |
| macOS 27: a new on-device model "rebuilt from the ground up"; its code sample prints `model.contextSize` as 8192 (the narration does not state the number); token-counting and context-size APIs shipped in 26.4; vision input; parameter count not stated | WWDC26 session 241 |
| The context size on macOS 26 (the owner's figure was 4K) | not verified on an Apple page; the helper reads `contextSize` at run time and reports it, so no number is hard-coded |
| macOS 27: a Private Cloud Compute (PCC) model, 32,000-token context, a reasoning level, "has usage limits", needs an entitlement, no prompts stored; free to developers under 2 million first-time downloads; users get a daily limit, higher with iCloud+ | WWDC26 session 241 and 334; the entitlement details are in a PCC video not read |
| macOS 27: the `fm` command line tool is pre-installed. Subcommands named: `respond`, `chat`, `schema`, "and more". `fm respond` takes `--model pcc`, `--image`, `--schema` (JSON schema file), `--instructions`. By default it uses the on-device model, "always available" | WWDC26 session 334, developer.apple.com/videos/play/wwdc2026/334 |
| No `fm serve` or server mode appears on the Apple page. A third-party write-up lists one in the beta help; not verified, so this RFC does not depend on it | WWDC26 session 334 (absence) |
| Python SDK `apple_fm_sdk` (GitHub `apple/python-apple-fm-sdk`): Python 3.10 or later, Xcode installed, Apple silicon; exposes the on-device model with tool calling, guided generation and streaming. The page does not say whether it needs macOS 27 | WWDC26 session 334 and 241 |
| Terms: "Acceptable Use Requirements for the Foundation Models Framework" apply to anyone who may "use, prompt, or expose" the framework or a model reached through it | developer.apple.com/apple-intelligence/acceptable-use-requirements-for-the-foundation-models-framework |

The acceptable use list matters for ahto in three ways. (a) The word "expose": an endpoint that lets other
programs or other people prompt the model is an exposure, so the helper serves loopback only, to the
local ahto process, with a token, and the RFC treats a wider reach as not allowed until the owner has
read the terms. (b) Item 12 forbids unsupervised decisions with a material effect on individuals in
employment, medical, legal and finance domains; item 11 forbids classifying people by behaviour or
traits to their detriment. ahto must never feed commit authors, review history or similar data to this
model to rate people (see "Uses"). (c) Items 17 and 18 forbid producing or citing the model's training
data, and item 16 forbids circumventing its guardrails; a guardrail refusal is passed on as a refusal,
never retried with a rewritten prompt.

### Windows and Linux

Read 2026-12-20 through a web search of Microsoft's pages (a summary, not the page text; verify before a
build).

- Windows: Phi Silica, a small language model reached through the Windows AI APIs in the Windows App SDK.
  It is aimed at Copilot+ PCs (the NPU path) and, per Microsoft's current page, also runs on some
  Windows 11 devices with a supported GPU (the page names an Nvidia GeForce path needing an Insider
  build and an experimental SDK as of June 2026). The app declares a `systemAIModels` capability; newer
  SDKs say access needs no token. It is a native (WinRT, C#, C++) API, so it has the same in-process
  shape as Apple's: a small native helper is the bridge.
- Linux: no OS-level model service was found. GNOME and KDE ship none; the usual answer is a model
  server the user runs, with Ollama the common one, serving an OpenAI-style API on `localhost:11434`.
  That is already a loopback target of the RFC 0063 kind "local model server".

So the design is "a built-in model is a loopback OpenAI-style endpoint that a platform helper may serve",
which fits all three. Windows gets its own phase, written when someone has a device to test on.

## The core problem

**Superseded in part (2026-12-20):** the open loopback HTTP endpoint with a token described in this section and in "The route's side" is not what gets built. See "Decided (2026-12-20, owner) and the terms read" at the end: the helper takes calls only from our own signed callers over a Unix socket or XPC, and offers fixed tasks.

The framework is Swift code that runs inside the calling process and is signed into an app. ahto is a Go
binary. A Go process cannot call `LanguageModelSession` directly. Something Swift must run the model;
the question is who starts it and how ahto talks to it.

```mermaid
flowchart LR
  A[agent or pane] --> R[model route in the ahto gateway]
  R -- name in models.targets, kind builtin --> H[Swift helper, loopback + token]
  R -- never_share, limits, filters first --> R
  H --> M[SystemLanguageModel on device]
  R -. only if chosen: Private Cloud Compute .-> P[PCC]
```

### Options

| Option | Cost | Risk | Verdict |
|---|---|---|---|
| A. A small signed Swift helper (`ahto-fm`): one process, serves `POST /v1/chat/completions` and `GET /v1/models` on `127.0.0.1` behind a per-install token, maps tools and a JSON schema to guided generation | The most work: a Swift package, signing and notarization, a release leg, a Homebrew path. About one small Swift file for the server plus the mapping. Reuses the RFC 0063 target kind and the Ollama-style client | Terms: serving an endpoint is "exposing" the framework (see above); loopback, a token and a single client keep it in the spirit but the owner should confirm. Needs macOS 26+ and Apple silicon, so it is Mac only. A second binary to sign and ship | Recommended |
| B. The macOS 27 `fm` CLI: ahto runs `fm respond --schema ... --instructions ...` per call | Almost none: no new binary, nothing to sign; Apple ships and updates it | One process per call (start-up on every request), no streaming or tool calls shown on the Apple page, macOS 27 only, flags may change in beta, and the CLI surface is smaller than the framework's. A request shape that is not OpenAI-style needs an adapter inside ahto | Fallback and first spike on macOS 27; not the base |
| C. cgo or Swift interop inside ahto | Large: a C bridge to async Swift, Swift runtime linked into a Go binary, cross-compiles get harder (the Linux and Windows builds must not need Swift) | The model runs in ahto's address space, the gateway's crashes and the model's become one, release gets a Mac-only build tag matrix | Rejected |
| D. Ahto Term hosts it: Term, already a native signed app, runs the model and exposes it to ahto | Low for the helper code if Term has Swift code already; needs Term running | A CLI-only or server user (no Term) gets nothing; ties the model's availability to a GUI app being open; same "expose" question as A | Not instead of A; Term may embed the same helper (see "Term's side") |

Recommendation (the owner decides): option A, built so Term can host it. One helper, the same code
whether `ahto` or Term starts it, the same endpoint, so the route has one built-in kind. Use option B
as the quick spike (on macOS 27 it proves the availability check and the schema path before any Swift is
written) and as the fallback if the owner does not want a second binary.

Whoever starts the helper owns its life: the gateway starts it on first use of a `builtin` target and
stops it when idle (it holds a model session). The helper binds `127.0.0.1` on a free port chosen at
start, refuses any request without the token, and exits when its parent exits.

## The route's side (no parallel path)

- `models.targets` gains the kind `builtin` with a name such as `apple`. Its upstream is fixed by the
  gateway (the helper's loopback address and token), never taken from a request. Still at most 8 targets.
- The route treats it like any reroute target: token check, path allow-list (chat completions and models
  only), size limits, the never-share guard, limit holds and filters run before the forward, exactly as in
  RFC 0063. A built-in target does not make guards optional because "it is local".
- The reroute carries no credential. The helper's token never goes to the caller and is not logged.
- A request that asks for a context larger than the model's is refused with a clear error in the
  provider's error shape; the route never truncates silently. The helper reports `contextSize` in the
  model list so the route can check before sending.
- Private Cloud Compute is a separate target name (`apple-pcc`), off by default, never a fallback of the
  on-device target (see "Security and privacy").

## Availability

The helper has one call, `GET /v1/models`, answering from the framework's `availability`:

| State | Source | ahto doctor | Model list |
|---|---|---|---|
| no helper (not a Mac, macOS before 26, Intel) | OS and arch check in Go, before starting anything | info: "not supported on this machine" (no warning on a machine that cannot have it) | not shown |
| device not eligible | helper reports the framework's reason | info | shown disabled, reason "this Mac cannot run it" |
| Apple Intelligence not enabled | helper | warn, with "turn on Apple Intelligence in System Settings" | shown disabled |
| model not ready (still downloading) | helper | info: "downloading, try later" | shown, state "preparing" |
| language or region unsupported | helper (`supportsLocale`-style check; not verified on an Apple page) | warn | shown disabled |
| available | helper; context size, vision yes/no | OK, with the context size | shown as **Built in**, enabled |

It adds one `check` to `doctor()` in `cli/doctor.go`. The model list is the same list the UI already
builds for Cloud, Local and Remote; "Built in" is a fourth group value. No new API: the group value and the
state are fields of the existing model entry. API parity (every UI fact pullable) holds because the
state is in that entry.

## Uses

A small model on the machine is useful only where the answer is short, the input fits in a few thousand
tokens, being wrong is cheap, and nobody must wait on a cloud call. Candidates, all off until the owner
names one (question 1):

| Candidate | Why it fits | Guard |
|---|---|---|
| A one-line summary of a commit, a PR title list or a run log tail | summarization is the model's stated strength | input cut by the caller to fit; the full text stays one click away |
| Tagging and sorting: a label for an issue, a topic for a note, which group a file belongs to | classification and tag generation, guided output keeps the shape valid | the label is a suggestion; a person or a rule confirms |
| Extraction: names, versions or dates from a short text into a fixed schema | extraction with a Generable schema | the result is checked against the schema and a regex or the source before it is used |
| Draft text for rules or a filter name (RFC 0063) | cheap, offline, a draft only | shown to the owner, never applied unseen |
| The Improver (named in RFC 0053): only the first, cheap pass (cluster or label items) | offline, no data leaves | not its judgement of whether a fix is right |
| Offline fallback for the above when the network or the cloud budget is gone | works on a plane | the UI says it is the built-in model |

Must not be used for:

- Reasoning, code review, writing or changing code, security findings, or anything the owner would act
  on without reading. Apple states it is not for advanced reasoning or world knowledge.
- Deciding anything about a person (rating, ranking or flagging authors, reviewers or contributors): the
  usage terms (items 11 and 12) forbid it, and it is a bad idea regardless.
- Any text longer than the context: the caller shortens, ahto never silently truncates.
- Untrusted text put in the instructions. Repository content, issue text and logs are data; they go in the
  prompt, never in the instructions (Apple says the protection against injection is not bullet proof).
  A built-in model can read injected text like any other; its outputs get no more trust, and it gets
  no tools that act (no write, no network, no approvals).
- Replacing a cloud call silently. The UI always says which model answered.

Tool calling is not enabled in the first phases: the first uses need no tools, and a tool is code that
runs on behalf of text the model read.

## Security and privacy

- On-device by default: the on-device model runs on the Mac, offline, with no account and no key. No
  prompt or answer is sent anywhere for it.
- `never_share` stays in force (RFC 0061, RFC 0063 secret guard): the route asks `Shares.Barred` before
  any forward, including to a loopback target. Reason: a built-in target may later be swapped for a
  remote one by settings; the guard must not depend on the target's kind. A barred repository's content
  is refused for the built-in model too; the owner may relax this per target in a later RFC, not here.
- No prompt leaves the machine unless Private Cloud Compute is chosen explicitly: the PCC target is a
  separate named target, off by default, selected per use by the owner, shown with a "leaves this Mac,
  Apple" label, subject to a visible daily limit, and never the automatic fallback of an on-device
  failure. Apple states prompts are not stored there; this RFC treats that as a claim to cite, not as a
  reason to relax never_share (barred content is refused for PCC as for any cloud).
- The helper: loopback only, a random per-install token (RFC 0022's helper), constant-time compare, one
  client (the gateway), no CORS, no listing beyond the model list, the token never logged, exits with its
  parent. A local process of the same user can read the token file; the RFC 0063 note about pane tokens
  applies (convenience, not a boundary against other local software of the user).
- Terms: see "Apple" above. The owner confirms the loopback-only endpoint is acceptable use before
  phase 2 ships (question 3).
- Logs: the route writes the tap's packet (status, sizes, tokens, time) and not prompt text, as for other
  targets.

## Phases

| Phase | Adds | Needs |
|---|---|---|
| 0 | The owner names a use case and approves the bridge; ADR written | owner |
| 1 | Spike on macOS 27: `fm respond --schema` from a scratch script to measure start-up, output quality and context on the named use | a macOS 27 Mac |
| 2 | The helper (option A): `GET /v1/models`, `POST /v1/chat/completions`, guided output from a schema, streaming; availability states; `ahto doctor` check; `builtin` kind in `models.targets`; "Built in" in the model list | RFC 0063 phase 4 (reroute) merged |
| 3 | Term hosts or starts the helper (Term's atlas) | Term lead |
| 4 | The first use behind its own setting, off by default, with a visible label | the named use case |
| 5 | PCC as an explicit, separate target with its entitlement and limit display | owner, entitlement |
| 6 | Windows: a helper over the Windows AI APIs (Phi Silica) behind the same endpoint | a Windows device |
| 7 | Tool calling, only if a use needs it and only for read-only tools | owner |

Each code phase carries the benchmarks and profiles the repository's worker rules ask for. Hot paths the
route touches are already named in RFC 0063; the helper adds none to the agent's direct path (a built-in
target is used only when a request is rerouted to it).

## Tests for later

1. Availability: a fake helper answering each state; `ahto doctor` and the model entry show the exact
   text and group for each row of the table; a non-Mac shows nothing.
2. Route: a request to a `builtin` target without the helper's token never reaches it; a barred repository
   is refused before the forward; a request past the context size is refused, not cut; the target cannot
   name a host.
3. Helper (Mac only, in a Swift test, skipped where the model is unavailable): schema output validates;
   a guardrail refusal comes back as a refusal; the helper exits with its parent; a request without the
   token gets 401.
4. No-leak: with the PCC target off, a network trace of a built-in call shows no outbound connection from
   the helper.
5. Use case: a fixed set of 30 inputs per named use, scored by a person once, kept as the regression set;
   the same set with the model unavailable shows the feature off, not broken.
6. Prompt injection: an input containing instructions to ignore the task; the output is still shaped by
   the schema and no tool ran.

## Term's side

This is for the Term lead to write in Term's own atlas, not here: whether Term embeds or launches the
helper (one signed app is easier to notarize than two), how Term shows the model in its own list, whether
Term's panes can use the built-in model for their own small tasks (title, tab names, a summary of a
finished run) through the same route, and what Term does when Apple Intelligence is off. This RFC only
fixes the contract Term sees: a loopback OpenAI-style endpoint with a token, started by either side.

## Not decided here

- Any use in the UI beyond the model list entry.
- Tool calling, images, adapters (fine-tuned add-ons), and custom models on Core AI or MLX (Apple's other
  local backends named in WWDC26 session 241).
- A built-in target for a remote peer.

## Open questions for the owner

1. Which use case comes first? Without one, phases 4 and later stay unplanned and the helper has no
   test to prove itself against. The candidates are the rows of "Uses".
2. Bridge: option A (helper, Term may host it), or B (the `fm` CLI only, macOS 27 only, no new binary)?
3. Is a loopback-only endpoint over the framework acceptable under Apple's use terms ("use, prompt, or
   expose")? A person who owns that reading should say so before phase 2 ships.
4. Do we need macOS 26 (the first model, a smaller context, not verified) or is macOS 27 the floor? The
   floor decides whether option B is a base or a fallback.
5. May a barred (`never_share`) repository's text go to the built-in on-device model? This RFC says no.
6. Should PCC ever be offered (an entitlement, a daily limit that makes a feature fail without notice), or
   is the on-device model the whole scope?
7. Windows: is Phi Silica worth a phase now, or wait for a device and a use?

## Decided (2026-12-20, owner) and the terms read

**The owner's choices (Ahto Term ask, 2026-12-20), each as recommended:**
1. **First use:** short summaries of agent runs and of asks waiting for the owner, shown in Ahto Term. Not decisions and not actions: a person reads them.
2. **Apple's terms:** read before anything ships (below).
3. **The helper:** ahto ships one small signed helper, and Ahto Term can host the same helper. There is no second helper and no Term-only path.

**The terms, read 2026-12-20.** Apple's Acceptable Use Requirements for the Foundation Models framework (developer.apple.com/apple-intelligence/acceptable-use-requirements-for-the-foundation-models-framework/) and the Apple Developer Program License Agreement (developer.apple.com/support/terms/apple-developer-program-license-agreement/, section 3.3.11(A); not read in full). This is a reading, not legal advice. Overall: allowed with conditions, low risk, for the scope above.
- The requirements are "for developers that wish to use, prompt, or expose" the framework. "Expose" is not defined and nothing bans it; it makes the bans cover what we expose too. 3.3.11(A) asks the developer to "maintain reasonable guardrails" supporting the requirements. A helper that only the user's own apps reach, with a fixed purpose, doesn't make the model a general service.
- The bans (unsupervised decisions with material impact on people in high-risk domains, rating or classifying people, inaccurate or dangerous output) don't touch summaries a person reads. The conditions: never act on a summary automatically, label summaries as generated on the device, and never feed them into automated actions about people.
- No disclosure duty, entitlement or App Store requirement was found. Separate distribution of a macOS helper is allowed. The source can be Apache-2.0, published without signing keys. We link the requirements in the README and in Term's About text, which is a recommendation, not an Apple requirement.

**What this changes in the design.** Option A stays, narrowed:
- The helper takes calls only from our own signed callers. It listens on a Unix socket or an XPC service and checks the caller's code signature, rather than serving an open loopback HTTP port.
- It offers fixed tasks (summarise a run, summarise the waiting asks) with prompt templates it owns, not a free-form OpenAI-style passthrough. ahto's model route reaches it as the `builtin` target through that narrow interface.
- The macOS 27 `fm` CLI stays the fallback. A generic OpenAI-compatible proxy for any caller is ruled out.

**Open, for a lawyer or Apple before a release:** whether "expose" covers a local service limited to our signed callers; whether the License Agreement binds an open-source helper signed with a Developer ID; and whether passing the requirements on to users is required. Review the terms again on 2027-03-20, or when either document changes.

**Next.** A first PR builds the helper and the `builtin` target behind the narrow interface, with `ahto doctor`'s availability check. Term's summary view is Term's own PR and uses the same helper.

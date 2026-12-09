---
kind: adr
number: 22
title: A custom agent is an API endpoint that prefers the Anthropic protocol; MCP headers are secrets
status: accepted
date: 2026-12-01
public: false
summary: "A custom agent is a base URL, a model and a key, spoken to with the Anthropic protocol through the claude program by default, or as an OpenAI-style chat endpoint with ahto's tool loop. Grok, Mistral and Ollama keep the OpenAI protocol. MCP header values are secrets like API keys: saved write-only from the UI, shown as a fingerprint, and only while no remote client can reach the gateway."
---

## Context

Asked (owner, 2026-12-01): people connect agents with a subscription, an Anthropic or OpenAI
API key, or a custom API, and add their own MCP servers with headers. All of it is managed
on the app's settings page (RFC 0016, connections amendment).

Found (origin/main 0f3b329, 2026-12-01):

- ahto had two ways to run an agent: a CLI driver (`claude`, `codex`) and a chat driver for
  OpenAI-style endpoints (`grok`, `mistral`, `ollama`) with ahto's own tool loop.
- Many providers now serve an Anthropic-compatible endpoint with tool use. DeepSeek does at
  `https://api.deepseek.com/anthropic` (api-docs.deepseek.com, checked 2026-12-01). The
  `claude` program runs against such an endpoint with its own tools and MCP.
- A URL MCP server usually needs a token in a header. The header is as sensitive as an API
  key: it opens the same kind of account.
- The settings API (RFC 0011) locked every secret and map, and remote callers have no
  sign-in the settings service could check.

## Decision

- A custom agent (`agents.custom.<name>`) is an API endpoint: `base_url`, `model`, `api_key`
  (or `AHTO_AGENTS_<NAME>_API_KEY`) and a `protocol`.
  - `anthropic`, the default for custom agents and DeepSeek, runs through the claude driver.
    The key goes through ahto's key proxy (RFC 0022), never into the program.
  - `openai` runs through the chat driver, as Grok, Mistral and Ollama do.
- Grok, Mistral and Ollama keep `openai` and their drivers. They were not switched or
  researched for this change.
- No third driver: a custom agent reuses one of the two code paths.
- MCP `headers` and `env` values are secrets, like `api_key`: never logged, never in an
  answer, shown as `sha256:` and 12 hex characters. The `codex` program gets a header
  through a variable it reads, not on its command line.
- The settings API saves these secrets write-only, one map entry at a time, and only while
  `protocol.allow_remote` is off. A gateway remote clients can reach, and a public one, are
  changed in their config file.
- 2026-12-09 (issue #1321, found by the #1311 test): a provider or tool may echo a key in
  its own text. Every event of every agent (the ask error, text, deltas, tool input and
  output) passes through `redact.Values` with the agent's `api_key`, its MCP header and
  env values and, for the CLI agents, the run's proxy token. The value as is, JSON-escaped
  or URL-encoded becomes `[secret]`; a `Bearer`, `Basic` or `Token` prefix is stripped
  too, so the bare credential is caught. Longest secret first, so one that holds another
  is not left half-shown. A delta is held back by the longest secret's length minus one
  byte, so a key split across two deltas is still caught. Values under 8 characters are
  left alone, they would mangle ordinary text. `sandboxRun.scrub` still covers the
  sandboxed runs' own tokens.

## Consequences

- Any Anthropic-compatible provider is a custom agent with tools, without new code.
- An OpenAI-only provider still works, with ahto's smaller tool loop.
- An `anthropic` agent needs the `claude` program installed; the page says so when it is
  missing, and the agent is not ready.
- A key or header typed into the page lands in the saved settings file, readable by the
  user who runs ahto only. Someone who wants it out of the file uses the variable instead.
- A changed custom agent or MCP server applies after `ahto serve` starts again.

## Alternatives considered

- Custom agents as OpenAI-style chat endpoints only: simpler, but they would lose the
  `claude` program's tools, and most providers now offer the Anthropic protocol.
- A separate driver per provider: more code to keep current for the same runs.
- MCP headers as plain settings: they would show in the UI and in answers, which leaks
  tokens.
- Saving secrets from remote callers: there is no sign-in to tell who is asking.

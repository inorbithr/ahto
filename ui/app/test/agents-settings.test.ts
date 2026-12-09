// The Agents and connections pane's data in src/agents-settings.ts (RFC 0016). Written for ahto on 2026-12-01.
import assert from "node:assert/strict";
import { test } from "node:test";
import type { Info } from "../src/api.ts";
import {
  type Setting,
  agentsOf,
  headerLines,
  keyEnv,
  mcpTestLine,
  nameProblem,
  newAgent,
  newServer,
  pendingOf,
  protocolOf,
  readOnlyReason,
  serversOf,
  showsMcpTest,
  unquote,
  valueOf,
} from "../src/agents-settings.ts";

const row = (key: string, next_value: string, more: Partial<Setting> = {}): Setting => ({
  key,
  value: next_value,
  next_value,
  default_value: "",
  source: "file",
  source_file: "",
  env: "",
  apply: "restart",
  editable: true,
  locked_reason: "",
  secret: false,
  pending: false,
  kind: "string",
  ...more,
});

const rows: Setting[] = [
  row("agents.enabled", "true", { apply: "live" }),
  row("agents.default", '"claude"', { apply: "live" }),
  row("agents.deepseek.enabled", "false"),
  row("agents.deepseek.protocol", '""'),
  row("agents.claude.enabled", "true"),
  row("agents.claude.auth", "subscription"),
  row("agents.grok.protocol", '""'),
  row("agents.custom.zeta.base_url", '"https://z.example/v1"'),
  row("agents.custom.alpha.protocol", '"anthropic"', { pending: true, value: "" }),
  row("agents.custom.alpha.api_key", "sha256:0123456789ab", { secret: true }),
  row("agents.mcp.servers.gh.url", '"https://mcp.example/mcp"'),
  row("agents.mcp.servers.gh.headers.Authorization", "sha256:aaaaaaaaaaaa", { secret: true }),
  row("agents.mcp.servers.fs.command", '["npx", "-y", "fs-mcp"]'),
];

test("agentsOf: built-ins in their order, then custom entries by name", () => {
  const names = agentsOf(rows).map((e) => `${e.custom ? "custom:" : ""}${e.name}`);
  assert.deepEqual(names, ["claude", "grok", "deepseek", "custom:alpha", "custom:zeta"]);
  const alpha = agentsOf(rows).find((e) => e.name === "alpha");
  assert.equal(alpha?.prefix, "agents.custom.alpha");
  assert.equal(valueOf(alpha!, "protocol"), "anthropic", "a pending entry reads next_value");
});

test("protocolOf: deepseek and custom prefer anthropic only when set; the other API agents keep openai", () => {
  const by = Object.fromEntries(agentsOf(rows).map((e) => [e.name, protocolOf(e)]));
  assert.deepEqual(by, { claude: "anthropic", grok: "openai", deepseek: "anthropic", alpha: "anthropic", zeta: "openai" });
});

test("serversOf: headers and a command list", () => {
  const s = serversOf(rows);
  assert.deepEqual(
    s.map((e) => e.name),
    ["fs", "gh"],
  );
  assert.equal(valueOf(s[0], "command"), "npx -y fs-mcp");
  assert.deepEqual(Object.keys(s[1].fields).sort(), ["headers.Authorization", "url"]);
});

test("unquote reads YAML scalars", () => {
  assert.equal(unquote('"a b"'), "a b");
  assert.equal(unquote("'it''s'"), "it's");
  assert.equal(unquote("null"), "");
  assert.equal(unquote(undefined), "");
  assert.equal(unquote("42"), "42");
});

test("newAgent spells every value as YAML and leaves an empty key out", () => {
  assert.deepEqual(newAgent("router", { protocol: "openai", base_url: " https://r.example/v1 ", model: "", api_key: "" }), {
    "agents.custom.router.enabled": "true",
    "agents.custom.router.protocol": '"openai"',
    "agents.custom.router.base_url": '"https://r.example/v1"',
  });
  const v = newAgent("ds", { protocol: "anthropic", base_url: "https://d.example", model: "007", api_key: "sk-1" });
  assert.equal(v["agents.custom.ds.model"], '"007"', "a model name is never read as a number");
  assert.equal(v["agents.custom.ds.api_key"], '"sk-1"');
});

test("newServer: a URL with headers, or a command with its environment", () => {
  assert.deepEqual(newServer("gh", "url", "https://m.example/mcp", "Authorization: Bearer x:y\nno colon here\n"), {
    "agents.mcp.servers.gh.url": '"https://m.example/mcp"',
    "agents.mcp.servers.gh.enabled": "true",
    "agents.mcp.servers.gh.headers.Authorization": '"Bearer x:y"',
  });
  assert.deepEqual(newServer("fs", "command", "npx  -y fs-mcp", "LOG: info"), {
    "agents.mcp.servers.fs.command": '["npx","-y","fs-mcp"]',
    "agents.mcp.servers.fs.enabled": "true",
    "agents.mcp.servers.fs.env.LOG": '"info"',
  });
  assert.deepEqual(headerLines(": x\nA:b"), [["A", "b"]]);
});

test("nameProblem follows the server's rules", () => {
  assert.equal(nameProblem("", [], true), "Give it a name.");
  assert.match(nameProblem("-x", [], true), /not starting with a dash/);
  assert.match(nameProblem("a.b", [], true), /letters, digits and dashes/);
  assert.match(nameProblem("claude", [], true), /built-in/);
  assert.equal(nameProblem("claude", [], false), "", "an MCP server may share a built-in agent's name");
  assert.match(nameProblem("x", ["x"], false), /taken/);
  assert.equal(nameProblem("open-router2", ["x"], true), "");
});

test("keyEnv matches agent.CustomKeyEnv", () => {
  assert.equal(keyEnv("open-router"), "AHTO_AGENTS_OPEN_ROUTER_API_KEY");
});

test("pendingOf counts only agents rows waiting for a restart", () => {
  assert.deepEqual(
    pendingOf([...rows, row("protocol.listen", '":9"', { pending: true })]).map((s) => s.key),
    ["agents.custom.alpha.protocol"],
  );
});

test("readOnlyReason: public, remote, then the server's reason", () => {
  const base = { allow_remote: false } as Info;
  const list = { settings: [], writable: true, read_only_reason: "", saved_file: "", restart_needed: false };
  assert.equal(readOnlyReason(list, base), "");
  assert.match(readOnlyReason(list, { ...base, public: true } as Info), /public/);
  assert.match(readOnlyReason(list, { ...base, allow_remote: true }), /Other machines/);
  assert.equal(readOnlyReason({ ...list, writable: false, read_only_reason: "no config file" }, base), "Read only: no config file.");
});

// The MCP server card's Test (issue 1329): when it shows, and the line under it.
test("Test shows on a server only when the gateway takes it, is not public, and the row is not locked", () => {
  const on = row("agents.mcp.servers.docs.enabled", "true");
  const g = { why: "", list: { writable: true, read_only_reason: "" } };
  const open = { denied: false, isPublic: false };
  assert.equal(showsMcpTest(on, g, open), true);
  assert.equal(showsMcpTest(on, g, { ...open, denied: true }), false, "TestMCPServer is in denied_rpcs");
  assert.equal(showsMcpTest(on, g, { ...open, isPublic: true }), false, "a public gateway");
  assert.equal(showsMcpTest(on, g, { ...open, isPublic: null }), false, "GetInfo has not answered");
  assert.equal(showsMcpTest(row(on.key, "true", { editable: false, locked_reason: "set in a config file: edit it there" }), g, open), false, "the row is locked");
  assert.equal(showsMcpTest(on, { ...g, why: "Other machines can call this gateway" }, open), false, "the page is locked");
  assert.equal(showsMcpTest(on, { ...g, list: { writable: false, read_only_reason: "no saved file" } }, open), false, "settings are read only");
  assert.equal(showsMcpTest(undefined, g, open), false, "no row for the server");
});

test("the Test line says the tools, or the error", () => {
  assert.equal(mcpTestLine({ ok: true, tool_count: 3, tools: ["a", "b", "c"] }), "3 tools: a, b, c");
  assert.equal(mcpTestLine({ ok: true, tool_count: 1, tools: ["ping"] }), "1 tool: ping");
  assert.equal(mcpTestLine({ ok: true, tool_count: 12, tools: ["a", "b", "c", "d", "e", "f", "g", "h"] }), "12 tools: a, b, c, d, e, f, g, h, …");
  assert.equal(mcpTestLine({ ok: true }), "0 tools");
  assert.equal(mcpTestLine({ ok: false, error: "agent: mcp server docs: Unauthorized" }), "Failed: agent: mcp server docs: Unauthorized");
  assert.equal(mcpTestLine({ ok: false }), "Failed: the server did not answer");
});

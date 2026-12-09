// Editing in Settings (PR 3, issue 1254): the control per type, secrets never shown, locked and public rows with no
// control, reset to default, live versus restart, the restart banner's count, and the Agents pane after its editors
// folded into the one control set. The rules are in src/settings-data.ts; the view only draws them.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { type Setting, agentsOf, authsOf, newAgent, newServer } from "../src/agents-settings.ts";
import { CARD_FIELDS, canEdit, controlOf, currentOf, editText, inCards, labelOf, listText, optionsOf, resetOf, rowsFor, savedText, waiting, waitingText, writeOf } from "../src/settings-data.ts";

const api = (key: string, value: string, o: Partial<Setting> = {}): Setting => ({
  key, value, next_value: value, default_value: value, source: "default", source_file: "", env: "", apply: "restart", editable: true,
  locked_reason: "", secret: false, pending: false, kind: "scalar", ...o,
});

test("the control matches the row's type", () => {
  assert.equal(controlOf(api("agents.enabled", "true")), "switch");
  assert.equal(controlOf(api("protocol.streams.max_items", "100")), "number");
  assert.equal(controlOf(api("protocol.streams.timeout", "10s")), "text");
  assert.equal(controlOf(api("protocol.listen", "127.0.0.1:8080")), "text");
  assert.equal(controlOf(api("log.level", "info")), "choice");
  assert.equal(controlOf(api("protocol.rpcs.deny", "[]", { kind: "list" })), "list");
  assert.equal(controlOf(api("protocol.write_token", "sha256:0123456789ab", { secret: true })), "secret");
  assert.equal(controlOf(api("protocol.surfaces", "{}", { kind: "map" })), null);
  // an empty number default that holds text is text, not a number
  assert.equal(controlOf(api("x.y", "abc", { default_value: "0" })), "text");
});

test("the choices PR 2 dropped are back, and the agents' own fields are choices", () => {
  assert.deepEqual(optionsOf("log.format")?.map((o) => o[0]), ["console", "json"]);
  assert.equal(optionsOf("log.level")?.length, 8);
  assert.deepEqual(optionsOf("env")?.map((o) => o[0]), ["development", "test", "staging", "production"]);
  assert.deepEqual(optionsOf("agents.claude.auth")?.map((o) => o[0]), ["subscription", "api_key"]);
  assert.deepEqual(optionsOf("agents.custom.mine.protocol")?.map((o) => o[0]), ["anthropic", "openai"]);
  assert.deepEqual(optionsOf("agents.codex.sandbox")?.map((o) => o[0]), ["read_only", "workspace_write"]);
  assert.equal(optionsOf("lake.dir"), null);
  assert.deepEqual(authsOf("ollama", false), ["none", "api_key"]);
});

test("what is written is what the file reads", () => {
  const n = api("protocol.streams.max_items", "100");
  assert.deepEqual(writeOf(n, " 250 "), { yaml: "250" });
  assert.ok("error" in writeOf(n, "many"));
  assert.deepEqual(writeOf(api("protocol.streams.timeout", "10s"), "30s"), { yaml: '"30s"' });
  assert.deepEqual(writeOf(api("a.on", "true"), "false"), { yaml: "false" });
  const l = api("protocol.rpcs.deny", "[source.Add, function.Add]", { kind: "list" });
  assert.equal(editText(l), "source.Add, function.Add");
  assert.deepEqual(writeOf(l, "a.B, c.D ,"), { yaml: '["a.B","c.D"]' });
  assert.equal(listText("[]"), "");
  assert.ok("error" in writeOf(api("log.level", "info"), "loud"));
  assert.deepEqual(writeOf(api("log.level", "info"), "warn"), { yaml: '"warn"' });
});

test("a secret is never shown: only its fingerprint, and an empty one shows nothing", () => {
  const set = api("agents.claude.api_key", "sha256:0123456789ab", { secret: true });
  assert.equal(editText(set), "sha256:0123456789ab");
  assert.equal(editText(api("agents.claude.api_key", '""', { secret: true })), "");
  // even if a gateway sent a real value by mistake, it is not echoed
  assert.equal(editText(api("agents.claude.api_key", "sk-ant-LEAK", { secret: true })), "");
  assert.deepEqual(writeOf(set, "sk-new"), { yaml: '"sk-new"' });
  assert.ok("error" in writeOf(set, "  "));
  assert.equal(resetOf(api("p.s", "sha256:0123456789ab", { secret: true, source: "saved" }), true), null);
});

test("locked rows and public servers have no control", () => {
  const free = api("protocol.streams.max_items", "100");
  assert.equal(canEdit(free, true), true);
  assert.equal(canEdit(free, false), false, "public or not admin");
  assert.equal(canEdit(api("env", "production", { editable: false, locked_reason: "chosen by AHTO_ENV" }), true), false);
  assert.equal(canEdit(api("x.y", "1", { locked_reason: "it names a program to run" }), true), false);
  assert.equal(canEdit(api("protocol.surfaces", "{}", { kind: "map" }), true), false);
  assert.equal(resetOf(api("x.y", "2", { default_value: "1", source: "saved" }), false), null, "public: no reset");
});

test("reset to default: a saved value is taken out, a file's is saved as the default", () => {
  assert.deepEqual(resetOf(api("log.level", "debug", { default_value: "info", source: "saved", apply: "live" }), true), { values: {}, unset: ["log.level"] });
  assert.deepEqual(resetOf(api("log.format", "json", { default_value: "console", source: "file" }), true), { values: { "log.format": "console" }, unset: [] });
  assert.equal(resetOf(api("log.level", "info", { source: "default" }), true), null, "nothing to reset");
  assert.equal(resetOf(api("protocol.listen", "0.0.0.0:1", { default_value: "127.0.0.1:8080", source: "flag", editable: false, locked_reason: "set by a flag" }), true), null);
});

test("live applies at once, restart waits, and the banner counts the waiting rows", () => {
  const list = {
    writable: true, read_only_reason: "", saved_file: "x", restart_needed: true,
    settings: [
      api("log.level", "debug", { apply: "live", default_value: "info", source: "saved" }),
      api("protocol.listen", "127.0.0.1:8080", { next_value: "127.0.0.1:9090", pending: true, source: "saved" }),
      api("protocol.streams.max_items", "100", { next_value: "200", pending: true, source: "saved" }),
      api("protocol.streams.timeout", "10s"),
    ],
  };
  const rows = rowsFor(list, false);
  assert.equal(waiting(rows).length, 2);
  assert.match(waitingText(rows), /^2 changes wait for a restart: Listen address, Stream item limit\.$/);
  assert.match(waitingText(rowsFor({ ...list, settings: list.settings.slice(1, 2) }, false)), /^1 change waits/);
  assert.equal(waitingText(rowsFor({ ...list, settings: [list.settings[0]] }, false)), "");
  // a waiting row edits from the value the files give, not the one in effect
  assert.equal(currentOf(list.settings[2]), "200");
  assert.equal(savedText(["log.level"], []), "Saved: 1 applied now.");
  assert.equal(savedText([], ["protocol.listen"]), "Saved: 1 waits for a restart.");
  const many = rowsFor({ ...list, settings: ["a", "b", "c", "d", "e"].map((k) => api(`log.${k}`, "1", { pending: true })) }, false);
  assert.match(waitingText(many), /and 2 more\.$/);
  assert.ok(!waiting(rowsFor({ ...list, settings: [api("lake.dir", "", { pending: true, locked_reason: "hidden on a public server" })] }, true)).length, "a hidden row is not counted");
});

test("hand-written labels read well where the generated ones did not", () => {
  assert.equal(labelOf("p2p.limits.max_peers"), "Most peers");
  assert.equal(labelOf("protocol.limits.requests.per_second"), "Requests per second");
  assert.equal(labelOf("debug.ingest.alert_401_per_minute"), "Alert after 401s per minute");
});

// ---- the Agents pane after the fold
test("the Agents pane keeps adding, removing and testing, through the same controls", () => {
  const src = readFileSync(new URL("../src/views/agents-pane.tsx", import.meta.url), "utf8");
  for (const gone of ["function ChoiceRow", "function TextRow", "function SecretRow"]) assert.ok(!src.includes(gone), gone);
  assert.ok(src.includes("SettingControl"));
  for (const kept of ["AddCustom", "AddServer", "CustomActions", "askTest", "Remove ${e.name}", "newAgent(", "newServer("]) assert.ok(src.includes(kept), kept);
  assert.ok(!src.includes("saveSettings") && !src.includes("listSettings"), "one read and one write, held by the page");
  const add = newAgent("mine", { protocol: "openai", base_url: "https://x/v1", model: "m", api_key: "k" });
  assert.equal(add["agents.custom.mine.enabled"], "true");
  assert.equal(Object.keys(newServer("gh", "url", "https://x/mcp", "Authorization: t")).length, 3);
});

test("the generic rows leave out what the agent cards edit, so no field shows twice", () => {
  for (const k of ["agents.enabled", "agents.default", "agents.claude.model", "agents.codex.api_key", "agents.custom.mine.base_url", "agents.mcp.servers.gh.url"]) assert.ok(inCards(k), k);
  for (const k of ["agents.claude.binary", "agents.claude.timeout", "agents.dispatch.accept", "agents.claude.models"]) assert.ok(!inCards(k), k);
  assert.ok(CARD_FIELDS.includes("model"));
  const e = agentsOf([api("agents.claude.model", "opus"), api("agents.claude.auth", "subscription")]);
  assert.equal(e[0].fields.model.key, "agents.claude.model");
});

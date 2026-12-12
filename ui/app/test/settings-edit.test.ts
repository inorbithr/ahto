// Editing in Settings (PR 3, issue 1254): the control per type, secrets never shown, locked and public rows with no
// control, reset to default, live versus restart, the restart banner's count, and the Agents pane after its editors
// folded into the one control set. The rules are in src/settings-data.ts; the view only draws them.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { type Gate, type Setting, agentsOf, authsOf, cardFields, inCards, lockOf, newAgent, newServer, removePlan, serversOf } from "../src/agents-settings.ts";
import { canEdit, controlOf, currentOf, editText, labelOf, listText, optionsOf, resetOf, rowsFor, savedText, waiting, waitingText, writeOf } from "../src/settings-data.ts";

const OPEN: Gate = { why: "", list: { writable: true, read_only_reason: "" }, denied: false };
const SHUT: Gate = { why: "This is a public ahto.", list: null, denied: false };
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
  assert.equal(resetOf(api("p.s", "sha256:0123456789ab", { secret: true, source: "saved" }), OPEN), null);
});

test("locked rows and public servers have no control", () => {
  const free = api("protocol.streams.max_items", "100");
  assert.equal(canEdit(free, OPEN), true);
  assert.equal(canEdit(free, SHUT), false, "public or not admin");
  assert.equal(canEdit(api("env", "production", { editable: false, locked_reason: "chosen by AHTO_ENV" }), OPEN), false);
  assert.equal(canEdit(api("x.y", "1", { locked_reason: "it names a program to run" }), OPEN), false);
  assert.equal(canEdit(api("protocol.surfaces", "{}", { kind: "map" }), OPEN), false);
  assert.equal(resetOf(api("x.y", "2", { default_value: "1", source: "saved" }), SHUT), null, "public: no reset");
});

test("reset to default: a saved value is taken out, a file's is saved as the default", () => {
  assert.deepEqual(resetOf(api("log.level", "debug", { default_value: "info", source: "saved", apply: "live" }), OPEN), { values: {}, unset: ["log.level"] });
  assert.deepEqual(resetOf(api("log.format", "json", { default_value: "console", source: "file" }), OPEN), { values: { "log.format": "console" }, unset: [] });
  assert.equal(resetOf(api("log.level", "info", { source: "default" }), OPEN), null, "nothing to reset");
  assert.equal(resetOf(api("protocol.listen", "0.0.0.0:1", { default_value: "127.0.0.1:8080", source: "flag", editable: false, locked_reason: "set by a flag" }), OPEN), null);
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

const row = api;
const entry = (name: string, auth: string, extra: string[] = [], custom = false) => {
  const at = custom ? `agents.custom.${name}` : `agents.${name}`;
  const fields = ["enabled", "auth", "protocol", "api_key", "base_url", "sandbox", "model", "binary", ...extra];
  return agentsOf(fields.map((f) => row(`${at}.${f}`, f === "auth" ? auth : f === "enabled" ? "true" : "x")))[0];
};

test("the generic rows leave out a key only where the card shows it (issue 1315)", () => {
  const all = (auth: Record<string, string | undefined>) =>
    agentsOf(["claude", "codex", "grok", "mistral", "ollama", "deepseek"].flatMap((n) => ["enabled", "auth", "protocol", "api_key", "base_url", "sandbox", "model", "binary"].map((f) => row(`agents.${n}.${f}`, f === "auth" ? (auth[n] ?? "api_key") : "x"))));
  for (const auth of [{ claude: "subscription", codex: "subscription" }, { claude: "api_key", codex: "api_key", ollama: "none" }]) {
    const entries = all(auth);
    for (const e of entries) {
      const shown = cardFields(e);
      for (const f of Object.keys(e.fields)) assert.equal(inCards(`${e.prefix}.${f}`, entries), shown.includes(f), `${e.prefix}.${f} ${JSON.stringify(auth)}`);
    }
  }
  const sub = all({ claude: "subscription" });
  // protocol on claude, codex, grok; api_key under subscription; auth on API agents: all stay in the generic rows.
  for (const k of ["agents.claude.protocol", "agents.codex.protocol", "agents.grok.protocol", "agents.claude.api_key", "agents.grok.auth", "agents.mistral.auth", "agents.claude.binary"]) assert.ok(!inCards(k, sub), k);
  for (const k of ["agents.claude.auth", "agents.claude.model", "agents.claude.sandbox", "agents.grok.api_key", "agents.deepseek.protocol", "agents.ollama.base_url", "agents.enabled", "agents.default", "agents.custom", "agents.mcp.servers"]) assert.ok(inCards(k, sub), k);
  assert.ok(inCards("agents.claude.api_key", all({ claude: "api_key" })), "the key sign-in shows the key");
  assert.ok(inCards("agents.claude.base_url", all({ claude: "api_key" })) && !inCards("agents.claude.base_url", sub));
  assert.ok(!inCards("agents.dispatch.accept", sub) && !inCards("agents.claude.models", sub));
  // A card that is not there hides nothing; a custom API and an MCP server follow the same rule.
  assert.ok(!inCards("agents.grok.model", []));
  const mine = agentsOf(["enabled", "protocol", "base_url", "model", "api_key", "timeout"].map((f) => row(`agents.custom.mine.${f}`, "x")));
  assert.ok(inCards("agents.custom.mine.base_url", mine) && !inCards("agents.custom.mine.timeout", mine));
  const gh = serversOf([row("agents.mcp.servers.gh.url", "u"), row("agents.mcp.servers.gh.enabled", "true"), row("agents.mcp.servers.gh.headers.A", "h"), row("agents.mcp.servers.gh.command", "[]"), row("agents.mcp.servers.gh.env.B", "e")]);
  assert.deepEqual(cardFields(gh[0]), ["enabled", "url", "headers.A"]);
  assert.ok(inCards("agents.mcp.servers.gh.headers.A", gh) && !inCards("agents.mcp.servers.gh.env.B", gh) && !inCards("agents.mcp.servers.gh.command", gh));
  assert.deepEqual(cardFields(entry("claude", "subscription")), ["enabled", "auth", "sandbox", "model"]);
  assert.deepEqual(cardFields(entry("mine", "api_key", [], true)), ["enabled", "protocol", "api_key", "base_url", "model"]);
});

test("one lock reads every signal, for the cards and the generic rows (issue 1317)", () => {
  const free = api("agents.claude.model", "x");
  assert.equal(lockOf(free, OPEN), "");
  assert.equal(lockOf(undefined, OPEN), "Not a setting of this gateway.");
  assert.equal(lockOf(api("env", "x", { editable: false }), OPEN), "Set elsewhere.", "editable false, no reason");
  assert.equal(lockOf(api("env", "x", { editable: false, locked_reason: "chosen by AHTO_ENV" }), OPEN), "chosen by AHTO_ENV", "the gateway's own words");
  assert.equal(lockOf(api("x.y", "1", { locked_reason: "it names a program to run" }), OPEN), "it names a program to run", "a reason locks even when editable");
  assert.equal(lockOf(free, { ...OPEN, list: { writable: false, read_only_reason: "no saved file" } }), "Read only: no saved file.", "list writable");
  assert.match(lockOf(free, { ...OPEN, denied: true }), /read-only/, "UpdateSettings in denied_rpcs");
  assert.equal(lockOf(api("env", "x", { locked_reason: "row" }), SHUT), "This is a public ahto.", "the page's reason first");
  // canEdit and resetOf are built on it.
  assert.equal(canEdit(free, { ...OPEN, denied: true }), false);
  assert.equal(canEdit(free, { ...OPEN, list: { writable: false, read_only_reason: "x" } }), false);
  assert.equal(resetOf(api("log.level", "debug", { default_value: "info", source: "saved" }), { ...OPEN, denied: true }), null);
});

test("Remove asks first, says the stored key goes too, and leaves locked fields alone (issue 1316)", () => {
  const fields = (extra: Partial<Setting> = {}) =>
    agentsOf([
      row("agents.custom.mine.enabled", "true"),
      row("agents.custom.mine.base_url", "https://x/v1"),
      row("agents.custom.mine.api_key", "sha256:0123456789ab", { secret: true }),
      row("agents.custom.mine.model", "m", extra),
    ])[0];
  const open = removePlan(fields(), OPEN);
  assert.equal(open.refused, "");
  assert.ok(open.keyStored);
  assert.match(open.ask, /^Remove mine\? Its stored API key is removed too\./);
  assert.match(removePlan(agentsOf([row("agents.custom.k.enabled", "true"), row("agents.custom.k.api_key", "", { secret: true })])[0], OPEN).ask, /^Remove k\? It stops/, "no key stored, no key note");
  // Any one locked field refuses the whole removal and names it with the gateway's reason.
  const some = removePlan(fields({ editable: false, locked_reason: "set by AHTO_AGENTS_MINE_MODEL" }), OPEN);
  assert.match(some.refused, /Cannot remove mine: model is locked \(set by AHTO_AGENTS_MINE_MODEL\)\./);
  assert.match(removePlan(fields({ editable: false }), OPEN).refused, /model is locked \(Set elsewhere\.\)/);
  assert.equal(removePlan(fields(), SHUT).refused, "This is a public ahto.");
  assert.match(removePlan(fields(), { ...OPEN, denied: true }).refused, /read-only/);
  // The pane's Remove goes through that plan, asks in the page and sends nothing until the answer.
  const src = readFileSync(new URL("../src/views/agents-pane.tsx", import.meta.url), "utf8");
  assert.ok(!src.includes("window.confirm") && !src.includes("alert("), "an in-page ask");
  assert.ok(src.includes("removePlan(e, ctx)") && src.includes('role="alertdialog"') && src.includes("setAsking(true)"));
  assert.equal(src.split("ctx.save({}, [e.prefix]").length, 2, "one Remove save");
  assert.ok(src.indexOf('role="alertdialog"') < src.indexOf("onClick={remove}"), "the save sits behind the ask");
  const server = serversOf([row("agents.mcp.servers.gh.url", "u"), row("agents.mcp.servers.gh.headers.A", "sha256:0123456789ab", { secret: true })])[0];
  assert.match(removePlan(server, OPEN).ask, /^Remove the MCP server gh\? Its stored header and environment values are removed too\. Agents lose its tools/);
});

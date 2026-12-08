// The settings data, search and file view in src/settings-data.ts. Written for ahto on 2026-11-23; rewritten 2026-12-08
// (issues 1289 and 1290): a row is a row of GET /v1/settings, and the file view holds only the keys the API lists.
import assert from "node:assert/strict";
import { test } from "node:test";
import type { Setting, SettingsList } from "../src/agents-settings.ts";
import { readFileSync } from "node:fs";
import { ALL, EXTRA, HIDDEN, HIDDEN_ON_PUBLIC, changed, changedRows, groupRows, hiddenKeys, isBool, labelOf, matchesQuery, OLD_PANES, paneOfKey, rowsFor, show, valueText, yamlOf } from "../src/settings-data.ts";

const api = (key: string, value: string, o: Partial<Setting> = {}): Setting => ({
  key,
  value,
  next_value: value,
  default_value: value,
  source: "default",
  source_file: "",
  env: `AHTO_${key.toUpperCase().replace(/\./g, "_")}`,
  apply: "restart",
  editable: true,
  locked_reason: "",
  secret: false,
  pending: false,
  kind: "scalar",
  ...o,
});

// What GET /v1/settings lists for the keys the page labels, and a few more (a secret, a map, a list over two lines).
const list: SettingsList = {
  writable: true,
  read_only_reason: "",
  saved_file: "",
  restart_needed: false,
  settings: [
    api("env", "production", { editable: false, locked_reason: "chosen by AHTO_ENV or --env" }),
    api("log.level", "info", { apply: "live" }),
    api("log.format", "json", { apply: "live", default_value: "console", source: "file" }),
    api("lake.dir", "/srv/lake", { source: "file" }),
    api("protocol.listen", "0.0.0.0:9090", { default_value: "127.0.0.1:8080", source: "flag" }),
    api("protocol.allow_remote", "true", { default_value: "false", source: "file", editable: false }),
    api("protocol.tls.cert_file", '""'),
    api("protocol.tls.key_file", '""'),
    api("protocol.rpcs.allow", "[]", { kind: "list" }),
    api("protocol.rpcs.deny", "[source.AddRepository,\n  function.Add]", { kind: "list", default_value: "[]", source: "file" }),
    api("protocol.streams.max_items", "100"),
    api("protocol.streams.timeout", "10s"),
    api("protocol.mcp.allow", "[]", { kind: "list" }),
    api("protocol.mcp.deny", "[]", { kind: "list" }),
    api("protocol.surfaces", "{}", { kind: "map" }),
    api("protocol.write_token", "sha256:0123456789ab", { secret: true }),
    api("agents.claude.enabled", "true"),
  ],
};
const keys = new Set(list.settings.map((s) => s.key));

/** The keys of a YAML as the page writes it: the nested path of every `key:` line that has a value. */
function yamlKeys(text: string): string[] {
  const out: string[] = [];
  const path: string[] = [];
  for (const line of text.split("\n")) {
    const m = /^( *)([^\s#:][^:]*):(.*)$/.exec(line);
    if (!m) continue;
    path.length = m[1].length / 2;
    path.push(m[2]);
    if (m[3].trim() !== "" && !m[3].trim().startsWith("#")) out.push(path.join("."));
  }
  return out;
}

const row = (key: string, pub = false) => {
  const r = rowsFor(list, pub).find((x) => x.key === key);
  assert.ok(r, key);
  return r;
};

test("rowsFor: one model, the API row with the page's words", () => {
  const r = row("protocol.listen");
  assert.equal(r.value, "0.0.0.0:9090");
  assert.equal(r.default_value, "127.0.0.1:8080");
  assert.equal(r.source, "flag");
  assert.equal(r.apply, "restart");
  assert.equal(r.label, "Listen address");
  assert.equal(r.pane, "server");
  assert.equal(row("env").locked_reason, "chosen by AHTO_ENV or --env");
  assert.equal(row("log.level").apply, "live");
  assert.ok(changed(r));
  assert.ok(!changed(row("log.level")));
  assert.ok(isBool(row("protocol.allow_remote")));
  assert.ok(!isBool(r));
});

test("rowsFor: every row is a key the API lists; none of the phantom keys is left", () => {
  const all = rowsFor(list, false).map((r) => r.key);
  for (const k of all) assert.ok(keys.has(k), `${k} is not an API key`);
  for (const k of all) assert.doesNotMatch(k, /^adapters\.|^protocol\.surfaces\.|^protocol\.tls$|<name>/);
  assert.ok(all.includes("protocol.allow_remote") && all.includes("log.format") && all.includes("lake.dir"));
});

test("rowsFor: before the gateway answers there is no row, so no default is shown as a value", () => {
  assert.deepEqual(rowsFor(null, false), []);
});

test("a public server shows the listen address and the lake directory as hidden, never a default", () => {
  for (const k of HIDDEN_ON_PUBLIC) {
    const r = row(k, true);
    assert.equal(r.hidden, true);
    assert.equal(valueText(r), "hidden on a public server");
    assert.ok(!changed(r));
  }
  assert.equal(HIDDEN, "hidden on a public server");
  const pub = rowsFor({ ...list, settings: list.settings.map((s) => (s.key === "protocol.listen" ? { ...s, value: "127.0.0.1:8080", source: "default" } : s)) }, true);
  assert.doesNotMatch(JSON.stringify(valueText(pub.find((r) => r.key === "protocol.listen")!)), /127\.0\.0\.1/);
  // A local server shows it as the API gives it.
  assert.equal(valueText(row("protocol.listen")), "0.0.0.0:9090");
  assert.equal(row("protocol.listen").hidden, false);
  // Other rows are not hidden on a public server.
  assert.equal(row("log.level", true).hidden, false);
});

test("matchesQuery: label, key, variable and help, every word", () => {
  const r = row("protocol.listen");
  assert.ok(matchesQuery(r, "listen"));
  assert.ok(matchesQuery(r, "AHTO_PROTOCOL_LISTEN"));
  assert.ok(matchesQuery(r, "listen address"));
  assert.ok(matchesQuery(r, "ahto serve"));
  assert.ok(!matchesQuery(r, "listen clickhouse"));
});

test("show: nothing, lists, switches, quoted text", () => {
  assert.equal(show(""), "–");
  assert.equal(show('""'), "–");
  assert.equal(show("null"), "–");
  assert.equal(show("[]"), "none");
  assert.equal(show("[a, b]"), "a, b");
  assert.equal(show("true"), "on");
  assert.equal(show("false"), "off");
  assert.equal(show("30"), "30");
  assert.equal(show('"0.0.0.0:9090"'), "0.0.0.0:9090");
});

test("yamlOf: only keys from the API rows, nested, defaults marked, secrets left out", () => {
  const y = yamlOf(list.settings);
  const got = yamlKeys(y);
  assert.ok(got.length > 10);
  for (const k of got) assert.ok(keys.has(k), `${k} is not an API key`);
  assert.match(y, /^env: production {2}# default$/m);
  assert.match(y, /^log:\n {2}level: info {2}# default\n {2}format: json$/m);
  assert.match(y, /^protocol:\n {2}listen: 0\.0\.0\.0:9090$/m);
  assert.match(y, /^ {2}allow_remote: true$/m);
  assert.match(y, /^ {4}cert_file: "" {2}# default$/m);
  assert.match(y, /^ {2}surfaces: \{\} {2}# default$/m);
  assert.match(y, /^ {4}deny: \[source\.AddRepository, function\.Add\]$/m);
  assert.doesNotMatch(y, /write_token|sha256/);
  assert.doesNotMatch(y, /adapters|<name>|^ {2}tls: (true|false)$/m);
});

test("yamlOf: a public server's hidden keys are left out too", () => {
  const y = yamlOf(list.settings, HIDDEN_ON_PUBLIC);
  assert.doesNotMatch(y, /listen:|dir:/);
  assert.match(y, /allow_remote: true/);
});

test("a gateway-marked hidden row (value '' and its locked_reason) is out of the YAML and shows hidden", () => {
  const marked = list.settings.map((s) => (s.key === "protocol.tls.cert_file" || s.key === "protocol.listen" ? { ...s, value: "", default_value: "", locked_reason: HIDDEN } : s));
  const l = { ...list, settings: marked };
  const y = yamlOf(l.settings);
  assert.doesNotMatch(y, /listen:|cert_file:/);
  assert.match(y, /allow_remote: true/);
  // Whatever the page thinks of public: the mark alone hides the row.
  for (const pub of [false, true, null]) {
    const r = rowsFor(l, pub).find((x) => x.key === "protocol.tls.cert_file")!;
    assert.equal(r.hidden, true);
    assert.equal(valueText(r), HIDDEN);
  }
  assert.equal(rowsFor(l, false).find((x) => x.key === "log.level")!.hidden, false);
});

test("while public is unknown (null) no listen or path value shows and none is in the YAML", () => {
  for (const k of ["protocol.listen", "lake.dir"]) {
    const r = rowsFor(list, null).find((x) => x.key === k)!;
    assert.equal(r.hidden, true);
    assert.equal(valueText(r), "");
  }
  const y = yamlOf(list.settings, hiddenKeys(list.settings, null));
  assert.doesNotMatch(y, /listen:|dir:|path:/);
  assert.doesNotMatch(y, /0\.0\.0\.0/);
  assert.match(y, /allow_remote: true/);
});

test("Appearance is the first pane, Developer mode lives in it, and the search finds the code settings", () => {
  assert.equal(ALL[0].id, "interface");
  assert.ok(!ALL.some((p) => (p.id as string) === "mode"));
  for (const w of ["syntax highlighting", "font size", "line height", "wrap long lines", "line numbers", "developer mode", "theme"]) assert.ok(EXTRA.interface.includes(w), w);
});

// ---- the nine panes (PR 2 of Settings, 2026-12-08): every key of the gateway in exactly one pane

/** The 205 keys the public demo lists (v0.2.1), with the fields the page reads. */
const fixture = JSON.parse(readFileSync(new URL("./fixtures/settings-keys.json", import.meta.url), "utf8")) as Partial<Setting>[];
const demo: SettingsList = {
  writable: false,
  read_only_reason: "settings are read only on a public gateway",
  saved_file: "",
  restart_needed: false,
  settings: fixture.map((f) => api(f.key!, f.secret ? '""' : "x", { ...f, value: f.locked_reason === HIDDEN ? "" : f.secret ? '""' : "x" })),
};

test("nine panes, in the approved order", () => {
  assert.deepEqual(
    ALL.map((p) => p.label),
    ["Appearance", "Lake and repositories", "Memory and limits", "Agents and MCP", "Tasks, decisions and runs", "Security", "Network and sign-in", "Server", "Config file and About"],
  );
});

test("every API key lands in exactly one pane, and none is lost or invented", () => {
  assert.equal(fixture.length, 205);
  const rows = rowsFor(demo, true);
  assert.equal(rows.length, demo.settings.length);
  const seen = new Map<string, string>();
  for (const p of ALL) {
    const inPane = groupRows(p.id, rows.filter((r) => r.pane === p.id)).flatMap((g) => g.rows);
    for (const r of inPane) {
      assert.ok(!seen.has(r.key), `${r.key} is in ${seen.get(r.key)} and ${p.id}`);
      seen.set(r.key, p.id);
    }
  }
  assert.deepEqual([...seen.keys()].sort(), demo.settings.map((s) => s.key).sort());
  // The panes that hold keys all hold some (Appearance and the file pane hold none of the gateway's).
  for (const id of ["lake", "memory", "agents", "tasks", "security", "network", "server"]) assert.ok([...seen.values()].includes(id), id);
  assert.ok(![...seen.values()].includes("interface") && ![...seen.values()].includes("about"));
  // A key no rule names (a future one) is the Server's, never lost.
  assert.equal(paneOfKey("something.new"), "server");
});

test("Security: access and secret keys, wherever their prefix would put them", () => {
  const sec = rowsFor(demo, true).filter((r) => r.pane === "security").map((r) => r.key);
  for (const k of [
    "lake.security.feed_max_age", "lake.security.first_sync", "protocol.write_token", "protocol.origins", "protocol.allow_remote", "protocol.local_roots",
    "protocol.tls.cert_file", "protocol.tls.key_file", "lake.git.credentials", "lake.git.ssh_command", "lake.git.allow_http", "lake.git.allow_local",
    "lake.git.local_logins", "lake.webhook.secret_file", "tasks.issues.token.env", "tasks.issues.token.file", "tasks.issues.token.command",
  ])
    assert.ok(sec.includes(k), `${k} is not in Security`);
  assert.equal(sec.length, 17);
  // The rest of those prefixes stay where they were.
  assert.equal(paneOfKey("lake.git.binary"), "lake");
  assert.equal(paneOfKey("lake.git.timeout"), "lake");
  assert.equal(paneOfKey("tasks.issues.repos"), "tasks");
  assert.equal(paneOfKey("protocol.listen"), "server");
  assert.equal(paneOfKey("protocol.admin_listen"), "server");
  assert.equal(paneOfKey("protocol.mcp.allow"), "agents");
  assert.equal(paneOfKey("lake.limits.query_memory"), "memory");
  assert.equal(paneOfKey("lake.parse.workers"), "memory");
  assert.equal(paneOfKey("lake.parse.enabled"), "lake");
  assert.equal(paneOfKey("p2p.enabled"), "network");
  assert.equal(paneOfKey("decide.provider"), "tasks");
  assert.equal(paneOfKey("agents.claude.model"), "agents");
});

test("labels are made from the key with the acronyms right; hand-written help is kept", () => {
  assert.equal(labelOf("lake.git.ssh_command"), "Git SSH command");
  assert.equal(labelOf("agents.claude.api_key"), "API key");
  assert.equal(labelOf("agents.claude.base_url"), "Base URL");
  assert.equal(labelOf("p2p.nat.autonat"), "NAT AutoNAT");
  assert.equal(labelOf("protocol.tls.cert_file"), "TLS certificate");
  assert.equal(labelOf("protocol.limits.requests.per_second"), "Requests per second");
  for (const r of rowsFor(demo, true)) assert.doesNotMatch(r.label, /_|\bapi\b|\btls\b|\bmcp\b|\burl\b/, r.key);
  assert.equal(row("protocol.listen").help, "host:port the gateway serves every surface on. ahto serve --listen overrides it.");
});

test("search matches the label, the key, the variable and the help, across every pane", () => {
  const rows = rowsFor(demo, false);
  const find = (q: string) => rows.filter((r) => matchesQuery(r, q));
  assert.ok(find("advisory").some((r) => r.key === "lake.security.feed_max_age")); // label
  assert.ok(find("p2p.nat").every((r) => r.key.startsWith("p2p.nat")) && find("p2p.nat").length === 4); // key
  assert.deepEqual(find("AHTO_LOG_LEVEL").map((r) => r.key), ["log.level"]); // variable
  assert.ok(find("lowest level").some((r) => r.key === "log.level")); // help
  assert.ok(new Set(find("timeout").map((r) => r.pane)).size > 2); // more than one pane
  assert.deepEqual(find("no such setting anywhere"), []);
  // The pane's own name is not a match: a row is found by what it says.
  assert.ok(!find("Config file and About").length);
});

test("Changed from default counts gateway rows by source, never a browser preference", () => {
  const rows = rowsFor(demo, true);
  const n = demo.settings.filter((s) => s.source !== "default" && s.locked_reason !== HIDDEN).length;
  assert.equal(changedRows(rows).length, n);
  assert.ok(n > 0 && n < rows.length);
  // lake.dir is set by the file but a public server hides it, so it is not counted.
  assert.ok(!changed(rows.find((r) => r.key === "lake.dir")!));
  // Browser preferences are not rows: a changed theme or code theme moves nothing.
  const store = new Map<string, string>([["ahto.theme", "dark"], ["ahto.code", '{"theme":"x"}']]);
  assert.ok(store.size === 2);
  assert.equal(changedRows(rowsFor(demo, true)).length, n);
  // A row nothing set, and a row not yet reported, are not changed.
  assert.ok(!changed(row("log.level")));
  assert.ok(changed(row("log.format")));
  assert.equal(changedRows(rowsFor(null, null)).length, 0);
});

test("a hidden row says it is hidden on a public server, and is not a value", () => {
  const rows = rowsFor(demo, true);
  const hidden = rows.filter((r) => r.locked_reason === HIDDEN);
  assert.ok(hidden.length >= 8);
  for (const r of hidden) {
    assert.equal(r.hidden, true, r.key);
    assert.equal(valueText(r), "hidden on a public server", r.key);
  }
  assert.equal(rows.filter((r) => r.hidden).length, hidden.length);
  // A secret is only ever "set" with its fingerprint or "not set".
  const secret = rows.find((r) => r.key === "agents.claude.api_key")!;
  assert.equal(valueText(secret), "not set");
  assert.equal(valueText({ ...secret, value: "sha256:0123456789ab" }), "set · sha256:0123456789ab");
});

test("the config file view still lists only keys the gateway lists, with no secret or hidden value", () => {
  const y = yamlOf(demo.settings, hiddenKeys(demo.settings, true));
  const got = yamlKeys(y);
  const have = new Set(demo.settings.map((s) => s.key));
  for (const k of got) assert.ok(have.has(k), k);
  assert.doesNotMatch(y, /api_key|write_token|listen:|ssh_command/);
});

test("old pane links still land on a pane", () => {
  for (const id of ["gateway", "backends", "general", "developer", "mode"]) assert.ok(ALL.some((p) => p.id === OLD_PANES[id]), id);
  assert.ok(EXTRA.about.includes("version") && EXTRA.about.includes("update") && EXTRA.about.includes("health"));
});

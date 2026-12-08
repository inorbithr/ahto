// The settings data, search and file view in src/settings-data.ts. Written for ahto on 2026-11-23; rewritten 2026-12-08
// (issues 1289 and 1290): a row is a row of GET /v1/settings, and the file view holds only the keys the API lists.
import assert from "node:assert/strict";
import { test } from "node:test";
import type { Setting, SettingsList } from "../src/agents-settings.ts";
import { HIDDEN, HIDDEN_ON_PUBLIC, differs, hiddenKeys, isBool, matchesQuery, rowsFor, show, valueText, yamlOf } from "../src/settings-data.ts";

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
  assert.equal(r.pane, "gateway");
  assert.equal(row("env").locked_reason, "chosen by AHTO_ENV or --env");
  assert.equal(row("log.level").apply, "live");
  assert.ok(differs(r));
  assert.ok(!differs(row("log.level")));
  assert.ok(isBool(row("protocol.allow_remote")));
  assert.ok(!isBool(r));
});

test("rowsFor: every row is a key the API lists; none of the phantom keys is left", () => {
  const all = rowsFor(list, false).map((r) => r.key);
  for (const k of all) assert.ok(keys.has(k), `${k} is not an API key`);
  for (const k of all) assert.doesNotMatch(k, /^adapters\.|^protocol\.surfaces\.|^protocol\.tls$|<name>/);
  assert.ok(all.includes("protocol.allow_remote") && all.includes("log.format") && all.includes("lake.dir"));
});

test("rowsFor: before the gateway answers a row is blank, not a default", () => {
  const r = rowsFor(null, false).find((x) => x.key === "protocol.listen");
  assert.ok(r);
  assert.equal(r.source, "");
  assert.equal(valueText(r), "–");
  assert.ok(!differs(r));
});

test("a public server shows the listen address and the lake directory as hidden, never a default", () => {
  for (const k of HIDDEN_ON_PUBLIC) {
    const r = row(k, true);
    assert.equal(r.hidden, true);
    assert.equal(valueText(r), "hidden on a public server");
    assert.ok(!differs(r));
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

test("matchesQuery: label, key, variable, help and pane, every word", () => {
  const r = row("protocol.listen");
  assert.ok(matchesQuery(r, "Gateway", "listen"));
  assert.ok(matchesQuery(r, "Gateway", "AHTO_PROTOCOL_LISTEN"));
  assert.ok(matchesQuery(r, "Gateway", "gateway address"));
  assert.ok(matchesQuery(r, "Gateway", "ahto serve"));
  assert.ok(!matchesQuery(r, "Gateway", "listen clickhouse"));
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

test("Appearance is the first pane, Developer mode lives in it, and the search finds the code settings", async () => {
  const { ALL, EXTRA } = await import("../src/settings-data.ts");
  assert.equal(ALL[0].id, "interface");
  assert.ok(!ALL.some((p) => (p.id as string) === "mode"));
  for (const w of ["syntax highlighting", "font size", "line height", "wrap long lines", "line numbers", "developer mode", "theme"]) assert.ok(EXTRA.interface.includes(w), w);
});

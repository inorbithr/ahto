// The settings data, search and file view in src/settings-data.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import type { Info } from "../src/api.ts";
import { envVar, logDefaults, matchesQuery, rowsFor, show, yamlOf } from "../src/settings-data.ts";

const info: Info = {
  version: "v0.1.0",
  environment: "production",
  go_version: "go1.26.0",
  os: "linux",
  arch: "amd64",
  started_at: "2026-11-23T10:00:00Z",
  commit: "",
  build_time: "",
  listen: "0.0.0.0:9090",
  allow_remote: true,
  tls: false,
  surfaces: [
    { name: "rest", path: "/" },
    { name: "mcp", path: "/agents" },
    { name: "grpc", path: "" },
  ],
};

const row = (key: string, i: Info | null = info) => {
  const r = rowsFor(i).find((x) => x.key === key);
  assert.ok(r, key);
  return r;
};

test("envVar and logDefaults follow src/config", () => {
  assert.equal(envVar("protocol.listen"), "AHTO_PROTOCOL_LISTEN");
  assert.equal(envVar("log.level"), "AHTO_LOG_LEVEL");
  assert.deepEqual(logDefaults("development"), { level: "debug", format: "console" });
  assert.deepEqual(logDefaults("test"), { level: "warn", format: "console" });
  assert.deepEqual(logDefaults("production"), { level: "info", format: "json" });
});

test("rowsFor: live values from info, defaults for the rest", () => {
  assert.equal(row("protocol.listen").value, "0.0.0.0:9090");
  assert.equal(row("protocol.listen").live, true);
  assert.equal(row("protocol.surfaces.mcp.enabled").value, true);
  assert.deepEqual(row("protocol.surfaces.mcp.enabled").tags, ["/agents"]);
  assert.equal(row("protocol.surfaces.graphql.enabled").value, false);
  assert.equal(row("log.level").value, "info");
  assert.equal(row("log.level").live, false);
  // No gateway: everything is a default, the environment is development.
  assert.equal(row("protocol.listen", null).value, "127.0.0.1:8080");
  assert.equal(row("protocol.listen", null).live, false);
  assert.equal(row("log.format", null).value, "console");
});

test("matchesQuery: label, key, variable, users and pane, every word", () => {
  const r = row("protocol.listen");
  assert.ok(matchesQuery(r, "Gateway", "listen"));
  assert.ok(matchesQuery(r, "Gateway", "AHTO_PROTOCOL_LISTEN"));
  assert.ok(matchesQuery(r, "Gateway", "gateway address"));
  assert.ok(matchesQuery(r, "Gateway", "ahto serve"));
  assert.ok(!matchesQuery(r, "Gateway", "listen clickhouse"));
});

test("show: nothing, lists, switches", () => {
  assert.equal(show(""), "–");
  assert.equal(show([]), "none");
  assert.equal(show(["a", "b"]), "a, b");
  assert.equal(show(true), "on");
  assert.equal(show(30), "30");
});

test("yamlOf: nested keys, quoting, defaults marked, non-keys left out", () => {
  const y = yamlOf(rowsFor(info));
  assert.match(y, /^env: production$/m);
  assert.match(y, /^log:\n {2}level: info {2}# default\n {2}format: json {2}# default$/m);
  assert.match(y, /^protocol:\n {2}listen: "0\.0\.0\.0:9090"$/m);
  assert.match(y, /^ {2}allow_remote: true$/m);
  assert.match(y, /^ {4}cert_file: "" {2}# default$/m);
  assert.match(y, /^ {4}mcp:\n {6}enabled: true$/m);
  assert.match(y, /^ {4}addresses: \["127\.0\.0\.1:9000"\] {2}# default$/m);
  assert.doesNotMatch(y, /tls: (true|false)$/m);
  assert.doesNotMatch(y, /<name>/);
});

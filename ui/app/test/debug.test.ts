// The Debugger's pure helpers (src/debug.ts): the query string, int64 text, RFC 3339 times to the microsecond,
// durations as people read them, the trace waterfall (tree order, cycles, a trace with no length), the code
// browser's address for a span or frame, and log severities. No network. Written for ahto on 2026-11-30
// (atlas/prd/0005, chunk 1).
import assert from "node:assert/strict";
import { test } from "node:test";
import { formatCode, parseCode } from "../src/code-route.ts";
import { codeHref, funcText, int, placeText, queryOf, readFailure, severityTone, usOf, usText, waterfall, type Span } from "../src/debug.ts";

test("a failed read as people read it", () => {
  const locked =
    "rpc error: code = Unavailable desc = the debug store is not open: only `ahto serve` opens it: debug store /home/a/.local/share/ahto/debug/debug.duckdb: IO Error: Could not set lock on file: Conflicting lock is held in /usr/bin/ahto (PID 78280)";
  const l = readFailure(locked);
  assert.equal(l.title, "Another ahto has the Debugger's store open");
  assert.match(l.text, /\(process 78280\)/);
  assert.ok(l.detail.startsWith("the debug store is not open"), "Details keeps the gateway's text without the rpc prefix");
  assert.doesNotMatch(readFailure(locked.replace(" (PID 78280)", "")).text, /process/);
  assert.equal(readFailure("rpc error: code = Unavailable desc = the debug store is not open: only `ahto serve` opens it").title, "The Debugger's store is not open");
  assert.equal(readFailure("the debug store is not open: only `ahto serve` opens it: migrate: disk full").title, "The Debugger's store could not open");
  // The gateway that opens the store again on the next call words both cases its own way.
  const held =
    "rpc error: code = Unavailable desc = the debug store is not open, the next call tries again: debug store /home/a/.local/share/ahto/debug/debug.duckdb: another process holds it (often another `ahto serve`); stop it, or give this gateway its own file with debug.path or its own XDG_DATA_HOME: IO Error: Could not set lock on file: Conflicting lock is held in /usr/bin/ahto (PID 78280)";
  assert.equal(readFailure(held).title, "Another ahto has the Debugger's store open");
  assert.match(readFailure(held).text, /\(process 78280\).*try again/);
  assert.equal(readFailure("the debug store is not open, the next call tries again: migrate: disk full").title, "The Debugger's store could not open");
  assert.match(readFailure("the debug store is not open, the next call tries again: migrate: disk full").text, /try again/);
  assert.equal(readFailure("no route matches GET /v1/debug/targets").title, "This gateway has no Debugger");
  const other = readFailure("rpc error: code = Internal desc = boom");
  assert.equal(other.title, "Could not read from the Debugger");
  assert.equal(other.detail, "boom");
});

const span = (id: string, parent: string, startUs: number, durUs: number): Span => ({
  span_id: id,
  parent_span_id: parent,
  name: id,
  service: "svc",
  kind: "internal",
  start: new Date(Date.UTC(2026, 10, 30, 9, 0, 0) + Math.floor(startUs / 1000)).toISOString().replace(/\.(\d{3})Z$/, (_, ms) => `.${ms}${String(startUs % 1000).padStart(3, "0")}Z`),
  duration_us: String(durUs),
  error: false,
  status_message: "",
  attributes: [],
  events: [],
  code: null,
});

test("queryOf keeps only the set values", () => {
  assert.equal(queryOf({}), "");
  assert.equal(queryOf({ service: "", errors_only: false, page_size: 0, page_token: undefined }), "");
  assert.equal(queryOf({ service: "api gw", errors_only: true, page_size: 50 }), "?service=api+gw&errors_only=true&page_size=50");
});

test("int reads int64 text, and 0 for anything else", () => {
  assert.equal(int("1234"), 1234);
  assert.equal(int(7), 7);
  assert.equal(int(""), 0);
  assert.equal(int(null), 0);
  assert.equal(int(undefined), 0);
  assert.equal(int("x"), 0);
});

test("usOf keeps the microseconds Date.parse drops", () => {
  const base = Date.parse("2026-11-30T09:00:00Z") * 1000;
  assert.equal(usOf("2026-11-30T09:00:00Z"), base);
  assert.equal(usOf("2026-11-30T09:00:00.000123Z"), base + 123);
  assert.equal(usOf("2026-11-30T09:00:00.5Z"), base + 500_000);
  assert.equal(usOf("2026-11-30T09:00:00.123456789Z"), base + 123_456);
  assert.equal(usOf("2026-11-30T11:00:00.000001+02:00"), base + 1);
  assert.ok(Number.isNaN(usOf("")));
  assert.ok(Number.isNaN(usOf(null)));
  assert.ok(Number.isNaN(usOf("yesterday")));
});

test("usText reads like a person would say it", () => {
  assert.equal(usText(0), "0 µs");
  assert.equal(usText(850), "850 µs");
  assert.equal(usText(1_234), "1.23 ms");
  assert.equal(usText(12_340), "12.3 ms");
  assert.equal(usText(456_700), "457 ms");
  assert.equal(usText(1_240_000), "1.24 s");
  assert.equal(usText(12_400_000), "12.4 s");
  assert.equal(usText(125_000_000), "2 min 5 s");
  assert.equal(usText(120_000_000), "2 min");
});

test("waterfall puts parents before children, siblings by start, with shares of the trace", () => {
  const bars = waterfall([span("c2", "root", 600, 300), span("root", "", 0, 1000), span("c1", "root", 100, 200), span("g", "c1", 150, 50)]);
  assert.deepEqual(
    bars.map((b) => [b.span.span_id, b.depth]),
    [
      ["root", 0],
      ["c1", 1],
      ["g", 2],
      ["c2", 1],
    ],
  );
  const by = Object.fromEntries(bars.map((b) => [b.span.span_id, b]));
  assert.equal(by.root.left, 0);
  assert.equal(by.root.width, 1);
  assert.equal(by.c1.left, 0.1);
  assert.equal(by.c1.width, 0.2);
  assert.equal(by.c2.left, 0.6);
  assert.equal(by.c2.width, 0.3);
});

test("waterfall: a missing parent makes a root, and a cycle still shows every span once", () => {
  const orphan = waterfall([span("a", "gone", 0, 10), span("b", "a", 2, 3)]);
  assert.deepEqual(
    orphan.map((b) => [b.span.span_id, b.depth]),
    [
      ["a", 0],
      ["b", 1],
    ],
  );
  const cycle = waterfall([span("x", "y", 0, 10), span("y", "x", 5, 5), span("self", "self", 1, 1)]);
  assert.deepEqual(cycle.map((b) => b.span.span_id).sort(), ["self", "x", "y"]);
  assert.equal(new Set(cycle.map((b) => b.span.span_id)).size, 3);
});

test("waterfall: a trace with no length gives each bar the whole width, and no spans give no bars", () => {
  assert.deepEqual(waterfall([]), []);
  const flat = waterfall([span("a", "", 0, 0), span("b", "a", 0, 0)]);
  assert.deepEqual(
    flat.map((b) => [b.left, b.width]),
    [
      [0, 1],
      [0, 1],
    ],
  );
});

test("codeHref opens the code browser at the build's commit and line, and nothing when the build is not in the lake", () => {
  const c = { repository: "github.com/acme/shop", commit: "0123456789abcdef0123456789abcdef01234567", path: "cmd/api/main.go", line: 42, function: "main.run", modified: false };
  const href = codeHref(c);
  assert.equal(href, formatCode({ view: "blob", repo: c.repository, ref: c.commit, path: c.path, lines: { from: 42, to: 42 } }));
  assert.ok(href);
  const [rest, query = ""] = href.replace(/^#\/code\//, "").split("?");
  const r = parseCode(rest, query);
  assert.ok(r && r.view === "blob");
  assert.equal(r.ref, c.commit);
  assert.equal(r.path, c.path);
  assert.equal(codeHref({ ...c, repository: "" }), null);
  assert.equal(codeHref({ ...c, path: "" }), null);
  assert.equal(codeHref(null), null);
  assert.equal(codeHref({ ...c, commit: "" }), formatCode({ view: "blob", repo: c.repository, ref: "HEAD", path: c.path, lines: { from: 42, to: 42 } }));
  assert.equal(codeHref({ ...c, line: 0 }), formatCode({ view: "blob", repo: c.repository, ref: c.commit, path: c.path }));
});

test("placeText keeps the last two path segments and the line", () => {
  assert.equal(placeText("/home/ci/src/shop/cmd/api/main.go", 42), "api/main.go:42");
  assert.equal(placeText("main.go", 7), "main.go:7");
  assert.equal(placeText("cmd/api/main.go", 0), "api/main.go");
  assert.equal(placeText("", 0), "");
});

test("funcText drops the module path and keeps the receiver", () => {
  assert.equal(funcText("github.com/inorbithr/ahto/src/source.(*Server).file"), "source.(*Server).file");
  assert.equal(funcText("net/http.HandlerFunc.ServeHTTP"), "http.HandlerFunc.ServeHTTP");
  assert.equal(funcText("main.main"), "main.main");
  assert.equal(funcText("example.com/m/pkg.Map[go.shape.*example.com/m/t.T]"), "pkg.Map[go.shape.*example.com/m/t.T]");
  assert.equal(funcText(""), "");
});

test("severityTone", () => {
  assert.equal(severityTone("ERROR"), "bad");
  assert.equal(severityTone("FATAL"), "bad");
  assert.equal(severityTone("error2"), "bad");
  assert.equal(severityTone("WARN"), "warn");
  assert.equal(severityTone("info"), "info");
  assert.equal(severityTone("DEBUG"), "muted");
  assert.equal(severityTone(""), "muted");
});

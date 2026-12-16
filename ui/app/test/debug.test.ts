// The Debugger's pure helpers (src/debug.ts): the query string, int64 text, RFC 3339 times to the microsecond,
// durations as people read them, the trace waterfall (tree order, cycles, a trace with no length), the code
// browser's address for a span or frame, and log severities. No network. Written for ahto on 2026-11-30
// (atlas/prd/0005, chunk 1).
import { ApiError, userError } from "../src/api.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { formatCode, parseCode } from "../src/code-route.ts";
import {
  agentFailure,
  costText,
  agentSessionAt,
  answerSummary,
  argsLine,
  hideLocal,
  indentJSON,
  maskedCount,
  attrOf,
  buildsOf,
  commitsSince,
  lastGoodBuild,
  ranClean,
  codeHref,
  focusOf,
  httpStatusOf,
  servicesOf,
  spanSort,
  excerptOf,
  funcText,
  groupMatches,
  int,
  outOfRange,
  panicNote,
  placeText,
  attrRows,
  queryOf,
  rangeOf,
  readFailure,
  recentOf,
  severityTone,
  sinceOf,
  usOf,
  usText,
  waterfall,
  debuggerAt,
  debugOff,
  minutesLeft,
  personText,
  probePageAt,
  valueTree,
  hitMarks,
  valueShort,
  PROBE_CAPTURE,
  PROBE_LIMITS,
  PROBE_SECRETS,
  probeOrder,
  probeProblem,
  probeStateText,
  probeVars,
  repoProbes,
  eventKindText,
  eventText,
  exitText,
  leaseText,
  runFailure,
  runMs,
  runOpen,
  runStateText,
  RUN_STATES,
  RUN_VIEWS,
  runSteps,
  runCostKnown,
  runUsage,
  runPeers,
  runQuery,
  toolsText,
  usdText,
  seqGaps,
  parseWatches,
  watchProblem,
  watchValue,
  WATCH_MAX,
  toolParts,
  type AgentRun,
  type Build,
  type CrashSummary,
  type GoroutineGroup,
  type Probe,
  type Span,
  type Target,
  type TraceSummary,
  type LogRecord,
  RECORD_LIMITS,
  frameOf,
  hitFrames,
  hitGoroutine,
  placeValues,
  labelName,
  funcParams,
  funcStart,
  probeKind,
  recordStep,
  recordings,
  stepBefore,
  stepMoves,
  varChanges,
  runChanges,
  runTitle,
  toolTally,
  RUN_TITLE,
  keepsNoText,
} from "../src/debug.ts";

// Probes (chunk 3): who asked, the state a person reads, the time left, list order, captured values and what
// stops a new probe; the Debugger's address and when it is off.
const probe = (id: string, state: string, created: string, more: Partial<Probe> = {}): Probe => ({
  id,
  service: "shop",
  version: "v1",
  file: "cart/total.go",
  line: 17,
  kind: "snapshot",
  message: "",
  state,
  requested_by: "",
  approved_by: "",
  create_time: created,
  approve_time: null,
  end_time: null,
  expire_time: null,
  hits: 0,
  max_hits: 5,
  code: null,
  ...more,
});

test("a person as a probe shows them: never a full email", () => {
  assert.equal(personText("ana@example.com"), "ana");
  assert.equal(personText("@example.com"), "someone");
  assert.equal(personText("local"), "this machine");
  assert.equal(personText("  "), "");
  assert.equal(personText(null), "");
  assert.equal(personText("ana"), "ana");
});

test("probe states read as words, and an unknown one is kept", () => {
  assert.deepEqual(probeStateText("pending"), ["Waiting for approval", "warn"]);
  assert.deepEqual(probeStateText("live"), ["Live", "live"]);
  assert.deepEqual(probeStateText("done"), ["Done", "info"]);
  assert.deepEqual(probeStateText("expired"), ["Expired", "muted"]);
  assert.deepEqual(probeStateText("removed"), ["Removed", "muted"]);
  assert.deepEqual(probeStateText("odd"), ["odd", "muted"]);
  assert.deepEqual(probeStateText(""), ["unknown", "muted"]);
});

test("minutes left: rounded up, never below zero, none once a probe has ended", () => {
  const now = Date.parse("2026-11-30T12:00:00Z");
  assert.equal(minutesLeft({ state: "live", expire_time: "2026-11-30T12:10:30Z" }, now), 11);
  assert.equal(minutesLeft({ state: "pending", expire_time: "2026-11-30T11:59:00Z" }, now), 0);
  assert.equal(minutesLeft({ state: "done", expire_time: "2026-11-30T12:10:00Z" }, now), null);
  assert.equal(minutesLeft({ state: "live", expire_time: null }, now), null);
  assert.equal(minutesLeft({ state: "live", expire_time: "not a time" }, now), null);
});

test("probes list what needs a person first, newest first within a state", () => {
  const got = probeOrder([
    probe("a", "done", "2026-11-30T10:00:00Z"),
    probe("b", "live", "2026-11-30T09:00:00Z"),
    probe("c", "pending", "2026-11-30T08:00:00Z"),
    probe("d", "pending", "2026-11-30T11:00:00Z"),
    probe("e", "weird", "2026-11-30T12:00:00Z"),
    probe("f", "expired", "2026-11-30T12:00:00Z"),
  ]).map((p) => p.id);
  assert.deepEqual(got, ["d", "c", "b", "a", "f", "e"]);
});

test("probes in a repository: open ones whose line maps to it, in list order, with where and what they caught", () => {
  const code = (repository: string, path: string, line: number) => ({ repository, commit: "c1", path, line, function: "", modified: false });
  const got = repoProbes(
    [
      probe("a", "live", "2026-11-30T10:00:00Z", { hits: 12, max_hits: 20, code: code("lake/shop", "pricing/discount.go", 32) }),
      probe("b", "live", "2026-11-30T11:00:00Z", { kind: "logpoint", hits: 1, max_hits: 100, code: code("lake/shop", "http.go", 141) }),
      probe("c", "pending", "2026-11-30T09:00:00Z", { code: code("lake/shop", "tax.go", 8) }),
      probe("d", "done", "2026-11-30T12:00:00Z", { code: code("lake/shop", "tax.go", 9) }),
      probe("e", "live", "2026-11-30T12:00:00Z", { code: code("lake/other", "tax.go", 9) }),
      probe("f", "live", "2026-11-30T12:00:00Z", { code: null }),
      probe("g", "live", "2026-11-30T08:00:00Z", { hits: 3, max_hits: 0, code: code("lake/shop", "a b.go", 0) }),
    ],
    ["github.com/acme/shop", "lake/shop"],
  );
  assert.deepEqual(
    got.map((r) => [r.id, r.kind, r.where, r.meta, r.href]),
    [
      ["c", "snapshot", "tax.go:8", "snapshot · waiting for approval", "#/debugger/probe/c"],
      ["b", "logpoint", "http.go:141", "logpoint · 1 line", "#/debugger/probe/b"],
      ["a", "snapshot", "discount.go:32", "snapshot · 12 of 20 hits", "#/debugger/probe/a"],
      ["g", "snapshot", "a b.go:17", "snapshot · 3 hits", "#/debugger/probe/g"],
    ],
  );
  assert.equal(got[2]!.title, "pricing/discount.go:32 in shop");
  assert.deepEqual(repoProbes([probe("h", "live", "2026-11-30T12:00:00Z", { code: code("", "x.go", 1) })], ["", undefined]), []);
  // The code browser's address holds the name; before the repository list answers, only the name is known.
  assert.deepEqual(repoProbes([probe("i", "live", "2026-11-30T12:00:00Z", { code: code("lake/shop", "x.go", 1) })], ["github.com/acme/shop", undefined]), []);
});

test("a hit's values are its var. attributes, in the order sent", () => {
  const r = { attributes: [{ key: "probe.id", value: "p1" }, { key: "var.total", value: "42" }, { key: "var.cart", value: "{...}" }] };
  assert.deepEqual(probeVars(r), [["total", "42"], ["cart", "{...}"]]);
  assert.deepEqual(probeVars({ attributes: [] }), []);
});

test("what stops a new probe, in the order a person fixes it", () => {
  const ok = { service: "shop", version: "v1", line: 17, kind: "snapshot" as const };
  assert.equal(probeProblem(ok), "");
  assert.equal(probeProblem({ ...ok, version: "" }), "Pick a running build.");
  assert.equal(probeProblem({ ...ok, line: 0 }), "Pick a line.");
  assert.equal(probeProblem({ ...ok, kind: "logpoint", message: "  " }), "A logpoint needs a message.");
  assert.equal(probeProblem({ ...ok, kind: "logpoint", message: "total {total}" }), "");
  // The limit is in bytes, as the gateway counts it: 128 two-byte letters fit, 129 do not.
  assert.equal(probeProblem({ ...ok, kind: "logpoint", message: "é".repeat(PROBE_LIMITS.message / 2) }), "");
  assert.match(probeProblem({ ...ok, kind: "logpoint", message: "é".repeat(PROBE_LIMITS.message / 2 + 1) }), /over 256 bytes/);
});

test("the probe limits the form shows are the gateway's and the Go SDK's", () => {
  const read = (path: string) => readFileSync(new URL(`../../../${path}`, import.meta.url), "utf8");
  const num = (src: string, name: string) => src.match(new RegExp(`\\b${name} = ([^\\n]+)`))?.[1].trim();
  const gw = read("src/debug/probes.go");
  assert.equal(num(gw, "ProbesPerBuild"), String(PROBE_LIMITS.perBuild));
  assert.equal(num(gw, "ProbeHits"), String(PROBE_LIMITS.hits));
  assert.equal(num(gw, "ProbeTTL"), `${PROBE_LIMITS.minutes} * time.Minute`);
  assert.equal(num(gw, "ProbeMessageMax"), String(PROBE_LIMITS.message));
  const sdk = read("sdk/go/probe/capture.go");
  assert.equal(num(sdk, "MaxDepth"), String(PROBE_CAPTURE.depth));
  assert.equal(num(sdk, "MaxBytes"), `${PROBE_CAPTURE.bytes >> 10} << 10`);
  assert.equal(num(sdk, "MaxString"), String(PROBE_CAPTURE.string));
  const list = sdk.match(/var secrets = \[\]string\{([^}]*)\}/)?.[1] ?? "";
  assert.deepEqual([...list.matchAll(/"([^"]+)"/g)].map((m) => m[1]), [...PROBE_SECRETS]);
});

test("the Debugger's address: overview bare, a tab with its filters", () => {
  assert.equal(debuggerAt(), "#/debugger");
  assert.equal(debuggerAt("overview", { service: "shop" }), "#/debugger?service=shop");
  assert.equal(debuggerAt("probes", { service: "shop", probe: "p 1" }), "#/debugger?tab=probes&service=shop&probe=p+1");
});

test("the Debugger is off on a public or remote gateway, or when its reads are denied", () => {
  assert.equal(debugOff({ public: false, allow_remote: false, denied_rpcs: [] }), false);
  assert.equal(debugOff({ public: true, allow_remote: false, denied_rpcs: [] }), true);
  assert.equal(debugOff({ public: false, allow_remote: true, denied_rpcs: [] }), true);
  assert.equal(debugOff({ public: false, allow_remote: false, denied_rpcs: ["ahto.debug.v1.DebugService.ListTargets"] }), true);
});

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
  assert.equal(funcText("example.com/shop/cart.SplitShipments(...)"), "cart.SplitShipments", "the argument list a Go stack prints is dropped");
  assert.equal(funcText("main.main()"), "main.main");
  assert.equal(funcText("example.com/m.(*T).run(0xc000010000, 0x2)"), "m.(*T).run");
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

test("a time range as the lists ask for it", () => {
  const now = Date.parse("2026-11-30T12:00:00Z");
  assert.equal(sinceOf("15m", now), "2026-11-30T11:45:00.000Z");
  assert.equal(sinceOf("1d", now), "2026-11-29T12:00:00.000Z");
  assert.equal(sinceOf("", now), undefined, "All asks for no since");
  assert.equal(rangeOf("6h"), "6h");
  assert.equal(rangeOf("2y"), "", "an unknown range is all");
  assert.equal(rangeOf(null), "");
  assert.equal(queryOf({ service: "api", since: sinceOf("", now) }), "?service=api");
  assert.equal(queryOf({ since: sinceOf("1h", now) }), "?since=2026-11-30T11%3A00%3A00.000Z");
});

test("the lines around a crashing line", () => {
  assert.deepEqual(excerptOf(96), { start: 86, end: 106 });
  assert.deepEqual(excerptOf(3), { start: 1, end: 13 }, "never before line 1");
  assert.deepEqual(excerptOf(57, 4), { start: 53, end: 61 });
});

test("the index and length an out-of-range panic names", () => {
  assert.deepEqual(outOfRange("runtime error: index out of range [3] with length 3"), { index: 3, length: 3 });
  assert.deepEqual(outOfRange("runtime error: index out of range [-1] with length 0"), { index: -1, length: 0 });
  assert.equal(outOfRange("runtime error: invalid memory address or nil pointer dereference"), null);
});

test("panicNote: the panic's first line without Go's lead-ins, cut short", () => {
  assert.equal(panicNote("runtime error: index out of range [3] with length 3"), "index out of range [3] with length 3");
  assert.equal(panicNote("panic: runtime error: invalid memory address or nil pointer dereference [recovered]\n\tpanic: again"), "invalid memory address or nil pointer dereference");
  assert.equal(panicNote("\n  order 42 has no items\ngoroutine 1 [running]:"), "order 42 has no items");
  assert.equal(panicNote(""), "");
  const long = panicNote("x".repeat(300), 20);
  assert.equal(long.length, 20);
  assert.ok(long.endsWith("…"));
});

test("filtering goroutine groups", () => {
  const g: GoroutineGroup = {
    state: "chan receive",
    count: 2,
    ids: ["7", "8"],
    frames: [{ function: "github.com/a/b/cart.SplitShipments", file: "/src/cart/split.go", line: 57, code: null }],
  };
  assert.ok(groupMatches(g, ""));
  assert.ok(groupMatches(g, "  CHAN "));
  assert.ok(groupMatches(g, "splitship"));
  assert.ok(groupMatches(g, "split.go"));
  assert.ok(!groupMatches(g, "IO wait"));
});

test("the Recent list: crashes and failed traces, newest first", () => {
  const crash = (id: string, at: string | null): CrashSummary => ({
    id,
    service: "api",
    version: "v1",
    panic: `panic ${id}`,
    top: null,
    count: 3,
    first_seen: at,
    last_seen: at,
    source: "sdk",
  });
  const trace = (id: string, at: string): TraceSummary => ({
    trace_id: id,
    service: "api",
    root: "GET /x",
    start: at,
    duration_us: "10",
    spans: 1,
    error: true,
    error_message: "",
    version: "v1",
  });
  const r = recentOf([crash("c1", "2026-11-30T10:00:00Z"), crash("c2", null)], [trace("t1", "2026-11-30T10:05:00Z"), trace("t2", "2026-11-30T09:00:00Z")], 3);
  assert.deepEqual(
    r.map((e) => e.id),
    ["t1", "c1", "t2"],
  );
  assert.equal(r[0].title, "GET /x", "a failed trace reads its root span");
  assert.equal(r[1].kind, "crash");
  assert.equal(r[1].count, 3);
  assert.equal(r[1].title, "panic c1", "a crash with no frame reads its panic");
  const top = { function: "example.com/shop/cart.SplitShipments(...)", file: "split.go", line: 57, code: null };
  const [c] = recentOf([{ ...crash("c3", "2026-11-30T10:00:00Z"), top }], [{ ...trace("t3", "2026-11-30T09:00:00Z"), error_message: "boom" }], 2);
  assert.deepEqual([c.title, c.detail], ["Panic in cart.SplitShipments", "panic c3"]);
  const [, e] = recentOf([], [{ ...trace("t4", "2026-11-30T09:00:00Z"), error_message: "boom" }, { ...trace("t5", "2026-11-30T09:01:00Z"), root: "", error_message: "boom" }], 2);
  assert.deepEqual([e.title, e.detail], ["GET /x", "boom"]);
});

test("builds: one row per service and commit, the newest first", () => {
  const b = (commit: string, version: string, first: string, last: string): Build => ({ commit, version, repository: commit ? "r1" : "", modified: false, first_seen: first, last_seen: last });
  const t = (service: string, builds: Build[]): Target => ({ service, traces: "0", errors: "0", logs: "0", crashes: "0", builds, last_seen: null });
  const rows = buildsOf([
    t("api", [b("", "e2e", "2026-11-30T11:00:00Z", "2026-11-30T12:00:00Z"), b("abc", "abc", "2026-11-30T09:00:00Z", "2026-11-30T10:00:00Z"), b("abc", "v0.1.1-abc", "2026-11-30T08:00:00Z", "2026-11-30T10:30:00Z")]),
    t("web", [b("abc", "abc", "2026-11-30T07:00:00Z", "2026-11-30T07:30:00Z")]),
  ]);
  assert.deepEqual(
    rows.map((r) => [r.service, r.build.commit || r.build.version, r.build.first_seen, r.build.last_seen, r.versions]),
    [
      ["api", "e2e", "2026-11-30T11:00:00Z", "2026-11-30T12:00:00Z", 1],
      ["api", "abc", "2026-11-30T08:00:00Z", "2026-11-30T10:30:00Z", 2],
      ["web", "abc", "2026-11-30T07:00:00Z", "2026-11-30T07:30:00Z", 1],
    ],
  );
});

test("lastGoodBuild: the newest earlier build of the same repository that ran clean", () => {
  const b = (commit: string, version: string, first: string, n: Partial<Build> = {}): Build => ({ commit, version, repository: "r1", modified: false, first_seen: first, last_seen: first, ...n });
  const t: Target = {
    service: "shop",
    traces: "0",
    errors: "0",
    logs: "0",
    crashes: "0",
    last_seen: null,
    builds: [
      b("bad", "v4", "2026-11-30T12:00:00Z", { traces: "9", errors: "2", crashes: "1" }),
      b("later", "v5", "2026-11-30T13:00:00Z", { traces: "4" }),
      b("fails", "v3", "2026-11-30T11:00:00Z", { traces: "3", errors: "1" }),
      b("other", "v2b", "2026-11-30T10:30:00Z", { traces: "3", repository: "r2" }),
      b("silent", "v2a", "2026-11-30T10:15:00Z"),
      b("good", "v2", "2026-11-30T10:00:00Z", { logs: "5" }),
      b("good", "v2-pseudo", "2026-11-30T09:00:00Z", { traces: "1" }),
      b("old", "v1", "2026-11-30T08:00:00Z", { traces: "7" }),
    ],
  };
  const r = lastGoodBuild(t, "v4");
  assert.equal(r?.bad.build.commit, "bad");
  assert.equal(r?.good.build.commit, "good", "not a later build, one that failed, another repository's or one that sent nothing");
  assert.deepEqual([r?.good.versions, r?.good.build.traces, r?.good.build.logs], [2, "1", "5"], "the counts of a commit's versions add up");
  assert.ok(ranClean(r!.good.build) && !ranClean(r!.bad.build));
  assert.equal(lastGoodBuild(t, "v1"), null, "nothing before the oldest");
  assert.equal(lastGoodBuild({ ...t, builds: [b("", "e2e", "2026-11-30T12:00:00Z")] }, "e2e"), null, "a build with no commit has no range");
  assert.equal(lastGoodBuild(t, "missing"), null);
});

test("attrOf and httpStatusOf read the first attribute a span carries, new names before old", () => {
  const s = { ...span("a", "", 0, 1), attributes: [{ key: "http.status_code", value: "404" }, { key: "db.system", value: "" }] };
  assert.equal(httpStatusOf(s), "404");
  assert.equal(httpStatusOf({ ...s, attributes: [{ key: "http.response.status_code", value: "200" }, ...s.attributes] }), "200");
  assert.equal(attrOf(s, "db.system"), "");
  assert.equal(httpStatusOf(span("b", "", 0, 1)), "");
});

test("spanSort: a failure first, then a database call, a call out, and work inside the service", () => {
  const base = span("a", "", 0, 1);
  assert.equal(spanSort({ ...base, error: true, kind: "client" }), "error");
  assert.equal(spanSort({ ...base, kind: "client", attributes: [{ key: "db.system.name", value: "postgresql" }] }), "db");
  assert.equal(spanSort({ ...base, kind: "client" }), "out");
  assert.equal(spanSort({ ...base, kind: "producer" }), "out");
  assert.equal(spanSort(base), "in");
});

test("focusOf opens on the span that threw, else the deepest failure, else the root", () => {
  const ok = waterfall([span("root", "", 0, 100), span("kid", "root", 10, 20)]);
  assert.equal(focusOf(ok), "root");
  const failed = (id: string, parent: string) => ({ ...span(id, parent, 0, 10), error: true });
  const deep = waterfall([failed("root", ""), failed("kid", "root"), failed("grand", "kid")]);
  assert.equal(focusOf(deep), "grand");
  const thrown = waterfall([failed("root", ""), { ...failed("kid", "root"), events: [{ name: "exception", time: null, attributes: [] }] }, failed("grand", "kid")]);
  assert.equal(focusOf(thrown), "kid");
  assert.equal(focusOf([]), "");
});

test("servicesOf counts spans and failures per service in first-seen order", () => {
  const rows = servicesOf([{ ...span("a", "", 0, 1), service: "api" }, { ...span("b", "a", 0, 1), service: "db", error: true }, { ...span("c", "a", 0, 1), service: "api" }, { ...span("d", "a", 0, 1), service: "" }]);
  assert.deepEqual(rows, [
    { service: "api", spans: 2, errors: 0 },
    { service: "db", spans: 1, errors: 1 },
    { service: "unknown", spans: 1, errors: 0 },
  ]);
});

// Agent runs (chunk 4): the words for a state, an exit and an event, where a run's time went, and the
// failures a person sees when the runs cannot be read.
const run = (state: string, more: Partial<AgentRun> = {}): AgentRun => ({
  id: "01JZ0000000000000000ABCDEF",
  agent: "claude",
  peer: "",
  state,
  created_at: "2026-11-30T10:00:00Z",
  queued_at: "2026-11-30T10:00:00Z",
  assigned_at: null,
  started_at: null,
  ended_at: null,
  lease_until: null,
  error: "",
  seq: "1",
  task_id: "",
  base_commit: "",
  ...more,
});
const at = (s: string) => Date.parse(`2026-11-30T10:00:${s}Z`);

test("run states read as words with a tone, and an unknown one is kept", () => {
  assert.deepEqual(runStateText("queued"), ["Queued", "muted"]);
  assert.deepEqual(runStateText("assigned"), ["Assigned", "info"]);
  assert.deepEqual(runStateText("running"), ["Running", "live"]);
  assert.deepEqual(runStateText("finished"), ["Finished", "info"]);
  assert.deepEqual(runStateText("failed"), ["Failed", "bad"]);
  assert.deepEqual(runStateText("lost"), ["Lost", "warn"]);
  assert.deepEqual(runStateText("cancelled"), ["Cancelled", "muted"]);
  assert.deepEqual(runStateText("paused"), ["paused", "muted"]);
  assert.deepEqual(runStateText(""), ["unknown", "muted"]);
  assert.equal(runOpen(run("running")), true);
  assert.equal(runOpen(run("finished")), false);
  assert.equal(runOpen(run("cancelled")), false, "a cancelled run is an end");
});

test("every run state reads as a word, and the run views list the ends from the one list of states", () => {
  for (const s of RUN_STATES) assert.notEqual(runStateText(s)[0], s, `${s} has a label`);
  assert.deepEqual(
    RUN_VIEWS.map(([v]) => v),
    ["", "open", "finished", "failed", "lost", "cancelled"],
  );
  assert.deepEqual(RUN_VIEWS.at(-1), ["cancelled", "Cancelled"]);
  assert.equal(exitText(run("cancelled"))[0], "—");
  assert.match(exitText(run("cancelled"))[1], /cancelled before it ended/);
});

test("a run's tool calls: counted beside turns, the failed ones named, none when not reported", () => {
  assert.equal(toolsText(runUsage(run("finished"))), null);
  assert.equal(toolsText(runUsage(run("finished", { turns: 3 }))), null);
  assert.deepEqual(toolsText(runUsage(run("finished", { turns: 3, tool_calls: 12, failed_tool_calls: 0 }))), { text: "12", failed: "" });
  assert.deepEqual(toolsText(runUsage(run("failed", { tool_calls: 5, failed_tool_calls: 2 }))), { text: "5", failed: "2 failed" });
  assert.deepEqual(runUsage(run("finished", { turns: 3, tool_calls: 12, failed_tool_calls: 1 }))?.failed, 1);
});

test("the Runs tab's peer filter: peers from the list plus the one picked, and peer= in the read", () => {
  assert.deepEqual(runPeers([{ peer: "b" }, { peer: "" }, { peer: "a" }, { peer: "b" }]), ["a", "b"]);
  assert.deepEqual(runPeers([{ peer: "a" }], "gone"), ["a", "gone"]);
  assert.equal(runQuery({ peer: "box-1" }), "?peer=box-1");
  assert.equal(runQuery({ agent: "claude", peer: "box 1", states: ["running"], page_size: 50 }), "?agent=claude&peer=box+1&states=running&page_size=50");
  assert.equal(runQuery({ peer: "" }), "");
});

test("an exit as a person reads it: none yet, none at all, good and bad", () => {
  assert.deepEqual(exitText(run("running")), ["", "Not ended yet."]);
  assert.equal(exitText(run("lost"))[0], "—");
  assert.match(exitText(run("lost"))[1], /lost before it ended/);
  assert.equal(exitText(run("failed", { exit_code: null }))[1], "No exit code was recorded.");
  assert.equal(exitText(run("failed", { exit_code: -1 }))[0], "none");
  assert.deepEqual(exitText(run("finished", { exit_code: 0 })), ["0", "Exit 0: the agent ended well."]);
  assert.deepEqual(exitText(run("failed", { exit_code: 2 })), ["2", "Exit 2: the agent's program ended with an error."]);
});

test("a run's usage: int64 counts as strings, none when nothing was reported, cost under a cent kept", () => {
  assert.equal(runUsage(run("finished")), null);
  assert.equal(runUsage(run("finished", { input_tokens: "0", output_tokens: "0", cached_tokens: "0", cost_usd: 0, turns: 0 })), null);
  assert.deepEqual(runUsage(run("finished", { input_tokens: "1234", output_tokens: "56", cached_tokens: "1000", cost_usd: 0, turns: 1 })), { input: 1234, output: 56, cached: 1000, cost: 0, costKnown: false, turns: 1, tools: 0, failed: 0 });
  assert.equal(runUsage(run("finished", { cost_usd: 0.0123 }))?.cost, 0.0123);
  assert.equal(usdText(1.5), "$1.50");
  assert.equal(usdText(0.0042), "$0.0042");
  assert.equal(usdText(0), "$0.00");
});

test("a lease reads as the time left, or as run out", () => {
  const now = Date.parse("2026-11-30T10:00:00Z");
  assert.equal(leaseText(null, now), "—");
  assert.equal(leaseText("2026-11-30T10:00:20Z", now), "20.0 s left");
  assert.match(leaseText("2026-11-30T09:59:55Z", now), /^ran out 5\.00 s ago: /);
});

test("where a run's time went: each step it reached, the open one running to now", () => {
  const done = run("finished", {
    assigned_at: "2026-11-30T10:00:02Z",
    started_at: "2026-11-30T10:00:03Z",
    ended_at: "2026-11-30T10:00:13Z",
  });
  assert.deepEqual(
    runSteps(done, at("59")).map((s) => [s.state, s.ms, s.current]),
    [
      ["queued", 2000, false],
      ["assigned", 1000, false],
      ["running", 10000, false],
    ],
  );
  assert.equal(runMs(done, at("59")), 10000);
  // Still queued: one step, running to now; it has not started, so it has no run time.
  const waiting = run("queued");
  assert.deepEqual(
    runSteps(waiting, at("05")).map((s) => [s.state, s.ms, s.current]),
    [["queued", 5000, true]],
  );
  assert.equal(runMs(waiting, at("05")), null);
  // Lost while assigned, never started: the step ends at the run's end and is not current.
  const lost = run("lost", { assigned_at: "2026-11-30T10:00:01Z", ended_at: "2026-11-30T10:00:31Z" });
  assert.deepEqual(
    runSteps(lost, at("59")).map((s) => [s.state, s.ms, s.current]),
    [
      ["queued", 1000, false],
      ["assigned", 30000, false],
    ],
  );
  // A running run runs to now; a time that does not parse is skipped.
  const live = run("running", { queued_at: "not a time", created_at: null, started_at: "2026-11-30T10:00:04Z" });
  assert.deepEqual(
    runSteps(live, at("10")).map((s) => [s.state, s.ms, s.current]),
    [["running", 6000, true]],
  );
  assert.equal(runMs(live, at("10")), 6000);
  // Clock skew never gives a negative step.
  assert.equal(runMs(run("finished", { started_at: "2026-11-30T10:00:09Z", ended_at: "2026-11-30T10:00:08Z" }), 0), 0);
});

test("seq gaps: each missing stretch once, from 1", () => {
  const seqs = (...n: number[]) => n.map((s) => ({ seq: String(s) }));
  assert.deepEqual(seqGaps(seqs(1, 2, 3)), []);
  assert.deepEqual(seqGaps(seqs()), []);
  assert.deepEqual(seqGaps(seqs(3, 4, 7, 8, 10)), [
    [1, 2],
    [5, 6],
    [9, 9],
  ]);
  assert.deepEqual(seqGaps(seqs(1, 1, 2)), [], "a repeated seq is no gap");
});

test("event kinds read as words, and a new kind still reads", () => {
  assert.equal(eventKindText("tool_call"), "Tool call");
  assert.equal(eventKindText("late_finish"), "Late finish");
  assert.equal(eventKindText("model_switch"), "Model switch");
  assert.equal(eventKindText(""), "Event");
  assert.equal(eventKindText("dispatched"), "Dispatched");
  assert.equal(eventKindText("patch"), "Changes");
});

test("a dispatched run names its caller without an address", () => {
  assert.equal(eventText("dispatched", "by p-admin, caller run 01ABC"), "by p-admin, caller run 01ABC");
  assert.equal(eventText("dispatched", "by ana@example.com, caller run none"), "by ana, caller run none");
  assert.equal(eventText("dispatched", "by local, caller run none"), "by this machine, caller run none");
  assert.equal(eventText("dispatched", "ana@example.com"), "ana");
  assert.equal(eventText("answer", "mail ana@example.com"), "mail ana@example.com", "only dispatched text is rewritten");
});

test("a tool event splits into the tool and the rest; a failed result says so", () => {
  assert.deepEqual(toolParts("tool_call", 'source_search {"q":"x"}'), { name: "source_search", rest: '{"q":"x"}', failed: false });
  assert.deepEqual(toolParts("tool_call", "describe_tools"), { name: "describe_tools", rest: "", failed: false });
  assert.deepEqual(toolParts("tool_result", "source_search: 3 hits\nline two"), { name: "source_search", rest: "3 hits\nline two", failed: false });
  assert.deepEqual(toolParts("tool_result", "source_get_file failed: not found"), { name: "source_get_file", rest: "not found", failed: true });
  assert.deepEqual(toolParts("tool_result", "no colon here"), { name: "", rest: "no colon here", failed: false });
  assert.deepEqual(toolParts("answer", "done"), { name: "", rest: "done", failed: false });
});

test("a failed run read as people read it", () => {
  assert.equal(runFailure("no route matches GET /v1/agents/runs").title, "This gateway keeps no agent runs");
  assert.equal(runFailure("rpc error: code = Unavailable desc = this server keeps no run table; ahto serve opens it").title, "Runs are kept by ahto serve");
  const down = runFailure("rpc error: code = Unavailable desc = the run table is not open: disk full");
  assert.equal(down.title, "The run table could not open");
  assert.equal(down.detail, "the run table is not open: disk full");
  assert.equal(runFailure("agents run on the owner's machine only; this gateway is public").title, "Agents are off on this gateway");
  assert.equal(runFailure("agents are off while the gateway accepts remote clients (protocol.allow_remote): there is no sign-in").title, "Agents are off on this gateway");
  assert.equal(runFailure("rpc error: code = PermissionDenied desc = no grant of yours allows this call").title, "Runs are for admins");
  assert.equal(runFailure("boom").title, "Could not read the runs");
});

test("attrRows drops the build machine's folders and keeps routes and plain values", () => {
  const code = { path: "src/source/service.go", line: 12 } as unknown as Parameters<typeof attrRows>[1];
  const rows = attrRows(
    [
      { key: "code.file.path", value: "/home/ci/work/ahto/src/source/service.go" },
      { key: "exception.stacktrace", value: "main.f()\n\t/home/ci/work/ahto/src/source/service.go:40\nnet/http.serve()\n\t/root/go/pkg/mod/std/net/http/server.go:2294" },
      { key: "url.path", value: "/v1/source/file" },
      { key: "http.route", value: "/home/{user}/files" },
      { key: "db.statement", value: "select 1 / 2" },
      { key: "note", value: "built in C:\\Users\\x\\proj\\a\\b.go" },
    ],
    code,
  );
  assert.deepEqual(rows[0], ["code.file.path", "src/source/service.go"]);
  assert.equal(rows[1][1], "main.f()\n\tsrc/source/service.go:40\nnet/http.serve()\n\t…/net/http/server.go:2294");
  assert.deepEqual(rows[2], ["url.path", "/v1/source/file"]);
  assert.deepEqual(rows[3], ["http.route", "/home/{user}/files"]);
  assert.deepEqual(rows[4], ["db.statement", "select 1 / 2"]);
  assert.equal(rows[5][1], "built in ~/proj/a/b.go");
  assert.deepEqual(attrRows([{ key: "code.filepath", value: "/Users/x/dev/p/main.go" }], null), [["code.filepath", "~/dev/p/main.go"]]);
  for (const v of [rows[0][1], rows[1][1], rows[5][1]]) assert.doesNotMatch(v, /\/home\/|\/Users\/|\/root\//);
});

test("a probe's page address names the probe and, when picked, the hit", () => {
  assert.equal(probePageAt("p 1"), "#/debugger/probe/p%201");
  assert.equal(probePageAt("p1", 3), "#/debugger/probe/p1?hit=3");
  assert.equal(probePageAt("p1", 0), "#/debugger/probe/p1");
});

test("a captured value is a tree when the gateway wrote a list or a map, else text", () => {
  assert.deepEqual(valueTree('["a",1]'), ["a", 1]);
  assert.deepEqual(valueTree('{"b":{"c":"[redacted]"}}'), { b: { c: "[redacted]" } });
  assert.equal(valueTree("[redacted]"), "[redacted]");
  assert.equal(valueTree("[cut]"), "[cut]");
  assert.equal(valueTree("[not json"), "[not json");
  assert.equal(valueTree("42"), "42");
});

test("a hit's masked and cut values are counted at any depth", () => {
  assert.deepEqual(hitMarks([["token", "[redacted]"], ["cart", '{"items":["[cut]",{"card":"[redacted]"}]}'], ["n", "3"]]), { masked: 2, cut: 1 });
  assert.deepEqual(hitMarks([]), { masked: 0, cut: 0 });
});

test("a value on the code line is short: a list or a map by its size, text cut with an ellipsis", () => {
  assert.equal(valueShort('["a","b"]'), "[2 items]");
  assert.equal(valueShort('{"a":1}'), "{1 field}");
  assert.equal(valueShort("abcdef", 4), "abc…");
  assert.equal(valueShort("abc", 4), "abc");
});

test("commitsSince: the commits after the good one, or all with found false", () => {
  const h = ["c4", "c3", "c2", "c1"].map((id) => ({ commit: `${id}aaaaaaaa` }));
  assert.deepEqual(commitsSince(h, "c2aaaaaaaa"), { commits: h.slice(0, 2), found: true });
  assert.deepEqual(commitsSince(h, "c2aa"), { commits: h.slice(0, 2), found: true });
  assert.deepEqual(commitsSince(h, "c4aaaaaaaa"), { commits: [], found: true });
  assert.deepEqual(commitsSince(h, "c9"), { commits: h, found: false });
  assert.deepEqual(commitsSince(h, ""), { commits: h, found: false });
});

// Watches (the canvas's Snapshot frame): worked out in the browser from what one hit kept, the values encoded as the
// Go SDK writes them (sdk/go/probe/capture.go) and the gateway sends them (src/debug/otlp.go: scalars as text).
test("watchValue reads the canvas's watches from a snapshot hit", () => {
  const vars: [string, string][] = [
    ["total", JSON.stringify({ Cents: -499, Currency: "EUR" })],
    ["c", JSON.stringify({ ID: "c-1", Coupons: [{ Code: "SAMPLE50" }, { Code: "SAMPLE10" }], Owner: "nil" })],
    ["cp", JSON.stringify({ Code: "SAMPLE50", Pct: 50 })],
    ["n", "-499"],
    ["ok", "true"],
    ["name", "basket"],
    ["token", "[redacted]"],
    ["body", "[cut]"],
  ];
  const w = (e: string) => watchValue(e, vars);
  assert.deepEqual(w("total.Cents"), { kind: "value", text: "-499" });
  assert.deepEqual(w("len(c.Coupons)"), { kind: "value", text: "2" });
  assert.deepEqual(w("cp.Code"), { kind: "value", text: '"SAMPLE50"' });
  assert.deepEqual(w("total.Cents < 0"), { kind: "value", text: "true" });
  assert.deepEqual(w("c.Coupons[1].Code == \"SAMPLE10\" && cp.Pct * 2 == 100"), { kind: "value", text: "true" });
  assert.deepEqual(w("c.Owner == nil"), { kind: "value", text: "true" });
  assert.deepEqual(w("n + 1"), { kind: "value", text: "-498" });
  assert.deepEqual(w("!ok || name == `basket`"), { kind: "value", text: "true" });
  assert.deepEqual(w("total"), { kind: "value", text: "{2 fields}" });
  assert.deepEqual(w("c.Coupons"), { kind: "value", text: "[2 items]" });
  assert.deepEqual(w("c[\"ID\"] + \"/x\""), { kind: "value", text: '"c-1/x"' });
  assert.equal(w("token").kind, "masked");
  assert.equal(w("len(token)").kind, "masked");
  assert.equal(w("body").kind, "cut");
  // Short-circuit: the right side is never read.
  assert.deepEqual(w("false && token == \"x\""), { kind: "value", text: "false" });
  const unset = w("missing.Field");
  assert.equal(unset.kind, "unset");
  assert.match(unset.text, /missing is not among/);
  assert.match(w("cp.Nope").text, /has no field Nope/);
  assert.match(w("c.Coupons[5]").text, /out of range: c.Coupons has 2 items/);
  assert.match(w("name.Len").text, /text, so it has no field Len/);
  assert.match(w("c.Owner.X").text, /c.Owner is nil/);
  assert.match(w("total == 1").text, /compared with nil/);
  assert.match(w("ok + 1").text, /cannot work on/);
  assert.match(w("!n").text, /needs a bool/);
});

test("watchValue knows what the SDK cut", () => {
  const vars: [string, string][] = [
    ["items", JSON.stringify([1, 2, 3, "[+61 more]"])],
    ["m", JSON.stringify({ a: 1, "…": "[+9 more]" })],
    ["s", "abc…"],
    ["big", "18446744073709551615"],
    ["f", "1.5"],
  ];
  const w = (e: string) => watchValue(e, vars);
  assert.deepEqual(w("len(items)"), { kind: "value", text: "64" });
  assert.deepEqual(w("items[2]"), { kind: "value", text: "3" });
  assert.equal(w("items[10]").kind, "cut");
  assert.equal(w("items[64]").kind, "error");
  assert.deepEqual(w("len(m)"), { kind: "value", text: "10" });
  assert.equal(w("m.zz").kind, "cut");
  assert.deepEqual(w("items"), { kind: "value", text: "[64 items]" });
  assert.equal(w("len(s)").kind, "cut");
  assert.deepEqual(w("big"), { kind: "value", text: "18446744073709551615" });
  assert.deepEqual(w("big - 1 > 18446744073709551613"), { kind: "value", text: "true" });
  assert.deepEqual(w("big == 18446744073709551615"), { kind: "value", text: "true" });
  assert.match(w("big + f").text, /fraction/);
  assert.deepEqual(w("f * 2"), { kind: "value", text: "3" });
});

test("watchProblem checks a watch before it is kept, and parseWatches reads what was kept", () => {
  assert.equal(watchProblem("a.b[0] == \"x\""), "");
  assert.equal(watchProblem(" "), "Write an expression.");
  assert.match(watchProblem("a +"), /Expected a value at the end/);
  assert.match(watchProblem("a b"), /Unexpected at "b" \(column 3\)/);
  assert.match(watchProblem("a # b"), /"#" at column 3/);
  assert.match(watchProblem("\"open"), /no closing quote/);
  assert.match(watchProblem("a."), /field name/);
  assert.match(watchProblem("x".repeat(WATCH_MAX + 1)), /at most/);
  assert.equal(watchValue("(".repeat(5000) + "1" + ")".repeat(5000), []).kind, "error");
  assert.deepEqual(parseWatches(JSON.stringify(["a", " a ", "b", 3, "", "x".repeat(WATCH_MAX + 1)])), ["a", "b"]);
  assert.deepEqual(parseWatches("{"), []);
  assert.deepEqual(parseWatches(null), []);
  assert.deepEqual(parseWatches('{"a":1}'), []);
});

test("agent session log helpers", () => {
  assert.equal(agentSessionAt("7ca1 x"), "#/debugger/agent/7ca1%20x");
  assert.equal(agentSessionAt("7ca1", 3), "#/debugger/agent/7ca1?call=3");
  assert.equal(maskedCount('{"token":"[masked]","a":{"password":"[masked]"},"b":"[masked] text"}'), 2);
  assert.equal(maskedCount(""), 0);
  // Every token stays as it was: 1.50 and a 20-digit number are not re-read.
  assert.equal(indentJSON('{"n":1.50,"big":12345678901234567890,"s":"a, {b}: \\"c\\"","e":{},"l":[ ],"x":[1,{"y":null}]}'),
    '{\n  "n": 1.50,\n  "big": 12345678901234567890,\n  "s": "a, {b}: \\"c\\"",\n  "e": {},\n  "l": [],\n  "x": [\n    1,\n    {\n      "y": null\n    }\n  ]\n}');
  assert.equal(indentJSON('{"a":1}', true), '{"a":1}');
  assert.equal(indentJSON('{"a":'), '{"a":');
  assert.equal(indentJSON("not json"), "not json");
  assert.equal(indentJSON(""), "");
  assert.equal(JSON.stringify(JSON.parse(indentJSON('[{"k":"v w"},2]'))), '[{"k":"v w"},2]');
  assert.equal(agentFailure("no route matches GET /v1/debug/agent/sessions").title, "This gateway keeps no agent log");
  assert.equal(agentFailure("the agent session log is kept on a loopback gateway only; this gateway is public").title, "The agent log is off on a public gateway");
  assert.equal(agentFailure("the agent session log is off while the gateway accepts remote clients (protocol.allow_remote)").title, "The agent log is off while remote clients are allowed");
  assert.equal(agentFailure('agent session "nope" is not in the log: the gateway restarted or dropped it').title, "This session is no longer in the log");
  assert.equal(agentFailure("boom").title, "Could not read the agent log");
});

// Record probes (PRD 0005): a record probe's hits are the steps of recordings.
const stepLog = (rec: string, step: number, depth: number, fn: string, file: string, line: number, time: string, vars: [string, string][] = [], more: [string, string][] = []): LogRecord => ({
  time,
  service: "shop",
  severity: "INFO",
  body: "step",
  trace_id: "",
  span_id: "",
  attributes: [
    ["ahto.probe.kind", "record"],
    ["ahto.record.id", rec],
    ["ahto.record.step", String(step)],
    ["ahto.record.depth", String(depth)],
    ["code.function.name", fn],
    ["code.file.path", file],
    ["code.line.number", String(line)],
    ...vars.map(([k, v]): [string, string] => [`var.${k}`, v]),
    ...more,
  ].map(([key, value]) => ({ key, value })),
  code: null,
});

test("a record probe's hit is a step; any other log line is not", () => {
  const s = recordStep(stepLog("aa", 2, 1, "shop.price", "/b/shop/price.go", 9, "2026-12-02T10:00:00.000002Z"));
  assert.deepEqual(s && { record: s.record, step: s.step, depth: s.depth, fn: s.fn, path: s.path, line: s.line }, {
    record: "aa",
    step: 2,
    depth: 1,
    fn: "shop.price",
    path: "/b/shop/price.go",
    line: 9,
  });
  const plain = stepLog("aa", 1, 0, "f", "a.go", 1, "2026-12-02T10:00:00Z");
  assert.equal(recordStep({ ...plain, attributes: plain.attributes.filter((a) => a.key !== "ahto.record.id") }), null);
  assert.equal(recordStep({ ...plain, attributes: plain.attributes.map((a) => (a.key === "ahto.record.step" ? { ...a, value: "0" } : a)) }), null);
  // A build in the lake gives the repository's path and line, never the build machine's.
  const inLake = recordStep({ ...plain, code: { repository: "r1", commit: "c", path: "shop/cart.go", line: 40, function: "shop.total", modified: false } });
  assert.equal(inLake?.path, "shop/cart.go");
  assert.equal(inLake?.line, 40);
});

test("recordings group the steps, newest first, each step once, with the callers of step 1", () => {
  const frames = JSON.stringify(["shop.total cart.go:17", "shop.handle server.go:52", "noise"]);
  const logs = [
    stepLog("old", 1, 0, "shop.total", "cart.go", 17, "2026-12-02T10:00:00Z"),
    stepLog("new", 2, 1, "shop.price", "price.go", 9, "2026-12-02T10:05:00.000010Z"),
    stepLog("new", 1, 0, "shop.total", "cart.go", 17, "2026-12-02T10:05:00Z", [], [["ahto.probe.frames", frames]]),
    stepLog("new", 2, 1, "shop.price", "price.go", 9, "2026-12-02T10:05:00.000010Z"),
    stepLog("", 1, 0, "x", "x.go", 1, "2026-12-02T11:00:00Z"),
  ];
  const r = recordings(logs);
  assert.deepEqual(r.map((x) => x.id), ["new", "old"]);
  assert.deepEqual(r[0].steps.map((s) => s.step), [1, 2]);
  assert.deepEqual(r[0].frames, [
    { fn: "shop.total", place: "cart.go:17" },
    { fn: "shop.handle", place: "server.go:52" },
    { fn: "noise", place: "" },
  ]);
  assert.deepEqual(r[1].frames, []);
  // Frames that are not a JSON list of strings are dropped, not shown half-read.
  const bad = recordings([stepLog("b", 1, 0, "f", "f.go", 1, "2026-12-02T10:00:00Z", [], [["ahto.probe.frames", "{not json"]])]);
  assert.deepEqual(bad[0].frames, []);
  assert.deepEqual(frameOf("pkg.(*T).Run file.go:3"), { fn: "pkg.(*T).Run", place: "file.go:3" });
});

test("a snapshot hit names its callers and its goroutine; bad or missing ones read as none", () => {
  const log = (attrs: [string, string][]) => ({ attributes: attrs.map(([key, value]) => ({ key, value })) });
  const hit = log([["ahto.probe.frames", JSON.stringify(["main.price cart.go:43", "main.checkout cart.go:28"])], ["ahto.probe.goroutine", "18"]]);
  assert.deepEqual(hitFrames(hit), [
    { fn: "main.price", place: "cart.go:43" },
    { fn: "main.checkout", place: "cart.go:28" },
  ]);
  assert.equal(hitGoroutine(hit), 18);
  assert.deepEqual(hitFrames(log([["ahto.probe.frames", "[1, \"main.f f.go:1\"]"]])), [{ fn: "main.f", place: "f.go:1" }]);
  assert.deepEqual(hitFrames(log([["ahto.probe.frames", "nope"]])), []);
  assert.deepEqual(hitFrames(log([])), []);
  assert.equal(hitGoroutine(log([])), 0);
  assert.equal(hitGoroutine(log([["ahto.probe.goroutine", "-3"]])), 0);
});

/** Where placeValues puts each value: its name and the line it sits on. */
const placedAt = (lines: string[], hit: number, vars: [string, string][], first = 1) =>
  Object.fromEntries([...placeValues(lines, first, hit, vars)].flatMap(([n, kv]) => kv.map(([k]) => [k, n])));

test("a hit's values sit on the line that last set them in its function, or on the hit line", () => {
  // cart.go of the scratch shop service, lines 24 to 52.
  const lines = [
    "func checkout(ctx context.Context, c Customer, items []Item) int {",
    "\there().Hit(ctx, probe.Int(\"items\", len(items)), probe.Any(\"customer\", c))",
    "\tsum := 0",
    "\tfor i, it := range items {",
    "\t\tcents := price(ctx, it)",
    "\t\tsum += cents",
    "\t\there().Hit(ctx, probe.Int(\"i\", i), probe.Int(\"sum\", sum))",
    "\t}",
    "\ttotal := sum + tax(ctx, sum)",
    "\there().Hit(ctx, probe.Int(\"sum\", sum), probe.Int(\"total\", total))",
    "\treturn total",
    "}",
    "",
    "// price is the item's line total, 10% off from three of a kind.",
    "func price(ctx context.Context, it Item) int {",
    "\tcents := it.Qty * it.Cents",
    "\there().Hit(ctx, probe.String(\"sku\", it.SKU), probe.Int(\"qty\", it.Qty), probe.Int(\"cents\", cents))",
    "\tif it.Qty >= 3 {",
    "\t\tcents = cents * 9 / 10 // 10% off",
    "\t\there().Hit(ctx, probe.String(\"sku\", it.SKU), probe.Int(\"cents\", cents))",
    "\t}",
    "\treturn cents",
    "}",
    "",
    "// tax is 25% of the sum.",
    "func tax(ctx context.Context, sum int) int {",
    "\tt := sum * 25 / 100",
    "\there().Hit(ctx, probe.Int(\"sum\", sum), probe.Int(\"tax\", t))",
    "\treturn t",
    "}",
  ];
  // cents was last set on 42; sku is a field, never assigned, so it stays on the hit line.
  assert.deepEqual(placedAt(lines, 43, [["sku", "\"A-1\""], ["cents", "3240"]], 24), { sku: 43, cents: 42 });
  // The loop sets i; += sets sum. The search does not go above the function's own line.
  assert.deepEqual(placedAt(lines, 30, [["i", "2"], ["sum", "7400"]], 24), { i: 27, sum: 29 });
  // A parameter sits on the func line. The label tax is t in the call, and t is set on 50.
  assert.deepEqual(placedAt(lines, 51, [["sum", "9000"], ["tax", "2250"]], 24), { sum: 49, tax: 50 });
  // Values of the same line keep their order.
  assert.deepEqual(placeValues(lines, 24, 40, [["qty", "3"], ["cents", "3600"]]).get(39), [["cents", "3600"]]);
  assert.deepEqual(placeValues(lines, 24, 40, [["qty", "3"], ["cents", "3600"]]).get(40), [["qty", "3"]]);
});

test("a value never sits on a line that cannot have set it", () => {
  // In a loop, a line below the hit sets sum on the pass before: the value stays on the hit line.
  const loop = ["func f(xs []int) int {", "\tsum := 0", "\tfor _, x := range xs {", '\t\there().Hit(ctx, probe.Int("sum", sum))', "\t\tsum += x", "\t}", "\treturn sum", "}"];
  assert.deepEqual(placedAt(loop, 4, [["sum", "7400"], ["x", "3"]]), { sum: 4, x: 3 });
  // A `:=` in a block that closed before the hit makes another variable: it is passed over.
  const shadow = ["func f() int {", "\ttotal := 1", "\tif ok {", "\t\ttotal := 5", "\t\t_ = total", "\t}", '\there().Hit(ctx, probe.Int("total", total))', "}"];
  assert.deepEqual(placedAt(shadow, 7, [["total", "1"]]), { total: 2 });
  // A function literal is the function: the search does not go into the declaration before it.
  const lit = [
    "func other() {",
    "\terr := run()",
    "\t_ = err",
    "}",
    "",
    "var handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {",
    '\there().Hit(r.Context(), probe.Any("err", err), probe.Any("r", r))',
    "})",
  ];
  assert.deepEqual(placedAt(lit, 7, [["err", "nil"], ["r", "req"]]), { err: 7, r: 6 });
  // A package named in a parameter's type is not a parameter.
  assert.deepEqual(placedAt(["func f(t time.Time) {", '\there().Hit(ctx, probe.Any("time", x), probe.Any("t", t))', "}"], 2, [["time", "x"], ["t", "now"]]), { time: 2, t: 1 });
  // A `}` at column 0 ends the search; a brace in a string does not.
  const two = ["}", "", "\tx := 1", '\ts := "}{"', '\there().Hit(ctx, probe.Int("x", x))'];
  assert.deepEqual(funcStart(two, 1, 5), { line: 2, isFunc: false, sig: "" });
  assert.deepEqual(placedAt(two, 5, [["x", "1"]]), { x: 3 });
});

test("a value stays on the hit line when the line that last set it may not have run", () => {
  // A plain `=` in a block that closed before the hit may have run: the hit line, not the `:=`.
  const wrap = ["func f() error {", "\terr := a()", "\tif err != nil {", '\t\terr = fmt.Errorf("a: %w", err)', "\t}", '\there().Hit(ctx, probe.Any("err", err))', "\treturn err", "}"];
  assert.deepEqual(placedAt(wrap, 6, [["err", "a: no"]]), { err: 6 });
  // `++` in a loop that ended before the hit.
  const count = ["func f(xs []int) int {", "\tcount := 0", "\tfor range xs {", "\t\tcount++", "\t}", '\there().Hit(ctx, probe.Int("count", count))', "\treturn count", "}"];
  assert.deepEqual(placedAt(count, 6, [["count", "3"]]), { count: 6 });
  // `++`, `<<=` and `&^=` straight after the declaration set the name: the value sits on them.
  const ops = ["func f() {", "\tn := 1", "\tn++", "\tx := 1", "\tx <<= 2", "\tm := 7", "\tm &^= 2", "\tk := 9", "\tk--", '\there().Hit(ctx, probe.Int("n", n), probe.Int("x", x), probe.Int("m", m), probe.Int("k", k))', "}"];
  assert.deepEqual(placedAt(ops, 10, [["n", "2"], ["x", "4"], ["m", "5"], ["k", "8"]]), { n: 3, x: 5, m: 7, k: 9 });
  // Another case of the switch that holds the hit did not run before it: a `=` there leaves the value on the hit
  // line, on its own line or after the label; a `:=` there is another variable and is passed over.
  const sw = ["func f(k int) {", "\tn := 0", "\tswitch k {", "\tcase 1:", "\t\tn = 5", "\tcase 2:", '\t\there().Hit(ctx, probe.Int("n", n))', "\t}", "}"];
  assert.deepEqual(placedAt(sw, 7, [["n", "0"]]), { n: 7 });
  const one = ["func f(k int) {", "\tn := 0", "\tswitch k {", "\tcase 1: n = 5", "\tcase 2:", '\t\there().Hit(ctx, probe.Int("n", n))', "\t}", "}"];
  assert.deepEqual(placedAt(one, 6, [["n", "0"]]), { n: 6 });
  const fresh = ["func f(k int) {", "\tn := 0", "\tswitch k {", "\tcase 1:", "\t\tn := 5", "\t\t_ = n", "\tdefault:", "\t\tif k > 2 {", '\t\t\there().Hit(ctx, probe.Int("n", n))', "\t\t}", "\t}", "}"];
  assert.deepEqual(placedAt(fresh, 9, [["n", "0"]]), { n: 2 });
  // A type switch and a select: the hit's own case line runs, the ones above it did not.
  const ts = ["func f(x any) {", "\tn := 0", "\tswitch v := x.(type) {", "\tcase int:", "\t\tn = v", "\tcase string:", '\t\there().Hit(ctx, probe.Int("n", n), probe.Any("v", v))', "\t}", "}"];
  assert.deepEqual(placedAt(ts, 7, [["n", "0"], ["v", "\"a\""]]), { n: 7, v: 3 });
  const sel = ["func f(a, b chan int) {", "\tselect {", "\tcase v := <-a:", "\t\t_ = v", "\tcase v := <-b:", '\t\there().Hit(ctx, probe.Int("v", v))', "\t}", "}"];
  assert.deepEqual(placedAt(sel, 6, [["v", "2"]]), { v: 5 });
});

test("a value is looked for under the name its probe call gives the label", () => {
  assert.equal(labelName('\there().Hit(ctx, probe.Int("sum", total))', "sum"), "total");
  assert.equal(labelName('\there().Hit(ctx, probe.Str("id", req.ID), probe.Int("n", n))', "id"), "req.ID");
  assert.equal(labelName('\there().Hit(ctx, probe.Int("size", len(xs)))', "size"), "");
  assert.equal(labelName('\there().Hit(ctx, probe.Int("k", f(a, b)), probe.Int("m", m))', "k"), "");
  assert.equal(labelName("\there().Hit(ctx,", "sum"), "sum");
  // Another variable is named like the label: the value goes beside `total`, not beside `sum`.
  const sum = ["func f(xs []int) int {", "\tsum := len(xs)", "\ttotal := 0", "\ttotal += 3", '\there().Hit(ctx, probe.Int("sum", total), probe.Int("size", len(xs)))', "\treturn sum + total", "}"];
  assert.deepEqual(placedAt(sum, 5, [["sum", "3"], ["size", "2"]]), { sum: 4, size: 5 });
  // A call over two lines: the label is taken for the name.
  const two = ["func f() {", "\tn := 2", "\there().Hit(ctx,", '\t\tprobe.Int("n", n))', "}"];
  assert.deepEqual(placedAt(two, 3, [["n", "2"]]), { n: 2 });
});

test("funcStart finds a function's body, not a func type in the code before it", () => {
  // A receiver and a signature that runs over two lines keep their parameters.
  const pay = ["func (s *S) Pay(ctx context.Context,", "\treq *Req) error {", '\there().Hit(ctx, probe.Any("req", req), probe.Any("s", s))', "\treturn nil", "}"];
  assert.deepEqual(funcStart(pay, 1, 3), { line: 1, isFunc: true, sig: "func (s *S) Pay(ctx context.Context, \treq *Req) error {" });
  assert.deepEqual(funcParams(funcStart(pay, 1, 3).sig), ["s", "ctx", "req"]);
  // A `for` over a slice of funcs is not a function.
  const run = ["func run(a, b func() error) error {", "\tfor _, g := range []func() error{a, b} {", '\t\there().Hit(ctx, probe.Any("g", g))', "\t}", "\treturn nil", "}"];
  assert.equal(funcStart(run, 1, 3).line, 1);
  assert.deepEqual(funcParams(funcStart(run, 1, 3).sig), ["a", "b"]);
  assert.deepEqual(funcParams("for _, g := range []func() error{a, b} {"), []);
  assert.deepEqual(placedAt(run, 3, [["g", "f"], ["a", "f1"]]), { g: 2, a: 1 });
});

test("a function literal that closed above the hit is not the hit's function", () => {
  const handler = [
    "func h(w http.ResponseWriter, r *http.Request) {",
    '\tid := r.URL.Query().Get("id")',
    '\tmux.HandleFunc("/x", func(w http.ResponseWriter, r *http.Request) { _ = r })',
    '\there().Hit(r.Context(), probe.Any("id", id), probe.Any("r", r))',
    "}",
  ];
  assert.equal(funcStart(handler, 1, 4).line, 1);
  assert.deepEqual(placedAt(handler, 4, [["id", "7"], ["r", "req"]]), { id: 2, r: 1 });
  // A loop's `i` is set by the loop, not by the closure's parameter of the same name.
  const sorted = [
    "func f(xs []int) {",
    "\tfor i := 0; i < len(xs); i++ {",
    "\t\tsort.Slice(xs, func(i, j int) bool { return xs[i] < xs[j] })",
    '\t\there().Hit(ctx, probe.Int("i", i))',
    "\t}",
    "}",
  ];
  assert.equal(funcStart(sorted, 1, 4).line, 1);
  assert.deepEqual(placedAt(sorted, 4, [["i", "2"]]), { i: 2 });
  // A line that sets a name and closes its own literal still sets it.
  const set = ["func f() {", "\tn := count(func() { _ = 1 })", '\there().Hit(ctx, probe.Int("n", n))', "}"];
  assert.deepEqual(placedAt(set, 3, [["n", "4"]]), { n: 2 });
});

test("a hit line that opens a block is still in the loop that holds it", () => {
  const loop = ["func f(xs []int) int {", "\ttotal := 0", "\tfor _, x := range xs {", "\t\tif x > 10 {", "\t\t\tx = 10", "\t\t}", "\t\ttotal += x", "\t}", "\treturn total", "}"];
  assert.deepEqual(placedAt(loop, 4, [["total", "42"]]), { total: 4 });
  // `} else {` closes the block above it: what that block set is out of reach, the loop still holds the hit.
  const branch = ["func f(xs []int) int {", "\tn := 0", "\tfor _, x := range xs {", "\t\tif x > 0 {", "\t\t\tn := 1", "\t\t\t_ = n", "\t\t} else {", "\t\t\tx = -x", "\t\t}", "\t\tn += x", "\t}", "\treturn n", "}"];
  assert.deepEqual(placedAt(branch, 7, [["n", "3"]]), { n: 7 });
  const after = ["func f(xs []int) int {", "\tn := 0", "\tfor _, x := range xs {", "\t\tif x > 0 {", "\t\t\tn := 1", "\t\t\t_ = n", "\t\t} else {", "\t\t\tx = -x", "\t\t}", "\t}", "\treturn n", "}"];
  assert.deepEqual(placedAt(after, 7, [["n", "3"]]), { n: 2 });
});

test("the parameters of a signature over several lines sit on its func line", () => {
  const sig = ["func Pay(", "\tctx context.Context,", "\treq *Req,", ") error {", '\there().Hit(ctx, probe.Any("ctx", ctx), probe.Any("req", req))', "\treturn nil", "}"];
  assert.equal(funcStart(sig, 1, 5).line, 1);
  assert.equal(funcStart(sig, 1, 5).isFunc, true);
  assert.deepEqual(funcParams(funcStart(sig, 1, 5).sig), ["ctx", "req"]);
  const where = placedAt(sig, 5, [["ctx", "c"], ["req", "r"]]);
  assert.deepEqual(where, { ctx: 1, req: 1 });
});

test("funcParams names the receiver, the parameters and named results, not their types", () => {
  assert.deepEqual(funcParams("func (s *Shop) Pay(ctx context.Context, a, b int, f func(int) error) (n int, err error) {"), ["s", "ctx", "a", "b", "f", "n", "err"]);
  assert.deepEqual(funcParams("func f(int, string) error {"), []);
  assert.deepEqual(funcParams("var h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {"), ["w", "r"]);
  assert.deepEqual(funcParams("x := 1"), []);
});

test("a result type with braces or a func type does not hide the function's parameters", () => {
  const load = ["func load(path string) map[string]interface{} {", '\there().Hit(ctx, probe.Str("path", path))', "\treturn nil", "}"];
  assert.equal(funcStart(load, 1, 2).isFunc, true);
  assert.deepEqual(funcParams(funcStart(load, 1, 2).sig), ["path"]);
  assert.deepEqual(placedAt(load, 2, [["path", "/tmp"]]), { path: 1 });
  assert.deepEqual(funcParams("func pair(a int) struct{ x, y int } {"), ["a"]);
  assert.deepEqual(funcParams("func mk(n int) func() int {"), ["n"]);
  assert.deepEqual(funcParams("func mk(n int) func(a int) int {"), ["n"]);
  assert.deepEqual(funcParams("return func(w http.ResponseWriter, r *http.Request) {"), ["w", "r"]);
});

test("an else-if line that opens the hit's block ran, and a one-line closure may not have", () => {
  const elseIf = ["func f(a bool) {", "\ty := 1", "\tif a {", "\t\treturn", "\t} else if y := g(); y > 0 {", '\t\there().Hit(ctx, probe.Int("y", y))', "\t}", "}"];
  assert.deepEqual(placedAt(elseIf, 6, [["y", "5"]]), { y: 5 });
  const closure = ["func f() {", "\tx := 0", "\tdefer func() { x = 2 }()", '\there().Hit(ctx, probe.Int("x", x))', "}"];
  assert.deepEqual(placedAt(closure, 4, [["x", "0"]]), { x: 4 });
  const oneLineIf = ["func f(ok bool) {", "\tx := 0", "\tif ok { x = 2 }", '\there().Hit(ctx, probe.Int("x", x))', "}"];
  assert.deepEqual(placedAt(oneLineIf, 4, [["x", "2"]]), { x: 4 });
  // A new variable inside a one-line closure is passed over; a literal on the setting line still counts.
  const inner = ["func f() {", "\tx := T{a: 1}", "\tgo func() { x := 2; _ = x }()", '\there().Hit(ctx, probe.Any("x", x))', "}"];
  assert.deepEqual(placedAt(inner, 4, [["x", "{1}"]]), { x: 2 });
});

test("a block that opened and closed above the hit at its level ran up to its first brace", () => {
  // The literal's braces close on line 6; the call on line 4 ran and set err.
  const lit = ["func f(u string) error {", "\tresp, err := http.Get(u)", "\t_ = resp", "\tbody, err := json.Marshal(Req{", "\t\tURL: u,", "\t})", "\t_ = body", '\there().Hit(ctx, probe.Err("err", err))', "}"];
  assert.deepEqual(placedAt(lit, 8, [["err", "nil"], ["body", "[]"]]), { err: 4, body: 4 });
  const cfg = ["func f() {", "\tcfg := Config{", "\t\tN: 1,", "\t}", '\there().Hit(ctx, probe.Any("cfg", cfg))', "}"];
  assert.deepEqual(placedAt(cfg, 5, [["cfg", "{1}"]]), { cfg: 2 });
  // What an if header declares lives only in its blocks: err here is the one from line 2.
  const header = ["func f() {", "\terr := a()", "\tif err := b(); err != nil {", "\t\treturn", "\t}", '\there().Hit(ctx, probe.Err("err", err))', "}"];
  assert.deepEqual(placedAt(header, 6, [["err", "nil"]]), { err: 2 });
});

test("a case that opens its own block is the hit's case; the cases above it did not run", () => {
  const sw = ["func f(n int) {", "\tx := 0", "\tswitch n {", "\tcase 1:", "\t\tx = 1", "\tcase 2: {", '\t\there().Hit(ctx, probe.Int("x", x))', "\t}", "\t}", "}"];
  assert.deepEqual(placedAt(sw, 7, [["x", "0"]]), { x: 7 });
});

test("a hit in an else block sees what the if headers of its chain declared", () => {
  const chain = ["func f() {", "\terr := a()", "\tif err := b(); err != nil {", "\t\treturn", "\t} else {", '\t\there().Hit(ctx, probe.Err("err", err))', "\t}", "}"];
  assert.deepEqual(placedAt(chain, 6, [["err", "nil"]]), { err: 3 });
  const long = ["func f() {", "\tif x := a(); x > 0 {", "\t\tfor {", "\t\t\tbreak", "\t\t}", "\t} else if y := b(); y > 0 {", "\t\treturn", "\t} else {", '\t\there().Hit(ctx, probe.Int("x", x), probe.Int("y", y))', "\t}", "}"];
  assert.deepEqual(placedAt(long, 9, [["x", "0"], ["y", "0"]]), { x: 2, y: 6 });
});

test("a signature over several lines with a func-typed result is the function, not a literal", () => {
  const mw = ["func New(", "\tlog *Logger,", ") func(http.Handler) http.Handler {", "\tn := 0", '\there().Hit(ctx, probe.Int("n", n))', "}"];
  const start = funcStart(mw, 1, 5);
  assert.equal(start.line, 1);
  assert.equal(start.isFunc, true);
  assert.deepEqual(funcParams(start.sig), ["log"]);
  assert.deepEqual(placedAt(mw, 5, [["log", "{}"], ["n", "0"]]), { log: 1, n: 4 });
});

test("a block comment is not code, on one line or over several", () => {
  const one = ["func f() {", "\tx := 1", "\t/* x = 9 */", '\there().Hit(ctx, probe.Int("x", x))', "}"];
  assert.deepEqual(placedAt(one, 4, [["x", "1"]]), { x: 2 });
  const many = ["func f() {", "\tx := 1", "\t/*", "\tx = 9", "\t}", "\t*/", '\there().Hit(ctx, probe.Int("x", x))', "}"];
  assert.deepEqual(placedAt(many, 7, [["x", "1"]]), { x: 2 });
  assert.deepEqual(funcParams("func f(a int /* , b int */) {"), ["a"]);
});

test("funcParams passes over unnamed results with a chan or func type, and type parameters", () => {
  assert.deepEqual(funcParams("func f(n int) (chan int, error) {"), ["n"]);
  assert.deepEqual(funcParams("func f(n int) (func() int, error) {"), ["n"]);
  assert.deepEqual(funcParams("func f[F func(a int) int](n int) {"), ["n"]);
  assert.deepEqual(funcParams("func Map[K comparable, V any](m map[K]V) []K {"), ["m"]);
  // Type arguments and an interface's methods hold no parameters of the function.
  assert.deepEqual(funcParams("func f(x Pair[int, string], n int) {"), ["x", "n"]);
  assert.deepEqual(funcParams("func f(x int) (Pair[a, b c], error) {"), ["x"]);
  assert.deepEqual(funcParams("func f(a int) interface{ M(z int) } {"), ["a"]);
  assert.deepEqual(funcParams("func f(n []int, s struct{ a, b int }) {"), ["n", "s"]);
});

test("the stepping controls move over, into and out of calls in a recording", () => {
  // 0 total:17 (d0) → 1 price:9 (d1) → 2 tax:4 (d2) → 3 price:11 (d1) → 4 total:18 (d0) → 5 price:9 (d1)
  const steps = [
    { depth: 0, path: "cart.go", line: 17, fn: "total" },
    { depth: 1, path: "price.go", line: 9, fn: "price" },
    { depth: 2, path: "tax.go", line: 4, fn: "tax" },
    { depth: 1, path: "price.go", line: 11, fn: "price" },
    { depth: 0, path: "cart.go", line: 18, fn: "total" },
    { depth: 1, path: "price.go", line: 9, fn: "price" },
  ];
  assert.deepEqual(stepMoves(steps, 0), { restart: null, back: null, into: 1, over: 4, out: null, again: null });
  assert.deepEqual(stepMoves(steps, 1), { restart: 0, back: 0, into: 2, over: 3, out: 4, again: 5 });
  assert.deepEqual(stepMoves(steps, 2), { restart: 0, back: 1, into: 3, over: 3, out: 3, again: null });
  assert.deepEqual(stepMoves(steps, 5), { restart: 0, back: 4, into: null, over: null, out: null, again: null });
  assert.deepEqual(stepMoves(steps, 9), { restart: null, back: null, into: null, over: null, out: null, again: null });
  // Values compare with the step before in the same call of the same function only.
  assert.equal(stepBefore(steps, 3), 1);
  assert.equal(stepBefore(steps, 4), 0);
  assert.equal(stepBefore(steps, 1), null);
  assert.equal(stepBefore(steps, 5), null);
  assert.equal(stepBefore(steps, 0), null);
  assert.deepEqual(
    [...varChanges({ fn: "price", vars: [["n", "1"], ["s", "a"]] }, { fn: "price", vars: [["n", "2"], ["s", "a"], ["t", "x"]] })],
    ["n", "t"],
  );
  assert.equal(varChanges(null, { fn: "price", vars: [["n", "1"]] }).size, 0);
  assert.equal(varChanges({ fn: "total", vars: [] }, { fn: "price", vars: [["n", "1"]] }).size, 0);
});

test("a record probe in the code tree and the form", () => {
  assert.equal(probeKind("record"), "record");
  assert.equal(probeKind("something"), "snapshot");
  const p = probe("r", "live", "2026-12-02T10:00:00Z", { kind: "record", hits: 3, max_hits: 64, code: { repository: "r1", commit: "c", path: "cart/total.go", line: 17, function: "", modified: false } });
  assert.equal(repoProbes([p], ["r1"])[0].meta, "record · 3 of 64 steps");
  const ok = { service: "shop", version: "v1", file: "cart/total.go", line: 17, kind: "record" as const };
  assert.equal(probeProblem(ok), "");
  assert.equal(probeProblem({ ...ok, message: "x" }), "A record takes no message.");
});

test("the record limits the UI shows are the gateway's and the Go SDK's", () => {
  const read = (path: string) => readFileSync(new URL(`../../../${path}`, import.meta.url), "utf8");
  const num = (src: string, name: string) => src.match(new RegExp(`\\b${name}\\s+= ([^\\n]+)`))?.[1].trim();
  assert.equal(num(read("src/debug/probes.go"), "RecordHits"), String(RECORD_LIMITS.hits));
  const sdk = read("sdk/go/probe/record.go");
  assert.equal(num(sdk, "RecordSteps"), String(RECORD_LIMITS.steps));
  assert.equal(num(sdk, "RecordFor"), `${RECORD_LIMITS.seconds} * time.Second`);
});

test("hideLocal keeps no folder, file: URL or address of this machine, and JSON stays JSON", () => {
  assert.equal(hideLocal("/Users/x/work/app"), "~/work/app");
  assert.equal(hideLocal("open file:///Users/x/work/app now"), "open ~/work/app now");
  assert.equal(hideLocal("at /home/dev/a/b/c/d.go:12"), "at …/b/c/d.go:12");
  assert.equal(hideLocal("/root/x"), "~/x");
  assert.equal(hideLocal("mail dev@example.com"), "mail (email hidden)");
  assert.equal(hideLocal("GET /v1/debug/agent/sessions"), "GET /v1/debug/agent/sessions");
  const json = '{"path":"/Users/x/work/app/main.go","text":"dev@example.com file:///Users/x/work/app","win":"C:\\\\Users\\\\x\\\\p"}';
  const out = hideLocal(json);
  assert.deepEqual(JSON.parse(out), { path: "~/work/app/main.go", text: "(email hidden) ~/work/app", win: "~/p" });
  assert.doesNotMatch(out, /Users|\bx\b|@|file:/);
  // A cut text whose last path stops at the person's name.
  assert.equal(hideLocal('{"p":"/Users/sam'), '{"p":"~');
  // A Windows drive written with forward slashes is a path too.
  assert.equal(hideLocal("at C:/Users/x/app/main.go:3"), "at ~/app/main.go:3");
  assert.equal(hideLocal("D:/src/a/b/c/d.go"), "…/b/c/d.go");
});

test("hideLocal keeps JSON valid and hides the name in every home-folder form", () => {
  // A quoted path inside a JSON string, and a text with an escaped newline or tab.
  for (const v of [
    { content: 'const p = "/Users/sam/x"\n' },
    { msg: 'file "/home/sam/a/b/c/d" missing' },
    { a: "line\nsam@example.com", b: "a\tsam@example.com" },
  ]) {
    const out = hideLocal(JSON.stringify(v));
    assert.doesNotThrow(() => JSON.parse(out), out);
    assert.doesNotMatch(out, /sam/, out);
  }
  for (const p of [
    "C:\\Users\\Jane Doe\\x",
    "/Users/Jane Doe/x",
    "/mnt/c/Users/sam/x",
    "/usr/home/sam/x",
    "/var/home/sam/x",
    "cd ~sam/work",
    "-I/Users/sam/inc",
  ]) assert.doesNotMatch(hideLocal(p), /sam|Doe/, p);
  // An address cut at the end of a kept text.
  assert.equal(hideLocal("from name.surname@exa"), "from (email hidden)");
});

test("attrRows writes a short path under a home as ~", () => {
  assert.deepEqual(attrRows([{ key: "note", value: "in /Users/x/dev/p" }], null), [["note", "in ~/dev/p"]]);
  const [[, file]] = attrRows([{ key: "code.filepath", value: "C:/Users/sam/p/main.go" }], null);
  assert.doesNotMatch(file, /sam/);
});

test("argsLine puts a call's arguments on one line as key=value, masked", () => {
  assert.equal(argsLine("{}"), "");
  assert.equal(argsLine('{"repo":"01a2","path":"main.go","content":true,"limit":3}'), "repo=01a2 path=main.go content=true limit=3");
  assert.equal(argsLine('{"name":"hot_files","args":{"limit":3}}'), 'name=hot_files args={"limit":3}');
  assert.equal(argsLine('{"sql":"select count(*) as n from commits","x":""}'), 'sql="select count(*) as n from commits" x=""');
  assert.equal(argsLine('{"path":"/Users/x/work/app/main.go","text":"dev@example.com file:///Users/x/work/app"}'), 'path=~/work/app/main.go text="(email hidden) ~/work/app"');
  // Cut arguments are not one JSON value: kept on one line as they were, masked.
  assert.equal(argsLine('{"text":"a\n  b /Users/x/q'), '{"text":"a b ~/q');
  // A key or a string that is not one bare word is quoted, so the line reads back.
  assert.equal(argsLine('{"a b":1}'), '"a b"=1');
  assert.equal(argsLine('{"s":"say\\"hi\\""}'), 's="say\\"hi\\""');
});

test("answerSummary says what a call answered in a few words", () => {
  const ok = (result: string, result_cut = false) => answerSummary({ error: "", result, result_cut });
  assert.equal(answerSummary({ error: "Users is not in the tree of /Users/x/a", result: "", result_cut: false }), "Users is not in the tree of ~/a");
  assert.equal(ok('{"columns":["n"],"rows":[[77]],"truncated":false}'), "1 row");
  assert.equal(ok('{"columns":["n"],"rows":[[1],[2]],"truncated":true}'), "2 rows, cut");
  assert.equal(ok('{"groups":[{"kind":"A","total":"3"},{"kind":"B","total":"0"},{"kind":"C"}]}'), "3 hits");
  assert.equal(ok('{"commit":"6afb","entry":{"path":"main.go","lines":"54"},"content":"x"}'), "main.go, 54 lines");
  assert.equal(ok('{"files":[{"path":"a.go"},{"path":"b.go"}],"total":"2"}'), "files: 2");
  assert.equal(ok('{"repositories":[{"id":"1"}]}'), "repositories: 1");
  // An empty list first, a total sent as text: the list with items, counted.
  assert.equal(ok('{"warnings":[],"files":[{"path":"a.go"},{"path":"b.go"}],"total":"2"}'), "files: 2");
  assert.equal(ok('{"files":[{"path":"a.go"}],"total":null}'), "files: 1");
  assert.equal(ok('{"ok":true}'), '{"ok":true}');
  assert.equal(ok('{"functions":[{"name":"a"', true), '{"functions":[{"name":"a"');
  assert.equal(ok("", true), "too big to keep");
  assert.equal(ok(""), "");
});

test("runTitle reads the first line of the prompt, masked and cut", () => {
  assert.equal(runTitle([]), "");
  assert.equal(runTitle([{ kind: "state", text: "x" }]), "");
  assert.equal(runTitle([{ kind: "prompt", text: "\n  Fix   the build in /Users/someone/src/app\nthen test" }]), "Fix the build in ~/src/app");
  const t = runTitle([{ kind: "prompt", text: "a".repeat(200) }]);
  assert.equal(t.length, RUN_TITLE);
  assert.ok(t.endsWith("…"));
});

test("runChanges reads the last patch event and never its hash", () => {
  assert.equal(runChanges([{ kind: "answer", text: "ok" }]), null);
  const c = runChanges([
    { kind: "patch", text: "files: old.go\ncommands: none\nhosts: none\nbase: abc\ndiff sha256: 00" },
    {
      kind: "patch",
      text: "files: a.go, b/c.ts\ncommands: go test ./...; git diff\nhosts: proxy.golang.org\nrefused hosts: evil.example\nbase: 1234\ndiff sha256: ff (too large to send)\nsome lists are cut at their cap",
    },
  ]);
  assert.deepEqual(c, {
    files: ["a.go", "b/c.ts"],
    commands: ["go test ./...", "git diff"],
    hosts: ["proxy.golang.org"],
    refused: ["evil.example"],
    tooLarge: true,
    cut: true,
  });
  const none = runChanges([{ kind: "patch", text: "files: none\ncommands: none\nhosts: none\nbase: x\ndiff sha256: 00" }]);
  assert.deepEqual(none, { files: [], commands: [], hosts: [], refused: [], tooLarge: false, cut: false });
  assert.ok(!JSON.stringify(none).includes("sha256"));
});

test("toolTally counts calls and failures and names the last failure", () => {
  assert.deepEqual(toolTally([]), { calls: 0, failed: 0, lastFailed: "" });
  const t = toolTally([
    { kind: "tool_call", text: "read_file {}", seq: "2" },
    { kind: "tool_result", text: "read_file failed: no such file", seq: "3" },
    { kind: "tool_call", text: "run {}", seq: "4" },
    { kind: "tool_result", text: "run: ok", seq: "5" },
    { kind: "tool_call", text: "run {}", seq: "6" },
    { kind: "tool_result", text: "run failed: exit 1", seq: "7" },
  ]);
  assert.deepEqual(t, { calls: 3, failed: 2, lastFailed: "7" });
});

test("keepsNoText follows the proto secret hint, p2p invites and sign-ins included", () => {
  for (const t of ["p2p_create_invite", "p2p_join_network", "identity_create_sign_in_challenge"]) assert.equal(keepsNoText(t), true, t);
  for (const t of ["p2p_list_networks", "source_run_query", ""]) assert.equal(keepsNoText(t), false, t);
});

test("the Debugger's failure titles read the server's text from the hook's detail, not the short line it shows", () => {
  const short = "ahto could not read this right now.";
  // What useLoad holds for an Unavailable or Internal failure: userError's short text, and the raw line as detail.
  const held = (e: unknown) => {
    const u = userError(e);
    return [u.text, u.detail] as const;
  };
  const locked = new ApiError(
    "rpc error: code = Unavailable desc = the debug store is not open, the next call tries again: debug store x.duckdb: IO Error: Conflicting lock is held in /usr/bin/ahto (PID 78280)",
    503,
    "unavailable",
  );
  const [t, d] = held(locked);
  assert.equal(t, short);
  assert.equal(readFailure(t).title, "Could not read from the Debugger", "the short line alone has lost the cause");
  assert.equal(readFailure(t, d).title, "Another ahto has the Debugger's store open");
  assert.match(readFailure(t, d).text, /\(process 78280\)/);
  assert.equal(readFailure(...held(new ApiError("the debug store is not open: only `ahto serve` opens it", 503, "unavailable"))).title, "The Debugger's store is not open");
  assert.equal(readFailure(...held(new ApiError("the debug store is not open: only `ahto serve` opens it: migrate: disk full", 503, "unavailable"))).title, "The Debugger's store could not open");
  assert.equal(readFailure(...held(new ApiError("boom", 500, "internal"))).title, "Could not read from the Debugger");
  assert.equal(readFailure(...held(new ApiError("boom", 500, "internal"))).detail, "", "the held text is never put on the page");
  assert.ok(!JSON.stringify(readFailure(...held(new ApiError("secret /home/a", 500, "internal")))).includes("secret"));

  const run = (m: string, c = "unavailable") => runFailure(...held(new ApiError(m, 503, c)));
  assert.equal(run("this server keeps no run table; ahto serve opens it").title, "Runs are kept by ahto serve");
  assert.equal(run("the run table is not open: disk full").title, "The run table could not open");
  assert.equal(run("agents are off while the gateway accepts remote clients (protocol.allow_remote)").title, "Agents are off on this gateway");
  assert.equal(run("boom", "internal").title, "Could not read the runs");

  const agent = (m: string, c = "unavailable") => agentFailure(...held(new ApiError(m, 503, c)));
  assert.equal(agent("the agent session log is kept on a loopback gateway only; this gateway is public").title, "The agent log is off on a public gateway");
  assert.equal(agent("the agent session log is off while the gateway accepts remote clients").title, "The agent log is off while remote clients are allowed");
  assert.equal(agent('agent session "nope" is not in the log: dropped').title, "This session is no longer in the log");
  assert.equal(agent("boom", "internal").title, "Could not read the agent log");

  // A line a person can act on is held as `error` with no detail: the old one-argument call still reads it.
  const [e2, d2] = held(new ApiError("no grant of yours allows this call", 403, "permission_denied"));
  assert.equal(d2, "");
  assert.equal(runFailure(e2, d2).title, "Runs are for admins");
});

test("a run's cost reads known only when the gateway says so, or a cost above 0 says so on an older one", () => {
  const known = runUsage(run("finished", { input_tokens: "10", cost_usd: 0.0123, cost_known: true }))!;
  assert.equal(known.costKnown, true);
  assert.deepEqual(costText(known), { text: "$0.01", known: true });
  const unknown = runUsage(run("finished", { input_tokens: "10", cost_usd: 0, cost_known: false }))!;
  assert.equal(unknown.costKnown, false);
  assert.deepEqual(costText(unknown), { text: "cost unknown", known: false });
  assert.equal(runCostKnown(run("finished", { cost_usd: 0.5 })), true);
  assert.equal(runCostKnown(run("finished", { cost_usd: 0 })), false);
  assert.equal(runCostKnown(run("finished")), false);
  assert.equal(runCostKnown(run("finished", { cost_usd: 0.5, cost_known: false })), false);
});

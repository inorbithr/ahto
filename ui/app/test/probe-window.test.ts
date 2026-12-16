// The Debugger's probe list drawn as a window of its rows (src/row-window.ts, ProbeTable in src/views/debugger.tsx).
// Written for ahto on 2026-12-12 (atlas/studies/0073, follow-up "a windowed probe list"). Node cannot load .tsx, so
// the table's arithmetic lives in row-window.ts and is tested here; the browser run is in the pull request.
import assert from "node:assert/strict";
import { test } from "node:test";
import { hitsMatching, hitText, probesMatching, rowsMatching, type LogRecord, type Probe } from "../src/debug.ts";

import { bandOf } from "../src/file-windows.ts";
import { ariaRowCount, ariaRowIndex, drawnRuns, FLAT, OVER, OVER_STEP, pageOf, rowKey } from "../src/row-window.ts";

const first = bandOf(1, 61, Infinity, OVER, OVER_STEP);
const size = (runs: [number, number][]) => runs.reduce((t, [a, z]) => t + z - a + 1, 0);

test("500 probes draw a window of rows, not all of them", () => {
  const runs = drawnRuns(500, first, 0, -1);
  assert.deepEqual(runs, [[1, 75]]);
  assert.ok(size(runs) < 120);
});

test("the lit row and the open row far from the screen are drawn too, with gaps between", () => {
  assert.deepEqual(drawnRuns(500, first, 299, 399), [[1, 75], [300, 300], [400, 400]]);
});

test("a list of FLAT rows or fewer is drawn whole and carries no row counts", () => {
  assert.deepEqual(drawnRuns(FLAT, first, 0, -1), [[1, FLAT]]);
  assert.equal(ariaRowCount(FLAT), undefined);
  assert.equal(ariaRowIndex(3, FLAT), undefined);
});

test("aria-rowcount is all the rows, the header included, and aria-rowindex a row's place in them", () => {
  assert.equal(ariaRowCount(500), 501);
  assert.equal(ariaRowIndex(0, 500), 2);
  assert.equal(ariaRowIndex(499, 500), 501);
});

test("the keys reach every row: Page Down steps to row 500, End jumps there, the ends do not wrap", () => {
  const page = pageOf(844, 53);
  let at = 0;
  let presses = 0;
  while (at < 499) {
    at = rowKey("PageDown", at, 500, page)!;
    presses++;
  }
  assert.equal(at, 499);
  assert.ok(presses <= Math.ceil(500 / page));
  assert.equal(rowKey("End", 0, 500, page), 499);
  assert.equal(rowKey("Home", 499, 500, page), 0);
  assert.equal(rowKey("ArrowDown", 499, 500, page), 499);
  assert.equal(rowKey("ArrowUp", 0, 500, page), 0);
  assert.equal(rowKey("a", 3, 500, page), null);
  assert.equal(rowKey("End", 0, 0, page), null);
  // The lit row is always drawn, so the row a key lands on can take focus.
  assert.ok(drawnRuns(500, first, 499, -1).some(([a, z]) => a <= 500 && 500 <= z));
});

// The filter box over the list (probesMatching in src/debug.ts): the whole list is filtered before it is windowed.
const probe = (o: Partial<Probe>): Probe => ({ id: "p", service: "api", version: "abc1234", file: "src/a.go", line: 7, kind: "snapshot", message: "", state: "live", requested_by: "", approved_by: "", create_time: null, approve_time: null, end_time: null, expire_time: null, ...o }) as Probe;
const many = Array.from({ length: 500 }, (_, i) => probe({ id: `p${i}`, file: `pkg/f${i}.go`, line: i + 1, service: i === 479 ? "billing" : "api", state: i % 2 ? "done" : "live" }));

test("the filter matches file:line, service, state (as shown and as sent) and message, in any case", () => {
  assert.deepEqual(probesMatching(many, "PKG/F479.GO:480").map((p) => p.id), ["p479"]);
  assert.deepEqual(probesMatching(many, "Billing").map((p) => p.id), ["p479"]);
  assert.equal(probesMatching(many, "done").length, 250);
  assert.equal(probesMatching(many, "Live").length, 250);
  assert.deepEqual(probesMatching([probe({ id: "m", kind: "logpoint", message: "Cart Total" })], "cart total").length, 1);
});

test("an empty or blank query is every probe, and the count is the match count", () => {
  assert.equal(probesMatching(many, "").length, 500);
  assert.equal(probesMatching(many, "   ").length, 500);
  assert.equal(probesMatching(many, "f48").length, 11); // f48 and f480 to f489
  assert.equal(probesMatching(many, "nothing like this").length, 0);
});

test("a match far down the list is in the filtered rows, so it is drawn", () => {
  const rows = probesMatching(many, "billing");
  assert.equal(rows.length, 1);
  assert.deepEqual(drawnRuns(rows.length, first, 0, -1), [[1, 1]]);
});

test("a field cannot be matched across its edge", () => {
  assert.equal(probesMatching([probe({ service: "ab", version: "cd" })], "abcd").length, 0);
});

// The hit list's box (hitsMatching, hitText in src/debug.ts): the same matcher, over the fields a hit row shows.
const hit = (i: number, o: Partial<LogRecord> = {}): LogRecord =>
  ({ time: `2026-12-12T10:${String(Math.floor(i / 60) % 60).padStart(2, "0")}:${String(i % 60).padStart(2, "0")}Z`, service: "svc", severity: "INFO", body: `got value ${i}`, trace_id: i % 2 ? "" : `ab${String(i).padStart(6, "0")}ffffffffffffffffffffffff`, span_id: "s", probe_id: "p0", attributes: [{ key: "var.name", value: `item-${i}` }, { key: "var.opts", value: `{"id":${i}}` }, { key: "attr.other", value: "hidden" }], ...o }) as LogRecord;
const hits = Array.from({ length: 500 }, (_, i) => hit(i));
const text = (snapshot: boolean) => (h: LogRecord, i: number) => hitText(h, i, snapshot, ["name"], snapshot ? [["len(name)", "6"]] : []);

test("the hit filter matches the number, time, trace, shown values, log line and watch answers, in any case", () => {
  assert.deepEqual(hitsMatching(hits, "ITEM-480", text(true)).map((r) => r.i), [480]);
  assert.deepEqual(hitsMatching(hits, "T10:01:00", text(true)).map((r) => r.i), [60]);
  assert.deepEqual(hitsMatching(hits, "ab000010", text(true)).map((r) => r.i), [10]);
  assert.equal(hitsMatching(hits, "len(name) 6", text(true)).length, 500);
  assert.deepEqual(hitsMatching(hits, "GOT VALUE 321", text(false)).map((r) => r.i), [321]);
});

test("a hit filter keeps each hit's place, so a row still picks its own number", () => {
  const rows = hitsMatching(hits, "item-48", text(true));
  assert.deepEqual(rows.map((r) => r.i + 1), [49, 481, 482, 483, 484, 485, 486, 487, 488, 489, 490]);
  assert.equal(rows[1].h, hits[480]);
});

test("a hit row text leaves out what the row does not show: other attributes and values past the shown columns", () => {
  assert.equal(hitsMatching(hits, "hidden", text(true)).length, 0);
  assert.equal(hitsMatching(hits, '"id":7', text(true)).length, 0); // opts is not a shown column
  assert.equal(hitsMatching(hits, "got value", text(true)).length, 0); // a snapshot row shows no log line
});

test("a blank hit query is every hit, and a match far down is drawn", () => {
  assert.equal(hitsMatching(hits, "  ", text(true)).length, 500);
  const rows = hitsMatching(hits, "item-499", text(true));
  assert.deepEqual(drawnRuns(rows.length, first, 0, -1), [[1, 1]]);
});

test("rowsMatching is the one matcher: probesMatching and hitsMatching are made of it", () => {
  assert.deepEqual(rowsMatching(["Ab", "cd"], "B", (r) => r), ["Ab"]);
  assert.deepEqual(rowsMatching(["Ab", "cd"], "", (r) => r), ["Ab", "cd"]);
});

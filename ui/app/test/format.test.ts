// The text helpers in src/format.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { fractionText, agoText, boardKeys, bytesText, escapeRe, hintParts, initials, percentile, monthRuns, profileUrl, textLines, whenText, whenTitle } from "../src/format.ts";

test("profileUrl: only a known account on its own forge's host", () => {
  assert.equal(profileUrl({ forge: "github", login: "octo", url: "https://github.com/octo" }), "https://github.com/octo");
  assert.equal(profileUrl({ forge: "gitlab", login: "lab", url: "https://gitlab.com/lab" }), "https://gitlab.com/lab");
  assert.equal(profileUrl(undefined), undefined);
  assert.equal(profileUrl({ forge: "", login: "", url: "" }), undefined);
  assert.equal(profileUrl({ forge: "github", login: "", url: "https://github.com/octo" }), undefined);
  assert.equal(profileUrl({ forge: "github", login: "octo", url: "https://evil.example/octo" }), undefined);
  assert.equal(profileUrl({ forge: "github", login: "octo", url: "https://github.com.evil.example/octo" }), undefined);
  assert.equal(profileUrl({ forge: "gitlab", login: "octo", url: "https://github.com/octo" }), undefined);
  assert.equal(profileUrl({ forge: "github", login: "octo", url: "https://github.com/octo?tab=x" }), undefined);
});

test("escapeRe: a name with a dot or a slash matches only itself", () => {
  assert.ok(new RegExp(`^${escapeRe("req.ID")}$`).test("req.ID"));
  assert.ok(!new RegExp(`^${escapeRe("req.ID")}$`).test("reqXID"));
  assert.ok(new RegExp(`^${escapeRe("a/b[1](x)+{2}|$^*?\\")}$`, "u").test("a/b[1](x)+{2}|$^*?\\"));
});

test("initials: two words, one word, nothing", () => {
  assert.equal(initials("Ada Lovelace"), "AL");
  assert.equal(initials("ahto"), "A");
  assert.equal(initials("  "), "?");
});

test("agoText: just now, seconds, minutes, hours", () => {
  const now = 1_000_000_000;
  assert.equal(agoText(now - 2_000, now), "just now");
  assert.equal(agoText(now - 12_000, now), "12 s ago");
  assert.equal(agoText(now - 180_000, now), "3 min ago");
  assert.equal(agoText(now - 7_200_000, now), "2 h ago");
  assert.equal(agoText(now + 5_000, now), "just now");
});

test("bytesText: gigabytes from 1024 MB up, not thousands of megabytes", () => {
  assert.equal(bytesText(1.6 * 2 ** 30), "1.6 GB");
  assert.equal(bytesText(2 ** 30), "1 GB");
  assert.equal(bytesText(2 ** 30 - 1024), "1024 MB");
});

test("bytesText: bytes, kilobytes with one decimal under 10 KB, megabytes", () => {
  assert.equal(bytesText(1425), "1.4 KB");
  assert.equal(bytesText(44), "44 B");
  assert.equal(bytesText(49_152), "48 KB");
  assert.equal(bytesText(1 << 20), "1 MB");
});

test("whenText: ago within two days, the day after", () => {
  const now = Date.UTC(2026, 10, 23, 12);
  assert.equal(whenText(now - 3 * 3600_000, now), "3 h ago");
  assert.equal(whenText(Date.UTC(2026, 9, 1), now), "2026-10-01");
  assert.equal(whenText(Date.UTC(2018, 1, 12, 20, 13, 33), now, true), "2018-02-12 20:13");
  assert.equal(whenText(now - 3 * 3600_000, now, true), "3 h ago");
});

test("textLines: a final newline makes no empty line; CRLF is split too", () => {
  assert.deepEqual(textLines(""), []);
  assert.deepEqual(textLines("a\nb\n"), ["a", "b"]);
  assert.deepEqual(textLines("a\r\nb"), ["a", "b"]);
  assert.deepEqual(textLines("\n"), [""]);
});

test("hintParts: keys, gestures over several words, and joining words", () => {
  assert.deepEqual(hintParts("⇧⌘Z"), [{ keys: "⇧⌘Z" }]);
  assert.deepEqual(hintParts("⌘ click"), [{ keys: "⌘" }, { mouse: "click" }]);
  assert.deepEqual(hintParts("mouse back or swipe"), [{ mouse: "mouse back" }, { word: "or" }, { mouse: "swipe" }]);
  assert.deepEqual(hintParts("+ · − · 0"), [{ keys: "+" }, { word: "·" }, { keys: "−" }, { word: "·" }, { keys: "0" }]);
  assert.deepEqual(hintParts("↩ or double-click"), [{ keys: "↩" }, { word: "or" }, { mouse: "double-click" }]);
  assert.deepEqual(hintParts("Space"), [{ keys: "Space" }]);
});

test("boardKeys: the physical keys a shortcut uses, each once", () => {
  assert.deepEqual(boardKeys("⇧⌘Z"), ["⇧", "⌘", "Z"]);
  assert.deepEqual(boardKeys("+ · − · 0"), ["=", "-", "0"]);
  assert.deepEqual(boardKeys("?"), ["⇧", "/"]);
  assert.deepEqual(boardKeys("⌘ scroll or pinch"), ["⌘"]);
  assert.deepEqual(boardKeys("O · ⇧O"), ["O", "⇧"]);
  assert.deepEqual(boardKeys("scroll or ← ↑ ↓ →"), ["←", "↑", "↓", "→"]);
  assert.deepEqual(boardKeys("Space"), ["Space"]);
  assert.deepEqual(boardKeys("mouse back or swipe"), []);
});

test("monthRuns: consecutive months, an out-of-order row starts a new run, an undated row joins the run before", () => {
  const at = (d: string | null) => (d ? Date.parse(`${d}T12:00:00Z`) : undefined);
  const rows = ["2020-03-02", "2020-03-01", null, "2019-04-21", "2020-02-10", "2020-02-01"];
  const runs = monthRuns(rows, at);
  assert.deepEqual(
    runs.map((r) => [r.month, r.rows.length]),
    [["March 2020", 3], ["April 2019", 1], ["February 2020", 2]],
  );
  assert.deepEqual(monthRuns([null], at), [{ month: "Undated", rows: [null] }]);
  assert.deepEqual(monthRuns([], at), []);
});

test("whenTitle: the landed time alone when it was written then, both when it waited a minute or more", () => {
  const landed = Date.UTC(2026, 10, 26, 19, 58);
  assert.equal(whenTitle(landed), new Date(landed).toLocaleString());
  assert.equal(whenTitle(landed, landed - 59_000), new Date(landed).toLocaleString());
  const written = Date.UTC(2026, 9, 27, 9, 0);
  assert.equal(whenTitle(landed, written), `Landed ${new Date(landed).toLocaleString()} · written ${new Date(written).toLocaleString()}`);
});

test("percentile: nearest rank, always one of the values", () => {
  const ten = [15, 20, 35, 40, 50, 3, 7, 9, 11, 13];
  assert.equal(percentile(ten, 50), 13);
  assert.equal(percentile(ten, 95), 50);
  assert.equal(percentile(ten, 100), 50);
  assert.equal(percentile(ten, 0), 3);
  assert.equal(percentile([42], 99), 42);
  assert.ok(Number.isNaN(percentile([], 50)));
  const hundred = Array.from({ length: 100 }, (_, i) => 100 - i);
  assert.equal(percentile(hundred, 95), 95);
  assert.equal(percentile(hundred, 99), 99);
  assert.deepEqual(hundred.slice(0, 2), [100, 99], "the input is not reordered");
});

test("fractionText waits for its total: a dash for a count with no total or a total of 0, today's text otherwise", () => {
  assert.equal(fractionText(1, 0), "–");
  assert.equal(fractionText(1, undefined), "–");
  assert.equal(fractionText(1, NaN), "–");
  assert.equal(fractionText(0, 0), "0 / 0");
  assert.equal(fractionText(1, 4), "1 / 4");
  assert.equal(fractionText(1200, 3000), "1,200 / 3,000");
});

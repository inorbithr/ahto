// The sidebar order (src/nav-layout.ts). Copied from eye (ui/app/test/nav-layout.test.ts, 2026-11-23), with
// ahto's section names and storage key. Run: node --test test/*.test.ts
import { test } from "node:test";
import assert from "node:assert/strict";
import { defaultNav, flatOrder, hide, isDefault, loadNav, moveBy, parseNav, pin, placeAt, saveNav, sectionOf, show, unpin, type NavSpec } from "../src/nav-layout.ts";

const SPEC: NavSpec = {
  ids: ["home", "status", "backends", "surfaces", "logs", "self", "wide"],
  home: { backends: "gateway", surfaces: "gateway", logs: "gateway", self: "examples", wide: "examples" },
  pinned: ["home", "status"],
};

test("fresh, and any stored junk, gives every page once", () => {
  const d = defaultNav(SPEC);
  assert.deepEqual(d.order, { pinned: ["home", "status"], code: [], gateway: ["backends", "surfaces", "logs"], examples: ["self", "wide"], more: [] });
  assert.deepEqual(parseNav("junk", SPEC), d);
  const p = parseNav({ v: 1, order: { gateway: ["logs", "zz", "logs", 3], examples: ["backends"] }, hidden: ["wide", "nope"] }, SPEC);
  assert.deepEqual(p.order.gateway, ["logs", "surfaces"], "unknown and repeated dropped; surfaces was missing so it goes home");
  assert.deepEqual(p.order.examples, ["backends", "self"]);
  assert.deepEqual(p.hidden, ["wide"]);
  assert.equal(flatOrder(p).length + p.hidden.length, SPEC.ids.length);
});

test("drag: placeAt moves before a row, into another section, and a drop into Pinned pins", () => {
  const d = defaultNav(SPEC);
  assert.deepEqual(placeAt(d, "logs", "gateway", "backends").order.gateway, ["logs", "backends", "surfaces"]);
  const s = placeAt(d, "logs", "examples", null);
  assert.deepEqual([s.order.gateway, s.order.examples], [["backends", "surfaces"], ["self", "wide", "logs"]]);
  assert.equal(sectionOf(placeAt(d, "self", "pinned", "status"), "self"), "pinned");
  assert.equal(placeAt(d, "logs", "gateway", null), d, "already last: the same object, so nothing goes on the undo stack");
});

test("pin and unpin: unpinned pages go home, or to More when they have none", () => {
  const d = defaultNav(SPEC);
  const p = pin(d, "logs");
  assert.deepEqual(p.order.pinned, ["home", "status", "logs"]);
  assert.deepEqual(unpin(p, "logs", SPEC).order.gateway, ["backends", "surfaces", "logs"]);
  assert.deepEqual(unpin(d, "home", SPEC).order.more, ["home"]);
});

test("moveBy steps within a section, crosses to the next one, and never into or out of Pinned", () => {
  const d = defaultNav(SPEC);
  assert.deepEqual(moveBy(d, "surfaces", -1).order.gateway, ["surfaces", "backends", "logs"]);
  const down = moveBy(d, "logs", 1);
  assert.deepEqual([down.order.gateway, down.order.examples], [["backends", "surfaces"], ["logs", "self", "wide"]]);
  const up = moveBy(d, "self", -1);
  assert.deepEqual(up.order.gateway, ["backends", "surfaces", "logs", "self"]);
  assert.equal(moveBy(d, "backends", -1), d, "top of Gateway: an empty Code and Pinned are not a step away");
  assert.equal(moveBy(d, "status", 1), d, "bottom of Pinned stays in Pinned");
  assert.equal(moveBy(d, "wide", 1), d, "the end of Examples stops: an empty More is not a place to step into");
  const more = unpin(d, "home", SPEC);
  assert.deepEqual(moveBy(more, "wide", 1).order.more, ["wide", "home"], "a More that shows is");
});

test("hide and show; reset is the default again", () => {
  const d = defaultNav(SPEC);
  const h = hide(d, "surfaces");
  assert.equal(sectionOf(h, "surfaces"), null);
  assert.deepEqual(h.hidden, ["surfaces"]);
  const s = show(h, "surfaces", SPEC);
  assert.deepEqual(s.order.gateway, ["backends", "logs", "surfaces"]);
  assert.ok(!isDefault(s, SPEC));
  assert.ok(isDefault(show(hide(d, "wide"), "wide", SPEC), SPEC));
});

test("saved and loaded through the store", () => {
  const m = new Map<string, string>();
  const st = { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k) };
  const n = pin(defaultNav(SPEC), "self");
  assert.ok(saveNav(st, n));
  assert.deepEqual(loadNav(st, SPEC), n);
  m.set("ahto.nav.v1", "{broken");
  assert.deepEqual(loadNav(st, SPEC), defaultNav(SPEC));
});

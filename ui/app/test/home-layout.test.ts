import { test } from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_VIEW_KEY,
  HOME_KEYS,
  isCustom,
  layoutKey,
  layoutOf,
  moved,
  readDefaultView,
  readLayout,
  resetLayout,
  withinGroup,
  spanOf,
  stepped,
  toggledHidden,
  viewOfHash,
  viewToShow,
  withSpan,
  writeDefaultView,
  writeLayout,
  type Board,
} from "../src/home-layout.ts";
import type { Store } from "../src/local.ts";

function fakeStore(): Store & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => void data.set(k, String(v)),
    removeItem: (k) => void data.delete(k),
  };
}

const board: Board = { ids: ["ask", "k:commits", "k:sync", "p:security", "p:repos"], spans: { "p:security": 4, "p:repos": 12 } };

test("a tab with nothing kept reads as the board as shipped", () => {
  const st = fakeStore();
  const l = readLayout(st, "command", board);
  assert.deepEqual(l, { order: [...board.ids], hidden: [], span: {} });
  assert.equal(isCustom(st, "command"), false);
  assert.equal(spanOf(l, board, "p:security"), 4);
  assert.equal(spanOf(l, board, "p:unknown"), 12);
});

test("order, hidden boxes and widths are kept per tab and read back", () => {
  const st = fakeStore();
  let l = readLayout(st, "fleet", board);
  l = { ...l, order: moved(l.order, "p:repos", 0) };
  l = toggledHidden(l, "k:sync");
  l = withSpan(l, "p:security", 8);
  assert.equal(writeLayout(st, "fleet", l), true);
  const back = readLayout(st, "fleet", board);
  assert.deepEqual(back.order, ["p:repos", "ask", "k:commits", "k:sync", "p:security"]);
  assert.deepEqual(back.hidden, ["k:sync"]);
  assert.equal(spanOf(back, board, "p:security"), 8);
  // Another tab is untouched.
  assert.deepEqual(readLayout(st, "command", board).order, [...board.ids]);
  assert.equal(isCustom(st, "fleet"), true);
  assert.equal(isCustom(st, "command"), false);
  // Showing it again takes it off the hidden list.
  assert.deepEqual(toggledHidden(back, "k:sync").hidden, []);
});

test("reset puts the tab back as shipped and leaves the others", () => {
  const st = fakeStore();
  writeLayout(st, "health", { order: ["p:repos", "ask"], hidden: ["ask"], span: {} });
  writeLayout(st, "command", { order: ["p:repos"], hidden: [], span: {} });
  writeLayout(st, "health", { order: ["ask"], hidden: [], span: {} }); // leaves a .prev copy
  resetLayout(st, "health");
  assert.equal(isCustom(st, "health"), false);
  assert.equal(st.data.has(`${layoutKey("health")}.prev`), false);
  assert.deepEqual(readLayout(st, "health", board), { order: [...board.ids], hidden: [], span: {} });
  assert.equal(readLayout(st, "command", board).order[0], "p:repos");
});

test("unknown ids are dropped, new ones appended, bad widths and bad values ignored", () => {
  const l = layoutOf(
    { order: ["p:gone", "p:repos", 7, "ask", "ask"], hidden: ["p:gone", "k:sync"], span: { "p:repos": 6, "p:security": 3, "k:sync": 6, "p:gone": 8 } },
    board,
  );
  assert.deepEqual(l.order, ["p:repos", "ask", "k:commits", "k:sync", "p:security"]);
  assert.deepEqual(l.hidden, ["k:sync"]);
  assert.deepEqual(l.span, { "p:repos": 6 });
  for (const bad of [null, "x", 3, [], { order: "ask" }]) assert.deepEqual(layoutOf(bad, board).order, [...board.ids]);
  const st = fakeStore();
  st.setItem(layoutKey("command"), "{not json");
  assert.deepEqual(readLayout(st, "command", board).order, [...board.ids]);
  assert.deepEqual(readLayout(null, "command", board).order, [...board.ids]);
});

test("the default tab is Command center until the person picks another", () => {
  const st = fakeStore();
  assert.equal(readDefaultView(st), "command");
  assert.equal(readDefaultView(null), "command");
  assert.equal(writeDefaultView(st, "health"), true);
  assert.equal(readDefaultView(st), "health");
  st.setItem(DEFAULT_VIEW_KEY, "peers");
  assert.equal(readDefaultView(st), "command");
  assert.equal(writeDefaultView(null, "fleet"), false);
});

test("a valid hash wins over the default tab", () => {
  const st = fakeStore();
  writeDefaultView(st, "health");
  assert.equal(viewToShow("#fleet", st), "fleet");
  assert.equal(viewToShow("#command", st), "command");
  assert.equal(viewToShow("#/fleet", st), "fleet");
  assert.equal(viewToShow("", st), "health");
  assert.equal(viewToShow("#/home", st), "health");
  assert.equal(viewToShow("#peers", st), "health");
  assert.equal(viewOfHash("#health?x=1"), "health");
  assert.equal(viewOfHash("#/repo/x"), null);
});

test("stepping moves among the boxes that show and stops at the ends", () => {
  const order = ["a", "b", "c", "d"];
  assert.deepEqual(stepped(order, [], "b", -1), ["b", "a", "c", "d"]);
  assert.deepEqual(stepped(order, [], "b", 1), ["a", "c", "b", "d"]);
  assert.deepEqual(stepped(order, [], "a", -1), order);
  assert.deepEqual(stepped(order, [], "d", 1), order);
  // c is hidden: b steps past it.
  assert.deepEqual(stepped(order, ["c"], "b", 1), ["a", "c", "d", "b"]);
  assert.deepEqual(stepped(order, ["c"], "d", -1), ["a", "d", "b", "c"]);
  assert.deepEqual(moved(order, "x", 0), order);
  assert.deepEqual(moved(order, "a", 99), ["b", "c", "d", "a"]);
});

test("Settings' Reset layout knows every key the home writes", () => {
  assert.deepEqual(HOME_KEYS, ["ahto.home.default", "ahto.home.layout.command", "ahto.home.layout.fleet", "ahto.home.layout.health"]);
});

test("a box moves within its group and the other groups keep their places", () => {
  const order = ["ask", "k:a", "k:b", "p:x", "p:y", "p:z"];
  const panel = (id: string) => id.startsWith("p:");
  // The first panel stepped up stays first among the panels instead of crossing into the tiles.
  assert.deepEqual(withinGroup(order, panel, (g) => stepped(g, [], "p:x", -1)), order);
  assert.deepEqual(withinGroup(order, panel, (g) => moved(g, "p:z", 0)), ["ask", "k:a", "k:b", "p:z", "p:x", "p:y"]);
  assert.deepEqual(withinGroup(order, (id) => id.startsWith("k:"), (g) => stepped(g, [], "k:a", 1)), ["ask", "k:b", "k:a", "p:x", "p:y", "p:z"]);
});

// The top bar's menu lists the icon rail's destinations below sm (#1478, item A): one list, built from the rail's own.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { destinationName, menuDestinations } from "../src/shell-nav.ts";

const rail = [{ href: "#/home", label: "Home" }, { href: "#/code", label: "Repositories", badge: 2 }, { href: "#/query", label: "Query" }];
const foot = [{ href: "#/settings", label: "Settings" }];

test("every rail destination and the foot appear in the menu, in the rail's order, once", () => {
  const list = menuDestinations(rail, foot);
  assert.deepEqual(list.map((d) => d.href), ["#/home", "#/code", "#/query", "#/settings"]);
  assert.equal(menuDestinations([...rail, rail[0]], foot).length, 4);
});

test("a destination's accessible name carries its label and what waits", () => {
  assert.equal(destinationName(rail[0]), "Home");
  assert.equal(destinationName(rail[1]), "Repositories, 2 waiting");
});

test("the Shell hides its rail below sm and gives the menu the same lists; the menu reads them", () => {
  const shell = readFileSync(new URL("../src/views/workbench.tsx", import.meta.url), "utf8");
  assert.match(shell, /menuDestinations\(rail, foot\)/);
  assert.match(shell, /ShellNav\.Provider/);
  assert.match(shell, /overflow-y-auto border-r py-2\.5 \[scrollbar-width:none\] max-sm:hidden/);
  const menu = readFileSync(new URL("../src/top-menu.tsx", import.meta.url), "utf8");
  assert.match(menu, /useContext\(ShellNav\)/);
  // The current page is marked, and opening the menu focuses the first listed page.
  assert.match(menu, /aria-current=\{d\.active \? "page" : undefined\}/);
  assert.match(menu, /pagesNav\.current\?\.querySelectorAll\("a"\)/);
});

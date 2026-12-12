// Browser-only code preferences (src/code-prefs.ts, PRD 0002 chunk 110): the store, its clamping, and the code themes.
import assert from "node:assert/strict";
import { test } from "node:test";
import { TAG_COLORS } from "../src/code-highlight.ts";
import {
  CODE_DEFAULT, CODE_KEY, CODE_THEMES, PALETTES, cleanPrefs, codeBoxStyle, codeThemeCss, createCodePrefs, parsePrefs, rowPx,
} from "../src/code-prefs.ts";

const memory = () => {
  const m = new Map<string, string>();
  return { m, st: { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k) } };
};

test("a browser that never chose has the defaults and keeps nothing", () => {
  const { m, st } = memory();
  const p = createCodePrefs(st);
  assert.deepEqual(p.get(), CODE_DEFAULT);
  assert.equal(m.size, 0);
});

test("a choice is kept as one JSON value, read back by a new store, and choosing the defaults forgets it", () => {
  const { m, st } = memory();
  const p = createCodePrefs(st);
  let heard = 0;
  p.subscribe(() => heard++);
  p.set({ theme: "github", size: 15, wrap: true });
  assert.equal(heard, 1);
  assert.deepEqual([...m.keys()], [CODE_KEY]);
  assert.deepEqual(createCodePrefs(st).get(), { ...CODE_DEFAULT, theme: "github", size: 15, wrap: true });
  p.set(CODE_DEFAULT);
  assert.equal(m.size, 0);
  assert.equal(heard, 2);
});

test("a wrong, missing or out-of-range value takes the default or the nearest bound", () => {
  assert.deepEqual(parsePrefs("not json"), CODE_DEFAULT);
  assert.deepEqual(parsePrefs(null), CODE_DEFAULT);
  assert.deepEqual(cleanPrefs({ theme: "neon", size: "big", leading: NaN, wrap: 1, numbers: "no" }), CODE_DEFAULT);
  assert.equal(cleanPrefs({ size: 99 }).size, 20);
  assert.equal(cleanPrefs({ size: 2 }).size, 10);
  assert.equal(cleanPrefs({ leading: 1.2000000000000002 }).leading, 1.2);
  assert.equal(cleanPrefs({ leading: 5 }).leading, 2);
});

test("no storage, or storage that throws, still holds the choice for this tab", () => {
  const p = createCodePrefs(null);
  p.set({ numbers: false });
  assert.equal(p.get().numbers, false);
  const bad = createCodePrefs({ getItem: () => { throw new Error("blocked"); }, setItem: () => { throw new Error("full"); }, removeItem: () => { throw new Error("blocked"); } });
  bad.set({ size: 16 });
  assert.equal(bad.get().size, 16);
});

test("row height follows size and line height, and the default draws as the file view always did within a pixel", () => {
  assert.equal(rowPx({ size: 13, leading: 1.5 }), 20);
  assert.equal(rowPx({ size: 16, leading: 1.2 }), 19);
  assert.deepEqual(codeBoxStyle({ size: 14, leading: 1.5 }), { fontSize: "14px", lineHeight: "21px" });
});

test("every code theme paints every token in both modes, and ahto is the tokens' own colours", () => {
  assert.deepEqual(CODE_THEMES, ["ahto", ...Object.keys(PALETTES)]);
  const tags = Object.keys(TAG_COLORS);
  for (const [name, p] of Object.entries(PALETTES))
    for (const mode of ["light", "dark"] as const) {
      assert.deepEqual(Object.keys(p[mode]).sort(), [...tags].sort(), `${name} ${mode}`);
      for (const c of Object.values(p[mode])) assert.match(c, /^#[0-9a-f]{6}$/);
    }
  const css = codeThemeCss();
  for (const k of Object.keys(PALETTES)) assert.ok(css.includes(`html[data-code="${k}"]`) && css.includes(`html.dark[data-code="${k}"]`));
  assert.ok(!css.includes('data-code="ahto"'));
  // The renderer reads the theme's variable and falls back to the ahto colour.
  for (const t of tags) assert.match(TAG_COLORS[t as keyof typeof TAG_COLORS], new RegExp(`^var\\(--code-${t}, .+\\)$`));
});

test("high contrast text meets 7:1 against white and against black", () => {
  const lum = (h: string) => {
    const c = [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
  };
  const ratio = (a: string, b: string) => (Math.max(lum(a), lum(b)) + 0.05) / (Math.min(lum(a), lum(b)) + 0.05);
  for (const c of Object.values(PALETTES.contrast.light)) assert.ok(ratio(c, "#ffffff") >= 7, `${c} on white`);
  for (const c of Object.values(PALETTES.contrast.dark)) assert.ok(ratio(c, "#000000") >= 7, `${c} on black`);
});

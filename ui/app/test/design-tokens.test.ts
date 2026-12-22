// The design tokens: src/tokens.css must render to the values in docs/design-tokens.md (the table decided on
// 2026-12-22), so a drifting colour, font or copy of the mark fails CI. Written for ahto on 2026-12-22.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const read = (p: string) => readFileSync(new URL(`../${p}`, import.meta.url), "utf8");
const doc = readFileSync(new URL("../../../docs/design-tokens.md", import.meta.url), "utf8");
const tokens = read("src/tokens.css");

/** The table's rows: name -> [light, dark] for every row whose two cells are hex colours. */
function tableColours(md: string): Map<string, [string, string]> {
  const rows = new Map<string, [string, string]>();
  for (const line of md.split("\n")) {
    const c = line.split("|").map((x) => x.trim());
    if (c.length < 4) continue;
    if (/^#[0-9a-fA-F]{6}$/.test(c[2]) && /^#[0-9a-fA-F]{6}$/.test(c[3])) rows.set(c[1], [c[2].toLowerCase(), c[3].toLowerCase()]);
  }
  return rows;
}

/** The custom properties declared in the first rule whose selector is `sel`. */
function vars(css: string, sel: string): Map<string, string> {
  const m = new RegExp(`(?:^|\\n)${sel.replace(/[.]/g, "\\.")} \\{([^}]*)\\}`).exec(css);
  assert.ok(m, `no ${sel} rule in tokens.css`);
  const out = new Map<string, string>();
  for (const d of m[1].matchAll(/(--[a-z0-9-]+):\s*([^;]+);/g)) out.set(d[1], d[2].trim());
  return out;
}

const hex = (r: number, g: number, b: number) => `#${[r, g, b].map((v) => Math.round(Math.min(1, Math.max(0, v)) * 255).toString(16).padStart(2, "0")).join("")}`;
const gamma = (u: number) => (u <= 0.0031308 ? 12.92 * u : 1.055 * u ** (1 / 2.4) - 0.055);
/** An oklch() or hex colour as #rrggbb (alpha ignored: the checked tokens are opaque). */
function toHex(v: string): string {
  if (/^#[0-9a-f]{6}$/i.test(v)) return v.toLowerCase();
  const m = /^oklch\(([\d.]+) ([\d.]+) ([\d.]+)\)$/.exec(v);
  assert.ok(m, `not a colour this test reads: ${v}`);
  const [L, C, H] = [Number(m[1]), Number(m[2]), (Number(m[3]) * Math.PI) / 180];
  const a = C * Math.cos(H);
  const b = C * Math.sin(H);
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const mm = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return hex(
    gamma(4.0767416621 * l - 3.3077115913 * mm + 0.2309699292 * s),
    gamma(-1.2684380046 * l + 2.6097574011 * mm - 0.3413193965 * s),
    gamma(-0.0041960863 * l - 0.7034186147 * mm + 1.707614701 * s),
  );
}

/** The table's token names and the CSS variable that carries each. */
const CSS_VAR: Record<string, string> = {
  amber: "--brand-amber",
  "amber-ink": "--amber-ink",
  "green (live)": "--live",
  bg: "--background",
  ink: "--foreground",
  "ink-2": "--ink-2",
  "ink-3": "--muted-foreground",
  line: "--border",
  panel: "--sidebar",
};

function resolve(set: Map<string, string>, fallback: Map<string, string>, name: string): string {
  let v = set.get(name) ?? fallback.get(name);
  assert.ok(v, `${name} is not declared`);
  for (let i = 0; i < 3; i++) {
    const ref = /^var\((--[a-z0-9-]+)\)$/.exec(v);
    if (!ref) break;
    v = set.get(ref[1]) ?? fallback.get(ref[1]);
    assert.ok(v, `${ref[1]} is not declared`);
  }
  return toHex(v);
}

test("every colour of the table is rendered by tokens.css, light and dark, within 1 unit per channel", () => {
  const rows = tableColours(doc);
  const light = vars(tokens, ":root");
  const dark = vars(tokens, "html.dark");
  for (const name of Object.keys(CSS_VAR)) assert.ok(rows.has(name), `docs/design-tokens.md has no row "${name}"`);
  for (const [name, [wantL, wantD]] of rows) {
    const cssVar = CSS_VAR[name];
    if (!cssVar) continue; // a Term-only row
    for (const [scheme, set, want] of [["light", light, wantL], ["dark", dark, wantD]] as const) {
      const got = resolve(set, light, cssVar);
      const d = [1, 3, 5].map((i) => Math.abs(parseInt(got.slice(i, i + 2), 16) - parseInt(want.slice(i, i + 2), 16)));
      assert.ok(Math.max(...d) <= 1, `${name} (${cssVar}) in ${scheme} is ${got}, the table says ${want}`);
    }
  }
});

test("the fonts are self-hosted: Inter Variable for text, Geist Mono Variable for code, none loaded remotely", () => {
  assert.match(doc, /@fontsource-variable\/inter/);
  assert.match(doc, /@fontsource-variable\/geist-mono/);
  const pkg = JSON.parse(read("package.json"));
  assert.ok(pkg.dependencies["@fontsource-variable/inter"]);
  assert.ok(pkg.dependencies["@fontsource-variable/geist-mono"]);
  const css = read("src/styles.css");
  assert.match(css, /@import "@fontsource-variable\/inter\/wght\.css"/);
  assert.match(css, /@import "@fontsource-variable\/geist-mono\/wght\.css"/);
  assert.match(tokens, /--font-sans: "Inter Variable"/);
  assert.match(tokens, /--font-mono: "Geist Mono Variable"/);
  for (const f of ["index.html", "src/styles.css", "src/tokens.css", "src/markdown.css", "src/canvas.css", "src/seo.ts"]) {
    assert.doesNotMatch(read(f), /fonts\.googleapis|fonts\.gstatic|typekit|use\.fontawesome/i, `${f} loads a font remotely`);
  }
});

test("the mark is one drawing: brand.tsx reads public/favicon.svg and docs/images/logo.svg is a copy of it", () => {
  const favicon = read("public/favicon.svg");
  assert.equal(readFileSync(new URL("../../../docs/images/logo.svg", import.meta.url), "utf8"), favicon);
  const brand = read("src/brand.tsx");
  assert.match(brand, /favicon\.svg\?raw/);
  assert.doesNotMatch(brand, /M6 25|17\.5/, "brand.tsx types the drawing again");
  assert.ok([...favicon.matchAll(/<path d="([^"]+)"/g)].length >= 2, "the mark has its two strokes");
});

test("the SDK UI kit is no longer a dependency", () => {
  assert.doesNotMatch(read("package.json"), /@inorbithr\/ui/);
  assert.doesNotMatch(read("pnpm-lock.yaml"), /@inorbithr\/ui/);
});

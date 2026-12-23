// The shared part of the README pictures of ahto and its starter kit: colours, letters, boxes, the mark, and
// writing or checking the files. What a picture says stands in draw.mjs beside it.
import { existsSync, readFileSync, writeFileSync } from "node:fs";

const themes = {
  light: { ink: "#0a0a0a", faint: "#6b6b6b", line: "#dedede", card: "#fafafa", amber: "#ff9e1b", amberText: "#9a5600", red: "#b3402b", redCard: "#fbeae5", green: "#15803d" },
  dark: { ink: "#fafafa", faint: "#a3a3a3", line: "#30343b", card: "#15181d", amber: "#ff9e1b", amberText: "#ff9e1b", red: "#f28b75", redCard: "#2b1a16", green: "#4ade80" },
};
const sans = "Inter,-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif";
const mono = "ui-monospace,SFMono-Regular,'SF Mono',Menlo,Consolas,'Liberation Mono',monospace";
const safe = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

const text = (x, y, s, { size = 13, fill, weight = 400, family = sans, middle = false, space = 0 } = {}) =>
  `<text x="${x}" y="${y}" font-family="${family}" font-size="${size}" font-weight="${weight}" fill="${fill}"` +
  `${middle ? ' text-anchor="middle"' : ""}${space ? ` letter-spacing="${space}"` : ""} xml:space="preserve">${safe(s)}</text>`;
const box = (x, y, w, h, { fill = "none", stroke = "none", r = 10 } = {}) =>
  `<rect x="${x}" y="${y}" width="${w}" height="${h}" rx="${r}" fill="${fill}" stroke="${stroke}"/>`;
const line = (d, stroke) =>
  `<path d="${d}" fill="none" stroke="${stroke}" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>`;
// The mark has one drawing (docs/design-tokens.md): it is read from logo.svg, never typed again.
const logo = readFileSync(new URL("logo.svg", import.meta.url), "utf8");
const [strokes, dot] = [[...logo.matchAll(/<path d="([^"]+)"/g)].map((m) => m[1]).join(""), logo.match(/<circle ([^>]*?) fill/)[1]];
const width = logo.match(/stroke-width="([^"]+)"/)[1];
const mark = (x, y, size, c) =>
  `<g transform="translate(${x} ${y}) scale(${size / 32})"><path d="${strokes}" fill="none" stroke="${c.ink}" stroke-width="${width}" stroke-linecap="round" stroke-linejoin="round"/><circle ${dot} fill="${c.amber}"/></g>`;
const svg = (w, h, title, parts) =>
  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${w} ${h}" width="${w}" height="${h}" role="img"><title>${safe(title)}</title>\n${parts.flat(9).join("\n")}\n</svg>\n`;

// A list that hangs from a name, as in a file browser: each row is a word and what it is for.
const tree = (x, y, c, { head, rows, gap, size, column }) => [
  text(x, y + 5, head, { size, fill: c.faint, family: mono }),
  rows.map(([name, why], i) => {
    const at = y + gap * (i + 1);
    return [
      line(`M${x + 8} ${i ? at - gap - 12 : y + 18}V${at - 12}q0 12 12 12h8`, c.line),
      `<circle cx="${x + 38}" cy="${at}" r="4" fill="${c.amber}"/>`,
      text(x + 52, at + 5, name, { size, fill: c.ink, weight: 600, family: mono }),
      text(x + column, at + 5, why, { size, fill: c.faint }),
    ];
  }),
];

// Four numbered cards, in one row or two by two. A step is [title, (x, y, colours) => parts].
const cards = (steps, about) => {
  const card = (i, x, y, w, c) => [
    box(x + 0.5, y + 32.5, w - 1, 135, { fill: c.card, stroke: c.line }),
    text(x + 2, y + 16, String(i + 1), { size: 14, fill: c.amberText, weight: 600, family: mono }),
    text(x + 20, y + 16, steps[i][0], { size: 15, fill: c.ink, weight: 650 }),
    steps[i][1](x + 18, y + 62, c),
  ];
  return {
    wide: (c) => svg(960, 174, about, steps.map((_, i) => card(i, i * 243, 2, 231, c))),
    narrow: (c) => svg(480, 380, about, steps.map((_, i) => card(i, (i % 2) * 243, 2 + Math.floor(i / 2) * 200, 236, c))),
  };
};

// Writes <picture>-<size>-<theme>.svg beside this file, or with --check says which are not up to date.
const save = (pictures) => {
  let stale = 0;
  for (const [name, sizes] of Object.entries(pictures)) {
    for (const [size, draw] of Object.entries(sizes)) {
      for (const [theme, colours] of Object.entries(themes)) {
        const file = `${name}-${size}-${theme}.svg`;
        const at = new URL(file, import.meta.url);
        const now = draw(colours);
        if (process.argv[2] !== "--check") writeFileSync(at, now);
        else if (!existsSync(at) || readFileSync(at, "utf8") !== now) {
          console.log(`${file} is not what draw.mjs draws: run it again`);
          stale = 1;
        }
      }
    }
  }
  process.exit(stale);
};

export { box, cards, line, mark, mono, save, svg, text, tree };

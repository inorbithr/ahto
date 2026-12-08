// Sequence diagrams drawn from Mermaid source (RFC 0025 and ADR 0019 prerender the docs; PRD 0002 chunk "Diagrams").
//
// A docs page holds a fenced ```mermaid block, which GitHub draws too, so the Markdown reads on both. This file
// draws the small subset the docs use as inline SVG, as plain synchronous code: the same `renderMarkdown` that
// writes the app's page writes the prerendered page, so the diagram is in the HTML with no script, no headless
// browser and no library (Mermaid itself is a large runtime that needs a DOM to lay out text).
//
// Subset (mermaid.js.org sequence diagram syntax, read 2026-12-08): `sequenceDiagram`, `participant` and `actor`
// with an optional `as` label, `autonumber`, messages `->>`, `-->>`, `->`, `-->`, `-)` and `--)` between two
// different participants with a text after the colon, and `Note over A[,B]: text`. A line outside it throws a
// `DiagramError` that names the line, so a docs build fails on a diagram it cannot draw rather than shipping text.
//
// The SVG takes every colour from the app's theme tokens (`var(--foreground)` and the like) so one drawing reads
// in light and dark. Its text is real text, its `<title>` and `<desc>` are the text alternative.

export class DiagramError extends Error {}

type Dash = boolean;
type Item = { kind: "msg"; from: number; to: number; text: string; dashed: Dash; bare: boolean } | { kind: "note"; a: number; b: number; text: string };
export type Sequence = { names: string[]; items: Item[]; numbered: boolean };

const MAX_PARTICIPANTS = 12;
const MAX_ITEMS = 80;
const MAX_TEXT = 120;

const ARROW = /^(\S+?)\s*(-->>|->>|-->|->|--\)|-\))\s*(\S+?)\s*:\s*(.+)$/;

/** Source in, the participants and the steps out; throws a `DiagramError` for anything outside the subset. */
export function parseSequence(src: string): Sequence {
  const lines = src.replace(/\r\n?/g, "\n").split("\n");
  const names: string[] = [];
  const ids: string[] = [];
  const items: Item[] = [];
  let numbered = false;
  let head = false;
  const fail = (n: number, why: string): never => {
    throw new DiagramError(`line ${n + 1}: ${why}`);
  };
  const who = (id: string, n: number, label?: string): number => {
    let i = ids.indexOf(id);
    if (i < 0) {
      if (ids.length >= MAX_PARTICIPANTS) fail(n, `more than ${MAX_PARTICIPANTS} participants`);
      i = ids.push(id) - 1;
      names.push(label ?? id);
    } else if (label !== undefined) names[i] = label;
    return i;
  };
  lines.forEach((raw, n) => {
    const l = raw.trim();
    if (!l || l.startsWith("%%")) return;
    if (!head) {
      if (l !== "sequenceDiagram") fail(n, `expected "sequenceDiagram", found "${l.slice(0, 40)}"`);
      head = true;
      return;
    }
    if (l === "autonumber") {
      numbered = true;
      return;
    }
    const p = /^(?:participant|actor)\s+(\S+?)(?:\s+as\s+(.+))?$/.exec(l);
    if (p) {
      who(p[1], n, p[2]?.trim());
      return;
    }
    const note = /^Note\s+over\s+([^,:\s]+)(?:\s*,\s*([^:\s]+))?\s*:\s*(.+)$/i.exec(l);
    if (note) {
      const a = who(note[1], n);
      const b = note[2] ? who(note[2], n) : a;
      if (note[3].length > MAX_TEXT) fail(n, `text over ${MAX_TEXT} characters`);
      items.push({ kind: "note", a: Math.min(a, b), b: Math.max(a, b), text: note[3].trim() });
      return;
    }
    const m = ARROW.exec(l);
    if (!m) return fail(n, `not in the supported subset: "${l.slice(0, 60)}"`);
    const [, f, arrow, t, text] = m;
    if (f === t) fail(n, "a message to the same participant is not supported");
    if (text.length > MAX_TEXT) fail(n, `text over ${MAX_TEXT} characters`);
    if (items.length >= MAX_ITEMS) fail(n, `more than ${MAX_ITEMS} steps`);
    items.push({ kind: "msg", from: who(f, n), to: who(t, n), text: text.trim(), dashed: arrow.startsWith("--"), bare: arrow === "->" || arrow === "-->" });
  });
  if (!head) throw new DiagramError("empty diagram");
  if (names.length < 2) throw new DiagramError("a sequence diagram needs two participants");
  if (!items.length) throw new DiagramError("a sequence diagram needs a step");
  return { names, items, numbered };
}

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

// Layout, in SVG user units (one per CSS pixel at the natural size). The font is the page's own sans at 13 px; the
// width of a character is estimated, so each text gets some room to spare.
const CHAR = 7.4;
const textW = (s: string) => Math.ceil(s.length * CHAR);
const PAD = 14; // inside a participant's box, left and right
const BOX_H = 34;
const ROW = 46; // from one step to the next
const MARGIN = 10;

/** The plain sentence a screen reader gets: each step in order. */
export function describe(seq: Sequence): string {
  return seq.items
    .map((it, i) => {
      const n = seq.numbered ? `${i + 1}. ` : "";
      if (it.kind === "note") return `${n}Note: ${it.text}.`;
      return `${n}${seq.names[it.from]} to ${seq.names[it.to]}${it.dashed ? " (reply)" : ""}: ${it.text}.`;
    })
    .join(" ");
}

/** The inline SVG for a parsed sequence. `title` names it (the text alternative's first line). */
export function sequenceSvg(seq: Sequence, title: string, id = "dg"): string {
  const n = seq.names.length;
  const box = seq.names.map((s) => textW(s) + 2 * PAD);
  // The distance between neighbouring lifelines: their boxes clear each other, and a message's text fits over
  // the lifelines it spans (shared out between them).
  const gap = Array.from({ length: n - 1 }, (_, i) => Math.max(box[i] / 2 + box[i + 1] / 2 + 16, 70));
  for (const it of seq.items) {
    const [a, b] = it.kind === "msg" ? [Math.min(it.from, it.to), Math.max(it.from, it.to)] : [it.a, it.b];
    const need = textW(it.kind === "msg" && seq.numbered ? `0. ${it.text}` : it.text) + (it.kind === "msg" ? 28 : 2 * PAD + 8);
    if (b === a) continue;
    const have = gap.slice(a, b).reduce((x, y) => x + y, 0);
    if (have < need) for (let k = a; k < b; k++) gap[k] += (need - have) / (b - a);
  }
  const x: number[] = [MARGIN + box[0] / 2];
  gap.forEach((g, i) => x.push(x[i] + g));
  // A note on one participant needs its own width around the lifeline.
  let width = x[n - 1] + box[n - 1] / 2 + MARGIN;
  for (const it of seq.items) if (it.kind === "note" && it.a === it.b) width = Math.max(width, x[it.a] + textW(it.text) / 2 + PAD + MARGIN);
  const left = Math.min(0, ...seq.items.map((it) => (it.kind === "note" && it.a === it.b ? x[it.a] - textW(it.text) / 2 - PAD - MARGIN : 0)));
  const shift = -left;
  const top = MARGIN;
  const bodyTop = top + BOX_H;
  const height = bodyTop + seq.items.length * ROW + 24 + BOX_H + MARGIN;
  const bottom = height - MARGIN - BOX_H;
  const W = Math.ceil(width + shift);
  const parts: string[] = [];
  parts.push(`<defs><marker id="${id}-a" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse"><path d="M0 1L10 5L0 9z" class="dg-head"/></marker></defs>`);
  // Lifelines first, so boxes and arrows sit over them.
  for (let i = 0; i < n; i++) parts.push(`<line class="dg-life" x1="${x[i] + shift}" y1="${bodyTop}" x2="${x[i] + shift}" y2="${bottom}"/>`);
  const boxAt = (i: number, y: number) =>
    `<g><rect class="dg-box" x="${x[i] + shift - box[i] / 2}" y="${y}" width="${box[i]}" height="${BOX_H}" rx="7"/><text class="dg-name" x="${x[i] + shift}" y="${y + BOX_H / 2}">${esc(seq.names[i])}</text></g>`;
  for (let i = 0; i < n; i++) parts.push(boxAt(i, top), boxAt(i, bottom));
  seq.items.forEach((it, k) => {
    const y = bodyTop + 14 + k * ROW + ROW / 2;
    if (it.kind === "note") {
      const w = Math.max(x[it.b] - x[it.a] + 2 * PAD + 8, textW(it.text) + 2 * PAD);
      const cx = (x[it.a] + x[it.b]) / 2 + shift;
      parts.push(`<g><rect class="dg-note" x="${cx - w / 2}" y="${y - 15}" width="${w}" height="30" rx="5"/><text class="dg-text" x="${cx}" y="${y}">${esc(it.text)}</text></g>`);
      return;
    }
    const x1 = x[it.from] + shift;
    const x2 = x[it.to] + shift;
    const dir = x2 > x1 ? 1 : -1;
    const label = (seq.numbered ? `${k + 1}. ` : "") + it.text;
    parts.push(
      `<g><text class="dg-msg" x="${(x1 + x2) / 2}" y="${y - 10}">${esc(label)}</text><line class="dg-line${it.dashed ? " dg-dash" : ""}" x1="${x1}" y1="${y}" x2="${x2 - dir * 1}" y2="${y}"${it.bare ? "" : ` marker-end="url(#${id}-a)"`}/></g>`,
    );
  });
  return (
    `<svg class="md-diagram-svg" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${Math.ceil(height)}" width="${W}" style="min-width:${Math.round(W * 0.72)}px" role="img" aria-labelledby="${id}-t ${id}-d">` +
    `<title id="${id}-t">${esc(title)}</title><desc id="${id}-d">${esc(describe(seq))}</desc>${parts.join("")}</svg>`
  );
}

/** A Mermaid fence as a figure, or null when it is not a sequence diagram; throws a `DiagramError` when it is one
 *  that cannot be drawn. */
export function mermaidFigure(text: string): string | null {
  const first = text.split("\n").map((l) => l.trim()).find((l) => l && !l.startsWith("%%"));
  if (first !== "sequenceDiagram") return null;
  const seq = parseSequence(text);
  const title = `Sequence diagram: ${seq.names.join(", ")}`;
  // Ids in one page must differ between diagrams, so they come from the source (FNV-1a).
  let h = 2166136261;
  for (let i = 0; i < text.length; i++) h = Math.imul(h ^ text.charCodeAt(i), 16777619);
  return `<figure class="md-diagram">${sequenceSvg(seq, title, `dg${(h >>> 0).toString(36)}`)}</figure>`;
}

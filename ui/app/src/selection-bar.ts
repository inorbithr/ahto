// The code view's selection toolbar (study 0025, step 3): select lines and a bar offers who wrote them
// (Blame), why (the newest commit and its review), the enclosing symbol's history and its callers and tests,
// and a link pinned to the commit. This is the logic without React: which lines a selection covers, which
// symbol encloses them (the lake's `symbols` table, one RunQuery per blob, kept for the session because a blob
// never changes), and the rows symbol_history answers.
// Written for ahto on 2026-11-29.
import type { Lines } from "./code-route.ts";
import { formatCode } from "./code-route.ts";
import type { Cell } from "./functions.ts";
import { HEX } from "./name-card.ts";
import { runQuery, sharedRead } from "./source.ts";

/** A definition's lines in a blob, 1-based and inclusive. */
export type Span = { name: string; kind: string; container: string; from: number; to: number };

/** The SQL for a blob's definitions and their lines. Throws on a blob that is not an object id, so nothing but
 *  hex ever reaches the SQL. */
export function spansSql(blob: string): string {
  if (!HEX.test(blob)) throw new Error(`not a blob id: ${blob}`);
  return `select name, kind, coalesce(container, '') as container, start_line, end_line from symbols where blob_oid = '${blob}' and name <> '' order by start_line, end_line desc`;
}

/** Rows of `spansSql` as spans; a row that is not one is skipped. */
export function spansOf(rows: unknown[][]): Span[] {
  const out: Span[] = [];
  for (const r of rows) {
    const [name, kind, container, from, to] = r;
    const a = Number(from);
    const b = Number(to);
    if (typeof name !== "string" || !name || !Number.isFinite(a) || !Number.isFinite(b) || a < 1 || b < a) continue;
    out.push({ name, kind: typeof kind === "string" ? kind : "", container: typeof container === "string" ? container : "", from: a, to: b });
  }
  return out;
}

const spans = new Map<string, Promise<Span[]>>();

/** The definitions of `blob`, kept per blob; a failed read is not kept. */
export function loadSpans(blob: string): Promise<Span[]> {
  return sharedRead(spans, blob, () =>
    Promise.resolve()
      .then(() => runQuery(spansSql(blob), 20000))
      .then((r) => spansOf(r.rows as unknown[][])),
  );
}

/** Kinds that a history or a caller list is about; a field or a local variable is not. */
const HAS_HISTORY = new Set(["function", "method", "struct", "type", "interface", "class", "enum", "trait", "impl", "module", "constant", "interface_method"]);

/** The narrowest definition that covers all of `lines`, among the kinds with a history; null when none does. */
export function enclosing(all: Span[], lines: Lines): Span | null {
  let best: Span | null = null;
  for (const s of all) {
    if (!HAS_HISTORY.has(s.kind) || s.from > lines.from || s.to < lines.to) continue;
    if (!best || s.to - s.from < best.to - best.from) best = s;
  }
  return best;
}

/** The address of `lines` in `path` pinned to `commit`, so it shows the same lines after the branch moves.
 *  `base` is the page's origin and path (`location.origin + location.pathname`). */
export const pinnedLink = (base: string, repo: string, commit: string, path: string, lines: Lines) =>
  base + formatCode({ view: "blob", repo, ref: commit, path, lines });

/** The lines a selection covers, from the line numbers of its two ends in either order; null when an end is
 *  outside the code. */
export function selectedLines(a: number | null, b: number | null): Lines | null {
  if (a === null || b === null || !Number.isFinite(a) || !Number.isFinite(b) || a < 1 || b < 1) return null;
  return { from: Math.min(a, b), to: Math.max(a, b) };
}

/** One change to a symbol, as symbol_history answers it; names only. */
export type Change = { commit: string; time: number; author: string; subject: string; path: string; change: string };

/** symbol_history's rows by their column names; a row without a commit is skipped. */
export function historyOf(columns: string[], rows: Cell[][]): Change[] {
  const at = (r: Cell[], c: string) => {
    const i = columns.indexOf(c);
    return i < 0 ? "" : (r[i] ?? "");
  };
  return rows
    .map((r) => ({
      commit: at(r, "commit_oid"),
      time: Number(at(r, "time")) * 1000 || 0,
      author: at(r, "author"),
      subject: at(r, "subject"),
      path: at(r, "path"),
      change: at(r, "change"),
    }))
    .filter((c) => c.commit);
}

/** What a change did, in a person's words. */
export const changeText = (c: string) =>
  ({ added: "Added", removed: "Removed", signature: "Signature changed", body: "Body changed", moved: "Moved", touched: "Touched" })[c] ?? c;

/** The last `limit` changes to `s` in `path` at `commit`, newest first. */
export async function loadHistory(repo: string, commit: string, path: string, s: Span, limit = 20, signal?: AbortSignal): Promise<Change[]> {
  const args: Record<string, string> = { name: s.name, path, limit: String(limit) };
  if (s.container) args.container = s.container;
  // functions.ts (and the function protobuf it reads) loads with the first symbol history, not with the entry.
  const { batchTable, callFunction } = await import("./functions.ts");
  const r = await callFunction("symbol_history", { repository: repo, commit, args }, signal);
  if (r.error) throw new Error(r.error.message || r.error.code || "symbol_history failed");
  const t = batchTable(r.rows);
  return historyOf(t.columns, t.rows);
}

/** Forget the kept spans; for tests. */
export function clearSelectionBar() {
  spans.clear();
}

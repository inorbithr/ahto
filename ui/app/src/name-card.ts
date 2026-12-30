// The code view's name card (study 0025, step 2): which names in a file can be hovered, and what the card says
// about one. Where the names are comes from the lake's symbol tables in one RunQuery per file (they are keyed
// by blob, so the answer never changes and is kept for the session); what the card says comes from the
// explain_symbol function, kept per commit, path and name.
// Written for ahto on 2026-11-28.
import { ApiError } from "./api.ts";
import { getFile, getText, runQuery, sharedRead } from "./source.ts";

/** A name the pointer can rest on: a definition, a reference or a call, placed on its line in UTF-16 columns. */
export type Target = {
  what: "def" | "ref" | "call";
  name: string;
  /** The line, 1-based, and the name's columns on it, [from, to). */
  line: number;
  from: number;
  to: number;
  /** The definition's kind (function, method, type…); empty for a use. */
  kind: string;
  /** What explain_symbol is asked: the definition's container and path when known, else the name alone. */
  container: string;
  path: string;
  /** Where a use comes from ("runtime", "../source.ts#getFile"), and how the parser resolved it. */
  from_import: string;
  resolution: string;
};

export const HEX = /^[0-9a-f]{40}([0-9a-f]{24})?$/;

/** The SQL for a blob's names: definitions by their name, references and calls by their whole span. */
export function targetsSql(blob: string): string {
  if (!HEX.test(blob)) throw new Error(`not a blob id: ${blob}`);
  return [
    `select 'def' k, idx, kind, name, container, null q, null ip, null res, null t, name_start_byte s, name_start_byte + strlen(name) e from symbols where blob_oid = '${blob}' and name <> ''`,
    `select 'ref', idx, kind, name, null, qualifier, import_path, resolution, target_symbol_idx, start_byte, end_byte from symbol_refs where blob_oid = '${blob}'`,
    `select 'call', idx, null, callee, null, qualifier, import_path, resolution, target_symbol_idx, start_byte, end_byte from calls where blob_oid = '${blob}'`,
  ].join(" union all ");
}

type Row = [string, number, string | null, string, string | null, string | null, string | null, string | null, number | null, number, number];

/** UTF-16 offsets of UTF-8 byte offsets into `text`, for every offset in `bytes`. */
export function utf16Offsets(text: string, bytes: number[]): Map<number, number> {
  const want = [...new Set(bytes)].sort((a, b) => a - b);
  const out = new Map<number, number>();
  let i = 0;
  let b = 0;
  let u = 0;
  for (const ch of text) {
    while (i < want.length && want[i] <= b) out.set(want[i++], u);
    if (i === want.length) return out;
    const cp = ch.codePointAt(0) ?? 0;
    b += cp < 0x80 ? 1 : cp < 0x800 ? 2 : cp < 0x10000 ? 3 : 4;
    u += ch.length;
  }
  while (i < want.length && want[i] <= b) out.set(want[i++], u);
  return out;
}

/** Where the relative import `spec` of the file `path` points: "ui/app/src/source.ts" for "../source.ts" from
 *  "ui/app/src/views/code-file.tsx". Empty when it is not relative or leaves the tree. */
export function importedPath(path: string, spec: string): string {
  if (!spec.startsWith("./") && !spec.startsWith("../")) return "";
  const at = path.split("/").slice(0, -1);
  for (const s of spec.split("/")) {
    if (s === "..") {
      if (!at.length) return "";
      at.pop();
    } else if (s !== "." && s !== "") at.push(s);
  }
  return at.join("/");
}

/** The names of `text` (the file `path`) from the symbol-table rows, placed and checked: a name whose text
 *  does not match where the row puts it is left out, and so are names the card has nothing to say about
 *  (a language's own, like `len`, and local variables). Per line, narrowest first. */
export function placeTargets(text: string, path: string, rows: Row[]): Map<number, Target[]> {
  const offsets = utf16Offsets(
    text,
    rows.flatMap((r) => [r[9], r[10]]),
  );
  const starts = [0];
  for (let i = text.indexOf("\n"); i >= 0; i = text.indexOf("\n", i + 1)) starts.push(i + 1);
  const lineOf = (u: number) => {
    let lo = 0;
    let hi = starts.length - 1;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (starts[mid] <= u) lo = mid;
      else hi = mid - 1;
    }
    return lo;
  };
  const defs = new Map<number, Row>();
  for (const r of rows) if (r[0] === "def") defs.set(r[1], r);
  const out = new Map<number, Target[]>();
  for (const r of rows) {
    const [what, , kind, name, container, q, ip, res, t, s, e] = r;
    if (!name || res === "predeclared" || (what === "ref" && res === "local")) continue;
    const us = offsets.get(s);
    const ue = offsets.get(e);
    if (us === undefined || ue === undefined) continue;
    let start = us;
    if (what !== "def") {
      const span = text.slice(us, ue);
      let at = span.indexOf(name, q ? q.length + 1 : 0);
      if (at < 0) at = span.indexOf(name);
      if (at < 0) continue;
      start = us + at;
    }
    if (text.slice(start, start + name.length) !== name) continue;
    const l = lineOf(start);
    const target: Target = {
      what: what as Target["what"],
      name,
      line: l + 1,
      from: start - starts[l],
      to: start - starts[l] + name.length,
      kind: kind && what === "def" ? kind : "",
      container: "",
      path: "",
      from_import: ip ?? "",
      resolution: res ?? "",
    };
    if (what === "def") Object.assign(target, { container: container ?? "", path });
    else if (res === "same_file" && t != null && defs.has(t)) {
      const d = defs.get(t) as Row;
      Object.assign(target, { name: d[3], container: d[4] ?? "", path });
    } else if (res === "import" && ip) {
      // A relative import names the file its definition is in ("../source.ts#getFile").
      const [file, sym] = ip.split("#", 2);
      const p = importedPath(path, file);
      // An import under another name (`import { getFile as file }`) asks for the name it was exported as.
      if (p) Object.assign(target, { path: p, name: sym || name });
    }
    const list = out.get(target.line) ?? [];
    list.push(target);
    out.set(target.line, list);
  }
  for (const list of out.values()) list.sort((a, b) => a.to - a.from - (b.to - b.from) || a.from - b.from);
  return out;
}

/** The name at column `col` of `line`, the narrowest when several hold it. */
export const targetAt = (targets: Map<number, Target[]> | null, line: number, col: number): Target | null =>
  targets?.get(line)?.find((t) => t.from <= col && col < t.to) ?? null;

const placed = new Map<string, Promise<Map<number, Target[]>>>();

/** The names of the file `path`, whose blob is `blob` and text `text`. Kept per blob; a failed read is not. */
export function loadTargets(blob: string, path: string, text: string): Promise<Map<number, Target[]>> {
  return sharedRead(placed, `${blob}\n${path}`, () =>
    runQuery(targetsSql(blob), 20000).then((r) => placeTargets(text, path, r.rows as unknown as Row[])),
  );
}

// ── The card ────────────────────────────────────────────────────────────────

export type CardLine = { path: string; line: number };
export type Caller = CardLine & { name: string; byName: boolean };
export type Change = CardLine & { author: string; commit: string; date: string; subject: string; change: string };

/** What the card shows, from explain_symbol's sections; a section it did not answer is empty. */
export type Card = {
  name: string;
  found: boolean;
  /** The package the name comes from when it is outside the repository ("runtime"); nothing is asked then. */
  external: string;
  /** True when explain_symbol was asked by name alone, so the definition it found may be another one. */
  byNameOnly: boolean;
  /** The first definition: its kind, its signature and where it is. */
  kind: string;
  signature: string;
  at: CardLine | null;
  definitions: number;
  doc: string;
  callers: Caller[];
  moreCallers: number;
  references: Caller[];
  moreReferences: number;
  tests: (CardLine & { name: string; uses: string })[];
  last: Change | null;
  owners: { name: string; changes: number }[];
};

const MORE = /^(\d+) more of (\d+)/;
const HISTORY = /^(\w+) in ([0-9a-f]+) at (\S+): (.*)$/s;

/** A card from explain_symbol's rows (section, path, line, name, detail). */
export function cardOf(name: string, rows: (string | null)[][]): Card {
  const c: Card = { name, found: true, external: "", byNameOnly: false, kind: "", signature: "", at: null, definitions: 0, doc: "", callers: [], moreCallers: 0, references: [], moreReferences: 0, tests: [], last: null, owners: [] };
  const where = (r: (string | null)[]): CardLine | null => (r[1] && r[2] ? { path: r[1], line: Number(r[2]) } : null);
  for (const r of rows) {
    const [section, , , n, detail] = r;
    const d = detail ?? "";
    switch (section) {
      case "not_found":
        c.found = false;
        break;
      case "not_read": // files of the commit are still being read
        c.found = rows.some((x) => x[0] === "definition");
        break;
      case "definition":
        if (!c.definitions++) {
          c.name = n ?? name;
          c.at = where(r);
          const m = /^(\S+)\s*(.*?)\s*\(\d+ lines?\)$/s.exec(d);
          c.kind = m ? m[1] : d.split(" ")[0];
          c.signature = m ? m[2] : "";
        }
        break;
      case "doc":
        // A doc comment wraps at the source's width: join its lines, keep its blank lines as paragraphs.
        if (!c.doc) c.doc = d.replace(/([^\n])\n(?!\n)/g, "$1 ");
        break;
      case "caller":
      case "reference": {
        const at = where(r);
        if (!at || !n) break;
        const item = { ...at, name: n, byName: /^by name/.test(d) };
        (section === "caller" ? c.callers : c.references).push(item);
        break;
      }
      case "test": {
        const at = where(r);
        if (at && n) c.tests.push({ ...at, name: n, uses: d });
        break;
      }
      case "history": {
        const m = HISTORY.exec(d);
        const at = where(r);
        if (m && at && !c.last) c.last = { ...at, author: n ?? "", change: m[1], commit: m[2], date: m[3], subject: m[4] };
        break;
      }
      case "owner": {
        const m = /^(\d+) change/.exec(d);
        if (n) c.owners.push({ name: n, changes: m ? Number(m[1]) : 0 });
        break;
      }
      case "more": {
        const m = MORE.exec(d);
        if (m && n === "caller") c.moreCallers = Number(m[1]);
        if (m && n === "reference") c.moreReferences = Number(m[1]);
        if (m && n === "definition") c.definitions = Number(m[2]);
        break;
      }
    }
  }
  // Callers resolved in the package or through an import first; those matched by name only can be wrong.
  const order = (l: Caller[]) => l.filter((x) => !x.byName).concat(l.filter((x) => x.byName));
  c.callers = order(c.callers);
  c.references = order(c.references);
  return c;
}

/** What the card asks for `t` in the file `file`: explain_symbol's arguments, or the package the name comes from
 *  when that is outside the repository, so nothing is asked (a hover on `runtime.Version` must not show some
 *  other `Version` of this repository). `module` is the repository's Go module, "" when it has none. */
export function askFor(t: Target, file: string, module: string): { args: Record<string, string> } | { external: string } {
  const args: Record<string, string> = { name: t.name, limit: "5" };
  if (t.container) args.container = t.container;
  let path = t.path;
  if (t.resolution === "import" && t.from_import && !path) {
    const spec = t.from_import.split("#", 2)[0];
    if (file.endsWith(".go")) {
      if (!module || (spec !== module && !spec.startsWith(`${module}/`))) return { external: spec };
      path = spec.slice(module.length + 1);
    } else if (/\.[cm]?[jt]sx?$/.test(file) && !spec.startsWith(".")) return { external: spec };
  }
  if (path) args.path = path;
  return { args };
}

/** The sections the card shows: history and owners are answered only when asked for. */
const CARD_SECTIONS = "definition,doc,caller,reference,test,history,owner";

const modules = new Map<string, Promise<string>>();

/** The module path go.mod declares, "" when there is none. */
export function moduleOf(gomod: string): string {
  const m = /^\s*module\s+("?)([^\s"]+)\1/m.exec(gomod);
  return m ? m[2] : "";
}

/** The Go module `repo` declares at `commit` (go.mod's `module` line), "" when it has none. Kept per commit;
 *  a failed read throws and is not kept. */
export function goModule(repo: string, commit: string): Promise<string> {
  return sharedRead(modules, `${repo}\n${commit}`, () =>
    getFile(repo, commit, "go.mod")
      .then((f) => (f.rawUrl ? getText(f.rawUrl) : ""))
      .then(moduleOf, (e: unknown) => {
        if (e instanceof ApiError && e.status === 404) return "";
        throw e;
      }),
  );
}

const cards = new Map<string, Promise<Card>>();

/** The card of `t`, a name in the file `file` of `repo` at `commit`. Kept per commit, path, name and container;
 *  an aborted or failed call is not kept, so the next hover asks again. */
export async function loadCard(repo: string, commit: string, file: string, t: Target, signal?: AbortSignal): Promise<Card> {
  const module = file.endsWith(".go") && t.resolution === "import" ? await goModule(repo, commit).catch(() => "") : "";
  const ask = askFor(t, file, module);
  if ("external" in ask) return { ...cardOf(t.name, []), found: false, external: ask.external };
  const { args } = ask;
  const key = [repo, commit, args.path ?? "", args.name, args.container ?? ""].join("\n");
  // A kept read is returned before sharedRead so this call's abort below never drops a read another hover started.
  if (cards.has(key)) return cards.get(key) as Promise<Card>;
  const p = sharedRead(cards, key, () =>
    // functions.ts (and the function protobuf it reads) loads with the first card, not with the entry.
    import("./functions.ts").then(({ batchTable, callFunction }) =>
      callFunction("explain_symbol", { repository: repo, commit, args: { ...args, section: CARD_SECTIONS } }, signal).then((r) => {
        if (r.error) throw new Error(r.error.message || r.error.code || "explain_symbol failed");
        return { ...cardOf(args.name, batchTable(r.rows).rows), byNameOnly: !args.path };
      }),
    ),
  );
  // Forgotten at once on abort, so a hover back on the name asks again rather than getting the aborted call.
  signal?.addEventListener("abort", () => cards.get(key) === p && cards.delete(key), { once: true });
  return p;
}

/** Forget the kept names and cards; for tests. */
export function clearNameCards() {
  placed.clear();
  cards.clear();
  modules.clear();
}

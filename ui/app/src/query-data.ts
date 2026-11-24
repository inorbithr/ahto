// The SQL designer's model (atlas/prd/0002-ahto-ui-code-browser.md, chunk 24; written for ahto on 2026-11-24).
// A Design is what the visual builder holds: FROM, joins, the picked columns, filters, sorts and a limit. toSql
// writes it as SQL, explain says each clause in one plain line, and parseSql reads back the SQL the builder writes
// (and simple hand edits in the same shape), so the editor and the builder stay in step; anything else is
// "edited by hand" (parseSql answers null). The schema comes from the lake itself (information_schema through
// RunQuery), never a list kept here. Pure: no React, no fetch, so node --test runs it.

export type Column = { name: string; type: string };
export type Table = { name: string; columns: Column[] };
export type Schema = Table[];

/** The lake's tables and columns, read through RunQuery. One statement, so RunQuery takes it. */
export const SCHEMA_SQL =
  "SELECT table_name, column_name, data_type FROM information_schema.columns ORDER BY table_name, ordinal_position";

/** Columns that hold a person's email, or the raw header bytes that carry it. The site never shows them. */
export const isPrivate = (column: string) => /(^|_)email$|_raw$/.test(column);

/** The schema from SCHEMA_SQL's rows, without the private columns. */
export function schemaOf(rows: readonly (readonly unknown[])[]): Schema {
  const by = new Map<string, Column[]>();
  for (const [t, c, ty] of rows) {
    if (typeof t !== "string" || typeof c !== "string" || isPrivate(c)) continue;
    const cols = by.get(t) ?? [];
    cols.push({ name: c, type: String(ty ?? "") });
    by.set(t, cols);
  }
  return [...by].map(([name, columns]) => ({ name, columns }));
}

const EMAIL = /[^\s<>()"',;:@]+@[^\s<>()"',;:@]+\.[a-z]{2,}/gi;
export const HIDDEN = "hidden";
/** A query's answer with the private columns and any email inside a text replaced, for the screen. */
export function maskRows(columns: readonly string[], rows: readonly unknown[][]): unknown[][] {
  const off = columns.map(isPrivate);
  return rows.map((r) =>
    r.map((v, i) => (off[i] && v !== null ? HIDDEN : typeof v === "string" ? v.replace(EMAIL, "[email hidden]") : v)),
  );
}

/** What kind of value a column holds, for the operators and the literals. */
export type Kind = "number" | "bool" | "time" | "text";
export function kindOf(c: Column): Kind {
  const t = c.type.toUpperCase();
  // The lake keeps times as Unix seconds in BIGINT columns named *_ts.
  if (/_ts$/.test(c.name) && /INT/.test(t)) return "time";
  if (/INT|DOUBLE|FLOAT|DECIMAL|REAL|NUMERIC|HUGEINT/.test(t)) return "number";
  if (t === "BOOLEAN") return "bool";
  return "text";
}

export const AGGS = ["", "count", "count_distinct", "sum", "avg", "min", "max"] as const;
export type Agg = (typeof AGGS)[number];
export const AGG_TEXT: Record<Agg, string> = {
  "": "the value",
  count: "count",
  count_distinct: "distinct count",
  sum: "sum",
  avg: "average",
  min: "smallest",
  max: "largest",
};
/** How a time column is cut: the strftime pattern, so the answer reads as text that sorts. */
export const GRAINS = {
  year: "%Y",
  month: "%Y-%m",
  day: "%Y-%m-%d",
  hour: "%Y-%m-%d %H:00",
  hour_of_day: "%H",
  weekday: "%w %a",
} as const;
export type Grain = "" | keyof typeof GRAINS;
export const GRAIN_TEXT: Record<Exclude<Grain, "">, string> = {
  year: "year",
  month: "month",
  day: "day",
  hour: "hour",
  hour_of_day: "hour of the day",
  weekday: "day of the week",
};

export type Pick = { table: string; column: string; agg: Agg; grain: Grain; as?: string };
export const OPS = ["=", "!=", ">", ">=", "<", "<=", "contains", "starts with", "is empty", "is set"] as const;
export type Op = (typeof OPS)[number];
export const OP_TEXT: Record<Op, string> = {
  "=": "is",
  "!=": "is not",
  ">": "is more than",
  ">=": "is at least",
  "<": "is less than",
  "<=": "is at most",
  contains: "contains",
  "starts with": "starts with",
  "is empty": "is empty",
  "is set": "is set",
};
export type Filter = { table: string; column: string; op: Op; value: string };
export type Join = { table: string; left: { table: string; column: string }; column: string; outer: boolean };
export type Sort = { key: string; desc: boolean };
export type Design = { from: string; joins: Join[]; picks: Pick[]; filters: Filter[]; sorts: Sort[]; limit: number };

export const EMPTY: Readonly<Design> = { from: "", joins: [], picks: [], filters: [], sorts: [], limit: 100 };

/** The operators that make sense for a column kind. */
export function opsFor(k: Kind): Op[] {
  if (k === "bool") return ["=", "!=", "is empty", "is set"];
  if (k === "text") return ["=", "!=", "contains", "starts with", "is empty", "is set"];
  return ["=", "!=", ">", ">=", "<", "<=", "is empty", "is set"];
}

export const tablesOf = (d: Design) => (d.from ? [d.from, ...d.joins.map((j) => j.table)] : []);
export const columnOf = (s: Schema, table: string, column: string) =>
  s.find((t) => t.name === table)?.columns.find((c) => c.name === column);

// ── names ───────────────────────────────────────────────────────────────────

const RESERVED = new Set(
  "all and as asc by case cast desc distinct else end from group having in is join left like ilike limit not null on or order select then true false when where with union".split(" "),
);
/** An identifier as SQL: bare when it is a plain lower-case word, quoted otherwise. */
export const ident = (s: string) => (/^[a-z_][a-z0-9_]*$/.test(s) && !RESERVED.has(s) ? s : `"${s.replace(/"/g, '""')}"`);
const lit = (s: string) => `'${s.replace(/'/g, "''")}'`;

/** The name a pick has in the answer (its alias, or the column). Unique within the design. */
export function outputNames(d: Design): string[] {
  const seen = new Map<string, number>();
  return d.picks.map((p) => {
    let n = p.as?.trim() || autoName(p, d);
    const k = seen.get(n) ?? 0;
    seen.set(n, k + 1);
    if (k) n = `${n}_${k + 1}`;
    return n;
  });
}
function autoName(p: Pick, d: Design): string {
  if (p.grain) return p.grain;
  if (p.agg === "count" && p.column === "*") return "count";
  if (p.agg === "count_distinct") return `distinct_${p.column}`;
  if (p.agg) return `${p.agg}_${p.column}`;
  // The same column name from two tables: say which.
  const twin = d.picks.some((q) => q !== p && !q.agg && !q.grain && q.column === p.column && q.table !== p.table);
  return twin ? `${p.table}_${p.column}` : p.column;
}

/** Whether the design needs a GROUP BY: an aggregate beside plain columns. */
export const hasAgg = (d: Design) => d.picks.some((p) => p.agg);
/** The picks that become GROUP BY keys. */
export const groupKeys = (d: Design) => (hasAgg(d) ? d.picks.filter((p) => !p.agg) : []);

// ── SQL ─────────────────────────────────────────────────────────────────────

const qualify = (d: Design) => d.joins.length > 0;
const ref = (d: Design, table: string, column: string) => (qualify(d) ? `${ident(table)}.${ident(column)}` : ident(column));

function pickExpr(d: Design, p: Pick): string {
  if (p.column === "*") return "count(*)";
  const r = ref(d, p.table, p.column);
  if (p.grain) return `strftime(to_timestamp(${r}), ${lit(GRAINS[p.grain])})`;
  if (p.agg === "count_distinct") return `count(DISTINCT ${r})`;
  if (p.agg) return `${p.agg}(${r})`;
  return r;
}

function filterSql(d: Design, s: Schema, f: Filter): string {
  const r = ref(d, f.table, f.column);
  const c = columnOf(s, f.table, f.column);
  const k = c ? kindOf(c) : "text";
  if (f.op === "is empty") return `${r} IS NULL`;
  if (f.op === "is set") return `${r} IS NOT NULL`;
  const v = f.value.trim();
  if (f.op === "contains" || f.op === "starts with") {
    const esc = /[%_\\]/.test(v);
    const body = v.replace(/[%_\\]/g, (m) => `\\${m}`);
    const pat = f.op === "contains" ? `%${body}%` : `${body}%`;
    return `${r} ILIKE ${lit(pat)}${esc ? ` ESCAPE '\\'` : ""}`;
  }
  const op = f.op === "!=" ? "<>" : f.op;
  if (k === "time" && /^\d{4}-\d{2}-\d{2}$/.test(v)) return `to_timestamp(${r}) ${op} DATE ${lit(v)}`;
  if ((k === "number" || k === "time") && /^-?\d+(\.\d+)?$/.test(v)) return `${r} ${op} ${v}`;
  if (k === "bool" && /^(true|false)$/i.test(v)) return `${r} ${op} ${v.toLowerCase()}`;
  return `${r} ${op} ${lit(v)}`;
}

/** The design as SQL, one clause per line. Empty when there is nothing to read from. */
export function toSql(d: Design, s: Schema): string {
  if (!d.from) return "";
  const names = outputNames(d);
  const cols = d.picks.length
    ? d.picks.map((p, i) => {
        const e = pickExpr(d, p);
        const bare = !p.agg && !p.grain && names[i] === p.column;
        return bare ? e : `${e} AS ${ident(names[i])}`;
      })
    : ["*"];
  const lines = [`SELECT ${cols.join(",\n       ")}`, `FROM ${ident(d.from)}`];
  for (const j of d.joins)
    lines.push(
      `${j.outer ? "LEFT JOIN" : "JOIN"} ${ident(j.table)} ON ${ident(j.left.table)}.${ident(j.left.column)} = ${ident(j.table)}.${ident(j.column)}`,
    );
  // A filter still waiting for its value is left out until it has one.
  const filters = d.filters.filter(filterReady);
  if (filters.length) lines.push(`WHERE ${filters.map((f) => filterSql(d, s, f)).join("\n  AND ")}`);
  const keys = groupKeys(d);
  if (keys.length) lines.push(`GROUP BY ${keys.map((p) => pickExpr(d, p)).join(", ")}`);
  const sorts = d.sorts.filter((o) => names.includes(o.key));
  if (sorts.length)
    lines.push(
      `ORDER BY ${sorts
        .map((o) => {
          const p = d.picks[names.indexOf(o.key)];
          // A plain column sorts by its expression, so a joined name never reads as ambiguous.
          const e = !p.agg && !p.grain ? pickExpr(d, p) : ident(o.key);
          return `${e}${o.desc ? " DESC" : ""}`;
        })
        .join(", ")}`,
    );
  if (d.limit > 0) lines.push(`LIMIT ${d.limit}`);
  return lines.join("\n");
}

// ── plain words ─────────────────────────────────────────────────────────────

export type Line = { clause: string; text: string };
const and = (xs: string[]) => (xs.length < 2 ? xs.join("") : `${xs.slice(0, -1).join(", ")} and ${xs[xs.length - 1]}`);

function pickWords(p: Pick): string {
  if (p.column === "*") return "the number of rows";
  if (p.grain) return `the ${GRAIN_TEXT[p.grain]} of ${p.column}`;
  if (p.agg === "count") return `how many rows have ${p.column}`;
  if (p.agg === "count_distinct") return `how many different ${p.column} there are`;
  if (p.agg) return `the ${AGG_TEXT[p.agg]} ${p.column}`;
  return p.column;
}
function filterWords(f: Filter): string {
  if (f.op === "is empty" || f.op === "is set") return `${f.column} ${f.op}`;
  return `${f.column} ${OP_TEXT[f.op]} ${f.value.trim() || "…"}`;
}

/** Each clause of the design in one plain sentence, for people learning SQL. */
export function explain(d: Design): Line[] {
  if (!d.from) return [];
  const out: Line[] = [];
  out.push({ clause: "SELECT", text: d.picks.length ? `Show ${and(d.picks.map(pickWords))}.` : "Show every column." });
  out.push({ clause: "FROM", text: `Read the rows of ${d.from}.` });
  for (const j of d.joins)
    out.push({
      clause: j.outer ? "LEFT JOIN" : "JOIN",
      text: `Match each row with the ${j.table} row whose ${j.column} equals ${j.left.table}.${j.left.column}${j.outer ? ", keeping rows with no match" : ""}.`,
    });
  if (d.filters.length) out.push({ clause: "WHERE", text: `Keep only the rows where ${and(d.filters.map(filterWords))}.` });
  const keys = groupKeys(d);
  if (keys.length)
    out.push({ clause: "GROUP BY", text: `Put rows with the same ${and(keys.map((k) => pickWords(k).replace(/^the /, "")))} together: one answer row per group.` });
  else if (hasAgg(d)) out.push({ clause: "", text: "No grouping, so all the rows fold into one answer row." });
  const names = outputNames(d);
  const sorts = d.sorts.filter((o) => names.includes(o.key));
  if (sorts.length)
    out.push({ clause: "ORDER BY", text: `Sort by ${and(sorts.map((o) => `${o.key}, ${o.desc ? "largest first" : "smallest first"}`))}.` });
  if (d.limit > 0) out.push({ clause: "LIMIT", text: `Stop after ${d.limit} ${d.limit === 1 ? "row" : "rows"}.` });
  return out;
}

// ── joins ───────────────────────────────────────────────────────────────────

/** Whether a column can join two tables: an id or a path both tables share by name. */
const keyLike = (c: string) => /(_oid|_id)$|^path$/.test(c);

/** The ways `table` can join the tables already in the design: each shared key column. */
export function joinsFor(s: Schema, d: Design, table: string): Join[] {
  const t = s.find((x) => x.name === table);
  if (!t) return [];
  const out: Join[] = [];
  for (const have of tablesOf(d)) {
    const h = s.find((x) => x.name === have);
    if (!h || have === table) continue;
    for (const c of t.columns)
      if (keyLike(c.name) && h.columns.some((x) => x.name === c.name))
        out.push({ table, left: { table: have, column: c.name }, column: c.name, outer: false });
  }
  // The commit id first: it is the key most questions mean.
  return out.sort((a, b) => Number(b.column === "commit_oid") - Number(a.column === "commit_oid"));
}

/** Add `table` to the design: as FROM when empty, otherwise joined on its first shared key. Null when no key fits. */
export function withTable(s: Schema, d: Design, table: string): Design | null {
  if (!d.from) return { ...d, from: table };
  if (tablesOf(d).includes(table)) return d;
  const j = joinsFor(s, d, table)[0];
  return j ? { ...d, joins: [...d.joins, j] } : null;
}

/** Drop a table from the design, with everything that read from it. Dropping FROM clears the design. */
export function withoutTable(d: Design, table: string): Design {
  if (table === d.from) return { ...EMPTY, limit: d.limit };
  const gone = new Set([table]);
  // A join that leaned on the dropped table goes too.
  let joins = d.joins;
  for (let changed = true; changed; ) {
    changed = false;
    joins = joins.filter((j) => {
      const keep = !gone.has(j.table) && !gone.has(j.left.table);
      if (!keep && !gone.has(j.table)) {
        gone.add(j.table);
        changed = true;
      }
      return keep;
    });
  }
  const picks = d.picks.filter((p) => !gone.has(p.table));
  const next = { ...d, joins, picks, filters: d.filters.filter((f) => !gone.has(f.table)) };
  const names = outputNames(next);
  return { ...next, sorts: d.sorts.filter((o) => names.includes(o.key)) };
}

// ── dropping a column on a clause ───────────────────────────────────────────

/** A column of one table, as the schema sidebar drags it. */
export type Ref = { table: string; column: string };
const plainAt = (d: Design, r: Ref) => d.picks.findIndex((p) => p.table === r.table && p.column === r.column && !p.agg && !p.grain);

/** Show `r` (SELECT), adding its table first. Null when its table shares no key with the design. */
export function withPick(s: Schema, d: Design, r: Ref): Design | null {
  const w = withTable(s, d, r.table);
  if (!w || !columnOf(s, r.table, r.column)) return null;
  return plainAt(w, r) >= 0 ? w : { ...w, picks: [...w.picks, { table: r.table, column: r.column, agg: "", grain: "" }] };
}

/** Filter on `r` (WHERE) with the operator its kind most often wants; the value is left to fill in. */
export function withFilter(s: Schema, d: Design, r: Ref): Design | null {
  const w = withTable(s, d, r.table);
  const c = columnOf(s, r.table, r.column);
  if (!w || !c) return null;
  const k = kindOf(c);
  const f: Filter = { table: r.table, column: r.column, op: k === "text" ? "contains" : k === "bool" ? "=" : ">=", value: k === "bool" ? "true" : "" };
  return { ...w, filters: [...w.filters, f] };
}

/** Group by `r` (GROUP BY): a key column (a time cut to the month), and a row count when nothing is counted yet. */
export function withGroup(s: Schema, d: Design, r: Ref): Design | null {
  const w = withTable(s, d, r.table);
  const c = columnOf(s, r.table, r.column);
  if (!w || !c) return null;
  const grain: Grain = kindOf(c) === "time" ? "month" : "";
  const have = w.picks.some((p) => p.table === r.table && p.column === r.column && !p.agg && p.grain === grain);
  const picks = have ? [...w.picks] : [...w.picks, { table: r.table, column: r.column, agg: "" as Agg, grain }];
  if (!picks.some((p) => p.agg)) picks.push({ table: "", column: "*", agg: "count", grain: "", as: "rows" });
  return { ...w, picks };
}

/** Sort by `r` (ORDER BY), showing it when it is not shown yet. */
export function withSort(s: Schema, d: Design, r: Ref): Design | null {
  const w = withPick(s, d, r);
  if (!w) return null;
  const key = outputNames(w)[plainAt(w, r)];
  return w.sorts.some((o) => o.key === key) ? w : { ...w, sorts: [...w.sorts, { key, desc: false }] };
}

/** Whether a filter says enough to become SQL: a value, unless its operator needs none. */
export const filterReady = (f: Filter) => f.op === "is empty" || f.op === "is set" || f.value.trim() !== "";

// ── reading SQL back ────────────────────────────────────────────────────────

type Tok = { k: "id" | "qid" | "str" | "num" | "op"; v: string };

function lex(sql: string): Tok[] | null {
  const out: Tok[] = [];
  let i = 0;
  while (i < sql.length) {
    const c = sql[i];
    if (/\s/.test(c)) {
      i++;
      continue;
    }
    if (c === "-" && sql[i + 1] === "-") {
      while (i < sql.length && sql[i] !== "\n") i++;
      continue;
    }
    if (c === "'" || c === '"') {
      let v = "";
      i++;
      for (;;) {
        if (i >= sql.length) return null;
        if (sql[i] === c) {
          if (sql[i + 1] === c) {
            v += c;
            i += 2;
            continue;
          }
          i++;
          break;
        }
        v += sql[i++];
      }
      out.push({ k: c === "'" ? "str" : "qid", v });
      continue;
    }
    const m = /^(?:[A-Za-z_][A-Za-z0-9_]*|-?\d+(?:\.\d+)?|<>|!=|>=|<=|[=<>(),.*;])/.exec(sql.slice(i));
    if (!m) return null;
    const v = m[0];
    out.push({ k: /^[A-Za-z_]/.test(v) ? "id" : /^-?\d/.test(v) ? "num" : "op", v });
    i += v.length;
  }
  if (out.length && out[out.length - 1].v === ";") out.pop();
  return out;
}

class Reader {
  i = 0;
  readonly t: Tok[];
  constructor(t: Tok[]) {
    this.t = t;
  }
  peek(o = 0) {
    return this.t[this.i + o];
  }
  /** The next token is this keyword (case-insensitive bare word). */
  is(word: string, o = 0) {
    const x = this.peek(o);
    return !!x && x.k === "id" && x.v.toLowerCase() === word;
  }
  eat(word: string) {
    if (!this.is(word)) return false;
    this.i++;
    return true;
  }
  op(v: string) {
    const x = this.peek();
    if (!x || x.k !== "op" || x.v !== v) return false;
    this.i++;
    return true;
  }
  name(): string | null {
    const x = this.peek();
    if (!x || (x.k !== "id" && x.k !== "qid")) return null;
    if (x.k === "id" && RESERVED.has(x.v.toLowerCase())) return null;
    this.i++;
    return x.k === "id" ? x.v.toLowerCase() : x.v;
  }
  str(): string | null {
    const x = this.peek();
    if (!x || x.k !== "str") return null;
    this.i++;
    return x.v;
  }
  done() {
    return this.i >= this.t.length;
  }
}

/**
 * Read SQL back into a design. Answers null for anything the builder cannot show (OR, HAVING, sub-queries, a
 * GROUP BY that is not the plain columns, an unknown table or column), so the editor says "edited by hand".
 */
export function parseSql(sql: string, s: Schema): Design | null {
  const toks = lex(sql);
  if (!toks || !toks.length) return null;
  const r = new Reader(toks);
  if (!r.eat("select")) return null;

  // The select list is read as raw tokens first: its names resolve once FROM and the joins are known.
  const start = r.i;
  let depth = 0;
  while (!r.done() && !(depth === 0 && r.is("from"))) {
    const x = r.peek()!;
    if (x.k === "op" && x.v === "(") depth++;
    if (x.k === "op" && x.v === ")") depth--;
    r.i++;
  }
  const selectToks = toks.slice(start, r.i);
  if (!r.eat("from")) return null;
  const from = r.name();
  if (!from || !s.some((t) => t.name === from)) return null;
  const d: Design = { from, joins: [], picks: [], filters: [], sorts: [], limit: 0 };

  const resolve = (table: string | null, column: string): Ref | null => {
    const tables = tablesOf(d);
    if (table) return tables.includes(table) && columnOf(s, table, column) ? { table, column } : null;
    const t = tables.find((x) => columnOf(s, x, column));
    return t ? { table: t, column } : null;
  };
  const readRef = (rr: Reader): Ref | null => {
    const a = rr.name();
    if (!a) return null;
    if (rr.op(".")) {
      const b = rr.name();
      return b ? resolve(a, b) : null;
    }
    return resolve(null, a);
  };

  for (;;) {
    let outer = false;
    if (r.is("left")) {
      r.i++;
      r.eat("outer");
      outer = true;
    } else r.eat("inner");
    if (!r.eat("join")) {
      if (outer) return null;
      break;
    }
    const table = r.name();
    if (!table || !s.some((t) => t.name === table) || tablesOf(d).includes(table)) return null;
    if (!r.eat("on")) return null;
    const known = tablesOf(d);
    d.joins.push({ table, left: { table: "", column: "" }, column: "", outer });
    const a = readRef(r);
    if (!a || !r.op("=")) return null;
    const b = readRef(r);
    if (!b) return null;
    const [mine, other] = a.table === table ? [a, b] : [b, a];
    if (mine.table !== table || !known.includes(other.table)) return null;
    d.joins[d.joins.length - 1] = { table, left: other, column: mine.column, outer };
  }

  // The select list.
  if (!(selectToks.length === 1 && selectToks[0].v === "*")) {
    const sr = new Reader(selectToks);
    for (;;) {
      const p = readPick(sr, readRef);
      if (!p) return null;
      if (sr.eat("as")) {
        const n = sr.name();
        if (!n) return null;
        p.as = n;
      }
      d.picks.push(p);
      if (sr.done()) break;
      if (!sr.op(",")) return null;
    }
    // An alias that is just what the builder would call it stays implicit.
    const auto = outputNames({ ...d, picks: d.picks.map((p) => ({ ...p, as: undefined })) });
    d.picks.forEach((p, i) => {
      if (p.as === auto[i]) delete p.as;
    });
  }

  if (r.eat("where")) {
    for (;;) {
      const f = readFilter(r, readRef, s);
      if (!f) return null;
      d.filters.push(f);
      if (!r.eat("and")) break;
    }
  }

  if (r.eat("group")) {
    if (!r.eat("by")) return null;
    const keys: Pick[] = [];
    for (;;) {
      const p = readPick(r, readRef);
      if (!p || p.agg) return null;
      keys.push(p);
      if (!r.op(",")) break;
    }
    const want = groupKeys(d);
    const same = (a: Pick, b: Pick) => a.table === b.table && a.column === b.column && a.grain === b.grain;
    if (keys.length !== want.length || !keys.every((k) => want.some((w) => same(k, w)))) return null;
  } else if (groupKeys(d).length) return null;

  if (r.eat("order")) {
    if (!r.eat("by")) return null;
    const names = outputNames(d);
    for (;;) {
      const at = r.i;
      let key: string | null = null;
      const p = readPick(r, readRef);
      if (p) {
        const i = d.picks.findIndex((q) => q.table === p.table && q.column === p.column && q.agg === p.agg && q.grain === p.grain);
        if (i >= 0) key = names[i];
      }
      if (!key) {
        r.i = at;
        const n = r.name();
        if (n && names.includes(n)) key = n;
      }
      if (!key) return null;
      const desc = r.eat("desc");
      if (!desc) r.eat("asc");
      d.sorts.push({ key, desc });
      if (!r.op(",")) break;
    }
  }

  if (r.eat("limit")) {
    const n = r.peek();
    if (!n || n.k !== "num" || !/^\d+$/.test(n.v)) return null;
    d.limit = Number(n.v);
    r.i++;
  }
  return r.done() ? d : null;
}

function readPick(r: Reader, readRef: (r: Reader) => Ref | null): Pick | null {
  const fn = r.peek();
  if (fn && fn.k === "id" && r.peek(1)?.v === "(") {
    const name = fn.v.toLowerCase();
    if (name === "strftime") {
      r.i += 2;
      if (!r.eat("to_timestamp") || !r.op("(")) return null;
      const x = readRef(r);
      if (!x || !r.op(")") || !r.op(",")) return null;
      const fmt = r.str();
      const grain = (Object.keys(GRAINS) as (keyof typeof GRAINS)[]).find((g) => GRAINS[g] === fmt);
      if (!grain || !r.op(")")) return null;
      return { ...x, agg: "", grain };
    }
    if (!(AGGS as readonly string[]).includes(name) || name === "count_distinct") return null;
    r.i += 2;
    if (name === "count" && r.op("*")) return r.op(")") ? { table: "", column: "*", agg: "count", grain: "" } : null;
    const distinct = r.eat("distinct");
    if (distinct && name !== "count") return null;
    const x = readRef(r);
    if (!x || !r.op(")")) return null;
    return { ...x, agg: distinct ? "count_distinct" : (name as Agg), grain: "" };
  }
  const x = readRef(r);
  return x ? { ...x, agg: "", grain: "" } : null;
}

function readFilter(r: Reader, readRef: (r: Reader) => Ref | null, s: Schema): Filter | null {
  let time = false;
  if (r.is("to_timestamp") && r.peek(1)?.v === "(") {
    r.i += 2;
    time = true;
  }
  const x = readRef(r);
  if (!x) return null;
  if (time && !r.op(")")) return null;
  if (!time && r.eat("is")) {
    const not = r.eat("not");
    if (!r.eat("null")) return null;
    return { ...x, op: not ? "is set" : "is empty", value: "" };
  }
  if (!time && r.eat("ilike")) {
    const pat = r.str();
    if (pat === null) return null;
    let esc = false;
    if (r.eat("escape")) {
      if (r.str() !== "\\") return null;
      esc = true;
    }
    const m = /^(%?)(.*)%$/s.exec(pat);
    if (!m) return null;
    const body = m[2];
    // Without ESCAPE a wildcard in the middle is not something the builder wrote.
    if (!esc && /[%_]/.test(body)) return null;
    const value = esc ? body.replace(/\\([%_\\])/g, "$1") : body;
    if (esc && /(^|[^\\])[%_]/.test(body)) return null;
    return { ...x, op: m[1] ? "contains" : "starts with", value };
  }
  const o = r.peek();
  if (!o || o.k !== "op" || !["=", "<>", "!=", ">", ">=", "<", "<="].includes(o.v)) return null;
  r.i++;
  const op = (o.v === "<>" ? "!=" : o.v) as Op;
  const v = r.peek();
  if (!v) return null;
  if (time) {
    if (!r.eat("date")) return null;
    const date = r.str();
    return date !== null && /^\d{4}-\d{2}-\d{2}$/.test(date) ? { ...x, op, value: date } : null;
  }
  const c = columnOf(s, x.table, x.column);
  if (v.k === "str" || v.k === "num") {
    r.i++;
    return { ...x, op, value: v.v };
  }
  if (v.k === "id" && /^(true|false)$/i.test(v.v) && c && kindOf(c) === "bool") {
    r.i++;
    return { ...x, op, value: v.v.toLowerCase() };
  }
  return null;
}

// ── starters ────────────────────────────────────────────────────────────────

/** Questions to start from. Each names only tables and columns the lake has; one whose table is missing is hidden. */
export const STARTERS: { title: string; hint: string; design: Design }[] = [
  {
    title: "Commits per month",
    hint: "count rows, grouped by a time cut",
    design: {
      ...EMPTY,
      from: "commits",
      picks: [
        { table: "commits", column: "author_ts", agg: "", grain: "month" },
        { table: "", column: "*", agg: "count", grain: "", as: "commits" },
      ],
      sorts: [{ key: "month", desc: false }],
      limit: 1000,
    },
  },
  {
    title: "Top authors",
    hint: "count, group, sort largest first",
    design: {
      ...EMPTY,
      from: "commits",
      picks: [
        { table: "commits", column: "author_name", agg: "", grain: "" },
        { table: "", column: "*", agg: "count", grain: "", as: "commits" },
      ],
      sorts: [{ key: "commits", desc: true }],
      limit: 20,
    },
  },
  {
    title: "Largest files",
    hint: "join two tables on a shared key",
    design: {
      ...EMPTY,
      from: "file_versions",
      joins: [{ table: "blobs", left: { table: "file_versions", column: "blob_oid" }, column: "blob_oid", outer: false }],
      picks: [
        { table: "file_versions", column: "path", agg: "", grain: "" },
        { table: "blobs", column: "size", agg: "max", grain: "", as: "bytes" },
      ],
      sorts: [{ key: "bytes", desc: true }],
      limit: 20,
    },
  },
  {
    title: "Most changed files",
    hint: "the paths touched by the most commits",
    design: {
      ...EMPTY,
      from: "path_changes",
      picks: [
        { table: "path_changes", column: "path", agg: "", grain: "" },
        { table: "path_changes", column: "commit_oid", agg: "count_distinct", grain: "", as: "commits" },
      ],
      sorts: [{ key: "commits", desc: true }],
      limit: 20,
    },
  },
  {
    title: "When people commit",
    hint: "a time cut that ignores the date",
    design: {
      ...EMPTY,
      from: "commits",
      picks: [
        { table: "commits", column: "author_ts", agg: "", grain: "hour_of_day" },
        { table: "", column: "*", agg: "count", grain: "", as: "commits" },
      ],
      sorts: [{ key: "hour_of_day", desc: false }],
      limit: 24,
    },
  },
  {
    title: "Symbols by kind",
    hint: "filter, then count",
    design: {
      ...EMPTY,
      from: "symbols",
      picks: [
        { table: "symbols", column: "kind", agg: "", grain: "" },
        { table: "", column: "*", agg: "count", grain: "", as: "symbols" },
      ],
      filters: [{ table: "symbols", column: "exported", op: "=", value: "true" }],
      sorts: [{ key: "symbols", desc: true }],
      limit: 50,
    },
  },
];

/** Whether every table and column a design names is in the schema. */
export function fits(d: Design, s: Schema): boolean {
  const refs = [
    ...d.picks.filter((p) => p.column !== "*"),
    ...d.filters,
    ...d.joins.flatMap((j) => [j.left, { table: j.table, column: j.column }]),
  ];
  return !!s.find((t) => t.name === d.from) && refs.every((x) => !!columnOf(s, x.table, x.column));
}

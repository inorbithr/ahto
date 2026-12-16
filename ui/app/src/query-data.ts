// The SQL designer's model (atlas/prd/0002-ahto-ui-code-browser.md, chunk 24; written for ahto on 2026-11-24).
// A Design is what the visual builder holds: FROM, joins, the picked columns, filters, sorts and a limit. toSql
// writes it as SQL, explain says each clause in one plain line, and parseSql reads back the SQL the builder writes
// (and simple hand edits in the same shape), so the editor and the builder stay in step; anything else is
// "edited by hand" (parseSql answers null). The schema comes from the lake itself (GetSchema,
// GET /v1/source/schema), never a list kept here. Not information_schema: since the engine's lazy views (91ac13b,
// 2026-11-25) the lake's tables are not in DuckDB's catalog, which then lists only fp_chain. Pure: no React, no
import { couldNot } from "./api.ts";

// fetch, so node --test runs it.

export type Column = { name: string; type: string; description?: string };
export type Table = { name: string; columns: Column[] };
export type Schema = Table[];

/** Columns that hold a person's email, or the raw header bytes that carry it. The site never shows them. */
export const isPrivate = (column: string) => /(^|_)email$|_raw$/.test(column);

const str = (v: unknown) => (typeof v === "string" ? v : "");
const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);

/** The schema from GetSchema's JSON ({tables: [{name, columns: [{name, type, description}]}]}), in the lake's
 *  order, without the private columns. Anything not in that shape is skipped. */
export function schemaOf(answer: unknown): Schema {
  const out: Schema = [];
  for (const t of list((answer as { tables?: unknown } | null)?.tables)) {
    const name = str((t as { name?: unknown }).name);
    if (!name) continue;
    const columns: Column[] = [];
    for (const c of list((t as { columns?: unknown }).columns)) {
      const col = c as { name?: unknown; type?: unknown; description?: unknown };
      const n = str(col.name);
      if (!n || isPrivate(n)) continue;
      columns.push({ name: n, type: str(col.type), ...(str(col.description) ? { description: str(col.description) } : {}) });
    }
    out.push({ name, columns });
  }
  return out;
}

// The same rule as emailPattern in src/query/workbench.go.
const EMAIL = /[^\s<>()"',;:@/]*[^\s<>()"',;:@/*][^\s<>()"',;:@/]*@[^\s<>()"',;:@/]+\.[a-z]{2,}/gi;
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

/** A column of the answer. `expr` is a free-form SQL expression written by hand (table and column are then
 *  empty); it is written as is, and it groups like a plain column unless it calls an aggregate. */
export type Pick = { table: string; column: string; agg: Agg; grain: Grain; as?: string; expr?: string };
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
/** A WHERE condition. `expr` is a free-form SQL condition written by hand (table and column are then empty). */
export type Filter = { table: string; column: string; op: Op; value: string; expr?: string };
export type Join = { table: string; left: { table: string; column: string }; column: string; outer: boolean };
/** An ORDER BY term: a column of the answer by its name (`key`), a column of a table that is not shown (`ref`,
 *  as under SELECT *), or a free-form expression (`expr`). */
export type Sort = { key: string; desc: boolean; ref?: { table: string; column: string }; expr?: string };
export type Design = {
  from: string;
  distinct: boolean;
  joins: Join[];
  picks: Pick[];
  filters: Filter[];
  sorts: Sort[];
  limit: number;
};

export const EMPTY: Readonly<Design> = { from: "", distinct: false, joins: [], picks: [], filters: [], sorts: [], limit: 100 };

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
  // DuckDB names an unaliased expression by its own text.
  if (p.expr !== undefined) return p.expr.trim();
  if (p.grain) return p.grain;
  if (p.agg === "count" && p.column === "*") return "count";
  if (p.agg === "count_distinct") return `distinct_${p.column}`;
  if (p.agg) return `${p.agg}_${p.column}`;
  // The same column name from two tables: say which.
  const twin = d.picks.some((q) => q !== p && !q.agg && !q.grain && q.column === p.column && q.table !== p.table);
  return twin ? `${p.table}_${p.column}` : p.column;
}

/** DuckDB's aggregate functions, as a hand-written expression calls them. A call with OVER is a window, not one. */
const AGG_CALL =
  /\b(count|count_star|sum|avg|mean|min|max|any_value|arg_max|arg_min|argmax|argmin|max_by|min_by|string_agg|group_concat|listagg|list|array_agg|median|mode|quantile|quantile_cont|quantile_disc|percentile_cont|percentile_disc|stddev|stddev_pop|stddev_samp|variance|var_pop|var_samp|bool_and|bool_or|bit_and|bit_or|first|last|product|histogram|approx_count_distinct|approx_quantile|entropy|kurtosis|skewness|corr|covar_pop|covar_samp|favg|fsum|sumkahan|bitstring_agg)\s*\(/i;
export const isAggExpr = (e: string) => AGG_CALL.test(e) && !/\bover\s*\(/i.test(e);
const isAgg = (p: Pick) => (p.expr !== undefined ? isAggExpr(p.expr) : !!p.agg);

/** Whether the design needs a GROUP BY: an aggregate beside plain columns. */
export const hasAgg = (d: Design) => d.picks.some(isAgg);
/** The picks that become GROUP BY keys. */
export const groupKeys = (d: Design) => (hasAgg(d) ? d.picks.filter((p) => !isAgg(p)) : []);

// ── SQL ─────────────────────────────────────────────────────────────────────

const qualify = (d: Design) => d.joins.length > 0;
const ref = (d: Design, table: string, column: string) => (qualify(d) ? `${ident(table)}.${ident(column)}` : ident(column));

function pickExpr(d: Design, p: Pick): string {
  if (p.expr !== undefined) return p.expr.trim();
  if (p.column === "*") return "count(*)";
  const r = ref(d, p.table, p.column);
  if (p.grain) return `strftime(to_timestamp(${r}), ${lit(GRAINS[p.grain])})`;
  if (p.agg === "count_distinct") return `count(DISTINCT ${r})`;
  if (p.agg) return `${p.agg}(${r})`;
  return r;
}

function filterSql(d: Design, s: Schema, f: Filter, alone: boolean): string {
  if (f.expr !== undefined) {
    const e = f.expr.trim();
    // Beside other conditions, a hand-written OR keeps its own meaning only inside brackets.
    return !alone && hasTopLevel(e, "or") ? `(${e})` : e;
  }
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
        const bare = p.expr !== undefined ? names[i] === e : !p.agg && !p.grain && names[i] === p.column;
        return bare ? e : `${e} AS ${ident(names[i])}`;
      })
    : ["*"];
  const lines = [`SELECT ${d.distinct ? "DISTINCT " : ""}${cols.join(",\n       ")}`, `FROM ${ident(d.from)}`];
  for (const j of d.joins)
    lines.push(
      `${j.outer ? "LEFT JOIN" : "JOIN"} ${ident(j.table)} ON ${ident(j.left.table)}.${ident(j.left.column)} = ${ident(j.table)}.${ident(j.column)}`,
    );
  // A filter still waiting for its value is left out until it has one.
  const filters = d.filters.filter(filterReady);
  if (filters.length) lines.push(`WHERE ${filters.map((f) => filterSql(d, s, f, filters.length === 1)).join("\n  AND ")}`);
  const keys = groupKeys(d);
  if (keys.length) lines.push(`GROUP BY ${keys.map((p) => pickExpr(d, p)).join(", ")}`);
  const sorts = liveSorts(d, names);
  if (sorts.length) lines.push(`ORDER BY ${sorts.map((o) => `${sortExpr(d, o, names)}${o.desc ? " DESC" : ""}`).join(", ")}`);
  if (d.limit > 0) lines.push(`LIMIT ${d.limit}`);
  return lines.join("\n");
}

/** The sorts that say something: a hand expression, a table column, or a name the answer has. */
const liveSorts = (d: Design, names: string[]) =>
  d.sorts.filter((o) => (o.expr !== undefined ? o.expr.trim() !== "" : o.ref ? true : names.includes(o.key)));

function sortExpr(d: Design, o: Sort, names: string[]): string {
  if (o.expr !== undefined) return o.expr.trim();
  if (o.ref) return ref(d, o.ref.table, o.ref.column);
  const p = d.picks[names.indexOf(o.key)];
  // A plain column sorts by its expression, so a joined name never reads as ambiguous; an unaliased hand
  // expression sorts by its own text, which is also its name.
  if (p.expr !== undefined) return o.key === p.expr.trim() ? o.key : ident(o.key);
  return !p.agg && !p.grain ? pickExpr(d, p) : ident(o.key);
}

/** Whether `sql` has `word` (AND, OR) outside brackets and CASE, the way a WHERE clause would split on it. */
function hasTopLevel(sql: string, word: string): boolean {
  const t = lex(sql);
  return !!t && splitTop(t, word).length > 1;
}

// ── plain words ─────────────────────────────────────────────────────────────

export type Line = { clause: string; text: string };
const and = (xs: string[]) => (xs.length < 2 ? xs.join("") : `${xs.slice(0, -1).join(", ")} and ${xs[xs.length - 1]}`);

function pickWords(p: Pick): string {
  if (p.expr !== undefined) return p.as ? `${p.expr.trim()} (as ${p.as})` : p.expr.trim();
  if (p.column === "*") return "the number of rows";
  if (p.grain) return `the ${GRAIN_TEXT[p.grain]} of ${p.column}`;
  if (p.agg === "count") return `how many rows have ${p.column}`;
  if (p.agg === "count_distinct") return `how many different ${p.column} there are`;
  if (p.agg) return `the ${AGG_TEXT[p.agg]} ${p.column}`;
  return p.column;
}
const sortName = (o: Sort) => (o.expr !== undefined ? o.expr.trim() : o.ref ? o.ref.column : o.key);
function filterWords(f: Filter): string {
  if (f.expr !== undefined) return f.expr.trim() || "…";
  if (f.op === "is empty" || f.op === "is set") return `${f.column} ${f.op}`;
  return `${f.column} ${OP_TEXT[f.op]} ${f.value.trim() || "…"}`;
}

/** Each clause of the design in one plain sentence, for people learning SQL. */
export function explain(d: Design): Line[] {
  if (!d.from) return [];
  const out: Line[] = [];
  const once = d.distinct ? ", each different row once" : "";
  out.push({ clause: d.distinct ? "SELECT DISTINCT" : "SELECT", text: d.picks.length ? `Show ${and(d.picks.map(pickWords))}${once}.` : `Show every column${once}.` });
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
  const sorts = liveSorts(d, names);
  if (sorts.length)
    out.push({ clause: "ORDER BY", text: `Sort by ${and(sorts.map((o) => `${sortName(o)}, ${o.desc ? "largest first" : "smallest first"}`))}.` });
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
  return { ...next, sorts: d.sorts.filter((o) => o.expr !== undefined || (o.ref ? !gone.has(o.ref.table) : names.includes(o.key))) };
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
  if (!picks.some(isAgg)) picks.push({ table: "", column: "*", agg: "count", grain: "", as: "rows" });
  return { ...w, picks };
}

/** Sort by `r` (ORDER BY). Under SELECT * the column sorts as it is; otherwise it is shown first when it is not yet. */
export function withSort(s: Schema, d: Design, r: Ref): Design | null {
  const t = withTable(s, d, r.table);
  if (!t || !columnOf(s, r.table, r.column)) return null;
  if (!t.picks.length) {
    const have = t.sorts.some((o) => o.ref?.table === r.table && o.ref.column === r.column);
    return have ? t : { ...t, sorts: [...t.sorts, { key: "", desc: false, ref: { ...r } }] };
  }
  const w = withPick(s, d, r);
  if (!w) return null;
  const key = outputNames(w)[plainAt(w, r)];
  return w.sorts.some((o) => o.key === key) ? w : { ...w, sorts: [...w.sorts, { key, desc: false }] };
}

/** The design with ORDER BY made to fit what SELECT returns. A grouped answer (or a DISTINCT one with its own columns)
 *  can sort only by what it shows: a sort on a table column (`ref`, set under SELECT *) then sorts by the shown
 *  plain column it names, or goes. `dropped` names the sorts that went, so the page can say why. */
export function settle(d: Design): { design: Design; dropped: string[] } {
  const strict = hasAgg(d) || (d.distinct && d.picks.length > 0);
  if (!strict || !d.sorts.some((o) => o.ref)) return { design: d, dropped: [] };
  const names = outputNames(d);
  const dropped: string[] = [];
  const sorts: Sort[] = [];
  for (const o of d.sorts) {
    if (!o.ref) {
      sorts.push(o);
      continue;
    }
    const i = plainAt(d, o.ref);
    if (i >= 0 && !sorts.some((x) => !x.ref && x.expr === undefined && x.key === names[i])) sorts.push({ key: names[i], desc: o.desc });
    else if (i < 0) dropped.push(o.ref.column);
  }
  return { design: { ...d, sorts }, dropped };
}

/** Whether a filter says enough to become SQL: a value, unless its operator needs none. */
export const filterReady = (f: Filter) =>
  f.expr !== undefined ? f.expr.trim() !== "" : f.op === "is empty" || f.op === "is set" || f.value.trim() !== "";

// ── reading SQL back ────────────────────────────────────────────────────────

/** A token and where it sits in the source (`at` up to `end`), so a hand-written part is kept as it was typed. */
type Tok = { k: "id" | "qid" | "str" | "num" | "op"; v: string; at: number; end: number };

/** SQL as tokens. Null only for an unterminated string or comment; any other character is an operator of its own. */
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
    if (c === "/" && sql[i + 1] === "*") {
      const close = sql.indexOf("*/", i + 2);
      if (close < 0) return null;
      i = close + 2;
      continue;
    }
    if (c === "'" || c === '"') {
      const at = i;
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
      out.push({ k: c === "'" ? "str" : "qid", v, at, end: i });
      continue;
    }
    const m = /^(?:[A-Za-z_][A-Za-z0-9_]*|-?\d+(?:\.\d+)?|<>|!=|>=|<=|.)/s.exec(sql.slice(i));
    const v = m![0];
    out.push({ k: /^[A-Za-z_]/.test(v) ? "id" : /^-?\d/.test(v) ? "num" : "op", v, at: i, end: i + v.length });
    i += v.length;
  }
  if (out.length && out[out.length - 1].v === ";") out.pop();
  return out;
}

const isWord = (x: Tok | undefined, w: string) => !!x && x.k === "id" && x.v.toLowerCase() === w;

/** The tokens of [a, b) that sit outside every bracket and CASE … END. */
function topLevel(t: Tok[], a = 0, b = t.length): number[] {
  const out: number[] = [];
  let depth = 0;
  for (let i = a; i < b; i++) {
    const x = t[i];
    const open = (x.k === "op" && "([{".includes(x.v)) || isWord(x, "case");
    const close = (x.k === "op" && ")]}".includes(x.v)) || (isWord(x, "end") && depth > 0);
    if (close) depth--;
    if (depth === 0 && !open && !close) out.push(i);
    if (open) depth++;
  }
  return out;
}

/** [a, b) cut at each top-level comma, or keyword (AND, OR); the AND of a BETWEEN does not cut. */
function splitTop(t: Tok[], sep: string, a = 0, b = t.length): [number, number][] {
  const out: [number, number][] = [];
  let start = a;
  let between = 0;
  for (const i of topLevel(t, a, b)) {
    const x = t[i];
    if (sep === "," ? x.k === "op" && x.v === "," : isWord(x, sep)) {
      if (sep === "and" && between > 0) {
        between--;
        continue;
      }
      out.push([start, i]);
      start = i + 1;
    } else if (isWord(x, "between")) between++;
  }
  out.push([start, b]);
  return out;
}

/** Two pieces of SQL that differ only in spacing and keyword case read the same. */
const norm = (sql: string) => lex(sql)?.map((t) => `${t.k}:${t.k === "id" ? t.v.toLowerCase() : t.v}`).join(" ") ?? sql;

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
 * Read SQL back into a design. Each part the builder has no control for (a CASE, a function, an OR) is kept as
 * hand-written text in its clause, so free-form SQL still shows in the builder. Answers null only for the shapes it
 * cannot hold at all (HAVING, WITH, UNION, OFFSET, sub-selects in FROM, a table alias, an unknown table, an aggregate
 * beside plain columns with no GROUP BY), so the editor says "edited by hand".
 */
export function parseSql(sql: string, s: Schema): Design | null {
  const toks = lex(sql);
  if (!toks || !toks.length) return null;
  const r = new Reader(toks);
  if (!r.eat("select")) return null;
  let distinct = false;
  if (r.eat("distinct")) {
    if (r.is("on")) return null;
    distinct = true;
  }
  // The select list is read once FROM and the joins are known, since its names resolve against them.
  const selA = r.i;
  const fromAt = topLevel(toks, selA).find((i) => isWord(toks[i], "from"));
  if (fromAt === undefined || fromAt === selA) return null;
  r.i = fromAt + 1;
  const from = r.name();
  if (!from || !s.some((t) => t.name === from)) return null;
  const d: Design = { from, distinct, joins: [], picks: [], filters: [], sorts: [], limit: 0 };
  const text = (a: number, b: number) => sql.slice(toks[a].at, toks[b - 1].end);
  const sub = (a: number, b: number) => new Reader(toks.slice(a, b));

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

  // The clauses after FROM, each running to the next. One the builder has no place for, or one out of order, is
  // SQL it cannot hold.
  const ORDER = ["where", "group", "order", "limit"];
  const STOP = new Set([...ORDER, "having", "offset", "union", "intersect", "except", "qualify", "window", "fetch"]);
  const heads = topLevel(toks, r.i).filter((i) => STOP.has(toks[i].v.toLowerCase()) && toks[i].k === "id");
  if (r.i < toks.length && heads[0] !== r.i) return null;
  const clause: Record<string, [number, number]> = {};
  let last = -1;
  for (const [n, i] of heads.entries()) {
    const w = toks[i].v.toLowerCase();
    const at = ORDER.indexOf(w);
    if (at <= last) return null;
    last = at;
    const body = w === "group" || w === "order" ? i + 2 : i + 1;
    if (body > i + 1 && !isWord(toks[i + 1], "by")) return null;
    const end = heads[n + 1] ?? toks.length;
    if (body >= end) return null;
    clause[w] = [body, end];
  }

  // SELECT: a column or aggregate the builder knows, else the expression as written.
  if (!(fromAt - selA === 1 && toks[selA].v === "*")) {
    for (const [a, b] of splitTop(toks, ",", selA, fromAt)) {
      if (a >= b) return null;
      const sr = sub(a, b);
      const p = readPick(sr, readRef);
      if (p && (sr.done() || (sr.eat("as") && (p.as = sr.name() ?? undefined) && sr.done()))) {
        d.picks.push(p);
        continue;
      }
      const named = b - a >= 3 && isWord(toks[b - 2], "as") && (toks[b - 1].k === "id" || toks[b - 1].k === "qid");
      const n = toks[b - 1];
      d.picks.push({
        table: "",
        column: "",
        agg: "",
        grain: "",
        expr: text(a, named ? b - 2 : b),
        ...(named ? { as: n.k === "id" ? n.v.toLowerCase() : n.v } : {}),
      });
    }
    // An alias that is just what the builder would call it stays implicit.
    const auto = outputNames({ ...d, picks: d.picks.map((p) => ({ ...p, as: undefined })) });
    d.picks.forEach((p, i) => {
      if (p.as === auto[i]) delete p.as;
    });
  }

  // WHERE: each AND-ed condition the builder knows, else as written. A top-level OR keeps the clause whole.
  if (clause.where) {
    const [a, b] = clause.where;
    const parts = splitTop(toks, "or", a, b).length > 1 ? [[a, b] as [number, number]] : splitTop(toks, "and", a, b);
    for (const [x, y] of parts) {
      if (x >= y) return null;
      const fr = sub(x, y);
      const f = readFilter(fr, readRef, s);
      d.filters.push(f && fr.done() ? f : { table: "", column: "", op: "=", value: "", expr: text(x, y) });
    }
  }

  // GROUP BY: the builder groups by every shown column that is not an aggregate, so the keys must be exactly those.
  const keys = groupKeys(d);
  if (clause.group) {
    if (!keys.length) return null;
    const [a, b] = clause.group;
    if (!(b - a === 1 && isWord(toks[a], "all"))) {
      const names = outputNames(d);
      const hit = new Set<number>();
      for (const [x, y] of splitTop(toks, ",", a, b)) {
        if (x >= y) return null;
        const t = toks[x];
        const one = y - x === 1;
        let i = -1;
        if (one && t.k === "num" && /^\d+$/.test(t.v)) i = Number(t.v) - 1;
        if (i < 0 && one && (t.k === "id" || t.k === "qid")) i = names.indexOf(t.k === "id" ? t.v.toLowerCase() : t.v);
        if (i < 0) {
          const gr = sub(x, y);
          const p = readPick(gr, readRef);
          if (p && gr.done()) i = d.picks.findIndex((q) => q.expr === undefined && q.table === p.table && q.column === p.column && q.grain === p.grain);
        }
        if (i < 0) i = d.picks.findIndex((q) => q.expr !== undefined && norm(q.expr) === norm(text(x, y)));
        if (i < 0 || !keys.includes(d.picks[i])) return null;
        hit.add(i);
      }
      if (hit.size !== keys.length) return null;
    }
  } else if (keys.length) return null;

  // ORDER BY: a name the answer has, else a column of the tables, else the expression as written.
  if (clause.order) {
    const names = outputNames(d);
    for (const [a, end] of splitTop(toks, ",", ...clause.order)) {
      let b = end;
      if (a >= b) return null;
      const desc = isWord(toks[b - 1], "desc");
      if (desc || isWord(toks[b - 1], "asc")) b--;
      if (a >= b) return null;
      const t = toks[a];
      const one = b - a === 1;
      const raw = text(a, b);
      let key = "";
      if (toks.slice(a, b).some((x) => isWord(x, "nulls"))) {
        d.sorts.push({ key: "", desc: false, expr: text(a, end) });
        continue;
      }
      if (one && (t.k === "id" || t.k === "qid") && names.includes(t.k === "id" ? t.v.toLowerCase() : t.v)) key = t.k === "id" ? t.v.toLowerCase() : t.v;
      if (!key && one && t.k === "num" && /^\d+$/.test(t.v)) key = names[Number(t.v) - 1] ?? "";
      if (!key) {
        const pr = sub(a, b);
        const p = readPick(pr, readRef);
        if (p && pr.done()) {
          const i = d.picks.findIndex((q) => q.expr === undefined && q.table === p.table && q.column === p.column && q.agg === p.agg && q.grain === p.grain);
          if (i >= 0) key = names[i];
          else if (!p.agg && !p.grain && p.column !== "*") {
            d.sorts.push({ key: "", desc, ref: { table: p.table, column: p.column } });
            continue;
          }
        }
      }
      if (!key) {
        const i = d.picks.findIndex((q) => q.expr !== undefined && norm(q.expr) === norm(raw));
        if (i >= 0) key = names[i];
      }
      d.sorts.push(key ? { key, desc } : { key: "", desc, expr: raw });
    }
  }

  if (clause.limit) {
    const [a, b] = clause.limit;
    const n = toks[a];
    if (b - a !== 1 || n.k !== "num" || !/^\d+$/.test(n.v)) return null;
    d.limit = Number(n.v);
  }
  return d;
}

/** What typing does to the builder: the design the text reads as (the old one stays when it does not), and whether it is "edited by hand". */
export function readTyped(text: string, s: Schema, prev: Design): { design: Design; hand: boolean } {
  const d = parseSql(text, s);
  return { design: d ?? prev, hand: !d && text.trim() !== "" };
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
    // A hand-written part names what it likes; the server says when it is wrong.
    ...d.picks.filter((p) => p.column !== "*" && p.expr === undefined),
    ...d.filters.filter((f) => f.expr === undefined),
    ...d.joins.flatMap((j) => [j.left, { table: j.table, column: j.column }]),
    ...d.sorts.flatMap((o) => (o.ref ? [o.ref] : [])),
  ];
  return !!s.find((t) => t.name === d.from) && refs.every((x) => !!columnOf(s, x.table, x.column));
}

/** Where `position` (a UTF-16 index into `sql`, as the lake's QueryError gives it) falls: its 1-based line and
 *  column, the line's text, and the span to underline in that line (at least one character, never past its end).
 *  Null when the position is outside the SQL. */
export type Spot = { line: number; column: number; text: string; from: number; to: number };
export function spotOf(sql: string, position: number, length = 0): Spot | null {
  if (!Number.isInteger(position) || position < 0 || position > sql.length) return null;
  const start = sql.lastIndexOf("\n", position - 1) + 1;
  const nl = sql.indexOf("\n", start);
  const end = nl < 0 ? sql.length : nl;
  const line = sql.slice(0, start).split("\n").length;
  const from = Math.min(position, end) - start;
  const to = Math.max(from + 1, Math.min(position + Math.max(length, 1), end) - start);
  return { line, column: from + 1, text: sql.slice(start, end), from, to };
}

/** The note for the lake's tables when the read failed: one sentence, whether the error is the short line or the server's. */
export const tablesNote = (error: string) => couldNot("read the lake's tables", error);

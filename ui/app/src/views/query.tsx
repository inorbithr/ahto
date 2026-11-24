// The SQL designer (atlas/prd/0002-ahto-ui-code-browser.md, chunk 24; written for ahto on 2026-11-24): the
// Query lens's way to ask the lake. The lake's own tables and columns sit on the left (read through RunQuery from
// information_schema, never a list kept here); a column is dragged, or tapped, onto a clause of the builder
// (FROM, SELECT, WHERE, GROUP BY, ORDER BY, LIMIT); the builder writes the SQL into a real SQL editor, says each
// clause in one plain line, and runs it. Typing in the editor reads back into the builder while the text keeps
// the shape the builder knows (query-data.ts parseSql); past that it says "edited by hand" and still runs.
// Private columns (emails, raw headers) are never offered, and any that come back are masked on screen.
import { autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap, type Completion } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap } from "@codemirror/commands";
import { PostgreSQL, sql as sqlLang, type SQLNamespace } from "@codemirror/lang-sql";
import { bracketMatching, HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { Annotation, Compartment, EditorState, Prec } from "@codemirror/state";
import { EditorView, keymap, placeholder } from "@codemirror/view";
import type { JsonValue } from "@bufbuild/protobuf";
import { cn } from "@inorbithr/ui/frame/cn";
import { ChevronDown, ChevronRight, GripVertical, Plus, Search, Table2, X } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type DragEvent, type ReactNode } from "react";
import { RULE_LOOK, TAG_COLORS, type RuleId, type RuleLook } from "../code-highlight.ts";
import { RULE_TAGS } from "../code-highlight-parse.ts";
import { sqlOf } from "../code-route.ts";
import { CopyButton, EYEBROW, FIELD, GRID, Note, outlineButton, Panel, Pill, PICKED, Seg, useMedia } from "../parts.tsx";
import {
  AGG_TEXT,
  EMPTY,
  GRAIN_TEXT,
  GRAINS,
  HIDDEN,
  OP_TEXT,
  SCHEMA_SQL,
  STARTERS,
  columnOf,
  explain,
  filterReady,
  fits,
  groupKeys,
  hasAgg,
  joinsFor,
  kindOf,
  maskRows,
  opsFor,
  outputNames,
  parseSql,
  schemaOf,
  tablesOf,
  toSql,
  withFilter,
  withGroup,
  withPick,
  withSort,
  withTable,
  withoutTable,
  type Agg,
  type Design,
  type Filter,
  type Grain,
  type Join,
  type Kind,
  type Op,
  type Pick,
  type Ref,
  type Schema,
} from "../query-data.ts";
import { runQuery, unserved } from "../source.ts";
import { num } from "./lenses.tsx";
import { NotYet } from "./workbench.tsx";

// ── the lake's schema ───────────────────────────────────────────────────────

let schemaOnce: Promise<Schema> | null = null;
/** The lake's tables and columns, asked once per page; asked again after a failure. */
function loadSchema(): Promise<Schema> {
  schemaOnce ??= runQuery(SCHEMA_SQL, 5000).then(
    (r) => schemaOf(r.rows),
    (e: unknown) => {
      schemaOnce = null;
      throw e;
    },
  );
  return schemaOnce;
}

type SchemaState = { schema?: Schema; error?: string; off?: boolean };
function useSchema(): SchemaState {
  const [st, setSt] = useState<SchemaState>({});
  useEffect(() => {
    let live = true;
    loadSchema().then(
      (schema) => live && setSt({ schema }),
      (e: unknown) => live && setSt({ off: unserved(e), error: e instanceof Error ? e.message : "failed" }),
    );
    return () => void (live = false);
  }, []);
  return st;
}

// ── running ─────────────────────────────────────────────────────────────────

type Answer = Awaited<ReturnType<typeof runQuery>>;
type Run = { busy: boolean; sql?: string; out?: Answer; error?: string; off?: boolean; ms?: number };

/** At most this many rows come back to the page; the SQL's own LIMIT may ask for fewer. */
const ROWS = 1000;

function useRun() {
  const [run, setRun] = useState<Run>({ busy: false });
  const ctl = useRef<AbortController | null>(null);
  useEffect(() => () => ctl.current?.abort(), []);
  const go = useCallback((sql: string) => {
    if (!sql.trim()) return;
    ctl.current?.abort();
    const c = (ctl.current = new AbortController());
    const t0 = performance.now();
    setRun((r) => ({ ...r, busy: true }));
    runQuery(sql, ROWS, c.signal).then(
      (out) => !c.signal.aborted && setRun({ busy: false, sql, out, ms: performance.now() - t0 }),
      (e: unknown) =>
        !c.signal.aborted && setRun({ busy: false, sql, off: unserved(e), error: e instanceof Error ? e.message : "failed" }),
    );
  }, []);
  return [run, go] as const;
}

// ── the designer ────────────────────────────────────────────────────────────

/** What a tap on a column (or a drop on a clause) does with it. */
type Act = "pick" | "filter" | "group" | "sort";
const ACT_TEXT: Record<Act, string> = { pick: "Show", filter: "Filter", group: "Group", sort: "Sort" };
const ACTS: Record<Act, (s: Schema, d: Design, r: Ref) => Design | null> = {
  pick: withPick,
  filter: withFilter,
  group: withGroup,
  sort: withSort,
};

/** The SQL designer: the schema, the builder, the SQL editor and the answer. */
export function QueryDesigner() {
  const sch = useSchema();
  const s = sch.schema;
  const [given] = useState(() => sqlOf(location.hash));
  const [design, setDesign] = useState<Design>(EMPTY);
  const [sql, setSql] = useState(given ?? "");
  const [hand, setHand] = useState(false);
  const [say, setSay] = useState("");
  const [dragging, setDragging] = useState(false);
  const [run, go] = useRun();
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => {
    if (!say) return;
    const t = setTimeout(() => setSay(""), 5000);
    return () => clearTimeout(t);
  }, [say]);

  // The builder's every change writes the SQL anew and asks for the answer a moment later.
  const apply = useCallback(
    (d: Design) => {
      if (!s) return;
      const q = toSql(d, s);
      setDesign(d);
      setSql(q);
      setHand(false);
      clearTimeout(timer.current);
      if (q) timer.current = setTimeout(() => go(q), 350);
    },
    [s, go],
  );

  // Once the schema is in: a question from Home (sqlHref) reads into the builder and runs; otherwise the first
  // starter fills the page, so it opens on an answer rather than an empty box.
  const started = useRef(false);
  useEffect(() => {
    if (started.current) return;
    if (given && (s || sch.error)) {
      started.current = true;
      const d = s ? parseSql(given, s) : null;
      if (d) setDesign(d);
      setHand(!d);
      go(given);
    } else if (!given && s) {
      started.current = true;
      const first = STARTERS.find((st) => fits(st.design, s));
      if (first) {
        const q = toSql(first.design, s);
        setDesign(first.design);
        setSql(q);
        go(q);
      }
    }
  }, [given, s, sch.error, go]);

  const typed = (text: string) => {
    setSql(text);
    if (!s) return;
    const d = parseSql(text, s);
    if (d) setDesign(d);
    setHand(!d && text.trim() !== "");
  };

  const act = (a: Act, r: Ref) => {
    if (!s) return;
    const d = r.column ? ACTS[a](s, design, r) : withTable(s, design, r.table);
    if (d) apply(d);
    else setSay(`${r.table} shares no key (an id or a path) with ${tablesOf(design).join(", ")}, so it cannot join them.`);
  };

  if (sch.off || run.off)
    return (
      <NotYet
        what="Queries over the lake's tables"
        by="Comes with RunQuery, asked of the lake on 2026-11-23; this ahto does not serve it yet."
      />
    );

  return (
    // Container queries, not the window's width: the explorer and the inspector beside the lens take room of their own.
    <div className="@container">
    <div className="grid gap-3.5 @3xl:grid-cols-[248px_minmax(0,1fr)]">
      <Tables schema={s} error={sch.error} design={design} onAct={act} onDrag={setDragging} />
      <div className="@container flex min-w-0 flex-col gap-3.5">
        <div className="grid gap-3.5 @4xl:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]">
          <Panel
            title="Design"
            description="drag a column onto a clause, or tap it"
            aside={
              design.from ? (
                <button type="button" onClick={() => apply({ ...EMPTY })} className="hover:text-foreground underline-offset-2 hover:underline">
                  Clear
                </button>
              ) : null
            }
          >
            {s ? (
              <Builder
                schema={s}
                design={design}
                hand={hand}
                dragging={dragging}
                sql={sql}
                onChange={apply}
                onAct={act}
                say={say}
              />
            ) : (
              <Note>{sch.error ? `The lake's tables could not be read: ${sch.error}` : "Reading the lake's tables…"}</Note>
            )}
          </Panel>
          <Panel
            title="SQL"
            description={hand ? undefined : "⌘↵ runs it"}
            aside={
              <span className="flex items-center gap-2">
                {hand ? (
                  <Pill tone="warn" title="The SQL says more than the builder can show (OR, HAVING, WITH, a function…). It still runs; changing the design writes it anew.">
                    edited by hand
                  </Pill>
                ) : null}
                <CopyButton text={sql} className="h-6" />
              </span>
            }
          >
            <SqlEditor value={sql} schema={s} onChange={typed} onRun={() => go(sql)} />
            <div className="flex flex-wrap items-center gap-3 border-t px-3.5 py-2.5">
              <button type="button" onClick={() => go(sql)} disabled={run.busy || !sql.trim()} className={cn(outlineButton, "h-7 px-2.5 text-[12px]")}>
                {run.busy ? "Running…" : "Run"}
              </button>
              <span className="text-muted-foreground text-[11.5px]">one read-only SELECT or WITH · at most {num(ROWS)} rows come back</span>
            </div>
            <Explain design={hand ? null : design} />
          </Panel>
        </div>
        <Results run={run} />
      </div>
    </div>
    </div>
  );
}

// ── drag and drop ───────────────────────────────────────────────────────────

const DRAG = "application/x-ahto-column";
const dragRef = (e: DragEvent, r: Ref) => {
  e.dataTransfer.setData(DRAG, JSON.stringify(r));
  // Dropped in the editor, or anywhere else, it is just the name.
  e.dataTransfer.setData("text/plain", r.column || r.table);
  e.dataTransfer.effectAllowed = "copy";
};
const dropRef = (e: DragEvent): Ref | null => {
  try {
    const r = JSON.parse(e.dataTransfer.getData(DRAG)) as Ref;
    return typeof r.table === "string" && typeof r.column === "string" ? r : null;
  } catch {
    return null;
  }
};

// ── the schema sidebar ──────────────────────────────────────────────────────

const KIND_MARK: Record<Kind, string> = { number: "123", time: "ts", bool: "y/n", text: "abc" };

function Tables({
  schema,
  error,
  design,
  onAct,
  onDrag,
}: {
  schema?: Schema;
  error?: string;
  design: Design;
  onAct: (a: Act, r: Ref) => void;
  onDrag: (on: boolean) => void;
}) {
  const wide = useMedia("(min-width: 1024px)");
  const [shown, setShown] = useState(false);
  const [find, setFind] = useState("");
  const [open, setOpen] = useState<Set<string>>(() => new Set());
  const [tapped, setTapped] = useState("");
  const used = tablesOf(design);
  const q = find.trim().toLowerCase();
  const list = (schema ?? [])
    .map((t) => ({ t, cols: q && !t.name.includes(q) ? t.columns.filter((c) => c.name.includes(q)) : t.columns }))
    .filter((x) => !q || x.t.name.includes(q) || x.cols.length);
  const toggle = (name: string) =>
    setOpen((o) => {
      const n = new Set(o);
      if (n.has(name)) n.delete(name);
      else n.add(name);
      return n;
    });
  const body = !schema ? (
    <Note>{error ? "The tables could not be read." : "Reading the tables…"}</Note>
  ) : (
    <>
      <div className="px-3.5 pt-1 pb-2">
        <label className="relative block">
          <Search className="text-muted-foreground absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
          <input value={find} onChange={(e) => setFind(e.target.value)} placeholder="Find a table or column" className={cn(FIELD, "pl-8")} aria-label="Find a table or column" />
        </label>
      </div>
      <ul className="max-h-[38vh] overflow-auto pb-2 @3xl:max-h-[calc(100vh-15rem)]">
        {list.map(({ t, cols }) => {
          const isOpen = !!q || open.has(t.name) || used.includes(t.name);
          return (
            <li key={t.name}>
              <div className="group hover:bg-accent/60 flex h-8 items-center gap-1 pr-2 pl-2.5">
                <button
                  type="button"
                  onClick={() => toggle(t.name)}
                  aria-expanded={isOpen}
                  className="text-muted-foreground hover:text-foreground flex size-5 shrink-0 items-center justify-center rounded"
                  aria-label={`${isOpen ? "Hide" : "Show"} the columns of ${t.name}`}
                >
                  {isOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                </button>
                <span
                  draggable
                  onDragStart={(e) => {
                    dragRef(e, { table: t.name, column: "" });
                    onDrag(true);
                  }}
                  onDragEnd={() => onDrag(false)}
                  className="flex min-w-0 flex-1 cursor-grab items-center gap-1.5 active:cursor-grabbing"
                  title={`Drag ${t.name} onto FROM, or use +`}
                >
                  <Table2 className={cn("size-3.5 shrink-0", used.includes(t.name) ? "text-[var(--tone-blue)]" : "text-muted-foreground")} />
                  <span className={cn("truncate font-mono text-[12px]", used.includes(t.name) && "text-[var(--tone-blue)]")}>{t.name}</span>
                  <span className="text-muted-foreground/70 font-mono text-[10.5px]">{t.columns.length}</span>
                </span>
                {!used.includes(t.name) ? (
                  <button
                    type="button"
                    onClick={() => onAct("pick", { table: t.name, column: "" })}
                    className="text-muted-foreground hover:text-foreground hover:bg-background flex size-6 shrink-0 items-center justify-center rounded opacity-70 group-hover:opacity-100"
                    aria-label={design.from ? `Join ${t.name}` : `Read from ${t.name}`}
                    title={design.from ? `Join ${t.name}` : `Read from ${t.name}`}
                  >
                    <Plus className="size-3.5" />
                  </button>
                ) : null}
              </div>
              {isOpen ? (
                <ul className="pb-1">
                  {cols.map((c) => {
                    const key = `${t.name}.${c.name}`;
                    const k = kindOf(c);
                    return (
                      <li key={key}>
                        <button
                          type="button"
                          draggable
                          onDragStart={(e) => {
                            dragRef(e, { table: t.name, column: c.name });
                            onDrag(true);
                          }}
                          onDragEnd={() => onDrag(false)}
                          onClick={() => setTapped((x) => (x === key ? "" : key))}
                          aria-expanded={tapped === key}
                          title={`${c.name} · ${c.type}. Drag it onto a clause, or tap for the choices.`}
                          className={cn(
                            "hover:bg-accent/60 flex h-7 w-full cursor-grab items-center gap-1.5 pr-3 pl-7 text-left active:cursor-grabbing",
                            tapped === key && "bg-accent/60",
                          )}
                        >
                          <GripVertical className="text-muted-foreground/50 size-3 shrink-0" />
                          <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{c.name}</span>
                          <span className="text-muted-foreground/80 shrink-0 font-mono text-[10px]" title={c.type}>
                            {KIND_MARK[k]}
                          </span>
                        </button>
                        {tapped === key ? (
                          <div className="flex flex-wrap gap-1 pt-0.5 pr-2 pb-1.5 pl-7">
                            {(Object.keys(ACT_TEXT) as Act[]).map((a) => (
                              <button
                                key={a}
                                type="button"
                                onClick={() => {
                                  onAct(a, { table: t.name, column: c.name });
                                  setTapped("");
                                }}
                                className={cn(outlineButton, "h-6 px-2 text-[11.5px]")}
                              >
                                {ACT_TEXT[a]}
                              </button>
                            ))}
                          </div>
                        ) : null}
                      </li>
                    );
                  })}
                </ul>
              ) : null}
            </li>
          );
        })}
        {!list.length ? <li className="text-muted-foreground px-3.5 py-3 text-[12px]">Nothing called “{find}”.</li> : null}
      </ul>
    </>
  );
  return (
    <Panel
      title="Tables"
      description={schema ? `${schema.length} in the lake` : undefined}
      aside={
        wide ? null : (
          <button type="button" onClick={() => setShown((x) => !x)} className="hover:text-foreground underline-offset-2 hover:underline" aria-expanded={shown}>
            {shown ? "Hide" : "Show"}
          </button>
        )
      }
      className="@3xl:sticky @3xl:top-0 @3xl:self-start"
    >
      {wide || shown ? body : <div className="h-1.5" />}
    </Panel>
  );
}

// ── the builder ─────────────────────────────────────────────────────────────

const CHIP = "bg-background inline-flex min-h-7 max-w-full flex-wrap items-center gap-x-1 rounded-md border py-0.5 pr-0.5 pl-2 text-[12px] whitespace-nowrap";
/** A column's name inside a chip: kept whole unless it is very long. */
const NAME = "max-w-[16rem] shrink-0 truncate font-mono";
const DROP_ON = "border-[var(--tone-blue)]/60 bg-[var(--tone-blue)]/8";

/** A compact select inside a chip, its arrow drawn so it looks the same in both themes. */
function Choice<T extends string>({ value, options, onChange, label, mono }: { value: T; options: [T, string][]; onChange: (v: T) => void; label: string; mono?: boolean }) {
  return (
    <label className="hover:bg-accent relative inline-flex h-6 shrink-0 items-center rounded">
      <span className="sr-only">{label}</span>
      <select
        value={value}
        onChange={(e) => onChange(e.target.value as T)}
        className={cn("field-sizing-content h-6 cursor-pointer appearance-none bg-transparent pr-5 pl-1.5 text-[12px] outline-none focus-visible:ring-2", mono && "font-mono")}
      >
        {options.map(([v, t]) => (
          <option key={v} value={v}>
            {t}
          </option>
        ))}
      </select>
      <ChevronDown className="text-muted-foreground pointer-events-none absolute right-1 size-3" />
    </label>
  );
}

const Drop = ({ onClick, label }: { onClick: () => void; label: string }) => (
  <button type="button" onClick={onClick} aria-label={label} title={label} className="text-muted-foreground hover:text-foreground hover:bg-accent flex size-6 shrink-0 items-center justify-center rounded">
    <X className="size-3.5" />
  </button>
);

/** One clause of the builder: its keyword, what it holds, and the drop target around it. */
function Slot({
  clause,
  hint,
  dragging,
  onDrop,
  children,
}: {
  clause: string;
  hint: string;
  dragging: boolean;
  onDrop?: (r: Ref) => void;
  children: ReactNode;
}) {
  const [over, setOver] = useState(false);
  const accepts = (e: DragEvent) => !!onDrop && e.dataTransfer.types.includes(DRAG);
  return (
    <div
      onDragOver={(e) => {
        if (!accepts(e)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = "copy";
        setOver(true);
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e) => {
        setOver(false);
        if (!accepts(e)) return;
        e.preventDefault();
        const r = dropRef(e);
        if (r) onDrop?.(r);
      }}
      className={cn(
        "grid grid-cols-1 items-start gap-x-2 gap-y-1 rounded-lg border border-transparent px-2 py-1.5 transition-colors @md:grid-cols-[88px_minmax(0,1fr)]",
        dragging && onDrop && "border-border border-dashed",
        over && DROP_ON,
      )}
    >
      <div className="@md:pt-1.5">
        <div className="font-mono text-[11px] font-semibold tracking-[0.04em]" style={{ color: TAG_COLORS.keyword }}>
          {clause}
        </div>
      </div>
      <div className="flex min-h-7 min-w-0 flex-wrap items-center gap-1.5">
        {children}
        {hint ? <span className="text-muted-foreground text-[11.5px]">{hint}</span> : null}
      </div>
    </div>
  );
}

/** A pick's "how": the value itself, a cut of a time, or a summary of many rows. */
function howOptions(k: Kind): [string, string][] {
  const out: [string, string][] = [["", "value"]];
  if (k === "time") for (const g of Object.keys(GRAINS) as Exclude<Grain, "">[]) out.push([`g:${g}`, `by ${GRAIN_TEXT[g]}`]);
  const aggs: Agg[] = k === "number" ? ["count", "count_distinct", "sum", "avg", "min", "max"] : ["count", "count_distinct", "min", "max"];
  for (const a of aggs) out.push([`a:${a}`, a === "count_distinct" ? "count different" : AGG_TEXT[a]]);
  return out;
}
const howOf = (p: Pick) => (p.grain ? `g:${p.grain}` : p.agg ? `a:${p.agg}` : "");
const withHow = (p: Pick, how: string): Pick => ({
  ...p,
  grain: how.startsWith("g:") ? (how.slice(2) as Grain) : "",
  agg: how.startsWith("a:") ? (how.slice(2) as Agg) : "",
});

function Builder({
  schema: s,
  design: d,
  hand,
  dragging,
  sql,
  onChange,
  onAct,
  say,
}: {
  schema: Schema;
  design: Design;
  hand: boolean;
  dragging: boolean;
  sql: string;
  onChange: (d: Design) => void;
  onAct: (a: Act, r: Ref) => void;
  say: string;
}) {
  const names = outputNames(d);
  const qualify = d.joins.length > 0;
  const label = (table: string, column: string) => (qualify && table ? `${table}.${column}` : column);
  const starters = STARTERS.filter((st) => fits(st.design, s));
  const joinable = s.map((t) => t.name).filter((t) => !tablesOf(d).includes(t) && (!d.from || joinsFor(s, d, t).length));
  const keys = groupKeys(d);
  const set = <K extends keyof Design>(k: K, v: Design[K]) => onChange({ ...d, [k]: v });
  const at = <T,>(xs: T[], i: number, v: T) => xs.map((x, j) => (j === i ? v : x));
  const without = <T,>(xs: T[], i: number) => xs.filter((_, j) => j !== i);

  return (
    <div className="@container flex flex-col gap-1 pb-3">
      <div className="flex flex-wrap items-center gap-1.5 px-3.5 pt-0.5 pb-2">
        <span className={cn(EYEBROW, "mr-1")}>Start from</span>
        {starters.map((st) => (
          <button
            key={st.title}
            type="button"
            title={`${st.hint}. Builds it in the design, so you can see how.`}
            onClick={() => onChange(st.design)}
            className={cn("h-6 rounded-md border px-2 text-[11.5px] transition-colors", sql === toSql(st.design, s) ? PICKED : "hover:bg-accent text-muted-foreground hover:text-foreground")}
          >
            {st.title}
          </button>
        ))}
      </div>
      {hand ? (
        <p className="mx-3.5 mb-1 rounded-lg border border-dashed px-3 py-2 text-[12px] text-pretty">
          <span className="text-muted-foreground">The SQL now says more than the design can show, so the design below is the last one it could read. It still runs as written. </span>
          <button type="button" onClick={() => onChange(d)} className="underline underline-offset-2">
            Write the design back
          </button>
        </p>
      ) : null}
      <div className="flex flex-col gap-0.5 px-1.5">
        <Slot
          clause="FROM"
          hint={d.from ? "" : "drag a table here, or pick one"}
          dragging={dragging}
          onDrop={(r) => onAct("pick", { table: r.table, column: "" })}
        >
          {d.from ? (
            <span className={CHIP}>
              <span className="font-mono">{d.from}</span>
              <Drop onClick={() => onChange(withoutTable(d, d.from))} label={`Remove ${d.from}`} />
            </span>
          ) : null}
          {d.joins.map((j, i) => (
            <JoinChip
              key={j.table}
              join={j}
              options={joinsFor(s, { ...d, joins: d.joins.slice(0, i) }, j.table)}
              onChange={(nj) => set("joins", at(d.joins, i, nj))}
              onRemove={() => onChange(withoutTable(d, j.table))}
            />
          ))}
          {joinable.length ? (
            <Choice
              value=""
              label={d.from ? "Join a table" : "Read from a table"}
              options={[["", d.from ? "+ join" : "pick a table"], ...joinable.map((t): [string, string] => [t, t])]}
              onChange={(t) => t && onAct("pick", { table: t, column: "" })}
              mono
            />
          ) : null}
        </Slot>
        {d.from ? (
          <>
            <Slot clause="SELECT" hint={d.picks.length ? "" : "every column; drop one here to choose"} dragging={dragging} onDrop={(r) => onAct("pick", r)}>
              {d.picks.map((p, i) => {
                const c = columnOf(s, p.table, p.column);
                return (
                  <span key={i} className={CHIP}>
                    {p.column === "*" ? (
                      <span>count rows</span>
                    ) : (
                      <>
                        <span className={NAME}>{label(p.table, p.column)}</span>
                        <Choice value={howOf(p)} label={`How to show ${p.column}`} options={howOptions(c ? kindOf(c) : "text")} onChange={(h) => set("picks", at(d.picks, i, withHow(p, h)))} />
                      </>
                    )}
                    <Rename pick={p} name={names[i]} onChange={(as) => set("picks", at(d.picks, i, { ...p, as }))} />
                    <Drop onClick={() => onChange({ ...d, picks: without(d.picks, i), sorts: d.sorts.filter((o) => o.key !== names[i]) })} label={`Remove ${names[i]}`} />
                  </span>
                );
              })}
              {!d.picks.some((p) => p.column === "*") ? (
                <button type="button" onClick={() => set("picks", [...d.picks, { table: "", column: "*", agg: "count", grain: "" }])} className={cn(CHIP, "text-muted-foreground hover:text-foreground border-dashed pr-2")}>
                  <Plus className="size-3" /> count rows
                </button>
              ) : null}
            </Slot>
            <Slot clause="WHERE" hint={d.filters.length ? "" : "every row; drop a column here to keep only some"} dragging={dragging} onDrop={(r) => onAct("filter", r)}>
              {d.filters.map((f, i) => (
                <FilterChip
                  key={i}
                  filter={f}
                  name={label(f.table, f.column)}
                  kind={kindOf(columnOf(s, f.table, f.column) ?? { name: f.column, type: "VARCHAR" })}
                  onChange={(nf) => set("filters", at(d.filters, i, nf))}
                  onRemove={() => set("filters", without(d.filters, i))}
                />
              ))}
            </Slot>
            <Slot
              clause="GROUP BY"
              hint={
                keys.length
                  ? "follows SELECT: every shown value that is not a summary"
                  : hasAgg(d)
                    ? "nothing, so all rows fold into one; drop a column to count per value"
                    : "drop a column to count rows per value"
              }
              dragging={dragging}
              onDrop={(r) => onAct("group", r)}
            >
              {keys.map((p, i) => (
                <span key={i} className={cn(CHIP, "text-muted-foreground pr-2")}>
                  <span className="font-mono">{p.grain ? `${p.grain} of ${label(p.table, p.column)}` : label(p.table, p.column)}</span>
                </span>
              ))}
            </Slot>
            <Slot clause="ORDER BY" hint={d.sorts.length ? "" : "as the lake finds them; drop a column to sort"} dragging={dragging} onDrop={(r) => onAct("sort", r)}>
              {d.sorts.map((o, i) => (
                <span key={i} className={CHIP}>
                  <Choice value={o.key} label="Sort by" options={names.map((n): [string, string] => [n, n])} onChange={(key) => set("sorts", at(d.sorts, i, { ...o, key }))} mono />
                  <button
                    type="button"
                    onClick={() => set("sorts", at(d.sorts, i, { ...o, desc: !o.desc }))}
                    className="hover:bg-accent h-6 rounded px-1.5 text-[11.5px]"
                    title="Flip the order"
                  >
                    {o.desc ? "largest first" : "smallest first"}
                  </button>
                  <Drop onClick={() => set("sorts", without(d.sorts, i))} label={`Stop sorting by ${o.key}`} />
                </span>
              ))}
              {names.some((n) => !d.sorts.some((o) => o.key === n)) ? (
                <Choice
                  value=""
                  label="Sort by a shown column"
                  options={[["", "+ sort"], ...names.filter((n) => !d.sorts.some((o) => o.key === n)).map((n): [string, string] => [n, n])]}
                  onChange={(key) => key && set("sorts", [...d.sorts, { key, desc: true }])}
                  mono
                />
              ) : null}
            </Slot>
            <Slot clause="LIMIT" hint="" dragging={false}>
              <Seg
                small
                label="How many rows at most"
                value={(["10", "100", "1000", "0"].includes(String(d.limit)) ? String(d.limit) : "") as string}
                options={[
                  ["10", "10"],
                  ["100", "100"],
                  ["1000", "1,000"],
                  ["0", "all", { title: "No LIMIT: the page still shows at most 1,000 rows" }],
                ]}
                onChange={(v) => set("limit", Number(v))}
              />
              <input
                type="number"
                min={0}
                value={d.limit || ""}
                placeholder="all"
                onChange={(e) => set("limit", Math.max(0, Math.floor(Number(e.target.value) || 0)))}
                aria-label="Rows at most"
                // FIELD sets h-8 w-full and cn only joins, so this small field spells its own look.
                className="bg-background/70 focus-visible:ring-ring/50 h-7 w-24 rounded-md border px-2 font-mono text-[12px] outline-none focus-visible:ring-[3px]"
              />
            </Slot>
          </>
        ) : null}
      </div>
      {say ? (
        <p role="status" className="mx-3.5 mt-1 rounded-md border border-warning/40 bg-warning/10 px-2.5 py-1.5 text-[12px]">
          {say}
        </p>
      ) : null}
    </div>
  );
}

/** A pick's name in the answer: blank keeps the automatic one. */
function Rename({ pick, name, onChange }: { pick: Pick; name: string; onChange: (as: string | undefined) => void }) {
  const [edit, setEdit] = useState(false);
  if (!edit)
    return (
      <button type="button" onClick={() => setEdit(true)} className="text-muted-foreground hover:text-foreground hover:bg-accent h-6 rounded px-1 font-mono text-[11px]" title="Rename it in the answer (AS)">
        as {name}
      </button>
    );
  return (
    <input
      autoFocus
      defaultValue={pick.as ?? ""}
      placeholder={name}
      aria-label="Name in the answer"
      onBlur={(e) => {
        setEdit(false);
        const v = e.target.value.trim().replace(/\s+/g, "_");
        onChange(v || undefined);
      }}
      onKeyDown={(e) => {
        if (e.key === "Enter") e.currentTarget.blur();
        if (e.key === "Escape") setEdit(false);
      }}
      className="bg-background h-6 w-24 rounded border px-1 font-mono text-[11.5px] outline-none focus-visible:ring-2"
    />
  );
}

function JoinChip({ join: j, options, onChange, onRemove }: { join: Join; options: Join[]; onChange: (j: Join) => void; onRemove: () => void }) {
  const keyOf = (x: Join) => `${x.left.table}.${x.left.column}=${x.column}`;
  return (
    <span className={cn(CHIP, "flex-wrap")}>
      <button
        type="button"
        onClick={() => onChange({ ...j, outer: !j.outer })}
        className="hover:bg-accent h-6 rounded px-1 font-mono text-[11px] font-semibold"
        style={{ color: TAG_COLORS.keyword }}
        title={j.outer ? "LEFT JOIN keeps rows with no match. Click for JOIN, which drops them." : "JOIN drops rows with no match. Click for LEFT JOIN, which keeps them."}
      >
        {j.outer ? "LEFT JOIN" : "JOIN"}
      </button>
      <span className="font-mono">{j.table}</span>
      <span className="text-muted-foreground">on</span>
      {options.length > 1 ? (
        <Choice
          value={keyOf(j)}
          label={`Join ${j.table} on`}
          options={options.map((o): [string, string] => [keyOf(o), `${o.left.table}.${o.left.column}`])}
          onChange={(k) => {
            const o = options.find((x) => keyOf(x) === k);
            if (o) onChange({ ...o, outer: j.outer });
          }}
          mono
        />
      ) : (
        <span className="text-muted-foreground px-1 font-mono">{j.column}</span>
      )}
      <Drop onClick={onRemove} label={`Remove ${j.table}`} />
    </span>
  );
}

function FilterChip({ filter: f, name, kind, onChange, onRemove }: { filter: Filter; name: string; kind: Kind; onChange: (f: Filter) => void; onRemove: () => void }) {
  const needs = f.op !== "is empty" && f.op !== "is set";
  const timeAsDate = kind === "time" && (f.value === "" || /^\d{4}-\d{2}-\d{2}$/.test(f.value));
  return (
    <span className={cn(CHIP, !filterReady(f) && "border-dashed")}>
      <span className={NAME}>{name}</span>
      <Choice value={f.op} label={`How to compare ${f.column}`} options={opsFor(kind).map((o): [Op, string] => [o, OP_TEXT[o]])} onChange={(op) => onChange({ ...f, op })} />
      {needs ? (
        kind === "bool" ? (
          <Choice value={f.value === "false" ? "false" : "true"} label="Value" options={[["true", "true"], ["false", "false"]]} onChange={(value) => onChange({ ...f, value })} mono />
        ) : (
          <input
            type={timeAsDate ? "date" : "text"}
            inputMode={kind === "number" ? "numeric" : undefined}
            value={f.value}
            placeholder={kind === "number" ? "0" : "text"}
            onChange={(e) => onChange({ ...f, value: e.target.value })}
            aria-label={`Value for ${f.column}`}
            className="bg-background/70 h-6 w-28 rounded border px-1.5 font-mono text-[11.5px] outline-none focus-visible:ring-2"
          />
        )
      ) : null}
      <Drop onClick={onRemove} label={`Remove the filter on ${f.column}`} />
    </span>
  );
}

// ── the plain words ─────────────────────────────────────────────────────────

function Explain({ design }: { design: Design | null }) {
  const lines = design ? explain(design) : [];
  return (
    <div className="@container border-t px-3.5 pt-2.5 pb-3">
      <div className={cn(EYEBROW, "pb-1.5")}>In plain words</div>
      {lines.length ? (
        <dl className="grid grid-cols-[72px_minmax(0,1fr)] gap-x-2 gap-y-1 text-[12.5px] @md:grid-cols-[88px_minmax(0,1fr)]">
          {lines.map((l, i) => (
            <div key={i} className="contents">
              <dt className="pt-px font-mono text-[11px] font-semibold" style={{ color: TAG_COLORS.keyword }}>
                {l.clause}
              </dt>
              <dd className="text-pretty">{l.text}</dd>
            </div>
          ))}
        </dl>
      ) : (
        <p className="text-muted-foreground text-[12px]">
          {design ? "Pick a table to read from, and each clause is said here in one line." : "Written by hand, so the designer cannot say it in words; it runs as written."}
        </p>
      )}
    </div>
  );
}

// ── the editor ──────────────────────────────────────────────────────────────

/** The highlight colours of every code view (code-highlight.ts), so the editor reads like the file pages. */
const STYLE = HighlightStyle.define(
  (Object.keys(RULE_TAGS) as RuleId[]).map((id) => {
    const r: RuleLook = RULE_LOOK[id];
    return { tag: RULE_TAGS[id], color: TAG_COLORS[r.name], ...r.look };
  }),
);

const THEME = EditorView.theme({
  "&": { fontSize: "12.5px", backgroundColor: "transparent", color: "var(--foreground)" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "1.6", minHeight: "9.5em" },
  ".cm-content": { padding: "8px 0 10px", caretColor: "var(--foreground)" },
  ".cm-line": { padding: "0 14px" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--foreground)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection": {
    backgroundColor: "color-mix(in oklch, var(--tone-blue) 24%, transparent)",
  },
  ".cm-placeholder": { color: "var(--muted-foreground)" },
  ".cm-matchingBracket": { backgroundColor: "color-mix(in oklch, var(--tone-blue) 18%, transparent)", outline: "none" },
  ".cm-tooltip": {
    backgroundColor: "var(--popover)",
    color: "var(--popover-foreground)",
    border: "1px solid var(--border)",
    borderRadius: "8px",
    overflow: "hidden",
    boxShadow: "0 8px 24px rgb(0 0 0 / 0.18)",
  },
  ".cm-tooltip.cm-tooltip-autocomplete > ul": { fontFamily: "var(--font-mono)", fontSize: "12px", maxHeight: "16em" },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li": { padding: "2px 10px" },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li[aria-selected]": {
    backgroundColor: "color-mix(in oklch, var(--tone-blue) 20%, transparent)",
    color: "var(--foreground)",
  },
  ".cm-completionDetail": { color: "var(--muted-foreground)", fontStyle: "normal", marginLeft: "10px" },
  ".cm-completionMatchedText": { textDecoration: "none", fontWeight: "600" },
});

/** Autocomplete for the lake's own tables, each column with its type. */
function namespace(s?: Schema): SQLNamespace {
  const out: Record<string, Completion[]> = {};
  for (const t of s ?? []) out[t.name] = t.columns.map((c) => ({ label: c.name, type: "property", detail: c.type.toLowerCase() }));
  return out;
}
const language = (s?: Schema) => sqlLang({ dialect: PostgreSQL, schema: namespace(s), upperCaseKeywords: true });

/** Marks a change that came from the builder, so it is not read back as typing. */
const FROM_DESIGN = Annotation.define<boolean>();

function SqlEditor({ value, schema, onChange, onRun }: { value: string; schema?: Schema; onChange: (v: string) => void; onRun: () => void }) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const [lang] = useState(() => new Compartment());
  const cb = useRef({ onChange, onRun });
  useLayoutEffect(() => {
    cb.current = { onChange, onRun };
  });
  const first = useRef(value);
  const firstSchema = useRef(schema);

  useEffect(() => {
    const v = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: first.current,
        extensions: [
          Prec.highest(keymap.of([{ key: "Mod-Enter", run: () => (cb.current.onRun(), true) }])),
          history(),
          closeBrackets(),
          bracketMatching(),
          autocompletion({ icons: false }),
          keymap.of([...closeBracketsKeymap, ...defaultKeymap, ...historyKeymap, ...completionKeymap]),
          lang.of(language(firstSchema.current)),
          syntaxHighlighting(STYLE),
          THEME,
          EditorView.lineWrapping,
          placeholder("SELECT … FROM …"),
          EditorView.contentAttributes.of({ "aria-label": "SQL", spellcheck: "false" }),
          EditorView.updateListener.of((u) => {
            if (u.docChanged && !u.transactions.some((t) => t.annotation(FROM_DESIGN))) cb.current.onChange(u.state.doc.toString());
          }),
        ],
      }),
    });
    view.current = v;
    return () => v.destroy();
  }, [lang]);

  useEffect(() => {
    const v = view.current;
    if (v && v.state.doc.toString() !== value)
      v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value }, annotations: FROM_DESIGN.of(true) });
  }, [value]);

  const ns = useMemo(() => language(schema), [schema]);
  useEffect(() => view.current?.dispatch({ effects: lang.reconfigure(ns) }), [lang, ns]);

  return <div ref={host} className="bg-muted/25 border-t" />;
}

// ── the answer ──────────────────────────────────────────────────────────────

const cellText = (v: unknown, column: string) => {
  if (v === null || v === undefined) return "∅";
  if (typeof v === "number") return /_ts$|_oid$|_id$|year/.test(column) ? String(v) : num(v);
  return typeof v === "object" ? JSON.stringify(v) : String(v);
};
/** A Unix-seconds time as a date, for a *_ts cell's tooltip. */
const tsTitle = (v: unknown, column: string) =>
  typeof v === "number" && /_ts$/.test(column) && v > 0 && v < 1e11 ? new Date(v * 1000).toISOString().replace("T", " ").slice(0, 19) + " UTC" : undefined;

function Results({ run }: { run: Run }) {
  const out = run.out;
  const rows = useMemo(() => (out ? maskRows(out.columns, out.rows as unknown[][]) : []), [out]);
  const right = useMemo(
    () => (out ? out.columns.map((_, j) => rows.some((r) => typeof r[j] === "number") && rows.every((r) => r[j] === null || typeof r[j] === "number")) : []),
    [out, rows],
  );
  return (
    <Panel
      title="Answer"
      description={
        out && !run.error
          ? `${num(rows.length)} ${rows.length === 1 ? "row" : "rows"}${out.truncated ? `, the first ${num(rows.length)} only` : ""} · ${Math.round(run.ms ?? 0)} ms${run.busy ? " · running…" : ""}`
          : run.busy
            ? "running…"
            : undefined
      }
    >
      {run.error ? (
        <div className="px-3.5 pt-1 pb-3">
          <p className="rounded-lg border border-[var(--tone-red)]/35 bg-[var(--tone-red)]/8 px-3 py-2 font-mono text-[12px] break-words whitespace-pre-wrap">{run.error}</p>
        </div>
      ) : !out ? (
        <Note>{run.busy ? "Asking the lake…" : "Run the SQL to see its answer here."}</Note>
      ) : !rows.length ? (
        <Note>No rows answer this. Loosen a filter in WHERE, or join with LEFT JOIN.</Note>
      ) : (
        <div className={cn("max-h-[60vh] overflow-auto transition-opacity", run.busy && "opacity-60")}>
          <table className={GRID.table}>
            <thead className="bg-card sticky top-0 z-10 shadow-[inset_0_-1px_0_var(--border)]">
              <tr>
                {out.columns.map((c, j) => (
                  <th key={j} className={cn(GRID.th, "normal-case tracking-normal font-mono", right[j] && "text-right")}>
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, i) => (
                <tr key={i} className="hover:bg-accent/40">
                  {row.map((v, j) => {
                    const c = out.columns[j];
                    const t = cellText(v as JsonValue, c);
                    return (
                      <td
                        key={j}
                        className={cn(
                          GRID.td,
                          GRID.mono,
                          "max-w-[28rem] truncate",
                          right[j] && "text-right tabular-nums",
                          (v === null || v === HIDDEN) && "text-muted-foreground italic",
                        )}
                        title={tsTitle(v, c) ?? t}
                      >
                        {t}
                      </td>
                    );
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}

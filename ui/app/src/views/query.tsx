// The SQL designer (atlas/prd/0002-ahto-ui-code-browser.md, chunk 24; written for ahto on 2026-11-24): the
// Query lens's way to ask the lake. The lake's own tables and columns sit on the left (read through RunQuery from
// information_schema, never a list kept here); a column is dragged, or tapped, onto a clause of the builder
// (FROM, SELECT, WHERE, GROUP BY, ORDER BY, LIMIT), or added from each clause's own + menu; any part can also be
// written as free SQL (an expression, a condition, a sort) right in its clause (chunk 28). The builder writes the
// SQL into a real SQL editor, says each clause in one plain line, and runs it. Typing in the editor reads back into
// the builder (query-data.ts parseSql); only shapes it cannot hold (HAVING, WITH, UNION …) say "edited by hand",
// and those still run. A failed run says the error's kind, line and column and underlines the spot (chunk 28).
// Private columns (emails, raw headers) are never offered, and any that come back are masked on screen.
import { autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap, type Completion } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap } from "@codemirror/commands";
import { PostgreSQL, sql as sqlLang, type SQLNamespace } from "@codemirror/lang-sql";
import { bracketMatching, HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { Annotation, Compartment, EditorState, Prec, StateEffect, StateField } from "@codemirror/state";
import { Decoration, EditorView, keymap, placeholder, type DecorationSet } from "@codemirror/view";
import type { JsonValue } from "@bufbuild/protobuf";
import { cn } from "@inorbithr/ui/frame/cn";
import { ChevronDown, ChevronRight, GripVertical, Plus, Search, Table2, X } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type DragEvent, type ReactNode } from "react";
import { ApiError, getInfo, useLoad, type QueryFault } from "../api.ts";
import { RULE_LOOK, TAG_COLORS, type RuleId, type RuleLook } from "../code-highlight.ts";
import { RULE_TAGS } from "../code-highlight-parse.ts";
import { sqlOf } from "../code-route.ts";
import { perFrame, useFrame } from "../frame.ts";
import { CopyButton, EYEBROW, FIELD, GRID, Note, outlineButton, Panel, Pill, PICKED, Seg, useMedia } from "../parts.tsx";
import {
  AGG_TEXT,
  EMPTY,
  GRAIN_TEXT,
  GRAINS,
  HIDDEN,
  OP_TEXT,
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
  readTyped,
  schemaOf,
  settle,
  spotOf,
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
  tablesNote,
} from "../query-data.ts";
import { askQuery, getSchema, unserved, type QueryAnswer } from "../source.ts";
import { num } from "./lenses.tsx";
import { NotYet } from "./workbench.tsx";

// ── the lake's schema ───────────────────────────────────────────────────────

let schemaOnce: Promise<Schema> | null = null;
/** The lake's tables and columns, asked once per page; asked again after a failure. */
function loadSchema(): Promise<Schema> {
  schemaOnce ??= getSchema().then(
    (r) => schemaOf(r),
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

/** One run: the SQL as sent, and its answer or its failure; `fault` is where and why, when the lake said. `live`
 *  while this run's rows are arriving (StreamQuery); `out` is the last run's answer while a new one has none yet. */
type Run = { busy: boolean; live?: boolean; sql?: string; out?: QueryAnswer; error?: string; fault?: QueryFault; off?: boolean; ms?: number };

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
    setRun((r) => ({ ...r, busy: true, live: false }));
    // The rows so far are drawn at most once a frame, however fast the messages come.
    const frame = perFrame<QueryAnswer>((out) => {
      if (!c.signal.aborted) setRun({ busy: true, live: true, sql, out, ms: performance.now() - t0 });
    });
    c.signal.addEventListener("abort", frame.cancel, { once: true });
    askQuery(sql, ROWS, frame.push, c.signal).then(
      (out) => {
        frame.cancel();
        if (!c.signal.aborted) setRun({ busy: false, sql, out, ms: performance.now() - t0 });
      },
      (e: unknown) => {
        frame.cancel();
        if (!c.signal.aborted)
          setRun({ busy: false, sql, off: unserved(e), error: e instanceof Error ? e.message : "failed", fault: e instanceof ApiError ? e.query : undefined });
      },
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

  // The editor shows what is typed at once (it is CodeMirror's own document). The page learns of it a frame later (one
  // frame for a burst of keys, the latest text winning): the parse and the re-render of the builder, the SQL box and the answer are what typing cost.
  // `text` is always the current text, so a run reads that, not the last frame's.
  const text = useRef(sql);
  // One function for the editor's life: a new one each render made its value-sync effect ([value, latest]) run, and read the whole document (doc.toString()), on every render.
  const latest = useCallback(() => text.current, []);
  const heard = useFrame<string>((t) => {
    setSql(t);
    if (!s) return;
    const r = readTyped(t, s, design);
    setDesign(r.design);
    setHand(r.hand);
  });
  // The builder's every change writes the SQL anew and asks for the answer a moment later.
  const apply = useCallback(
    (next: Design) => {
      if (!s) return;
      const { design: d, dropped } = settle(next);
      if (dropped.length)
        setSay(`No longer sorted by ${dropped.join(", ")}: a grouped or DISTINCT answer can sort only by what it shows. Show it first, then sort by it.`);
      const q = toSql(d, s);
      heard.cancel();
      text.current = q;
      setDesign(d);
      setSql(q);
      setHand(false);
      clearTimeout(timer.current);
      if (q) timer.current = setTimeout(() => go(q), 350);
    },
    [s, go, heard],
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
        text.current = q;
        setSql(q);
        go(q);
      }
    }
  }, [given, s, sch.error, go]);

  const typed = (t: string) => {
    text.current = t;
    heard.push(t);
  };
  const runNow = () => {
    heard.flush();
    go(text.current);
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
            description="add from each clause, or drag a column onto it"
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
              <Note>{sch.error ? tablesNote(sch.error) : "Reading the lake's tables…"}</Note>
            )}
          </Panel>
          <Panel
            title="SQL"
            description={hand ? undefined : "⌘↵ runs it"}
            aside={
              <span className="flex items-center gap-2">
                {hand ? (
                  <Pill tone="warn" title="The SQL says more than the builder can hold (HAVING, WITH, UNION, OFFSET, a subquery in FROM, a table alias). It still runs; changing the design writes it anew.">
                    edited by hand
                  </Pill>
                ) : null}
                <CopyButton text={sql} className="h-6" />
              </span>
            }
          >
            <SqlEditor value={sql} schema={s} onChange={typed} onRun={runNow} onBlur={heard.flush} latest={latest} mark={markOf(run, sql)} />
            <div className="flex flex-wrap items-center gap-3 border-t px-3.5 py-2.5">
              <button type="button" onClick={runNow} disabled={run.busy || !sql.trim()} className={cn(outlineButton, "h-7 px-2.5 text-[12px]")}>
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
                          title={`${c.name} · ${c.type}${c.description ? `: ${c.description}` : ""}. Drag it onto a clause, or tap for the choices.`}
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

/** A "+ …" menu over grouped choices; its first line is its own label, so picking resets it. */
type Group = { label: string; options: [string, string][] };
function AddMenu({ text, label, groups, onPick }: { text: string; label: string; groups: Group[]; onPick: (v: string) => void }) {
  const live = groups.filter((g) => g.options.length);
  if (!live.length) return null;
  return (
    <label className={cn(CHIP, "text-muted-foreground hover:text-foreground relative border-dashed pr-0.5 pl-0")}>
      <span className="sr-only">{label}</span>
      <select
        value=""
        onChange={(e) => e.target.value && onPick(e.target.value)}
        className="field-sizing-content h-6 cursor-pointer appearance-none bg-transparent pr-5 pl-2 text-[12px] outline-none focus-visible:ring-2"
      >
        <option value="">{text}</option>
        {live.map((g) => (
          <optgroup key={g.label} label={g.label}>
            {g.options.map(([v, t]) => (
              <option key={v} value={v}>
                {t}
              </option>
            ))}
          </optgroup>
        ))}
      </select>
      <ChevronDown className="pointer-events-none absolute right-1 size-3" />
    </label>
  );
}

/** Free SQL inside a chip: an expression, a condition or a sort. Enter or leaving it keeps the text; Escape undoes;
 *  emptied, the part goes. It is written into the query as typed; the lake checks it when it runs. */
function ExprInput({ value, label, placeholder, autoFocus, onCommit }: { value: string; label: string; placeholder?: string; autoFocus?: boolean; onCommit: (v: string) => void }) {
  return (
    <input
      key={value}
      defaultValue={value}
      autoFocus={autoFocus}
      placeholder={placeholder}
      aria-label={label}
      title={label}
      spellCheck={false}
      autoComplete="off"
      onBlur={(e) => {
        const v = e.target.value.trim();
        if (v !== value.trim() || !v) onCommit(v);
      }}
      onKeyDown={(e) => {
        if (e.key === "Enter") e.currentTarget.blur();
        if (e.key === "Escape") {
          e.currentTarget.value = value;
          e.currentTarget.blur();
        }
      }}
      className="bg-background/70 field-sizing-content h-6 max-w-full min-w-28 rounded border px-1.5 font-mono text-[11.5px] outline-none focus-visible:ring-2"
    />
  );
}

/** "+ expression": a button that opens an empty ExprInput and adds what is typed in it. */
function ExprAdd({ text, label, placeholder, onAdd }: { text: string; label: string; placeholder: string; onAdd: (v: string) => void }) {
  const [open, setOpen] = useState(false);
  if (open)
    return (
      <ExprInput
        value=""
        autoFocus
        label={label}
        placeholder={placeholder}
        onCommit={(v) => {
          setOpen(false);
          if (v) onAdd(v);
        }}
      />
    );
  return (
    <button type="button" onClick={() => setOpen(true)} title={label} className={cn(CHIP, "text-muted-foreground hover:text-foreground border-dashed pr-2")}>
      <Plus className="size-3" /> {text}
    </button>
  );
}

const ADD = cn(CHIP, "text-muted-foreground hover:text-foreground border-dashed pr-2");
/** A column as a menu value, and back. */
const colValue = (table: string, column: string) => `c:${table}\t${column}`;
const refOfValue = (v: string): Ref => {
  const [table, column] = v.slice(2).split("\t");
  return { table, column };
};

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
  const used = tablesOf(d);
  const joinable = s.map((t) => t.name).filter((t) => !used.includes(t) && (!d.from || joinsFor(s, d, t).length));
  const keys = groupKeys(d);
  const set = <K extends keyof Design>(k: K, v: Design[K]) => onChange({ ...d, [k]: v });
  const at = <T,>(xs: T[], i: number, v: T) => xs.map((x, j) => (j === i ? v : x));
  const without = <T,>(xs: T[], i: number) => xs.filter((_, j) => j !== i);

  // Every column the design can reach: its own tables', then each table that joins on a shared key (added on pick).
  const columns = (skip?: (r: Ref) => boolean): Group[] =>
    [...used, ...joinable].map((t) => ({
      label: used.includes(t) ? t : `${t} (joins on ${joinsFor(s, d, t)[0]?.column ?? "a key"})`,
      options: (s.find((x) => x.name === t)?.columns ?? [])
        .filter((c) => !skip?.({ table: t, column: c.name }))
        .map((c): [string, string] => [colValue(t, c.name), `${c.name}  ·  ${KIND_MARK[kindOf(c)]}`]),
    }));

  /** Change one pick, and keep the sorts that named it pointing at its new name. */
  const rePick = (i: number, p: Pick) => {
    const next = { ...d, picks: at(d.picks, i, p) };
    const was = names[i];
    const now = outputNames(next)[i];
    onChange({ ...next, sorts: d.sorts.map((o) => (o.expr === undefined && !o.ref && o.key === was ? { ...o, key: now } : o)) });
  };
  const dropPick = (i: number) => onChange({ ...d, picks: without(d.picks, i), sorts: d.sorts.filter((o) => o.ref || o.expr !== undefined || o.key !== names[i]) });
  // Back to SELECT *: a sort on a shown column keeps sorting by that column; a sort on a summary goes with it.
  const allColumns = () =>
    onChange({
      ...d,
      picks: [],
      sorts: d.sorts.flatMap((o) => {
        if (o.ref || o.expr !== undefined) return [o];
        const p = d.picks[names.indexOf(o.key)];
        return p && p.expr === undefined && !p.agg && !p.grain && p.column !== "*" ? [{ key: "", desc: o.desc, ref: { table: p.table, column: p.column } }] : [];
      }),
    });
  const sortedRef = (r: Ref) => d.sorts.some((o) => o.ref?.table === r.table && o.ref.column === r.column);
  const unsorted = names.filter((n) => !d.sorts.some((o) => !o.ref && o.expr === undefined && o.key === n));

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
        <Slot clause="FROM" hint={d.from ? "" : "drag a table here, or pick one"} dragging={dragging} onDrop={(r) => onAct("pick", { table: r.table, column: "" })}>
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
            <Slot clause="SELECT" hint={d.picks.length ? "" : "every column (*)"} dragging={dragging} onDrop={(r) => onAct("pick", r)}>
              <button
                type="button"
                onClick={() => set("distinct", !d.distinct)}
                aria-pressed={d.distinct}
                title={d.distinct ? "DISTINCT: each different row once. Click to show every row." : "Click for DISTINCT: each different row once."}
                className={cn(CHIP, "pr-2 font-mono text-[11px] font-semibold", d.distinct ? PICKED : "text-muted-foreground hover:text-foreground border-dashed font-normal")}
              >
                DISTINCT
              </button>
              {d.picks.map((p, i) => {
                const c = columnOf(s, p.table, p.column);
                return (
                  <span key={i} className={CHIP}>
                    {p.expr !== undefined ? (
                      <ExprInput value={p.expr} label="An expression to show" onCommit={(e) => (e ? rePick(i, { ...p, expr: e }) : dropPick(i))} />
                    ) : p.column === "*" ? (
                      <span>count rows</span>
                    ) : (
                      <>
                        <span className={NAME}>{label(p.table, p.column)}</span>
                        <Choice value={howOf(p)} label={`How to show ${p.column}`} options={howOptions(c ? kindOf(c) : "text")} onChange={(h) => rePick(i, withHow(p, h))} />
                      </>
                    )}
                    <Rename pick={p} name={names[i]} onChange={(as) => rePick(i, { ...p, as })} />
                    <Drop onClick={() => dropPick(i)} label={`Remove ${names[i]}`} />
                  </span>
                );
              })}
              <AddMenu text="+ column" label="Show a column" groups={columns()} onPick={(v) => onAct("pick", refOfValue(v))} />
              {!d.picks.some((p) => p.column === "*" && p.expr === undefined) ? (
                <button type="button" onClick={() => set("picks", [...d.picks, { table: "", column: "*", agg: "count", grain: "" }])} className={ADD}>
                  <Plus className="size-3" /> count rows
                </button>
              ) : null}
              <ExprAdd
                text="expression"
                label="Show an expression, in SQL"
                placeholder="length(path) · CASE WHEN … END"
                onAdd={(expr) => set("picks", [...d.picks, { table: "", column: "", agg: "", grain: "", expr }])}
              />
              {d.picks.length ? (
                <button type="button" onClick={allColumns} className={ADD} title="Show every column again (SELECT *)">
                  all columns
                </button>
              ) : null}
            </Slot>
            <Slot clause="WHERE" hint={d.filters.length ? "" : "every row"} dragging={dragging} onDrop={(r) => onAct("filter", r)}>
              {d.filters.map((f, i) =>
                f.expr !== undefined ? (
                  <span key={i} className={CHIP}>
                    <ExprInput value={f.expr} label="A condition, in SQL" onCommit={(e) => set("filters", e ? at(d.filters, i, { ...f, expr: e }) : without(d.filters, i))} />
                    <Drop onClick={() => set("filters", without(d.filters, i))} label="Remove the condition" />
                  </span>
                ) : (
                  <FilterChip
                    key={i}
                    filter={f}
                    name={label(f.table, f.column)}
                    kind={kindOf(columnOf(s, f.table, f.column) ?? { name: f.column, type: "VARCHAR" })}
                    onChange={(nf) => set("filters", at(d.filters, i, nf))}
                    onRemove={() => set("filters", without(d.filters, i))}
                  />
                ),
              )}
              <AddMenu text="+ condition" label="Keep only rows where a column…" groups={columns()} onPick={(v) => onAct("filter", refOfValue(v))} />
              <ExprAdd
                text="SQL condition"
                label="A condition, in SQL (OR, IN, BETWEEN, a function…)"
                placeholder="kind = 'a' OR size > 100"
                onAdd={(expr) => set("filters", [...d.filters, { table: "", column: "", op: "=", value: "", expr }])}
              />
            </Slot>
            <Slot
              clause="GROUP BY"
              hint={keys.length ? "" : hasAgg(d) ? "nothing, so all rows fold into one" : "add a column to count rows per value"}
              dragging={dragging}
              onDrop={(r) => onAct("group", r)}
            >
              {keys.map((p) => {
                const i = d.picks.indexOf(p);
                const shown = p.expr !== undefined ? p.expr.trim() : p.grain ? `${p.grain} of ${label(p.table, p.column)}` : label(p.table, p.column);
                return (
                  <span key={i} className={CHIP} title="A shown value that is not a summary: SELECT decides the groups">
                    <span className={NAME}>{shown}</span>
                    <Drop onClick={() => dropPick(i)} label={`Stop grouping by ${names[i]}`} />
                  </span>
                );
              })}
              <AddMenu text="+ group by" label="Group rows by a column" groups={columns()} onPick={(v) => onAct("group", refOfValue(v))} />
            </Slot>
            <Slot clause="ORDER BY" hint={d.sorts.length ? "" : "as the lake finds them"} dragging={dragging} onDrop={(r) => onAct("sort", r)}>
              {d.sorts.map((o, i) => (
                <span key={i} className={CHIP}>
                  {o.expr !== undefined ? (
                    <ExprInput value={o.expr} label="Sort by an expression, in SQL" onCommit={(e) => set("sorts", e ? at(d.sorts, i, { ...o, expr: e }) : without(d.sorts, i))} />
                  ) : o.ref ? (
                    <span className={NAME}>{label(o.ref.table, o.ref.column)}</span>
                  ) : (
                    <Choice value={o.key} label="Sort by" options={(names.includes(o.key) ? names : [o.key, ...names]).map((n): [string, string] => [n, n])} onChange={(key) => set("sorts", at(d.sorts, i, { ...o, key }))} mono />
                  )}
                  {/* NULLS FIRST or LAST is written after the direction, so such a sort keeps both in its own text. */}
                  {o.expr === undefined || !/\bnulls\b/i.test(o.expr) ? (
                    <button type="button" onClick={() => set("sorts", at(d.sorts, i, { ...o, desc: !o.desc }))} className="hover:bg-accent h-6 rounded px-1.5 text-[11.5px]" title="Flip the order">
                      {o.desc ? "largest first" : "smallest first"}
                    </button>
                  ) : null}
                  <Drop onClick={() => set("sorts", without(d.sorts, i))} label="Stop sorting by it" />
                </span>
              ))}
              <AddMenu
                text="+ sort"
                label="Sort by a column"
                groups={[{ label: "in the answer", options: unsorted.map((n): [string, string] => [`n:${n}`, n]) }, ...columns(sortedRef)]}
                onPick={(v) => (v.startsWith("n:") ? set("sorts", [...d.sorts, { key: v.slice(2), desc: true }]) : onAct("sort", refOfValue(v)))}
              />
              <ExprAdd
                text="expression"
                label="Sort by an expression, in SQL"
                placeholder="length(path) DESC NULLS LAST"
                onAdd={(e) => {
                  // A trailing DESC or ASC is the direction; NULLS FIRST or LAST stays in the text.
                  const m = /^(.*?)\s+(desc|asc)$/i.exec(e);
                  set("sorts", [...d.sorts, m ? { key: "", desc: m[2].toLowerCase() === "desc", expr: m[1] } : { key: "", desc: false, expr: e }]);
                }}
              />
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
  ".cm-fault": {
    textDecoration: "underline wavy var(--tone-red)",
    textUnderlineOffset: "3px",
    backgroundColor: "color-mix(in oklch, var(--tone-red) 14%, transparent)",
    borderRadius: "2px",
  },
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

/** The place a failed run's SQL went wrong, underlined in the editor while the text is still the SQL that ran. */
type Mark = { from: number; to: number } | null;
const setMark = StateEffect.define<Mark>();
const FAULT = Decoration.mark({ class: "cm-fault" });
const faultField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(marks, tr) {
    let out = tr.docChanged ? Decoration.none : marks;
    for (const e of tr.effects)
      if (e.is(setMark)) {
        const len = tr.state.doc.length;
        const m = e.value;
        out = m && len > 0 ? Decoration.set([FAULT.range(Math.min(m.from, len - 1), Math.max(Math.min(m.to, len), Math.min(m.from, len - 1) + 1))]) : Decoration.none;
      }
    return out;
  },
  provide: (f) => EditorView.decorations.from(f),
});

/** The span to underline: the lake's position in the SQL that ran, only while the editor still holds that SQL. */
function markOf(run: Run, sql: string): Mark {
  const at = run.fault?.position;
  if (run.busy || at === undefined || run.sql !== sql) return null;
  return { from: at, to: at + Math.max(run.fault?.length ?? 0, 1) };
}

function SqlEditor({
  value,
  schema,
  onChange,
  onRun,
  onBlur,
  latest,
  mark = null,
}: {
  value: string;
  schema?: Schema;
  onChange: (v: string) => void;
  onRun: () => void;
  onBlur: () => void;
  /** The text as it is now: `value` trails it by up to a frame while one types, and the editor must not be set back to that. */
  latest: () => string;
  mark?: Mark;
}) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const [lang] = useState(() => new Compartment());
  const cb = useRef({ onChange, onRun, onBlur });
  useLayoutEffect(() => {
    cb.current = { onChange, onRun, onBlur };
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
          faultField,
          syntaxHighlighting(STYLE),
          THEME,
          EditorView.lineWrapping,
          placeholder("SELECT … FROM …"),
          EditorView.contentAttributes.of({ "aria-label": "SQL", spellcheck: "false" }),
          EditorView.domEventHandlers({ blur: () => void cb.current.onBlur() }),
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
    const want = latest();
    if (v && v.state.doc.toString() !== want)
      v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: want }, annotations: FROM_DESIGN.of(true) });
  }, [value, latest]);

  const ns = useMemo(() => language(schema), [schema]);
  useEffect(() => view.current?.dispatch({ effects: lang.reconfigure(ns) }), [lang, ns]);

  const from = mark?.from ?? -1;
  const to = mark?.to ?? -1;
  useEffect(() => view.current?.dispatch({ effects: setMark.of(from < 0 ? null : { from, to }) }), [from, to, value]);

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

/** A failed run: what kind of error (parser, binder, catalog …), the lake's own line, and where in the SQL, as a
 *  line and column with the line shown and the spot marked under it. In public mode the lake keeps where and why
 *  to itself, and the page says so rather than leave the generic line unexplained. */
function Failure({ run }: { run: Run }) {
  const info = useLoad(getInfo, "info");
  const f = run.fault;
  const spot = f?.position !== undefined && run.sql !== undefined ? spotOf(run.sql, f.position, f.length) : null;
  // The marker sits under the spot; tabs before it are kept so it lines up under a tabbed line too.
  const lead = spot ? spot.text.slice(0, spot.from).replace(/[^\t]/g, " ") : "";
  return (
    <div className="px-3.5 pt-1 pb-3">
      <div role="alert" className="flex flex-col gap-2 rounded-lg border border-[var(--tone-red)]/35 bg-[var(--tone-red)]/8 px-3 py-2.5">
        {f ? (
          <>
            <p className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-[12.5px]">
              <span className="font-medium">{f.kind ? `${f.kind[0].toUpperCase()}${f.kind.slice(1)} error` : "Query error"}</span>
              <span className="text-muted-foreground">{spot ? `at line ${spot.line}, column ${spot.column}` : "the lake named no place in the SQL"}</span>
            </p>
            <p className="font-mono text-[12px] break-words whitespace-pre-wrap">{f.message || run.error}</p>
            {spot ? (
              <pre aria-label={`line ${spot.line} of the SQL`} className="bg-background/60 overflow-x-auto rounded-md border px-2.5 py-1.5 font-mono text-[12px] leading-[1.45]">
                <span className="text-muted-foreground mr-2 select-none">{spot.line} │</span>
                {spot.text}
                {"\n"}
                <span className="mr-2 invisible select-none">{spot.line} │</span>
                <span className="text-[var(--tone-red)] select-none">{lead + "^".repeat(spot.to - spot.from)}</span>
              </pre>
            ) : null}
          </>
        ) : (
          <>
            <p className="font-mono text-[12px] break-words whitespace-pre-wrap">{run.error}</p>
            {info.data?.public ? (
              <p className="text-muted-foreground text-[11.5px]">This ahto runs in public mode, so the lake does not say where or why a query failed.</p>
            ) : null}
          </>
        )}
      </div>
    </div>
  );
}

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
          ? run.live
            ? `${num(rows.length)} ${rows.length === 1 ? "row" : "rows"} so far · ${Math.round(run.ms ?? 0)} ms · running…`
            : `${num(rows.length)} ${rows.length === 1 ? "row" : "rows"}${out.truncated ? `, the first ${num(rows.length)} only` : ""} · ${Math.round(run.ms ?? 0)} ms${run.busy ? " · running…" : ""}`
          : run.busy
            ? "running…"
            : undefined
      }
    >
      {run.error ? (
        <Failure run={run} />
      ) : !out ? (
        <Note>{run.busy ? "Asking the lake…" : "Run the SQL to see its answer here."}</Note>
      ) : !rows.length && run.live ? (
        <Note>Asking the lake…</Note>
      ) : !rows.length ? (
        <Note>No rows answer this. Loosen a filter in WHERE, or join with LEFT JOIN.</Note>
      ) : (
        <div className={cn("max-h-[60vh] overflow-auto transition-opacity", run.busy && !run.live && "opacity-60")}>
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

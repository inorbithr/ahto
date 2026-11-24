// The Canvas lens: a diagram builder for the repository, after the Mac app's Canvas (iohr-mac src/canvas,
// origin/main f2c70ed93: dagre layout, groups as frames, fold and open, pinned nodes kept; Explore → Code
// palette). Click files in the explorer or search to put them on the board; double-click (or Enter) digs in:
// a folder opens to its files, a file to its functions and types, a function to who calls it and what it
// calls. Calls and imports between everything on the board are drawn from the lake (src/code-graph.ts) and
// roll up to the nearest node on the board. The board is kept in this browser (localStorage) in the Mac's
// iohr.canvas v3 shape. atlas/prd/0002-ahto-ui-code-browser.md, chunk 29. Written for ahto on 2026-11-24.
import "@xyflow/react/dist/style.css";
import "../canvas.css";
import { cn } from "@inorbithr/ui/frame/cn";
import {
  Background,
  BackgroundVariant,
  Handle,
  MarkerType,
  MiniMap,
  Position,
  ReactFlow,
  ReactFlowProvider,
  applyNodeChanges,
  useNodesInitialized,
  useReactFlow,
  useViewport,
  type Edge,
  type Node,
  type NodeChange,
  type NodeProps,
} from "@xyflow/react";
import {
  ArrowDownUp,
  ArrowLeftRight,
  Box,
  Check,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode,
  FlaskConical,
  Folder,
  LoaderCircle,
  Maximize,
  Minus,
  Network,
  Plus,
  Search,
  SquareFunction,
  StickyNote,
  Trash2,
  X,
} from "lucide-react";
import {
  createContext,
  memo,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as RKeyboardEvent,
  type ReactNode,
} from "react";
import {
  addItems,
  baseOf,
  callEdgesFrom,
  calleesFrom,
  calleesSql,
  callersFrom,
  callersSql,
  dirOf,
  dirOfId,
  edgesSql,
  FRAME_HEAD,
  FRAME_PAD,
  fileId,
  importEdgesFrom,
  importersSql,
  importsSql,
  layoutBoard,
  moduleOf,
  moduleSql,
  parentId,
  patchItem,
  pickSymbols,
  pkgId,
  readBoard,
  refOf,
  removeItems,
  rollUp,
  symId,
  symbolsFrom,
  symbolsSql,
  toneOf,
  visibleOf,
  type Board,
  type BoardItem,
  type Callee,
  type Caller,
  type GraphEdge,
  type Size,
  type Sym,
} from "../code-graph.ts";
import { formatCode } from "../code-route.ts";
import { hideEmails } from "../commit-message.ts";
import { GLASS, Note } from "../parts.tsx";
import { findFiles, getTree, runQuery } from "../source.ts";
import { CANVAS_ADD, Kv, RightPanel, Sec, type At } from "./workbench.tsx";

const KEY = (repo: string) => `ahto.canvas.v3.${repo}`;
/** The first board's key: its notes and pinned files and folders are carried over (readBoard). */
const OLD_KEY = (repo: string) => `ahto.canvas.${repo}`;

/** Most rows one lake answer is read to; more says so on the board. */
const ROWS = 20_000;
/** Callers and callees one dig puts on the board, the most frequent first. */
const DIG_CALLS = 12;
/** Files one folder opens to. */
const DIG_FILES = 48;
const CODE_FILE = /\.(go|ts|tsx|js|jsx|mjs|py|rs|java|kt|swift|c|h|cc|cpp|hpp|rb|cs|php|scala|zig|proto|sql)$/;

type Tone = ReturnType<typeof toneOf>;
type Look = { label: string; sub: string; tone: Tone; kind: string };

// ── Looks ───────────────────────────────────────────────────────────────────

function lookOf(item: BoardItem, syms: ReadonlyMap<string, Sym[]>, mod: string): Look {
  const r = refOf(item.id);
  switch (r.kind) {
    case "package":
      return { label: r.dir ? baseOf(r.dir) : mod ? baseOf(mod) : "(root)", sub: r.dir || "the root folder", tone: "unit", kind: "package" };
    case "file": {
      const s = syms.get(r.path);
      const n = s ? pickSymbols(s, Infinity).length : null;
      return { label: baseOf(r.path), sub: n === null ? dirOf(r.path) || "the root folder" : `${n} function${n === 1 ? "" : "s"} and types`, tone: toneOf("file", r.path), kind: "file" };
    }
    case "symbol": {
      const s = syms.get(r.path)?.find((x) => x.qual === r.qual);
      const kind = s?.kind ?? item.sk ?? "function";
      const line = s?.line ?? item.line;
      return { label: r.qual, sub: `${kind}${line ? ` · L${line}` : ""}`, tone: toneOf(kind, r.path), kind };
    }
    default:
      return { label: "Note", sub: "", tone: "note", kind: "note" };
  }
}

/** A node's size from its label: the mono label at about 7.6px a letter, an icon and padding. */
function sizeOf(look: Look, label = look.label): Size {
  const w = (min: number, max: number, pad: number) => Math.round(Math.min(max, Math.max(min, label.length * 7.6 + pad)));
  if (look.kind === "package") return { w: w(190, 320, 84), h: 48 };
  if (look.kind === "file") return { w: w(170, 300, 76), h: 44 };
  if (look.kind === "note") return { w: 220, h: 110 };
  return { w: w(150, 320, 64), h: 42 };
}

// ── Nodes ───────────────────────────────────────────────────────────────────

type CardData = Look & { dir: "LR" | "TB"; inside: number; count: number; text?: string };
type CardNode = Node<CardData>;

type Acts = { fold: (id: string) => void; write: (id: string, text: string) => void; drop: (id: string) => void };
const ActsContext = createContext<Acts | null>(null);
const useActs = () => useContext(ActsContext)!;

function KindIcon({ kind, tone, className }: { kind: string; tone: Tone; className?: string }) {
  const c = cn("shrink-0 text-[var(--cv-tone)]", className);
  if (kind === "package") return <Folder className={c} />;
  if (kind === "file") return <FileCode className={c} />;
  if (kind === "note") return <StickyNote className={c} />;
  if (tone === "test") return <FlaskConical className={c} />;
  if (tone === "type") return <Box className={c} />;
  return <SquareFunction className={c} />;
}

/** Hidden ends for the edges: in on the left (or top), out on the right (or bottom). */
function Ends({ dir }: { dir: "LR" | "TB" }) {
  return (
    <>
      <Handle type="target" position={dir === "LR" ? Position.Left : Position.Top} className="cv-handle" isConnectable={false} />
      <Handle type="source" position={dir === "LR" ? Position.Right : Position.Bottom} className="cv-handle" isConnectable={false} />
    </>
  );
}

const CodeCard = memo(function CodeCard({ data, selected }: NodeProps<CardNode>) {
  return (
    <div
      title={`${data.label} · ${data.sub}`}
      className={cn(
        "bg-card relative flex h-full w-full items-center gap-2 overflow-hidden rounded-lg border pr-2.5 pl-3.5 shadow-sm transition-shadow hover:shadow-md",
        selected && "border-transparent ring-2 ring-[var(--cv-accent)]",
      )}
    >
      <span className="absolute inset-y-0 left-0 w-[3px] bg-[var(--cv-tone)]" />
      <KindIcon kind={data.kind} tone={data.tone} className="size-4" />
      <div className="min-w-0 flex-1 leading-tight">
        <div className="truncate font-mono text-[12.5px] font-medium">{data.label}</div>
        <div className="text-muted-foreground truncate text-[11px]">{data.sub}</div>
      </div>
      {data.inside ? (
        <span className="bg-muted text-muted-foreground shrink-0 rounded-full px-1.5 font-mono text-[10.5px]" title={`${data.inside} folded inside`}>
          +{data.inside}
        </span>
      ) : null}
      <Ends dir={data.dir} />
    </div>
  );
});

const FrameCard = memo(function FrameCard({ id, data, selected }: NodeProps<CardNode>) {
  const acts = useActs();
  return (
    <div
      className={cn("h-full w-full rounded-xl border", selected && "ring-2 ring-[var(--cv-accent)]")}
      style={{
        background: "color-mix(in oklab, var(--cv-tone) 7%, var(--background))",
        borderColor: "color-mix(in oklab, var(--cv-tone) 40%, transparent)",
      }}
    >
      <div className="flex items-center gap-1.5 pr-3 pl-1.5" style={{ height: FRAME_HEAD }}>
        <button
          type="button"
          className="nodrag text-muted-foreground hover:bg-muted hover:text-foreground grid size-6 shrink-0 place-items-center rounded-md"
          title="Fold (F)"
          onClick={(e) => {
            e.stopPropagation();
            acts.fold(id);
          }}
        >
          <ChevronDown className="size-3.5" />
        </button>
        <KindIcon kind={data.kind} tone={data.tone} className="size-4" />
        <span className="truncate font-mono text-[12.5px] font-semibold">{data.label}</span>
        <span className="text-muted-foreground min-w-0 truncate text-[11px]">{data.sub}</span>
        <span className="text-muted-foreground ml-auto shrink-0 font-mono text-[10.5px]">{data.count}</span>
      </div>
      <Ends dir={data.dir} />
    </div>
  );
});

const NoteCard = memo(function NoteCard({ id, data, selected }: NodeProps<CardNode>) {
  const acts = useActs();
  return (
    <div
      className={cn("flex h-full w-full flex-col overflow-hidden rounded-lg border shadow-sm", selected && "ring-2 ring-[var(--cv-accent)]")}
      style={{ background: "color-mix(in oklab, var(--cv-note) 16%, var(--card))", borderColor: "color-mix(in oklab, var(--cv-note) 45%, transparent)" }}
    >
      <div className="text-muted-foreground flex h-6 shrink-0 items-center gap-1.5 px-2 text-[10.5px] font-semibold tracking-[0.08em] uppercase">
        <StickyNote className="size-3 text-[var(--cv-tone)]" />
        Note
        <button
          type="button"
          className="nodrag hover:text-foreground ml-auto grid size-5 place-items-center rounded"
          title="Remove the note"
          onClick={(e) => {
            e.stopPropagation();
            acts.drop(id);
          }}
        >
          <X className="size-3" />
        </button>
      </div>
      <textarea
        aria-label="Note"
        className="nodrag nowheel placeholder:text-muted-foreground/70 min-h-0 flex-1 resize-none bg-transparent px-2 pb-2 text-[12.5px] leading-snug outline-none"
        defaultValue={data.text ?? ""}
        placeholder="Write a note…"
        onBlur={(e) => acts.write(id, e.currentTarget.value)}
      />
      <Ends dir={data.dir} />
    </div>
  );
});

const TYPES = { code: CodeCard, frame: FrameCard, note: NoteCard };

// ── The lake, per commit ────────────────────────────────────────────────────

type Calls = { callers: Caller[]; callees: Callee[] };
type Cache = {
  commit: string;
  syms: Map<string, Sym[]>;
  symWait: Map<string, Promise<void>>;
  edges: Map<string, GraphEdge[]>;
  edgeWait: Map<string, Promise<void>>;
  calls: Map<string, Promise<Calls | null>>;
};
const newCache = (commit: string): Cache => ({ commit, syms: new Map(), symWait: new Map(), edges: new Map(), edgeWait: new Map(), calls: new Map() });

function loadBoard(repo: string): Board {
  try {
    return readBoard(repo, localStorage.getItem(KEY(repo)), localStorage.getItem(OLD_KEY(repo)));
  } catch {
    return readBoard(repo, null, null);
  }
}

/** Items with the folder and file around each, so a function sits in its file and its file in its folder. */
function withUp(items: readonly BoardItem[]): BoardItem[] {
  const out: BoardItem[] = [];
  for (const i of items) {
    const up: BoardItem[] = [];
    for (let p = parentId(i.id); p; p = parentId(p)) up.unshift({ id: p });
    out.push(...up, i);
  }
  return out;
}

/** Puts items on the board with what holds them, and opens what holds them. */
function put(b: Board, items: readonly BoardItem[]): Board {
  let next = addItems(b, withUp(items));
  const open = new Set<string>();
  for (const i of items) for (let p = parentId(i.id); p; p = parentId(p)) open.add(p);
  if ([...open].some((id) => next.items.find((x) => x.id === id)?.folded))
    next = { ...next, items: next.items.map((x) => (open.has(x.id) && x.folded ? { ...x, folded: false } : x)) };
  return next;
}

// ── The lens ────────────────────────────────────────────────────────────────

export function CodeCanvas({ here }: { here: At }) {
  if (!here.commit) return <Note>Reading the repository…</Note>;
  return (
    <ReactFlowProvider>
      <CodeBoard key={here.repo} here={here} />
    </ReactFlowProvider>
  );
}

function CodeBoard({ here }: { here: At }) {
  const { repo, commit } = here;
  const ref = here.ref || "HEAD";
  const rf = useReactFlow();
  const [board, setBoard] = useState<Board>(() => loadBoard(repo));
  const [sel, setSel] = useState<string | null>(null);
  const [mod, setMod] = useState<string | null>(null);
  const [busy, setBusy] = useState(0);
  const [fault, setFault] = useState<string | null>(null);
  const [cut, setCut] = useState(false);
  const [ver, setVer] = useState(0);
  const cache = useRef<Cache>(newCache(commit));
  if (cache.current.commit !== commit) cache.current = newCache(commit);
  const fitNext = useRef<string[] | true | null>(true);
  const area = useRef<HTMLDivElement>(null);

  useEffect(() => {
    try {
      localStorage.setItem(KEY(repo), JSON.stringify(board));
    } catch {
      /* kept for this visit only */
    }
  }, [board, repo]);

  const ask = useCallback(async (sql: string, limit = ROWS) => {
    setBusy((n) => n + 1);
    try {
      const r = await runQuery(sql, limit);
      if (r.truncated && limit >= ROWS) setCut(true);
      return r.rows;
    } catch (e) {
      setFault(e instanceof Error ? e.message : String(e));
      return null;
    } finally {
      setBusy((n) => n - 1);
    }
  }, []);

  useEffect(() => {
    let live = true;
    setMod(null);
    void ask(moduleSql(commit), 1).then((rows) => {
      if (live) setMod(moduleOf(typeof rows?.[0]?.[0] === "string" ? rows[0][0] : ""));
    });
    return () => {
      live = false;
    };
  }, [commit, ask]);

  /** Reads the symbols of these files once; resolves when every one of them is read (or failed). */
  const loadSyms = useCallback(
    (paths: readonly string[]): Promise<void> => {
      const c = cache.current;
      const want = [...new Set(paths)].filter((p) => !c.symWait.has(p));
      for (let i = 0; i < want.length; i += 200) {
        const chunk = want.slice(i, i + 200);
        const wait = ask(symbolsSql(c.commit, chunk)).then((rows) => {
          if (!rows) {
            for (const p of chunk) c.symWait.delete(p);
            return;
          }
          for (const p of chunk) c.syms.set(p, []);
          for (const s of symbolsFrom(rows)) c.syms.get(s.path)?.push(s);
          setVer((v) => v + 1);
        });
        for (const p of chunk) c.symWait.set(p, wait);
      }
      return Promise.all(paths.map((p) => c.symWait.get(p))).then(() => undefined);
    },
    [ask],
  );

  /** Reads the calls and imports made from these folders once. */
  const loadEdges = useCallback(
    (dirs: readonly string[]) => {
      const c = cache.current;
      if (mod === null) return;
      const want = [...new Set(dirs)].filter((d) => !c.edgeWait.has(d));
      if (!want.length) return;
      const wait = Promise.all([ask(edgesSql(c.commit, mod, want)), ask(importsSql(c.commit, mod, want))]).then(([calls, imports]) => {
        if (!calls || !imports) {
          for (const d of want) c.edgeWait.delete(d);
          return;
        }
        for (const d of want) c.edges.set(d, []);
        for (const e of [...callEdgesFrom(calls), ...importEdgesFrom(imports)]) {
          const d = dirOfId(e.from);
          if (d !== null) c.edges.get(d)?.push(e);
        }
        setVer((v) => v + 1);
      });
      for (const d of want) c.edgeWait.set(d, wait);
    },
    [ask, mod],
  );

  /** Who calls a symbol and what it calls, read once. */
  const loadCalls = useCallback(
    (id: string): Promise<Calls | null> => {
      const c = cache.current;
      const r = refOf(id);
      if (r.kind !== "symbol" || mod === null) return Promise.resolve(null);
      let wait = c.calls.get(id);
      if (!wait) {
        wait = Promise.all([ask(callersSql(c.commit, mod, r.path, r.qual), 300), ask(calleesSql(c.commit, mod, r.path, r.qual), 300)]).then(([a, b]) =>
          a && b ? { callers: callersFrom(a), callees: calleesFrom(b) } : null,
        );
        c.calls.set(id, wait);
        void wait.then((v) => v || c.calls.delete(id));
      }
      return wait;
    },
    [ask, mod],
  );

  // What is on the board brings its symbols and its folders' edges.
  useEffect(() => {
    const paths: string[] = [];
    const dirs: string[] = [];
    for (const i of board.items) {
      const r = refOf(i.id);
      if (r.kind === "file" || r.kind === "symbol") paths.push(r.path);
      const d = dirOfId(i.id);
      if (d !== null) dirs.push(d);
    }
    void loadSyms(paths);
    loadEdges(dirs);
  }, [board.items, loadSyms, loadEdges]);

  const select = useCallback((id: string | null, fit?: boolean) => {
    setSel(id);
    if (id && fit) fitNext.current = [id];
  }, []);

  /** Opens a node one level: a folder to its files, a file to its functions and types, a function to who
   *  calls it and what it calls. */
  const dig = useCallback(
    async (id: string) => {
      const c = cache.current;
      const r = refOf(id);
      let items: BoardItem[] = [{ id }];
      if (r.kind === "package") {
        setBusy((n) => n + 1);
        try {
          const t = await getTree(repo, c.commit, r.dir);
          const files = t.entries.filter((e) => e.kind === "file" || e.kind === "exec").map((e) => e.path);
          const code = files.filter((p) => CODE_FILE.test(p));
          items = items.concat((code.length ? code : files).slice(0, DIG_FILES).map((p) => ({ id: fileId(p) })));
        } catch (e) {
          setFault(e instanceof Error ? e.message : String(e));
        } finally {
          setBusy((n) => n - 1);
        }
      } else if (r.kind === "file") {
        await loadSyms([r.path]);
        items = items.concat(pickSymbols(c.syms.get(r.path) ?? []).map((s) => ({ id: symId(s.path, s.qual), sk: s.kind, line: s.line })));
      } else if (r.kind === "symbol") {
        const calls = await loadCalls(id);
        if (calls) {
          const callers = [...calls.callers].sort((a, b) => b.n - a.n).slice(0, DIG_CALLS);
          const callees = calls.callees.filter((x) => x.to).sort((a, b) => b.n - a.n).slice(0, DIG_CALLS);
          items = items.concat(
            callers.map((x) => (x.qual ? { id: symId(x.path, x.qual), sk: x.kind } : { id: fileId(x.path) })),
            callees.map((x) => ({ id: symId(x.to!.path, x.to!.qual), sk: x.to!.kind })),
          );
        }
      }
      if (cache.current !== c) return;
      setBoard((b) => patchItem(put(b, items), id, { folded: false }));
      setSel(id);
      fitNext.current = items.map((i) => i.id);
    },
    [repo, loadSyms, loadCalls],
  );

  const add = useCallback((items: BoardItem[], pick?: string) => {
    if (!items.length) return;
    setBoard((b) => put(b, items));
    const id = pick ?? items[items.length - 1].id;
    setSel(id);
    fitNext.current = items.map((i) => i.id);
  }, []);

  const drop = useCallback((id: string) => {
    setBoard((b) => removeItems(b, [id]));
    setSel((s) => (s && (s === id || isUnder(s, id)) ? null : s));
  }, []);

  const fold = useCallback((id: string) => {
    setBoard((b) => {
      const it = b.items.find((i) => i.id === id);
      const holds = b.items.some((i) => i.id !== id && isUnder(i.id, id));
      return it && (holds || it.folded) ? patchItem(b, id, { folded: !it.folded }) : b;
    });
  }, []);

  const write = useCallback((id: string, text: string) => setBoard((b) => patchItem(b, id, { text })), []);

  const note = useCallback(() => {
    const id = `n:${Date.now().toString(36)}`;
    setBoard((b) => addItems(b, [{ id, text: "" }]));
    select(id, true);
  }, [select]);

  const relayout = useCallback(() => {
    setBoard((b) => ({ ...b, items: b.items.map(({ x: _x, y: _y, pinned: _p, ...i }) => i) }));
    fitNext.current = true;
  }, []);

  const turn = useCallback(() => {
    setBoard((b) => ({ ...b, direction: b.direction === "LR" ? "TB" : "LR", items: b.items.map(({ x: _x, y: _y, pinned: _p, ...i }) => i) }));
    fitNext.current = true;
  }, []);

  const acts = useMemo<Acts>(() => ({ fold, write, drop }), [fold, write, drop]);

  // The explorer's file clicks.
  useEffect(() => {
    const on = (e: Event) => {
      const path = (e as CustomEvent<{ path?: string }>).detail?.path;
      if (path) add([{ id: fileId(path) }]);
    };
    window.addEventListener(CANVAS_ADD, on);
    return () => window.removeEventListener(CANVAS_ADD, on);
  }, [add]);

  // The folder in the address: a new board starts from it; a folder picked later is put on the board.
  const seen = useRef<string | null>(null);
  useEffect(() => {
    if (seen.current === here.path) return;
    const first = seen.current === null;
    seen.current = here.path;
    const id = pkgId(here.path);
    if (first && board.items.length) {
      if (board.items.some((i) => i.id === id)) setSel(id);
      return;
    }
    void dig(id);
    // Only the address changes this; the board is read as it is now.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [here.path, dig]);

  // ── The graph ──
  const graph = useMemo(() => {
    const c = cache.current;
    const vis = visibleOf(board);
    const drawn = new Set(vis.items.map((i) => i.id));
    const all: GraphEdge[] = [];
    for (const es of c.edges.values()) all.push(...es);
    const links = rollUp(all, drawn);
    const looks = new Map(vis.items.map((i) => [i.id, lookOf(i, c.syms, mod ?? "")]));
    const placed = layoutBoard(vis.items, vis.frameOf, links, (id) => sizeOf(looks.get(id)!), board.direction);
    const inside = new Map<string, number>();
    for (const i of board.items) for (let p = parentId(i.id); p; p = parentId(p)) inside.set(p, (inside.get(p) ?? 0) + 1);
    const count = new Map<string, number>();
    for (const f of vis.frameOf.values()) count.set(f, (count.get(f) ?? 0) + 1);
    const depth = (id: string) => {
      let d = 0;
      for (let p = vis.frameOf.get(id); p; p = vis.frameOf.get(p)) d++;
      return d;
    };
    return { vis, links, looks, placed, inside, count, depth };
    // ver: the caches above changed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [board, ver, mod]);

  /** The selection, what is inside it, and what it calls or is called by, with their frames. */
  const focus = useMemo(() => {
    if (!sel || !graph.looks.has(sel)) return null;
    const mine = new Set([sel]);
    for (const i of graph.vis.items) if (isUnder(i.id, sel)) mine.add(i.id);
    const f = new Set(mine);
    const up = (id: string) => {
      f.add(id);
      for (let p = parentId(id); p; p = parentId(p)) f.add(p);
    };
    up(sel);
    for (const l of graph.links)
      if (mine.has(l.from)) up(l.to);
      else if (mine.has(l.to)) up(l.from);
    return { mine, f };
  }, [sel, graph]);

  const derived = useMemo<CardNode[]>(() => {
    const { vis, looks, placed, inside, count, depth } = graph;
    const out = vis.items.map((i) => {
      const p = placed.get(i.id)!;
      const look = looks.get(i.id)!;
      const frame = vis.frames.has(i.id);
      const type = look.kind === "note" ? "note" : frame ? "frame" : "code";
      return {
        id: i.id,
        type,
        position: { x: p.x, y: p.y },
        parentId: p.parent,
        width: p.w,
        height: p.h,
        selected: sel === i.id,
        className: cn(`cv-${look.tone}`, focus && !focus.f.has(i.id) && "cv-dim"),
        data: { ...look, dir: board.direction, inside: i.folded ? (inside.get(i.id) ?? 0) : 0, count: count.get(i.id) ?? 0, text: i.text },
      } satisfies CardNode;
    });
    return out.sort((a, b) => depth(a.id) - depth(b.id));
  }, [graph, sel, focus, board.direction]);

  const [nodes, setNodes] = useState<CardNode[]>([]);
  useEffect(() => {
    setNodes((prev) => {
      const was = new Map(prev.map((n) => [n.id, n]));
      return derived.map((n) => {
        const m = was.get(n.id)?.measured;
        return m ? { ...n, measured: m } : n;
      });
    });
  }, [derived]);
  const onNodesChange = useCallback(
    (changes: NodeChange<CardNode>[]) => setNodes((ns) => applyNodeChanges(changes.filter((c) => c.type === "position" || c.type === "dimensions"), ns)),
    [],
  );

  const edges = useMemo<Edge[]>(
    () =>
      graph.links.map((l) => {
        const hot = !!focus && (focus.mine.has(l.from) || focus.mine.has(l.to));
        const what = l.kind === "calls" ? `${l.n} call${l.n === 1 ? "" : "s"}` : "imports";
        return {
          id: `${l.kind}:${l.from}>${l.to}`,
          source: l.from,
          target: l.to,
          type: "smoothstep",
          className: cn(`cv-${l.kind}`, hot && "cv-hot", focus && !hot && "cv-dimedge"),
          label: l.kind === "calls" && l.n > 1 ? `×${l.n}` : undefined,
          labelBgPadding: [4, 2] as [number, number],
          labelBgBorderRadius: 4,
          ariaLabel: what,
          markerEnd: { type: MarkerType.ArrowClosed, width: 14, height: 14, color: hot ? "var(--cv-edge-hot)" : "var(--cv-edge)" },
          zIndex: hot ? 1000 : undefined,
          selectable: false,
          focusable: false,
        };
      }),
    [graph, focus],
  );

  // Fit once the board has settled after a change that asked for it, and only once React Flow has measured
  // every card: before that it knows no sizes and fits nothing.
  const measured = useNodesInitialized();
  useEffect(() => {
    const want = fitNext.current;
    if (!want || busy > 0 || !nodes.length || !measured) return;
    // The ask is cleared only when the fit runs: a later render cancels this frame and asks again.
    const id = requestAnimationFrame(() => {
      fitNext.current = null;
      const known = want === true ? undefined : want.filter((x) => nodes.some((n) => n.id === x)).map((x) => ({ id: x }));
      void rf.fitView({ padding: CLEAR, duration: 280, maxZoom: 1.15, nodes: known?.length ? known : undefined });
    });
    return () => cancelAnimationFrame(id);
  }, [nodes, busy, measured, rf]);

  const fitSel = useCallback(() => {
    if (sel) void rf.fitView({ padding: CLEAR, duration: 280, maxZoom: 1.3, nodes: [{ id: sel }, ...graph.vis.items.filter((i) => isUnder(i.id, sel)).map((i) => ({ id: i.id }))] });
  }, [rf, sel, graph]);
  const fitAll = useCallback(() => void rf.fitView({ padding: CLEAR, duration: 280, maxZoom: 1.15 }), [rf]);

  const onKey = (e: RKeyboardEvent) => {
    const t = e.target as HTMLElement;
    if (t.closest("input, textarea, select, [contenteditable='true']")) return;
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    if (e.shiftKey && e.code === "Digit1") fitAll();
    else if (e.shiftKey && e.code === "Digit2") fitSel();
    else if (e.key === "Enter" && sel) void dig(sel);
    else if ((e.key === "Delete" || e.key === "Backspace") && sel) drop(sel);
    else if (e.key === "Escape") setSel(null);
    else if (e.key.toLowerCase() === "f" && sel) fold(sel);
    else if (e.key.toLowerCase() === "l") relayout();
    else if (e.key.toLowerCase() === "n") note();
    else return;
    e.preventDefault();
  };

  const selItem = sel ? board.items.find((i) => i.id === sel) : undefined;
  const onBoard = useMemo(() => new Set(board.items.map((i) => i.id)), [board.items]);

  return (
    <ActsContext.Provider value={acts}>
      <div ref={area} tabIndex={0} onKeyDown={onKey} className="code-canvas relative h-full min-h-[420px] w-full outline-none">
        <ReactFlow<CardNode, Edge>
          nodes={nodes}
          edges={edges}
          nodeTypes={TYPES}
          onNodesChange={onNodesChange}
          onNodeClick={(_, n) => setSel(n.id)}
          onNodeDoubleClick={(_, n) => void dig(n.id)}
          onPaneClick={() => setSel(null)}
          onNodeDragStop={(_, __, dragged) =>
            setBoard((b) =>
              dragged.reduce((acc, n) => {
                const inFrame = !!n.parentId;
                return patchItem(acc, n.id, {
                  pinned: true,
                  x: Math.round(inFrame ? Math.max(FRAME_PAD, n.position.x) : n.position.x),
                  y: Math.round(inFrame ? Math.max(FRAME_HEAD, n.position.y) : n.position.y),
                });
              }, b),
            )
          }
          nodesConnectable={false}
          elevateNodesOnSelect={false}
          elevateEdgesOnSelect={false}
          zoomOnDoubleClick={false}
          deleteKeyCode={null}
          selectionKeyCode={null}
          multiSelectionKeyCode={null}
          disableKeyboardA11y
          minZoom={0.08}
          maxZoom={2.5}
          proOptions={{ hideAttribution: true }}
        >
          <Background variant={BackgroundVariant.Dots} gap={22} size={1.2} />
          <MiniMap<CardNode>
            className="hidden! md:block!"
            style={{ width: 168, height: 112 }}
            pannable
            zoomable
            nodeClassName={(n) => cn(`cv-${n.data.tone}`, n.type === "frame" && "cv-mm-frame")}
            nodeBorderRadius={4}
          />
        </ReactFlow>

        <Toolbar
          here={here}
          onAdd={(items) => add(items)}
          onBoard={onBoard}
          direction={board.direction}
          relayout={relayout}
          turn={turn}
          note={note}
          fit={fitAll}
          clear={() => {
            setBoard((b) => ({ ...b, items: [] }));
            setSel(null);
          }}
          empty={!board.items.length}
        />

        <div className="pointer-events-none absolute right-3 bottom-3 left-3 flex items-end gap-2 md:right-[232px]">
          <ZoomBar />
          <div className="flex min-w-0 flex-1 flex-col items-start gap-1.5">
            {fault ? (
              <div className={cn(GLASS, "pointer-events-auto flex max-w-full items-start gap-2 rounded-lg border px-2.5 py-1.5 text-[12px]")}>
                <span className="text-[var(--tone-red)]">The lake did not answer:</span>
                <span className="min-w-0 truncate" title={fault}>
                  {fault}
                </span>
                <button type="button" className="text-muted-foreground hover:text-foreground" title="Dismiss" onClick={() => setFault(null)}>
                  <X className="size-3.5" />
                </button>
              </div>
            ) : null}
            {cut ? (
              <div className={cn(GLASS, "rounded-lg border px-2.5 py-1.5 text-[12px]")}>
                Some answers were longer than {ROWS.toLocaleString()} rows; edges past that are not drawn.
              </div>
            ) : null}
          </div>
          <Legend />
        </div>

        {busy > 0 ? (
          <div className={cn(GLASS, "text-muted-foreground pointer-events-none absolute top-3 right-3 flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11.5px]")}>
            <LoaderCircle className="size-3.5 animate-spin" /> Reading the lake
          </div>
        ) : null}

        {!board.items.length ? (
          <div className="pointer-events-none absolute inset-0 grid place-items-center p-6">
            <div className={cn(GLASS, "pointer-events-auto max-w-sm rounded-xl border p-5 text-center")}>
              <Network className="text-muted-foreground mx-auto mb-2 size-6" />
              <h2 className="text-[14px] font-semibold">Build a diagram of the code</h2>
              <p className="text-muted-foreground mt-1 text-[12.5px] text-pretty">
                Click files in the explorer or search above to put them here. Double-click anything to dig in: a folder opens to its files, a file to its
                functions, a function to who calls it and what it calls.
              </p>
              <button type="button" className="bg-foreground text-background mt-3 rounded-md px-3 py-1.5 text-[12.5px] font-medium" onClick={() => void dig(pkgId(here.path))}>
                Start from {here.path || "the root folder"}
              </button>
            </div>
          </div>
        ) : null}
      </div>

      {selItem ? (
        <RightPanel>
          <div className="code-canvas">
            <Inspector
              key={selItem.id}
              item={selItem}
              here={here}
              cache={cache.current}
              ver={ver}
              mod={mod}
              ask={ask}
              loadCalls={loadCalls}
              onBoard={onBoard}
              add={add}
              pick={(id) => (onBoard.has(id) ? select(id, true) : add([{ id }], id))}
              dig={dig}
              drop={drop}
              fold={fold}
              ref_={ref}
            />
          </div>
        </RightPanel>
      ) : null}
    </ActsContext.Provider>
  );
}

/** Room a fit leaves around the board: the toolbar on top, the zoom bar and legend below. */
const CLEAR = { top: "68px", bottom: "60px", left: "24px", right: "24px" } as const;

const isUnder = (id: string, up: string) => {
  for (let p = parentId(id); p; p = parentId(p)) if (p === up) return true;
  return false;
};

// ── Chrome ──────────────────────────────────────────────────────────────────

const TOOL = "text-muted-foreground hover:bg-muted hover:text-foreground grid size-8 shrink-0 place-items-center rounded-md disabled:opacity-40";

function Toolbar({
  here,
  onAdd,
  onBoard,
  direction,
  relayout,
  turn,
  note,
  fit,
  clear,
  empty,
}: {
  here: At;
  onAdd: (items: BoardItem[]) => void;
  onBoard: ReadonlySet<string>;
  direction: "LR" | "TB";
  relayout: () => void;
  turn: () => void;
  note: () => void;
  fit: () => void;
  clear: () => void;
  empty: boolean;
}) {
  const [sure, setSure] = useState(false);
  useEffect(() => {
    if (!sure) return;
    const t = setTimeout(() => setSure(false), 3000);
    return () => clearTimeout(t);
  }, [sure]);
  return (
    <div className="pointer-events-none absolute top-3 right-3 left-3 flex flex-wrap items-start gap-2 md:right-auto">
      <div className={cn(GLASS, "pointer-events-auto flex w-full min-w-0 items-center gap-0.5 rounded-xl border p-1 md:w-auto")}>
        <AddBox here={here} onAdd={onAdd} onBoard={onBoard} />
        <span className="bg-border mx-1 h-5 w-px shrink-0" />
        <button type="button" className={TOOL} title="Lay out again (L)" onClick={relayout} disabled={empty}>
          <Network className="size-4" />
        </button>
        <button type="button" className={cn(TOOL, "hidden sm:grid")} title={direction === "LR" ? "Lay out top to bottom" : "Lay out left to right"} onClick={turn}>
          {direction === "LR" ? <ArrowDownUp className="size-4" /> : <ArrowLeftRight className="size-4" />}
        </button>
        <button type="button" className={TOOL} title="Add a note (N)" onClick={note}>
          <StickyNote className="size-4" />
        </button>
        <button type="button" className={TOOL} title="Fit everything (⇧1)" onClick={fit} disabled={empty}>
          <Maximize className="size-4" />
        </button>
        <button
          type="button"
          className={cn(TOOL, sure && "w-auto px-2 text-[12px] text-[var(--tone-red)]")}
          title="Clear the canvas"
          disabled={empty}
          onClick={() => {
            if (sure) {
              clear();
              setSure(false);
            } else setSure(true);
          }}
        >
          {sure ? "Clear all?" : <Trash2 className="size-4" />}
        </button>
      </div>
    </div>
  );
}

/** Search the repository's files and folders and put one on the board. */
function AddBox({ here, onAdd, onBoard }: { here: At; onAdd: (items: BoardItem[]) => void; onBoard: ReadonlySet<string> }) {
  const [q, setQ] = useState("");
  const [hits, setHits] = useState<{ dirs: string[]; files: string[] } | null>(null);
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const text = q.trim();
    if (!text) {
      setHits(null);
      return;
    }
    let live = true;
    const t = setTimeout(() => {
      findFiles(here.repo, here.commit, text, 60)
        .then((r) => {
          if (!live) return;
          const files = r.files.map((f) => f.path);
          const low = text.toLowerCase();
          const dirs = [...new Set(files.map(dirOf))].filter((d) => d.toLowerCase().includes(low)).slice(0, 5);
          setHits({ dirs, files: files.slice(0, 8) });
        })
        .catch(() => live && setHits({ dirs: [], files: [] }));
    }, 160);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [q, here.repo, here.commit]);
  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => !box.current?.contains(e.target as globalThis.Node) && setOpen(false);
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [open]);
  const rows: { id: string; label: string; sub: string; kind: string }[] = hits
    ? [
        ...hits.dirs.map((d) => ({ id: pkgId(d), label: d || "(root)", sub: "folder", kind: "package" })),
        ...hits.files.map((p) => ({ id: fileId(p), label: baseOf(p), sub: dirOf(p), kind: "file" })),
      ]
    : [];
  const take = (id: string) => {
    onAdd([{ id }]);
    setQ("");
    setOpen(false);
  };
  return (
    <div ref={box} className="relative min-w-0 flex-1 md:flex-none">
      <label className="flex h-8 w-full items-center gap-1.5 rounded-md px-2 md:w-[240px]">
        <Search className="text-muted-foreground size-3.5 shrink-0" />
        <input
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setOpen(true);
          }}
          onFocus={() => setOpen(true)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && rows[0]) take(rows[0].id);
            else if (e.key === "Escape") {
              setQ("");
              setOpen(false);
            }
          }}
          placeholder="Add a file or folder…"
          aria-label="Add a file or folder"
          className="placeholder:text-muted-foreground min-w-0 flex-1 bg-transparent text-[12.5px] outline-none"
        />
      </label>
      {open && hits ? (
        <ul className="bg-popover absolute top-full left-0 z-20 mt-1.5 max-h-[320px] w-[min(340px,calc(100vw-40px))] overflow-auto rounded-lg border p-1 shadow-lg">
          {rows.length ? (
            rows.map((r) => (
              <li key={r.id}>
                <button
                  type="button"
                  className={cn("hover:bg-muted flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left", `cv-${r.kind === "package" ? "unit" : "file"}`)}
                  onClick={() => take(r.id)}
                >
                  <KindIcon kind={r.kind} tone={r.kind === "package" ? "unit" : "file"} className="size-3.5" />
                  <span className="min-w-0 truncate font-mono text-[12px]">{r.label}</span>
                  <span className="text-muted-foreground ml-auto min-w-0 shrink truncate text-[11px]">{r.sub}</span>
                  {onBoard.has(r.id) ? <Check className="text-muted-foreground size-3.5 shrink-0" /> : null}
                </button>
              </li>
            ))
          ) : (
            <li className="text-muted-foreground px-2 py-1.5 text-[12px]">No file or folder holds “{q.trim()}”.</li>
          )}
        </ul>
      ) : null}
    </div>
  );
}

function ZoomBar() {
  const { zoom } = useViewport();
  const rf = useReactFlow();
  return (
    <div className={cn(GLASS, "pointer-events-auto flex shrink-0 items-center rounded-lg border p-0.5")}>
      <button type="button" className={cn(TOOL, "size-7")} title="Zoom out" onClick={() => void rf.zoomOut({ duration: 150 })}>
        <Minus className="size-3.5" />
      </button>
      <button type="button" className="text-muted-foreground hover:text-foreground w-11 text-center font-mono text-[11px]" title="Zoom to 100%" onClick={() => void rf.zoomTo(1, { duration: 150 })}>
        {Math.round(zoom * 100)}%
      </button>
      <button type="button" className={cn(TOOL, "size-7")} title="Zoom in" onClick={() => void rf.zoomIn({ duration: 150 })}>
        <Plus className="size-3.5" />
      </button>
    </div>
  );
}

function Legend() {
  const kinds: [string, string][] = [
    ["unit", "folder"],
    ["file", "file"],
    ["function", "function"],
    ["method", "method"],
    ["type", "type"],
    ["test", "test"],
  ];
  return (
    <div className={cn(GLASS, "text-muted-foreground pointer-events-auto hidden shrink-0 items-center gap-2.5 rounded-lg border px-2.5 py-1.5 text-[11px] lg:flex")}>
      {kinds.map(([tone, label]) => (
        <span key={tone} className={cn("flex items-center gap-1", `cv-${tone}`)}>
          <span className="size-2 rounded-full bg-[var(--cv-tone)]" />
          {label}
        </span>
      ))}
      <span className="bg-border h-3 w-px" />
      <span className="flex items-center gap-1">
        <svg width="18" height="6" aria-hidden>
          <line x1="0" y1="3" x2="18" y2="3" stroke="currentColor" strokeWidth="1.4" />
        </svg>
        calls
      </span>
      <span className="flex items-center gap-1">
        <svg width="18" height="6" aria-hidden>
          <line x1="0" y1="3" x2="18" y2="3" stroke="currentColor" strokeWidth="1.4" strokeDasharray="4 3" />
        </svg>
        imports
      </span>
    </div>
  );
}

// ── Inspector ───────────────────────────────────────────────────────────────

type InspectorProps = {
  item: BoardItem;
  here: At;
  cache: Cache;
  ver: number;
  mod: string | null;
  ask: (sql: string, limit?: number) => Promise<unknown[][] | null>;
  loadCalls: (id: string) => Promise<Calls | null>;
  onBoard: ReadonlySet<string>;
  add: (items: BoardItem[], pick?: string) => void;
  pick: (id: string) => void;
  dig: (id: string) => Promise<void>;
  drop: (id: string) => void;
  fold: (id: string) => void;
  ref_: string;
};

function Inspector(p: InspectorProps) {
  const { item, cache, mod, onBoard } = p;
  const look = lookOf(item, cache.syms, mod ?? "");
  const r = refOf(item.id);
  const holds = [...onBoard].some((id) => isUnder(id, item.id));
  const digLabel = r.kind === "package" ? "Open to its files" : r.kind === "file" ? "Open to its functions" : r.kind === "symbol" ? "Show callers and calls" : null;
  return (
    <div className="text-[12.5px]">
      <div className={cn("flex items-start gap-2.5 border-b px-4 py-3.5", `cv-${look.tone}`)}>
        <span className="mt-0.5 grid size-7 shrink-0 place-items-center rounded-md" style={{ background: "color-mix(in oklab, var(--cv-tone) 14%, transparent)" }}>
          <KindIcon kind={look.kind} tone={look.tone} className="size-4" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="truncate font-mono text-[13.5px] font-semibold" title={look.label}>
            {look.label}
          </div>
          <div className="text-muted-foreground truncate text-[11.5px]">{look.sub}</div>
        </div>
        <button type="button" className={cn(TOOL, "size-7")} title="Remove from the canvas (Delete)" onClick={() => p.drop(item.id)}>
          <Trash2 className="size-3.5" />
        </button>
      </div>
      {digLabel || holds || item.folded ? (
        <div className="flex flex-wrap gap-1.5 border-b px-4 py-2.5">
          {digLabel ? (
            <button type="button" className="bg-foreground text-background rounded-md px-2.5 py-1 text-[12px] font-medium" onClick={() => void p.dig(item.id)}>
              {digLabel} <span className="opacity-60">↵</span>
            </button>
          ) : null}
          {holds || item.folded ? (
            <button type="button" className="hover:bg-muted flex items-center gap-1 rounded-md border px-2.5 py-1 text-[12px]" onClick={() => p.fold(item.id)}>
              {item.folded ? <ChevronRight className="size-3.5" /> : <ChevronDown className="size-3.5" />}
              {item.folded ? "Unfold" : "Fold"} <span className="text-muted-foreground">F</span>
            </button>
          ) : null}
        </div>
      ) : null}
      {r.kind === "symbol" ? <SymbolFacts {...p} path={r.path} qual={r.qual} /> : null}
      {r.kind === "file" ? <FileFacts {...p} path={r.path} /> : null}
      {r.kind === "package" ? <PackageFacts {...p} dir={r.dir} /> : null}
      {r.kind === "note" ? (
        <Sec title="Note">
          <p className="text-muted-foreground">Kept in this browser with the board. Write in the note on the canvas.</p>
        </Sec>
      ) : null}
    </div>
  );
}

/** One row of a list in the inspector: a symbol, file or folder, picked to select it or put it on the board. */
function Line({ id, label, sub, tone, onBoard, pick, add }: { id: string; label: string; sub?: ReactNode; tone: Tone; onBoard: boolean; pick?: () => void; add?: () => void }) {
  return (
    <li className={cn("flex min-w-0 items-center gap-2 py-[3px]", `cv-${tone}`)}>
      <span className="size-2 shrink-0 rounded-full bg-[var(--cv-tone)]" />
      {pick ? (
        <button type="button" className="min-w-0 truncate text-left font-mono text-[12px] hover:underline" title={id.slice(2)} onClick={pick}>
          {label}
        </button>
      ) : (
        <span className="min-w-0 truncate font-mono text-[12px]">{label}</span>
      )}
      {sub ? <span className="text-muted-foreground ml-auto shrink-0 font-mono text-[11px]">{sub}</span> : <span className="ml-auto" />}
      {add ? (
        onBoard ? (
          <Check className="text-muted-foreground size-3.5 shrink-0" aria-label="On the canvas" />
        ) : (
          <button type="button" className="text-muted-foreground hover:bg-muted hover:text-foreground grid size-5 shrink-0 place-items-center rounded" title="Add to the canvas" onClick={add}>
            <Plus className="size-3.5" />
          </button>
        )
      ) : null}
    </li>
  );
}

function AddAll({ items, onBoard, add }: { items: BoardItem[]; onBoard: ReadonlySet<string>; add: (items: BoardItem[]) => void }) {
  const left = items.filter((i) => !onBoard.has(i.id));
  if (!left.length) return null;
  return (
    <button type="button" className="text-muted-foreground hover:text-foreground text-[11px]" onClick={() => add(left)}>
      Add all {left.length}
    </button>
  );
}

const LIST = 40;
function More({ n }: { n: number }) {
  return n > LIST ? <li className="text-muted-foreground pt-1 text-[11.5px]">and {n - LIST} more</li> : null;
}

function SymbolFacts(p: InspectorProps & { path: string; qual: string }) {
  const { path, qual, here, cache, onBoard } = p;
  const sym = cache.syms.get(path)?.find((s) => s.qual === qual);
  const [calls, setCalls] = useState<Calls | null | undefined>(undefined);
  const { loadCalls } = p;
  const id = symId(path, qual);
  useEffect(() => {
    let live = true;
    setCalls(undefined);
    void loadCalls(id).then((v) => live && setCalls(v));
    return () => {
      live = false;
    };
  }, [id, loadCalls, p.mod]);
  const callers = calls ? [...calls.callers].sort((a, b) => b.n - a.n) : [];
  const resolved = calls ? calls.callees.filter((c) => c.to).sort((a, b) => b.n - a.n) : [];
  const outside = calls ? calls.callees.filter((c) => !c.to).sort((a, b) => b.n - a.n) : [];
  const callerItem = (c: Caller): BoardItem => (c.qual ? { id: symId(c.path, c.qual), sk: c.kind } : { id: fileId(c.path) });
  const calleeItem = (c: Callee): BoardItem => ({ id: symId(c.to!.path, c.to!.qual), sk: c.to!.kind });
  const open = formatCode({ view: "blob", repo: here.repo, ref: p.ref_, path, lines: sym ? { from: sym.line, to: sym.end || sym.line } : undefined });
  return (
    <>
      <Sec title="Where">
        <Kv
          rows={[
            ["Kind", sym?.kind ?? p.item.sk ?? "…"],
            ["File", path],
            [
              "Lines",
              sym ? (
                <a className="inline-flex items-center gap-1 hover:underline" href={open}>
                  {sym.line}–{sym.end || sym.line} <ExternalLink className="size-3" />
                </a>
              ) : (
                "…"
              ),
            ],
            ["Exported", sym ? (sym.exported ? "yes" : "no") : "…"],
          ]}
        />
        {sym?.signature ? <pre className="bg-muted/50 mt-2.5 overflow-x-auto rounded-md px-2 py-1.5 font-mono text-[11.5px] whitespace-pre-wrap">{sym.signature}</pre> : null}
        {sym?.doc ? <p className="text-muted-foreground mt-2 text-[12px] leading-relaxed whitespace-pre-line">{hideEmails(sym.doc).trim()}</p> : null}
      </Sec>
      <Sec title={`Called by${calls ? ` · ${callers.length}` : ""}`} aside={<AddAll items={callers.map(callerItem)} onBoard={onBoard} add={(i) => p.add(i, id)} />}>
        {calls === undefined ? (
          <p className="text-muted-foreground">Reading…</p>
        ) : !callers.length ? (
          <p className="text-muted-foreground">Nothing the lake resolves calls it.</p>
        ) : (
          <ul>
            {callers.slice(0, LIST).map((c) => {
              const it = callerItem(c);
              return (
                <Line
                  key={`${c.path}#${c.qual}`}
                  id={it.id}
                  label={c.qual || `${baseOf(c.path)} (outside a function)`}
                  sub={`${baseOf(c.path)}${c.n > 1 ? ` ×${c.n}` : ""}`}
                  tone={c.qual ? toneOf(c.kind, c.path) : toneOf("file", c.path)}
                  onBoard={onBoard.has(it.id)}
                  pick={() => p.pick(it.id)}
                  add={() => p.add([it], id)}
                />
              );
            })}
            <More n={callers.length} />
          </ul>
        )}
      </Sec>
      <Sec title={`Calls${calls ? ` · ${resolved.length}` : ""}`} aside={<AddAll items={resolved.map(calleeItem)} onBoard={onBoard} add={(i) => p.add(i, id)} />}>
        {calls === undefined ? (
          <p className="text-muted-foreground">Reading…</p>
        ) : !resolved.length ? (
          <p className="text-muted-foreground">No call to code in this repository the lake resolves.</p>
        ) : (
          <ul>
            {resolved.slice(0, LIST).map((c) => {
              const it = calleeItem(c);
              return (
                <Line
                  key={it.id}
                  id={it.id}
                  label={c.to!.qual}
                  sub={`${baseOf(c.to!.path)}${c.n > 1 ? ` ×${c.n}` : ""}`}
                  tone={toneOf(c.to!.kind, c.to!.path)}
                  onBoard={onBoard.has(it.id)}
                  pick={() => p.pick(it.id)}
                  add={() => p.add([it], id)}
                />
              );
            })}
            <More n={resolved.length} />
          </ul>
        )}
      </Sec>
      {outside.length ? (
        <Sec title={`Also calls · ${outside.length}`}>
          <ul>
            {outside.slice(0, LIST).map((c, i) => (
              <Line key={i} id={`x:${c.qualifier}.${c.callee}`} label={c.qualifier ? `${c.qualifier}.${c.callee}` : c.callee} sub={c.n > 1 ? `×${c.n}` : undefined} tone="file" onBoard={false} />
            ))}
            <More n={outside.length} />
          </ul>
          <p className="text-muted-foreground mt-2 text-[11.5px] text-pretty">
            The standard library, other modules, and calls through a value or an interface (most method calls): the lake counts them but cannot yet say
            which code they reach, so they are not drawn.
          </p>
        </Sec>
      ) : null}
    </>
  );
}

function FileFacts(p: InspectorProps & { path: string }) {
  const { path, here, cache, onBoard } = p;
  const syms = cache.syms.get(path);
  const worth = syms ? pickSymbols(syms, Infinity) : null;
  const imports = [...new Set((cache.edges.get(dirOf(path)) ?? []).filter((e) => e.kind === "imports" && e.from === fileId(path)).map((e) => e.to))];
  const symItem = (s: Sym): BoardItem => ({ id: symId(s.path, s.qual), sk: s.kind, line: s.line });
  return (
    <>
      <Sec title="Where">
        <Kv
          rows={[
            ["Folder", dirOf(path) || "(root)"],
            [
              "Source",
              <a key="o" className="inline-flex items-center gap-1 hover:underline" href={formatCode({ view: "blob", repo: here.repo, ref: p.ref_, path })}>
                Open in code <ExternalLink className="size-3" />
              </a>,
            ],
          ]}
        />
      </Sec>
      <Sec title={`Functions and types${worth ? ` · ${worth.length}` : ""}`} aside={worth ? <AddAll items={worth.map(symItem)} onBoard={onBoard} add={(i) => p.add(i, p.item.id)} /> : null}>
        {!worth ? (
          <p className="text-muted-foreground">Reading…</p>
        ) : !worth.length ? (
          <p className="text-muted-foreground">The lake has no functions or types for this file.</p>
        ) : (
          <ul>
            {worth.slice(0, LIST).map((s) => {
              const it = symItem(s);
              return <Line key={it.id} id={it.id} label={s.qual} sub={`L${s.line}`} tone={toneOf(s.kind, s.path)} onBoard={onBoard.has(it.id)} pick={() => p.pick(it.id)} add={() => p.add([it], p.item.id)} />;
            })}
            <More n={worth.length} />
          </ul>
        )}
      </Sec>
      <Sec title={`Imports from this repository · ${imports.length}`} aside={<AddAll items={imports.map((id) => ({ id }))} onBoard={onBoard} add={(i) => p.add(i, p.item.id)} />}>
        {imports.length ? (
          <ul>
            {imports.map((id) => (
              <Line key={id} id={id} label={id.slice(2) || "(root)"} tone="unit" onBoard={onBoard.has(id)} pick={() => p.pick(id)} add={() => p.add([{ id }], p.item.id)} />
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground">{cache.edges.has(dirOf(path)) ? "None." : "Reading…"}</p>
        )}
      </Sec>
    </>
  );
}

function PackageFacts(p: InspectorProps & { dir: string }) {
  const { dir, here, cache, onBoard, mod, ask } = p;
  const [tree, setTree] = useState<{ files: string[]; dirs: string[] } | null>(null);
  const [users, setUsers] = useState<string[] | null>(null);
  useEffect(() => {
    let live = true;
    getTree(here.repo, cache.commit, dir)
      .then((t) => {
        if (!live) return;
        setTree({
          files: t.entries.filter((e) => e.kind === "file" || e.kind === "exec").map((e) => e.path),
          dirs: t.entries.filter((e) => e.kind === "tree").map((e) => e.path),
        });
      })
      .catch(() => live && setTree({ files: [], dirs: [] }));
    return () => {
      live = false;
    };
  }, [here.repo, cache.commit, dir]);
  useEffect(() => {
    if (mod === null || !mod) return;
    let live = true;
    void ask(importersSql(cache.commit, mod, dir), 500).then((rows) => {
      if (!live) return;
      const dirs = [...new Set((rows ?? []).map((r) => dirOf(String(r[0] ?? ""))))].filter((d) => d !== dir).sort();
      setUsers(dirs);
    });
    return () => {
      live = false;
    };
  }, [mod, ask, cache.commit, dir]);
  const imports = [...new Set((cache.edges.get(dir) ?? []).filter((e) => e.kind === "imports").map((e) => e.to))].sort();
  const files = tree?.files ?? [];
  const code = files.filter((f) => CODE_FILE.test(f));
  const fileItems = (code.length ? code : files).map((f) => ({ id: fileId(f) }));
  return (
    <>
      <Sec title="Where">
        <Kv
          rows={[
            ["Path", dir || "(root)"],
            ["Module", mod ? (dir ? `${mod}/${dir}` : mod) : mod === "" ? "no go.mod" : "…"],
            [
              "Source",
              <a key="o" className="inline-flex items-center gap-1 hover:underline" href={formatCode({ view: "tree", repo: here.repo, ref: p.ref_, path: dir })}>
                Open in code <ExternalLink className="size-3" />
              </a>,
            ],
          ]}
        />
      </Sec>
      <Sec title={`Files${tree ? ` · ${files.length}` : ""}`} aside={<AddAll items={fileItems} onBoard={onBoard} add={(i) => p.add(i, p.item.id)} />}>
        {!tree ? (
          <p className="text-muted-foreground">Reading…</p>
        ) : (
          <ul>
            {files.slice(0, LIST).map((f) => (
              <Line key={f} id={fileId(f)} label={baseOf(f)} tone={toneOf("file", f)} onBoard={onBoard.has(fileId(f))} pick={() => p.pick(fileId(f))} add={() => p.add([{ id: fileId(f) }], p.item.id)} />
            ))}
            <More n={files.length} />
          </ul>
        )}
      </Sec>
      {tree?.dirs.length ? (
        <Sec title={`Folders · ${tree.dirs.length}`}>
          <ul>
            {tree.dirs.slice(0, LIST).map((d) => (
              <Line key={d} id={pkgId(d)} label={baseOf(d)} tone="unit" onBoard={onBoard.has(pkgId(d))} pick={() => p.pick(pkgId(d))} add={() => p.add([{ id: pkgId(d) }], p.item.id)} />
            ))}
            <More n={tree.dirs.length} />
          </ul>
        </Sec>
      ) : null}
      <Sec title={`Imports · ${imports.length}`} aside={<AddAll items={imports.map((id) => ({ id }))} onBoard={onBoard} add={(i) => p.add(i, p.item.id)} />}>
        {imports.length ? (
          <ul>
            {imports.map((id) => (
              <Line key={id} id={id} label={id.slice(2) || "(root)"} tone="unit" onBoard={onBoard.has(id)} pick={() => p.pick(id)} add={() => p.add([{ id }], p.item.id)} />
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground">{cache.edges.has(dir) ? "No folder of this repository." : "Reading…"}</p>
        )}
      </Sec>
      <Sec title={`Imported by${users ? ` · ${users.length}` : ""}`} aside={users ? <AddAll items={users.map((d) => ({ id: pkgId(d) }))} onBoard={onBoard} add={(i) => p.add(i, p.item.id)} /> : null}>
        {mod === "" ? (
          <p className="text-muted-foreground">No go.mod, so imports cannot be matched to folders.</p>
        ) : !users ? (
          <p className="text-muted-foreground">Reading…</p>
        ) : users.length ? (
          <ul>
            {users.slice(0, LIST).map((d) => (
              <Line key={d} id={pkgId(d)} label={d || "(root)"} tone="unit" onBoard={onBoard.has(pkgId(d))} pick={() => p.pick(pkgId(d))} add={() => p.add([{ id: pkgId(d) }], p.item.id)} />
            ))}
            <More n={users.length} />
          </ul>
        ) : (
          <p className="text-muted-foreground">No folder of this repository imports it.</p>
        )}
      </Sec>
    </>
  );
}

// The Canvas lens: a diagram builder for the repository, with a dagre layout, groups as frames, fold and open, pinned nodes kept; Explore → Code
// palette). Click files in the explorer or search to put them on the board; double-click (or Enter) digs in:
// a folder opens to its folders and files, a file to its functions and types, a function to who calls it and what it
// calls. Calls and imports between everything on the board are drawn from the lake (src/code-graph.ts) and
// roll up to the nearest node on the board. The board is kept in this browser (localStorage) in the Mac's
// iohr.canvas v3 shape. atlas/prd/0002-ahto-ui-code-browser.md, chunk 29. Written for ahto on 2026-11-24.
import "@xyflow/react/dist/style.css";
import "../canvas.css";
import { cn } from "../cn.ts";
import {
  Background,
  BackgroundVariant,
  Handle,
  MarkerType,
  MiniMap,
  Position,
  ReactFlow,
  NodeChangeset,
  ReactFlowProvider,
  useInternalNode,
  useNodesInitialized,
  useReactFlow,
  useViewport,
  useViewportStore,
  type Edge,
  type Node,
  type NodeProps,
} from "@xyflow/react";
import {
  ArrowDownUp,
  ArrowLeft,
  ArrowLeftRight,
  ArrowRight,
  Box,
  Check,
  ChevronDown,
  ChevronRight,
  ClipboardCopy,
  Copy,
  ExternalLink,
  Expand,
  Eye,
  FileCode,
  FlaskConical,
  Focus,
  Folder,
  Hand,
  Keyboard,
  LoaderCircle,
  Maximize,
  Minus,
  MousePointer2,
  Network,
  Plus,
  Redo2,
  Search,
  Shrink,
  SquareFunction,
  StickyNote,
  Trash2,
  Undo2,
  X,
} from "lucide-react";
import {
  createContext,
  Fragment,
  memo,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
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
  calleeItem,
  callerItem,
  callItems,
  copyTexts,
  calleesFrom,
  calleesSql,
  callersFrom,
  callersSql,
  dirOf,
  dirOfId,
  isCode,
  noParseText,
  type ParsedLanguage,
  edgesSql,
  extensionsSql,
  firstLine,
  splitSignature,
  FRAME_HEAD,
  FRAME_PAD,
  fileId,
  importEdgesFrom,
  importersSql,
  importsSql,
  layoutBoard,
  namedEdgesSql,
  namedFamilies,
  parentId,
  parsedFrom,
  parsedSql,
  patchItem,
  pickSymbols,
  pkgId,
  placeHelper,
  clearOfSheet,
  folderItems,
  worthFiles,
  rankCalls,
  readBoard,
  refOf,
  removeItems,
  rollUp,
  sliceLines,
  stepOf,
  symId,
  symbolsFrom,
  symbolsSql,
  toneOf,
  visibleOf,
  type Board,
  type BoardItem,
  type Callee,
  type Caller,
  type CallSide,
  type CanvasStep,
  type GraphEdge,
  type Size,
  type Sym,
  type View,
} from "../code-graph.ts";
import { getInfo, useLoad, readError } from "../api.ts";
import { boardKeys, oneLine } from "../format.ts";
import { fileLang } from "../code-highlight.ts";
import { formatCode } from "../code-route.ts";
import { CodeText } from "../code.tsx";
import { hideEmails } from "../commit-message.ts";
import { localStore } from "../local.ts";
import { goModule } from "../name-card.ts";
import { EYEBROW, GLASS, KeyHint, Note } from "../parts.tsx";
import { findFiles, getTree, runQuery } from "../source.ts";
import { readFile } from "./code-file.tsx";
import { CANVAS_ADD, Kv, RightPanel, Sec, type At } from "./shell.tsx";

const KEY = (repo: string) => `ahto.canvas.v3.${repo}`;
/** The first board's key: its notes and pinned files and folders are carried over (readBoard). */
const OLD_KEY = (repo: string) => `ahto.canvas.${repo}`;

/** Most rows one lake answer is read to; more says so on the board. */
const ROWS = 20_000;
/** Callers and callees one dig puts on the board, the most frequent first. */
const DIG_CALLS = 12;
/** Files one folder opens to. */
const DIG_FILES = 48;

type Tone = ReturnType<typeof toneOf>;
type Look = { label: string; sub: string; tone: Tone; kind: string };

// ── Looks ───────────────────────────────────────────────────────────────────

function lookOf(item: BoardItem, syms: ReadonlyMap<string, Sym[]>, mod: string, read: Read = { parsed: new Map(), langs: [] }): Look {
  const r = refOf(item.id);
  switch (r.kind) {
    case "package":
      return { label: r.dir ? baseOf(r.dir) : mod ? baseOf(mod) : "(root)", sub: r.dir || "the root folder", tone: "unit", kind: "package" };
    case "file": {
      const s = syms.get(r.path);
      const n = s ? pickSymbols(s, Infinity).length : null;
      const sub =
        n === null || !isCode(r.path, read.langs) ? dirOf(r.path) || "the root folder" : n === 0 && unparsed(read, r.path) ? "not parsed" : `${n} ${n === 1 ? "function or type" : "functions and types"}`;
      return { label: baseOf(r.path), sub, tone: toneOf("file", r.path), kind: "file" };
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
  /** The languages the gateway parses (GetInfo parsed_languages); empty until it answers, or from an older one. */
  langs: readonly ParsedLanguage[];
  syms: Map<string, Sym[]>;
  /** Whether the lake parsed each file read: its parse status, or null when no parser has seen it. */
  parsed: Map<string, string | null>;
  symWait: Map<string, Promise<void>>;
  edges: Map<string, GraphEdge[]>;
  edgeWait: Map<string, Promise<void>>;
  calls: Map<string, Promise<Calls | null>>;
};
/** What a file's look needs to tell an unparsed file from one with no functions. */
type Read = Pick<Cache, "parsed" | "langs">;
const newCache = (commit: string): Cache => ({ commit, langs: [], syms: new Map(), parsed: new Map(), symWait: new Map(), edges: new Map(), edgeWait: new Map(), calls: new Map() });

/** The board's code files when every one is read and none parsed (then it can show no functions at all), else null. */
function noneParsed(items: readonly BoardItem[], cache: Cache): string[] | null {
  const paths = items.map((i) => refOf(i.id)).flatMap((r) => (r.kind === "file" && isCode(r.path, cache.langs) ? [r.path] : []));
  return paths.length > 0 && paths.every((path) => unparsed(cache, path)) ? paths : null;
}

/** A code file the lake has read but no parser has seen: the server has not parsed it, so it shows no functions yet. */
const unparsed = (cache: Read, path: string) => isCode(path, cache.langs) && cache.parsed.has(path) && cache.parsed.get(path) === null;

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
  // A history entry this board wrote (Back into the lens, or a reload) gives the board as it was then.
  const [st0] = useState(() => stepOf(history.state, repo));
  const [board, setBoard] = useState<Board>(() => st0?.board ?? loadBoard(repo));
  // Opening the canvas (a reload, or Back into the lens) selects nothing, so the helper stays closed until a
  // card is picked. Back and forward inside the canvas still bring each step's selection (popstate below).
  const [sel, setSel] = useState<string | null>(null);
  const [mod, setMod] = useState<string | null>(null);
  const [busy, setBusy] = useState(0);
  const [fault, setFault] = useState<string | null>(null);
  const [cut, setCut] = useState(false);
  const [ver, setVer] = useState(0);
  const cache = useRef<Cache>(newCache(commit));
  if (cache.current.commit !== commit) cache.current = newCache(commit);
  // The languages this gateway parses: a code file in one of them with no parse is waiting for its turn.
  const info = useLoad(getInfo, "info");
  cache.current.langs = info.data?.parsed_languages ?? [];
  /** What the next settled render shows: these cards, everything, or a saved view. */
  const fitNext = useRef<string[] | true | View | null>(st0?.view ?? true);
  const [fitTick, setFitTick] = useState(0);
  const area = useRef<HTMLDivElement>(null);
  const [tool, setTool] = useState<Tool>(readTool);
  const [space, setSpace] = useState(false);
  const [keysOpen, setKeysOpen] = useState(false);
  // Full screen is the canvas element's own (the Fullscreen API), so the toolbar, helper, Peek and key sheet, all
  // inside it, come along. Esc (the browser's) or the button leaves. Where the API is missing (iPhone Safari) the
  // button is not shown.
  const [full, setFull] = useState(false);
  useEffect(() => {
    const on = () => setFull(!!area.current && document.fullscreenElement === area.current);
    document.addEventListener("fullscreenchange", on);
    return () => document.removeEventListener("fullscreenchange", on);
  }, []);
  const toggleFull = useCallback(() => {
    if (!document.fullscreenEnabled || !area.current) return;
    if (document.fullscreenElement) void document.exitFullscreen().catch(() => {});
    else void area.current.requestFullscreen().catch(() => {});
    area.current.focus({ preventScroll: true });
  }, []);
  /** The node whose helper was closed: clicking it (or another) again brings the helper back. */
  const [hidden, setHidden] = useState<string | null>(null);
  const [peek, setPeek] = useState(false);
  const [copied, setCopied] = useState<{ what: string; ok: boolean } | null>(null);
  const copyTimer = useRef(0);
  useEffect(() => () => clearTimeout(copyTimer.current), []);
  const copy = useCallback((text: string, what: string) => {
    const done = (ok: boolean) => {
      setCopied({ what, ok });
      clearTimeout(copyTimer.current);
      copyTimer.current = window.setTimeout(() => setCopied(null), 1800);
    };
    // The clipboard is there only on https and localhost; elsewhere say so rather than fail quietly.
    if (!navigator.clipboard?.writeText) return done(false);
    navigator.clipboard.writeText(text).then(
      () => done(true),
      () => done(false),
    );
  }, []);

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
      setFault(readError(e));
      return null;
    } finally {
      setBusy((n) => n - 1);
    }
  }, []);

  useEffect(() => {
    let live = true;
    setMod(null);
    goModule(repo, commit).then(
      (m) => live && setMod(m),
      (e: unknown) => {
        if (!live) return;
        setFault(readError(e));
        setMod(""); // the edges that need no module are still drawn
      },
    );
    return () => {
      live = false;
    };
  }, [repo, commit]);

  /** Reads the symbols of these files once; resolves when every one of them is read (or failed). */
  const loadSyms = useCallback(
    (paths: readonly string[]): Promise<void> => {
      const c = cache.current;
      const want = [...new Set(paths)].filter((p) => !c.symWait.has(p));
      for (let i = 0; i < want.length; i += 200) {
        const chunk = want.slice(i, i + 200);
        const wait = Promise.all([ask(symbolsSql(c.commit, chunk)), ask(parsedSql(c.commit, chunk))]).then(([rows, parsed]) => {
          if (!rows) {
            for (const p of chunk) c.symWait.delete(p);
            return;
          }
          for (const p of chunk) c.syms.set(p, []);
          for (const s of symbolsFrom(rows)) c.syms.get(s.path)?.push(s);
          // A file with no symbols says whether it was parsed at all, so "0 functions" is never a guess.
          if (parsed) for (const [p, st] of parsedFrom(parsed)) c.parsed.set(p, st);
          setVer((v) => v + 1);
        });
        for (const p of chunk) c.symWait.set(p, wait);
      }
      return Promise.all(paths.map((p) => c.symWait.get(p))).then(() => undefined);
    },
    [ask],
  );

  /** Reads the calls and imports made from these folders once. A new folder's calls are read against
   *  every folder already on the board, both ways, so a call between two folders put on at different
   *  times is still drawn. */
  const loadEdges = useCallback(
    (dirs: readonly string[]) => {
      const c = cache.current;
      if (mod === null) return;
      const want = [...new Set(dirs)].filter((d) => !c.edgeWait.has(d));
      if (!want.length) return;
      const all = [...new Set([...c.edgeWait.keys(), ...want])];
      const draw = (edges: readonly GraphEdge[]) => {
        for (const d of want) if (!c.edges.has(d)) c.edges.set(d, []);
        for (const e of edges) {
          const d = dirOfId(e.from);
          if (d === null) continue;
          const list = c.edges.get(d) ?? [];
          if (!list.some((x) => x.from === e.from && x.to === e.to && x.kind === e.kind)) list.push(e);
          c.edges.set(d, list);
        }
        setVer((v) => v + 1);
      };
      const main = Promise.all([ask(edgesSql(c.commit, mod, all, want)), ask(importsSql(c.commit, mod, want))]).then(([calls, imports]) => {
        if (calls && imports) draw([...callEdgesFrom(calls), ...importEdgesFrom(imports)]);
        else for (const d of want) c.edgeWait.delete(d);
      });
      // Calls found by name are a read of their own: the gateway's time limit is for one query, and a
      // read that fails here leaves the other edges on the board.
      const named = async () => {
        const exts = await ask(extensionsSql(c.commit, all));
        const fams = namedFamilies((exts ?? []).map((r) => String(r[0] ?? "")), c.langs);
        const calls = fams.length ? await ask(namedEdgesSql(c.commit, fams, all, want)) : null;
        if (calls) draw(callEdgesFrom(calls));
      };
      const wait = Promise.all([main, named()]).then(() => undefined);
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

  // ── Steps: every change to the board is a browser history entry, so Back (the button, ⌘Z, the mouse's
  // back button, a two-finger swipe) undoes it inside the canvas instead of leaving the page.
  /** The label of the board change being rendered; a labelled change is a new step. */
  const step = useRef<string | null>(null);
  const change = useCallback((label: string, f: (b: Board) => Board) => {
    setBoard((b) => {
      const nb = f(b);
      if (nb !== b) step.current = label;
      return nb;
    });
  }, []);
  const hist = useRef({ cur: st0?.n ?? 0, top: st0?.n ?? 0, timer: 0, at: 0, labels: new Map<number, string>() });
  const [pos, setPos] = useState<Pos>({ back: st0?.back ?? false, cur: st0?.n ?? 0, top: st0?.n ?? 0, label: st0?.label });
  const restoring = useRef<Board | null>(null);
  const popped = useRef<string | null>(null);
  const mounted = useRef(false);
  const last = useRef({ board, sel });
  const view = useRef<View | null>(st0?.view ?? null);
  const now = useRef({ board, sel, path: here.path });
  now.current = { board, sel, path: here.path };

  /** Keeps the current entry up to date with the board, the selection and the view, at most every 400 ms
   *  (Safari refuses more than about 100 history writes in 10 seconds). */
  const save = useCallback(() => {
    const h = hist.current;
    const run = () => {
      h.timer = 0;
      h.at = Date.now();
      const st = stepOf(history.state, repo);
      const n = now.current;
      if (!st || st.n !== h.cur || st.path !== n.path) return;
      writeStep("replace", { ...st, board: n.board, sel: n.sel, view: view.current ?? undefined });
    };
    if (h.timer) return;
    const wait = SAVE_MS - (Date.now() - h.at);
    if (wait <= 0) run();
    else h.timer = window.setTimeout(run, wait);
  }, [repo]);
  const stopSave = () => {
    clearTimeout(hist.current.timer);
    hist.current.timer = 0;
  };
  useEffect(() => () => clearTimeout(hist.current.timer), []);

  useEffect(() => {
    const h = hist.current;
    const showPos = (back: boolean, label: string | undefined) =>
      setPos((p) => (p.back === back && p.cur === h.cur && p.top === h.top && p.label === label ? p : { back, cur: h.cur, top: h.top, label }));
    if (restoring.current === board) {
      restoring.current = null;
      last.current = { board, sel };
      return;
    }
    const label = step.current;
    step.current = null;
    const st = stepOf(history.state, repo);
    if (!st || st.path !== here.path) {
      // A new address (or the first visit): this entry starts holding the board.
      const n = mounted.current ? h.cur + 1 : 0;
      const back = mounted.current;
      const lab = back ? `Open ${here.path || "the root folder"}` : undefined;
      stopSave();
      writeStep("replace", { repo, path: here.path, board, sel, n, back, label: lab, view: undefined });
      h.cur = h.top = n;
      if (lab) h.labels.set(n, lab);
      showPos(back, lab);
    } else if (label) {
      // A change: the entry keeps the board before it (and where the view was), a new one holds this.
      stopSave();
      writeStep("replace", { ...st, board: last.current.board, sel: last.current.sel, view: rf.getViewport() });
      const n = st.n + 1;
      writeStep("push", { repo, path: here.path, board, sel, n, back: true, label, view: undefined });
      view.current = null;
      h.cur = h.top = n;
      h.labels.set(n, label);
      showPos(true, label);
    } else save();
    last.current = { board, sel };
    mounted.current = true;
    // rf is stable; only a board, selection or address change is a step.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [board, sel, here.path, repo, save]);

  useEffect(() => {
    const on = (e: PopStateEvent) => {
      const st = stepOf(e.state, repo);
      if (!st) return;
      stopSave();
      const h = hist.current;
      h.cur = st.n;
      h.top = Math.max(h.top, st.n);
      if (st.label) h.labels.set(st.n, st.label);
      if (st.path !== now.current.path) popped.current = st.path;
      restoring.current = st.board;
      view.current = st.view ?? null;
      setBoard(st.board);
      setSel(st.sel);
      fitNext.current = st.view ?? true;
      setFitTick((t) => t + 1);
      setPos({ back: st.back, cur: h.cur, top: h.top, label: st.label });
    };
    addEventListener("popstate", on);
    return () => removeEventListener("popstate", on);
  }, [repo]);

  const goBack = useCallback(() => {
    if (pos.back) history.back();
  }, [pos.back]);
  const goForward = useCallback(() => {
    if (pos.cur < pos.top) history.forward();
  }, [pos.cur, pos.top]);

  // A trackpad's sideways swipe pans the canvas instead of going back a page.
  useEffect(() => {
    const root = document.documentElement;
    root.classList.add("cv-lock");
    return () => root.classList.remove("cv-lock");
  }, []);

  // ── Tools: the hand pans (cards stay put), the pointer moves cards. Space held is the hand.
  const pickTool = useCallback((t: Tool) => {
    setTool(t);
    try {
      localStore()?.setItem(TOOL_KEY, t);
    } catch {
      /* kept for this visit only */
    }
  }, []);
  useEffect(() => {
    if (!space) return;
    const up = (e: KeyboardEvent) => {
      if (e.code === "Space") setSpace(false);
    };
    const off = () => setSpace(false);
    addEventListener("keyup", up);
    addEventListener("blur", off);
    return () => {
      removeEventListener("keyup", up);
      removeEventListener("blur", off);
    };
  }, [space]);
  const moving = tool === "move" && !space;

  // The canvas takes the keyboard when the lens opens, unless something else already has it.
  useEffect(() => {
    if (document.activeElement === document.body || !document.activeElement) area.current?.focus({ preventScroll: true });
  }, []);

  /** Opens a node one level: a folder to its files, a file to its functions and types, a function to who
   *  calls it and what it calls. A dig the person asked for is a step; one the address asked for is not. */
  const dig = useCallback(
    async (id: string, asked = true, side: CallSide = "both") => {
      const c = cache.current;
      const r = refOf(id);
      let items: BoardItem[] = [{ id }];
      if (r.kind === "package") {
        setBusy((n) => n + 1);
        try {
          const t = await getTree(repo, c.commit, r.dir);
          const files = t.entries.filter((e) => e.kind === "file" || e.kind === "exec").map((e) => e.path);
          const dirs = t.entries.filter((e) => e.kind === "tree").map((e) => e.path);
          items = items.concat(folderItems(files, dirs, DIG_FILES));
        } catch (e) {
          setFault(readError(e));
        } finally {
          setBusy((n) => n - 1);
        }
      } else if (r.kind === "file") {
        await loadSyms([r.path]);
        items = items.concat(pickSymbols(c.syms.get(r.path) ?? []).map((s) => ({ id: symId(s.path, s.qual), sk: s.kind, line: s.line })));
      } else if (r.kind === "symbol") {
        const calls = await loadCalls(id);
        if (calls) items = items.concat(callItems(calls, side, DIG_CALLS));
      }
      if (cache.current !== c) return;
      const f = (b: Board) => {
        const nb = put(b, items);
        return nb.items.find((i) => i.id === id)?.folded ? patchItem(nb, id, { folded: false }) : nb;
      };
      const what = side === "callers" ? "Show callers of" : side === "calls" ? "Show calls of" : "Dig into";
      // A dig the person asked for selects what it dug into; the board the address builds selects nothing,
      // so opening the canvas does not open the helper over it.
      if (asked) {
        change(`${what} ${nameOf(id)}`, f);
        setSel(id);
      } else setBoard(f);
      fitNext.current = items.map((i) => i.id);
    },
    [repo, loadSyms, loadCalls, change],
  );

  const add = useCallback(
    (items: BoardItem[], pick?: string) => {
      if (!items.length) return;
      const id = pick ?? items[items.length - 1].id;
      change(`Add ${nameOf(id)}`, (b) => put(b, items));
      setSel(id);
      fitNext.current = items.map((i) => i.id);
    },
    [change],
  );

  const drop = useCallback(
    (id: string) => {
      change(`Remove ${nameOf(id)}`, (b) => removeItems(b, [id]));
      setSel((s) => (s && (s === id || isUnder(s, id)) ? null : s));
    },
    [change],
  );

  const fold = useCallback(
    (id: string) => {
      change(`Fold ${nameOf(id)}`, (b) => {
        const it = b.items.find((i) => i.id === id);
        const holds = b.items.some((i) => i.id !== id && isUnder(i.id, id));
        return it && (holds || it.folded) ? patchItem(b, id, { folded: !it.folded }) : b;
      });
    },
    [change],
  );

  // Typing in a note is not a step: the note's own undo has it.
  const write = useCallback((id: string, text: string) => setBoard((b) => patchItem(b, id, { text })), []);

  const note = useCallback(() => {
    const id = `n:${Date.now().toString(36)}`;
    change("Add a note", (b) => addItems(b, [{ id, text: "" }]));
    select(id, true);
  }, [select, change]);

  const relayout = useCallback(() => {
    change("Lay out", (b) => (b.items.some((i) => i.pinned || i.x !== undefined) ? { ...b, items: b.items.map(({ x: _x, y: _y, pinned: _p, ...i }) => i) } : b));
    fitNext.current = true;
    setFitTick((t) => t + 1);
  }, [change]);

  const turn = useCallback(() => {
    change("Turn the layout", (b) => ({ ...b, direction: b.direction === "LR" ? "TB" : "LR", items: b.items.map(({ x: _x, y: _y, pinned: _p, ...i }) => i) }));
    fitNext.current = true;
  }, [change]);

  const clear = useCallback(() => {
    change("Clear the canvas", (b) => (b.items.length ? { ...b, items: [] } : b));
    setSel(null);
  }, [change]);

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
    // Back to an earlier address: its entry already gave the board.
    const back = popped.current === here.path;
    popped.current = null;
    if (back || (first && st0)) return;
    // A saved board opens as it was, with nothing selected.
    if (first && board.items.length) return;
    void dig(pkgId(here.path), false);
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
    const looks = new Map(vis.items.map((i) => [i.id, lookOf(i, c.syms, mod ?? "", c)]));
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
    (changes: NodeChangeset<CardNode>) =>
      setNodes((ns) => new NodeChangeset<CardNode>(changes.toArray().filter((c) => c.type === "position" || c.type === "dimensions")).applyTo(ns)),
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
      if (want !== true && !Array.isArray(want)) {
        void rf.setViewport(want, { duration: 200 });
        return;
      }
      const known = want === true ? undefined : want.filter((x) => nodes.some((n) => n.id === x)).map((x) => ({ id: x }));
      void rf.fitView({ padding: CLEAR, duration: 280, maxZoom: 1.15, nodes: known?.length ? known : undefined });
    });
    return () => cancelAnimationFrame(id);
  }, [nodes, busy, measured, rf, fitTick]);

  const fitSel = useCallback(() => {
    if (sel) void rf.fitView({ padding: CLEAR, duration: 280, maxZoom: 1.3, nodes: [{ id: sel }, ...graph.vis.items.filter((i) => isUnder(i.id, sel)).map((i) => ({ id: i.id }))] });
  }, [rf, sel, graph]);
  const fitAll = useCallback(() => void rf.fitView({ padding: CLEAR, duration: 280, maxZoom: 1.15 }), [rf]);

  /** Where a node is in the Code lens: a folder's listing, a file, a function's lines. */
  const hrefOf = useCallback((id: string) => codeHref(repo, ref, id, cache.current), [repo, ref]);
  const openCode = useCallback(
    (id: string, tab: boolean) => {
      const href = hrefOf(id);
      if (!href) return;
      if (tab) window.open(href, "_blank", "noopener");
      else location.hash = href.slice(1);
    },
    [hrefOf],
  );

  const helperOn = !!sel && hidden !== sel && refOf(sel).kind !== "note" && board.items.some((i) => i.id === sel);

  const pan = (dx: number, dy: number) => {
    const v = rf.getViewport();
    void rf.setViewport({ ...v, x: v.x + dx, y: v.y + dy }, { duration: 120 });
  };

  const onKey = (e: RKeyboardEvent) => {
    const t = e.target as HTMLElement;
    if (t.closest("input, textarea, select, [contenteditable='true']")) return;
    const mod = e.metaKey || e.ctrlKey;
    const k = e.key.toLowerCase();
    if (mod && !e.altKey) {
      // ⌘Z / ⌘⇧Z (Ctrl+Z / Ctrl+Y elsewhere) walk the steps; anything else with ⌘ is the browser's.
      if (k === "z" && !e.shiftKey && pos.back) goBack();
      else if (((k === "z" && e.shiftKey) || (k === "y" && e.ctrlKey && !e.metaKey)) && pos.cur < pos.top) goForward();
      else return;
      e.preventDefault();
      return;
    }
    if (e.altKey) return;
    if (e.code === "Space") {
      if (!t.closest("button, a")) {
        if (!space) setSpace(true);
        e.preventDefault();
      }
      return;
    }
    // Arrows pan the view: Shift for a longer step.
    const by = e.shiftKey ? 320 : 80;
    if (e.key === "ArrowLeft") pan(by, 0);
    else if (e.key === "ArrowRight") pan(-by, 0);
    else if (e.key === "ArrowUp") pan(0, by);
    else if (e.key === "ArrowDown") pan(0, -by);
    else if (e.shiftKey && e.code === "Digit1") fitAll();
    else if (e.shiftKey && e.code === "Digit2") fitSel();
    else if (e.key === "?" || (e.shiftKey && e.code === "Slash")) setKeysOpen((o) => !o);
    else if (e.key === "+" || e.key === "=") void rf.zoomIn({ duration: 160 });
    else if (e.key === "-" || e.key === "_") void rf.zoomOut({ duration: 160 });
    else if (e.key === "0") void rf.zoomTo(1, { duration: 160 });
    else if (e.key === "Enter" && sel) {
      // Enter on a button or link is that button's.
      if (t.closest("button, a")) return;
      void dig(sel);
    }
    else if ((e.key === "Delete" || e.key === "Backspace") && sel) drop(sel);
    else if (e.key === "Escape") {
      if (keysOpen) setKeysOpen(false);
      else if (helperOn && sel) setHidden(sel);
      else setSel(null);
    } else if (k === "h") pickTool("hand");
    else if (k === "v") pickTool("move");
    else if (k === "o" && sel && hrefOf(sel)) openCode(sel, e.shiftKey);
    else if (k === "f" && e.shiftKey) toggleFull();
    else if (k === "f" && sel) fold(sel);
    else if (k === "p" && sel) {
      setPeek((v) => !v);
      setHidden(null);
    } else if (k === "c" && sel && copyTexts(sel)) copy(copyTexts(sel)!.name, "name");
    else if (k === "l") relayout();
    else if (k === "n") note();
    else return;
    e.preventDefault();
  };

  const selItem = sel ? board.items.find((i) => i.id === sel) : undefined;
  const onBoard = useMemo(() => new Set(board.items.map((i) => i.id)), [board.items]);
  const none = noneParsed(board.items, cache.current);

  return (
    <ActsContext.Provider value={acts}>
      <div
        ref={area}
        tabIndex={0}
        onKeyDown={onKey}
        // The canvas swallows the mouse-down (it pans), so focus is given here for the keys to reach it.
        onPointerDownCapture={(e) => {
          if (!(e.target as HTMLElement).closest("input, textarea, select, button, a, [contenteditable='true']")) area.current?.focus({ preventScroll: true });
        }}
        className={cn("code-canvas bg-background relative h-full min-h-[420px] w-full outline-none", moving ? "cv-move" : "cv-hand")}
        aria-label="Code canvas. Press ? for keyboard shortcuts."
      >
        <ReactFlow<CardNode, Edge>
          nodes={nodes}
          edges={edges}
          nodeTypes={TYPES}
          onNodesChange={onNodesChange}
          onNodeClick={(e, n) => {
            // ⌘-click (Ctrl-click) opens the node's code in a new tab, as a link would.
            if ((e.metaKey || e.ctrlKey) && hrefOf(n.id)) openCode(n.id, true);
            else {
              setSel(n.id);
              setHidden(null);
            }
          }}
          // Right-click (or a long press) shows the helper too, instead of the browser's menu.
          onNodeContextMenu={(e, n) => {
            e.preventDefault();
            setSel(n.id);
            setHidden(null);
          }}
          onNodeDoubleClick={(_, n) => void dig(n.id)}
          onPaneClick={() => setSel(null)}
          onNodeDragStop={(_, __, dragged) =>
            change(dragged.length === 1 ? `Move ${nameOf(dragged[0].id)}` : "Move cards", (b) =>
              dragged.reduce((acc, n) => {
                const inFrame = !!n.parentId;
                const x = Math.round(inFrame ? Math.max(FRAME_PAD, n.position.x) : n.position.x);
                const y = Math.round(inFrame ? Math.max(FRAME_HEAD, n.position.y) : n.position.y);
                const was = acc.items.find((i) => i.id === n.id);
                return was && was.pinned && was.x === x && was.y === y ? acc : patchItem(acc, n.id, { pinned: true, x, y });
              }, b),
            )
          }
          onMoveEnd={(_, vp) => {
            view.current = vp;
            save();
          }}
          nodesDraggable={moving}
          nodeDragThreshold={4}
          panOnDrag
          panActivationKeyCode={null}
          panOnScroll
          zoomOnScroll={false}
          zoomOnPinch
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
          clear={clear}
          empty={!board.items.length}
          pos={pos}
          labels={hist.current.labels}
          back={goBack}
          forward={goForward}
          tool={moving ? "move" : "hand"}
          pickTool={pickTool}
          keys={() => setKeysOpen((o) => !o)}
          full={full}
          toggleFull={toggleFull}
          busy={busy > 0}
        />

        {helperOn && selItem ? (
          <HelperSpot id={selItem.id}>
            <HelperCard
              key={selItem.id}
              item={selItem}
              here={here}
              cache={cache.current}
              mod={mod}
              loadCalls={loadCalls}
              dig={dig}
              drop={drop}
              fold={fold}
              fit={fitSel}
              holds={board.items.some((i) => isUnder(i.id, selItem.id))}
              href={hrefOf(selItem.id)}
              peek={peek}
              togglePeek={() => setPeek((v) => !v)}
              copy={copy}
              close={() => setHidden(selItem.id)}
            />
          </HelperSpot>
        ) : null}

        {keysOpen ? <KeySheet close={() => setKeysOpen(false)} /> : null}

        <div className="pointer-events-none absolute right-3 bottom-3 left-3 flex flex-col items-start gap-1.5 md:right-[232px]">
          {fault ? (
            <div className={cn(GLASS, "pointer-events-auto flex max-w-full items-start gap-2 rounded-lg border px-2.5 py-1.5 text-[12px]")}>
              <span className="min-w-0 break-words">
                <span className="text-[var(--tone-red)]">Could not read the lake:</span> {fault}
              </span>
              <button type="button" className="mt-0.5 shrink-0 text-muted-foreground hover:text-foreground" title="Dismiss" onClick={() => setFault(null)}>
                <X className="size-3.5" />
              </button>
            </div>
          ) : null}
          <div role="status" aria-live="polite" className="contents">
            {copied ? (
              <div className={cn(GLASS, "flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-[12px]")} data-copied={copied.ok ? "ok" : "no"}>
                {copied.ok ? <Check className="size-3.5 text-[var(--tone-green)]" /> : <X className="size-3.5 text-[var(--tone-red)]" />}
                {copied.ok ? `Copied the ${copied.what}` : `Could not copy the ${copied.what}: this browser keeps the clipboard from the page`}
              </div>
            ) : null}
          </div>
          {cut ? (
            <div className={cn(GLASS, "rounded-lg border px-2.5 py-1.5 text-[12px]")}>
              Some answers were longer than {ROWS.toLocaleString()} rows; edges past that are not drawn.
            </div>
          ) : null}
          <div className="flex w-full items-end justify-between gap-2">
            <ZoomBar />
            <Legend />
          </div>
        </div>

        {busy === 0 && none ? (
          <div className={cn(GLASS, "text-muted-foreground pointer-events-none absolute top-3 right-3 max-w-xs rounded-lg border px-2.5 py-1.5 text-[11.5px]")} data-noparse-board>
            {noParseText(none, cache.current.langs, true)}
          </div>
        ) : null}
        {busy > 0 ? <ReadingPill className="absolute top-3 right-3 max-md:hidden" /> : null}

        {!board.items.length ? (
          <div className="pointer-events-none absolute inset-0 grid place-items-center p-6">
            <div className={cn(GLASS, "pointer-events-auto max-w-sm rounded-xl border p-5 text-center")}>
              <Network className="text-muted-foreground mx-auto mb-2 size-6" />
              <h2 className="text-[14px] font-semibold">Build a diagram of the code</h2>
              <p className="text-muted-foreground mt-1 text-[12.5px] text-pretty">
                Click files in the explorer or search above to put them here. Double-click anything to dig in: a folder opens to its folders and files, a file to its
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
              href={hrefOf(selItem.id)}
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

// ── Steps, tools and links ──────────────────────────────────────────────────

/** Where the history stands: is there a step to go back to, which entry this is, the furthest one seen. */
type Pos = { back: boolean; cur: number; top: number; label?: string };
const SAVE_MS = 400;

/** Writes this canvas's step into the current history entry or a new one, keeping whatever else the entry
 *  holds. A refused write (a full or throttled history) leaves the board as it is. */
function writeStep(how: "replace" | "push", canvas: CanvasStep) {
  try {
    const was = history.state;
    const state = { ...(was && typeof was === "object" ? was : {}), canvas };
    if (how === "push") history.pushState(state, "");
    else history.replaceState(state, "");
  } catch {
    /* the step is not kept; the board still is */
  }
}

const lower = (s: string) => s.charAt(0).toLowerCase() + s.slice(1);

/** A node's short name for a step's label. */
function nameOf(id: string): string {
  const r = refOf(id);
  if (r.kind === "package") return r.dir ? baseOf(r.dir) : "the root folder";
  if (r.kind === "file") return baseOf(r.path);
  if (r.kind === "symbol") return r.qual;
  return "a note";
}

/** Where a node is in the Code lens: a folder's listing, a file, or a function's own lines. */
function codeHref(repo: string, ref: string, id: string, cache: Cache): string | null {
  const r = refOf(id);
  if (r.kind === "package") return formatCode({ view: "tree", repo, ref, path: r.dir });
  if (r.kind === "file") return formatCode({ view: "blob", repo, ref, path: r.path });
  if (r.kind === "symbol") {
    const s = cache.syms.get(r.path)?.find((x) => x.qual === r.qual);
    return formatCode({ view: "blob", repo, ref, path: r.path, lines: s ? { from: s.line, to: s.end || s.line } : undefined });
  }
  return null;
}

type Tool = "hand" | "move";
const TOOL_KEY = "ahto.canvas.tool";
function readTool(): Tool {
  try {
    return localStore()?.getItem(TOOL_KEY) === "move" ? "move" : "hand";
  } catch {
    return "hand";
  }
}

// The sheet's rows: a written shortcut (format.ts `hintParts`: keys, gestures, joining words) and what it does. Each
// key is one `onKey` takes above; the keyboard drawing lights the keys they use (`boardKeys`). Two columns, as written.
const KEYS: [string, [string, string][]][][] = [
  [
    [
      "Steps",
      [
        ["⌘Z", "Back: undo the last change"],
        ["⇧⌘Z", "Forward: redo it"],
        ["mouse back or swipe", "The same, as in any page"],
      ],
    ],
    [
      "Moving around",
      [
        ["H", "Hand: drag anywhere to pan"],
        ["V", "Pointer: drag cards to move them"],
        ["Space", "Hand while you hold it"],
        ["scroll or ← ↑ ↓ →", "Pan; with ⇧, further"],
        ["⌘ scroll or pinch", "Zoom"],
        ["+ · − · 0", "Zoom in, out, to 100%"],
        ["⇧1 · ⇧2", "Fit everything, fit the selection"],
      ],
    ],
  ],
  [
    [
      "The selection",
      [
        ["click or right-click", "Show the helper"],
        ["↩ or double-click", "Dig in"],
        ["O · ⇧O", "Open in Code, in a new tab"],
        ["⌘ click", "Open in Code in a new tab"],
        ["P", "Peek at the source"],
        ["C", "Copy the name"],
        ["F", "Fold or unfold"],
        ["⌫", "Remove from the canvas"],
        ["Esc", "Close the helper, then deselect"],
      ],
    ],
    [
      "The board",
      [
        ["N", "Add a note"],
        ["L", "Lay out again"],
        ["⇧F", "Full screen, and back"],
        ["?", "These shortcuts"],
      ],
    ],
  ],
];
const ROW_KEYS = new Map(KEYS.flat().flatMap(([, rows]) => rows.map(([k]) => [k, boardKeys(k)] as const)));
const USED = new Set([...ROW_KEYS.values()].flat());

// A compact Mac keyboard (US):
// a key is its id (as `boardKeys` names it), its label when that differs, and its width in keys.
type BoardKey = [id: string, label?: string, w?: number];
const BOARD: BoardKey[][] = [
  [["Esc", "esc", 1.5], ...Array.from({ length: 12 }, (_, i): BoardKey => [`F${i + 1}`]), ["⏏", "", 1]],
  [["`"], ..."1234567890".split("").map((c): BoardKey => [c]), ["-"], ["="], ["⌫", "⌫", 1.5]],
  [["⇥", "⇥", 1.5], ..."QWERTYUIOP".split("").map((c): BoardKey => [c]), ["["], ["]"], ["\\"]],
  [["⇪", "⇪", 1.8], ..."ASDFGHJKL".split("").map((c): BoardKey => [c]), [";"], ["'"], ["↩", "↩", 1.8]],
  [["⇧", "⇧", 2.3], ..."ZXCVBNM".split("").map((c): BoardKey => [c]), [","], ["."], ["/"], ["⇧", "⇧", 2.3]],
  [["fn"], ["⌃"], ["⌥"], ["⌘", "⌘", 1.25], ["Space", "", 5.2], ["⌘", "⌘", 1.25], ["⌥"], ["←"], ["↕"], ["→"]],
];

function Board({ hot, onKey }: { hot: Set<string>; onKey: (id: string | null) => void }) {
  const cap = (id: string, label: string, extra?: string) => (
    <div
      onPointerEnter={() => USED.has(id) && onKey(id)}
      onPointerLeave={() => onKey(null)}
      data-key={id}
      data-lit={hot.has(id) ? "hot" : USED.has(id) ? "used" : undefined}
      className={cn(
        "grid place-items-center rounded-[5px] border font-mono text-[10.5px] leading-none transition-colors duration-100",
        hot.has(id) ? "bg-primary text-primary-foreground border-primary" : USED.has(id) ? "bg-primary/10 text-foreground border-primary/30" : "bg-muted/40 text-muted-foreground/55 border-border/70",
        extra,
      )}
    >
      {label}
    </div>
  );
  return (
    <div aria-hidden className="bg-muted/30 hidden flex-col gap-1 rounded-lg border p-2 select-none sm:flex">
      {BOARD.map((row, r) => (
        <div key={r} className="flex gap-1">
          {row.map(([id, label = id, w = 1], i) => (
            <div key={i} className="flex" style={{ flex: `${w} 1 0` }}>
              {id === "↕" ? (
                <div className="flex w-full flex-col gap-px">
                  {cap("↑", "↑", "h-[13px] w-full")}
                  {cap("↓", "↓", "h-[13px] w-full")}
                </div>
              ) : (
                cap(id, label, cn("w-full", r === 0 ? "h-5" : id === "←" || id === "→" ? "h-[13px] self-end" : "h-7"))
              )}
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}

function KeySheet({ close }: { close: () => void }) {
  // What the pointer is on: a row lights its keys on the drawing, a key marks the rows that use it.
  const [row, setRow] = useState<string | null>(null);
  const [key, setKey] = useState<string | null>(null);
  const hot = new Set(row ? (ROW_KEYS.get(row) ?? []) : key ? [key] : []);
  return (
    <div className="pointer-events-none absolute inset-0 z-10 grid place-items-center p-4">
      <div role="dialog" aria-label="Keyboard shortcuts" className={cn(GLASS, "pointer-events-auto max-h-full w-full max-w-[680px] overflow-auto overscroll-contain rounded-xl border p-4")}>
        <div className="mb-3 flex items-center gap-2">
          <Keyboard className="text-muted-foreground size-4" />
          <h2 className="flex-1 text-[13.5px] font-semibold">Keyboard and mouse</h2>
          <button type="button" className={cn(TOOL, "size-7")} title="Close (Esc)" onClick={close}>
            <X className="size-4" />
          </button>
        </div>
        <Board hot={hot} onKey={setKey} />
        <p className="text-muted-foreground mt-1.5 mb-3 hidden text-[11px] sm:block">Marked keys do something on the canvas. Point at a row to see its keys, or at a key to find its rows.</p>
        <div className="grid gap-x-6 gap-y-4 sm:grid-cols-2">
          {KEYS.map((col, c) => (
            <div key={c} className="flex flex-col gap-4">
              {col.map(([group, rows]) => (
                <section key={group}>
                  <h3 className={cn(EYEBROW, "mb-1")}>{group}</h3>
                  {rows.map(([k, what]) => (
                    <div
                      key={k}
                      data-row={k}
                      onPointerEnter={() => setRow(k)}
                      onPointerLeave={() => setRow(null)}
                      className={cn(
                        "-mx-2 flex min-h-7 flex-wrap items-center gap-x-3 gap-y-1 rounded-md px-2 py-1 text-[12.5px] transition-colors duration-100",
                        row === k ? "bg-muted/70" : key && ROW_KEYS.get(k)?.includes(key) ? "bg-primary/10" : "hover:bg-muted/50",
                      )}
                    >
                      <span className="text-foreground/85 min-w-0 flex-1 basis-36">{what}</span>
                      <KeyHint combo={k} className="ml-auto justify-end" />
                    </div>
                  ))}
                </section>
              ))}
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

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
  pos,
  labels,
  back,
  forward,
  tool,
  pickTool,
  keys,
  full,
  toggleFull,
  busy,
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
  pos: Pos;
  labels: ReadonlyMap<number, string>;
  back: () => void;
  forward: () => void;
  tool: Tool;
  pickTool: (t: Tool) => void;
  keys: () => void;
  full: boolean;
  toggleFull: () => void;
  /** Reading the lake: at a phone's width the status is a line of the toolbar, not a corner over the search box. */
  busy: boolean;
}) {
  const next = labels.get(pos.cur + 1);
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
      <div className={cn(GLASS, "pointer-events-auto flex items-center gap-0.5 rounded-xl border p-1")}>
        <button
          type="button"
          className={TOOL}
          title={pos.back ? `Back: undo ${pos.label ? lower(pos.label) : "the last change"} (⌘Z)` : "Nothing to go back to"}
          aria-label="Back"
          onClick={back}
          disabled={!pos.back}
        >
          <Undo2 className="size-4" />
        </button>
        <button
          type="button"
          className={TOOL}
          title={pos.cur < pos.top ? `Forward: redo ${next ? lower(next) : "the next change"} (⌘⇧Z)` : "Nothing to go forward to"}
          aria-label="Forward"
          onClick={forward}
          disabled={pos.cur >= pos.top}
        >
          <Redo2 className="size-4" />
        </button>
        <span className="bg-border mx-1 h-5 w-px shrink-0" />
        <button
          type="button"
          className={cn(TOOL, tool === "hand" && "bg-muted text-foreground")}
          title="Hand: drag to pan, cards stay put (H, or hold Space)"
          aria-label="Hand"
          aria-pressed={tool === "hand"}
          onClick={() => pickTool("hand")}
        >
          <Hand className="size-4" />
        </button>
        <button
          type="button"
          className={cn(TOOL, tool === "move" && "bg-muted text-foreground")}
          title="Pointer: drag cards to move them (V)"
          aria-label="Pointer"
          aria-pressed={tool === "move"}
          onClick={() => pickTool("move")}
        >
          <MousePointer2 className="size-4" />
        </button>
        <span className="bg-border mx-1 hidden h-5 w-px shrink-0 md:block" />
        <button type="button" className={cn(TOOL, "hidden md:grid")} title="Keyboard shortcuts (?)" aria-label="Keyboard shortcuts" onClick={keys}>
          <Keyboard className="size-4" />
        </button>
        {document.fullscreenEnabled ? (
          <button
            type="button"
            className={TOOL}
            title={full ? "Leave full screen (⇧F or Esc)" : "Full screen (⇧F)"}
            aria-label={full ? "Leave full screen" : "Full screen"}
            aria-pressed={full}
            onClick={toggleFull}
          >
            {full ? <Shrink className="size-4" /> : <Expand className="size-4" />}
          </button>
        ) : null}
      </div>
      {busy ? <ReadingPill className="md:hidden" /> : null}
    </div>
  );
}

/** The "Reading the lake" status: a corner of the board from md up, a line of the toolbar below it. */
function ReadingPill({ className }: { className: string }) {
  return (
    <div className={cn(GLASS, "text-muted-foreground pointer-events-none flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11.5px]", className)}>
      <LoaderCircle className="size-3.5 animate-spin" /> Reading the lake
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
          className="placeholder:text-muted-foreground min-w-0 flex-1 self-stretch bg-transparent text-[12.5px] outline-none"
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

// ── Helper ──────────────────────────────────────────────────────────────────
// A small card next to the clicked node: what it is, where it lives, and what to do with it next. The inspector
// says the same at length, but only on wide screens (xl); the helper is there at every width, as a bottom
// sheet on a phone.

/** Below this pane width the helper is a sheet along the bottom instead of a card beside the node. */
const SHEET_BELOW = 640;
/** Room the helper leaves: the toolbar on top, the zoom bar and legend below. */
const HELPER_PAD = { top: 60, bottom: 56, side: 8 } as const;

/** Who calls a symbol and what it calls: undefined while reading, null when the lake cannot say (or it is
 *  not a symbol). Shared by the helper and the inspector; loadCalls reads each symbol once. */
function useCalls(id: string, loadCalls: (id: string) => Promise<Calls | null>, mod: string | null): Calls | null | undefined {
  const [got, setGot] = useState<{ id: string; calls: Calls | null } | null>(null);
  useEffect(() => {
    let live = true;
    void loadCalls(id).then((calls) => live && setGot({ id, calls }));
    return () => {
      live = false;
    };
  }, [id, loadCalls, mod]);
  return got && got.id === id ? got.calls : undefined;
}

/** Puts the helper beside a node on screen, below it when it fits, and follows it as the view moves. */
function HelperSpot({ id, children }: { id: string; children: ReactNode }) {
  const node = useInternalNode(id);
  const { x, y, zoom } = useViewport();
  const pw = useViewportStore((s) => s.width);
  const ph = useViewportStore((s) => s.height);
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  const [card, setCard] = useState<{ w: number; h: number } | null>(null);
  useLayoutEffect(() => {
    if (!el) return;
    const read = () => setCard((c) => (c && c.w === el.offsetWidth && c.h === el.offsetHeight ? c : { w: el.offsetWidth, h: el.offsetHeight }));
    read();
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);
  // On a phone the sheet covers the bottom of the canvas: once per node, move the view so the node
  // is above it. Only once, so the person can still pan it anywhere afterwards.
  const rf = useReactFlow();
  const cleared = useRef<string | null>(null);
  const sheet = pw > 0 && pw < SHEET_BELOW;
  useEffect(() => {
    if (!sheet || !card || !node || cleared.current === id) return;
    cleared.current = id;
    const h = (node.measured.height ?? node.height ?? 0) * zoom;
    const dy = clearOfSheet({ x: 0, y: y + node.internals.positionAbsolute.y * zoom, w: 0, h }, ph - HELPER_PAD.bottom - card.h, HELPER_PAD.top);
    if (Math.abs(dy) > 1) void rf.setViewport({ x, y: y + dy, zoom }, { duration: 200 });
  }, [sheet, card, node, id, x, y, zoom, ph, rf]);
  if (!node || !pw || !ph) return null;
  if (sheet)
    return (
      <div ref={setEl} className="absolute right-2 bottom-[56px] left-2 z-[5] max-h-[48%] overflow-y-auto overscroll-contain rounded-xl" data-helper="sheet">
        {children}
      </div>
    );
  const w = node.measured.width ?? node.width ?? 0;
  const h = node.measured.height ?? node.height ?? 0;
  const rect = { x: x + node.internals.positionAbsolute.x * zoom, y: y + node.internals.positionAbsolute.y * zoom, w: w * zoom, h: h * zoom };
  const at = card ? placeHelper(rect, { w: pw, h: ph }, card, HELPER_PAD) : { x: 0, y: 0 };
  if (!at) return null;
  return (
    <div
      ref={setEl}
      className="absolute z-[5] w-[320px] overflow-y-auto overscroll-contain rounded-xl"
      style={{ left: at.x, top: at.y, maxHeight: Math.max(160, ph - HELPER_PAD.top - HELPER_PAD.bottom), visibility: card ? undefined : "hidden" }}
      data-helper="card"
    >
      {children}
    </div>
  );
}

type HelperProps = {
  item: BoardItem;
  here: At;
  cache: Cache;
  mod: string | null;
  loadCalls: (id: string) => Promise<Calls | null>;
  dig: (id: string, asked?: boolean, side?: CallSide) => Promise<void>;
  drop: (id: string) => void;
  fold: (id: string) => void;
  fit: () => void;
  /** Something on the board is inside it, so it folds. */
  holds: boolean;
  href: string | null;
  peek: boolean;
  togglePeek: () => void;
  copy: (text: string, what: string) => void;
  close: () => void;
};

const ACT = "hover:bg-muted flex items-center gap-1.5 rounded-md border px-2 py-1 text-[12px] disabled:pointer-events-none disabled:opacity-45";
const KEY_HINT = "text-muted-foreground font-mono text-[10.5px]";

function HelperCard(p: HelperProps) {
  const { item, here, cache, mod } = p;
  const look = lookOf(item, cache.syms, mod ?? "", cache);
  const r = refOf(item.id);
  const sym = r.kind === "symbol" ? cache.syms.get(r.path)?.find((s) => s.qual === r.qual) : undefined;
  const calls = useCalls(item.id, p.loadCalls, mod);
  const ranked = calls ? rankCalls(calls) : null;
  const texts = copyTexts(item.id, sym?.line ?? item.line);
  const doc = sym?.doc ? hideEmails(firstLine(sym.doc)) : "";
  const lines = sym ? `${sym.line}${sym.end && sym.end !== sym.line ? `–${sym.end}` : ""}` : "";
  const where = r.kind === "symbol" ? `${r.path}${lines ? `:${lines}` : ""}` : r.kind === "file" ? dirOf(r.path) || "the root folder" : r.kind === "package" ? r.dir || "the root folder" : "";
  const sub =
    r.kind === "symbol"
      ? `${sym?.kind ?? item.sk ?? "function"}${sym ? (sym.exported ? " · exported" : " · not exported") : ""}`
      : r.kind === "file"
        ? isCode(r.path) && cache.syms.has(r.path)
          ? look.sub
          : "file"
        : "folder";
  const n = (k: "callers" | "resolved" | "outside") => (calls === undefined ? "…" : ranked ? String(ranked[k].length) : "–");
  // A file's dig puts its functions and types on the board: none read means nothing to open to.
  const fileSyms = r.kind === "file" ? cache.syms.get(r.path) : undefined;
  const fileN = fileSyms ? pickSymbols(fileSyms, Infinity).length : null;
  const noParse = r.kind === "file" && fileN === 0 && unparsed(cache, r.path);
  const icon = cn(TOOL, "size-6");
  return (
    <div role="dialog" aria-label={`${look.label}: what to do with it`} className={cn(GLASS, "rounded-xl border text-[12.5px] shadow-lg", `cv-${look.tone}`)}>
      <div className="flex items-center gap-2 py-1.5 pr-1 pl-2.5">
        <KindIcon kind={look.kind} tone={look.tone} className="size-4 shrink-0" />
        <div className="min-w-0 flex-1 leading-tight">
          <div className="truncate font-mono text-[13px] font-semibold" title={look.label}>
            {look.label}
          </div>
          <div className="text-muted-foreground truncate text-[11px]" title={where ? `${sub} · ${where}` : sub}>
            {sub}
            {where ? (
              <>
                {" · "}
                {p.href && r.kind === "symbol" ? (
                  <a className="font-mono hover:underline" href={p.href} title={`${where} · open in Code`}>
                    {where}
                  </a>
                ) : (
                  <span className="font-mono">{where}</span>
                )}
              </>
            ) : null}
          </div>
        </div>
        {texts ? (
          <>
            <button type="button" className={icon} title={`Copy the name: ${texts.name} (C)`} aria-label="Copy the name" onClick={() => p.copy(texts.name, "name")}>
              <Copy className="size-3.5" />
            </button>
            <button type="button" className={icon} title={`Copy the path: ${texts.path}`} aria-label="Copy the path" onClick={() => p.copy(texts.path, "path")}>
              <ClipboardCopy className="size-3.5" />
            </button>
          </>
        ) : null}
        <button type="button" className={icon} title="Fit it in view (⇧2)" aria-label="Fit it in view" onClick={p.fit}>
          <Focus className="size-3.5" />
        </button>
        {p.holds || item.folded ? (
          <button type="button" className={icon} title={item.folded ? "Unfold (F)" : "Fold (F)"} aria-label={item.folded ? "Unfold" : "Fold"} onClick={() => p.fold(item.id)}>
            {item.folded ? <ChevronRight className="size-3.5" /> : <ChevronDown className="size-3.5" />}
          </button>
        ) : null}
        <button type="button" className={icon} title="Remove from the canvas (Delete)" aria-label="Remove from the canvas" onClick={() => p.drop(item.id)}>
          <Trash2 className="size-3.5" />
        </button>
        <button type="button" className={icon} title="Hide this helper (Esc). Click the card again to bring it back." aria-label="Hide the helper" onClick={p.close}>
          <X className="size-3.5" />
        </button>
      </div>

      {r.kind === "symbol" && (sym?.signature || doc) ? (
        <div className="space-y-1 px-2.5 pb-1.5">
          {sym?.signature ? <Signature sig={sym.signature} /> : null}
          {doc ? <p className="text-muted-foreground line-clamp-2 text-[11.5px] leading-snug">{doc}</p> : null}
        </div>
      ) : null}
      {noParse ? (
        <p className="text-muted-foreground px-2.5 pb-1.5 text-[11.5px]" data-noparse>
          {noParseText([r.path], cache.langs)}
        </p>
      ) : null}

      <div className="flex flex-wrap items-center gap-1 border-t px-2 py-1.5">
        {p.href ? (
          <span className="flex">
            <a className={cn(ACT, "bg-foreground text-background hover:bg-foreground/90 rounded-r-none border-transparent")} href={p.href} title="Open in Code (O)" data-act="open">
              <FileCode className="size-3.5" /> Code
            </a>
            <a
              className={cn(ACT, "bg-foreground text-background hover:bg-foreground/90 rounded-l-none border-transparent border-l-background/30 px-1.5")}
              href={p.href}
              target="_blank"
              rel="noopener"
              title="Open in Code in a new tab (⇧O)"
              aria-label="Open in Code in a new tab"
            >
              <ExternalLink className="size-3.5" />
            </a>
          </span>
        ) : null}
        {r.kind === "symbol" || r.kind === "file" ? (
          <button type="button" className={cn(ACT, p.peek && "bg-muted")} aria-pressed={p.peek} title="Peek at the source here (P)" onClick={p.togglePeek} data-act="peek">
            <Eye className="size-3.5" /> Peek
          </button>
        ) : null}
        {r.kind === "symbol" ? (
          <>
            <button
              type="button"
              className={ACT}
              disabled={!!ranked && !ranked.callers.length}
              title="Put the functions that call it on the canvas"
              onClick={() => void p.dig(item.id, true, "callers")}
              data-act="callers"
            >
              <ArrowLeft className="size-3.5" /> <span className={KEY_HINT}>{n("callers")}</span>
            </button>
            <button
              type="button"
              className={ACT}
              disabled={!!ranked && !ranked.resolved.length}
              title={`Put the functions it calls on the canvas${ranked && ranked.outside.length ? ` (+${ranked.outside.length} calls outside this repository or through a value, which the lake cannot place yet)` : ""}`}
              onClick={() => void p.dig(item.id, true, "calls")}
              data-act="calls"
            >
              <span className={KEY_HINT}>{n("resolved")}</span> <ArrowRight className="size-3.5" />
            </button>
            <button
              type="button"
              className={ACT}
              disabled={!!ranked && !ranked.callers.length && !ranked.resolved.length}
              title="Callers and calls, the most frequent first (Enter or double-click)"
              onClick={() => void p.dig(item.id)}
              data-act="both"
            >
              Both <KeyHint combo="↩" className="opacity-80" />
            </button>
          </>
        ) : (r.kind === "file" && fileN !== 0) || r.kind === "package" ? (
          <button
            type="button"
            className={ACT}
            title={r.kind === "file" ? "Put its functions and types on the canvas (Enter or double-click)" : "Put its folders and files on the canvas (Enter or double-click)"}
            onClick={() => void p.dig(item.id)}
            data-act="dig"
          >
            {r.kind === "file" ? (
              <>
                <SquareFunction className="size-3.5" /> Functions{fileN !== null ? <span className={KEY_HINT}>{fileN}</span> : null}
              </>
            ) : (
              <>
                <Folder className="size-3.5" /> Open
              </>
            )}{" "}
            <KeyHint combo="↩" className="opacity-80" />
          </button>
        ) : null}
      </div>

      {p.peek && (r.kind === "symbol" || r.kind === "file") ? (
        <div className="px-2.5 pb-2">
          {r.kind === "file" ? (
            <Peek repo={here.repo} commit={cache.commit} path={r.path} from={1} to={Infinity} max={PEEK_FILE} box="max-h-56" />
          ) : sym ? (
            <Peek repo={here.repo} commit={cache.commit} path={r.path} from={sym.line} to={sym.end || sym.line} max={PEEK_SYMBOL} box="max-h-56" />
          ) : (
            <p className="text-muted-foreground">Reading…</p>
          )}
        </div>
      ) : null}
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
  /** The item in the Code lens, or null for a note. */
  href: string | null;
};

function Inspector(p: InspectorProps) {
  const { item, cache, mod, onBoard } = p;
  const look = lookOf(item, cache.syms, mod ?? "", cache);
  const r = refOf(item.id);
  const holds = [...onBoard].some((id) => isUnder(id, item.id));
  const fileSyms = r.kind === "file" ? cache.syms.get(r.path) : undefined;
  const fileN = fileSyms ? pickSymbols(fileSyms, Infinity).length : null;
  const noParse = r.kind === "file" && fileN === 0 && unparsed(cache, r.path);
  const digLabel =
    r.kind === "package" ? "Open to its folders and files" : r.kind === "file" ? (fileN === 0 ? null : "Open to its functions") : r.kind === "symbol" ? "Show callers and calls" : null;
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
        {p.href ? (
          <a className={cn(TOOL, "size-7")} href={p.href} title="Open in Code (O; ⌘-click or ⇧O for a new tab)" aria-label="Open in Code">
            <FileCode className="size-3.5" />
          </a>
        ) : null}
        <button type="button" className={cn(TOOL, "size-7")} title="Remove from the canvas (Delete)" onClick={() => p.drop(item.id)}>
          <Trash2 className="size-3.5" />
        </button>
      </div>
      {noParse ? (
        <p className="text-muted-foreground border-b px-4 py-2.5" data-noparse>
          {noParseText([r.path], cache.langs)}
        </p>
      ) : null}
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

const PEEK_SYMBOL = 80;
const PEEK_FILE = 60;

/** Open in the Code lens here, or in a new tab. */
function OpenLinks({ href }: { href: string }) {
  return (
    <span className="flex items-center gap-2.5 text-[11px]">
      <a className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1" href={href}>
        <FileCode className="size-3" /> Open in Code
      </a>
      <a className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1" href={href} target="_blank" rel="noopener" title="Open in a new tab">
        <ExternalLink className="size-3" /> New tab
      </a>
    </span>
  );
}

/** Lines `from`–`to` of a file at the board's commit (at most `max`), coloured, with line numbers and
 *  every email address hidden. Shares readFile with the Code lens; the text stays in the browser. */
/** A signature short enough to read on one line stays on one; a longer one shows a parameter per line. */
const SIG_ONE_LINE = 56;

/** A type that may wrap after a bracket, a dot or a comma first (`*SourceUnit[` `Node[` `ast_pb.`), mid-word only when it must. */
const breakable = (t: string) =>
  t.split(/(?<=[[(.,])/).map((bit, i) => (
    <Fragment key={i}>
      {i ? <wbr /> : null}
      {bit}
    </Fragment>
  ));

/**
 * A function's signature, readable at any length: a short one as written; a long one cut into its
 * parameters, a row each, the name in the foreground and its type muted, then what it returns. Long types
 * wrap inside their column (under their name in a narrow box); nothing is clamped or cut, and it has no
 * scroller of its own: the helper or the inspector around it scrolls.
 */
function Signature({ sig, className }: { sig: string; className?: string }) {
  const parts = useMemo(() => (sig.length > SIG_ONE_LINE ? splitSignature(sig) : null), [sig]);
  const frame = cn("bg-muted/50 rounded-md px-2.5 py-1.5 font-mono text-[11.5px] leading-[1.55]", className);
  if (!parts || !parts.params.length)
    return (
      <pre className={cn(frame, "whitespace-pre-wrap [overflow-wrap:anywhere]")} title={sig} data-signature="line">
        {oneLine(sig)}
      </pre>
    );
  return (
    <div className={cn(frame, "@container")} title={sig} data-signature="params">
      <div className="text-muted-foreground">(</div>
      {/* Two columns when there is room; in a narrow box (a phone's sheet) each type goes under its name. */}
      <dl className="grid grid-cols-1 gap-x-2.5 pl-3 @[18rem]:grid-cols-[auto_minmax(0,1fr)]">
        {parts.params.map((q, i) => (
          <Fragment key={i}>
            <dt className={cn("text-foreground", !q.name && "hidden")}>{q.name}</dt>
            <dd className={cn("text-muted-foreground [overflow-wrap:anywhere]", q.name ? "pl-3 @[18rem]:pl-0" : "@[18rem]:col-span-2")}>{breakable(q.type)}</dd>
          </Fragment>
        ))}
      </dl>
      <div className="[overflow-wrap:anywhere]">
        <span className="text-muted-foreground">)</span>
        {parts.results ? (
          <>
            <span className="text-muted-foreground"> → </span>
            <span className="text-foreground">{breakable(parts.results)}</span>
          </>
        ) : null}
      </div>
    </div>
  );
}

function Peek({ repo, commit, path, from, to, max, box = "max-h-80" }: { repo: string; commit: string; path: string; from: number; to: number; max: number; box?: string }) {
  const f = useLoad(() => readFile(repo, commit, path), `${repo}\u0000${commit}\u0000${path}\u0000peek`);
  const text = f.data?.text;
  const slice = useMemo(() => {
    if (text == null) return null;
    const s = sliceLines(text, from, to, max);
    // Per line, so a hidden address never joins two lines and the numbers stay true.
    return { ...s, text: s.text.split("\n").map(hideEmails).join("\n") };
  }, [text, from, to, max]);
  const nums = useMemo(() => (slice ? Array.from({ length: slice.to - slice.from + 1 }, (_, i) => slice.from + i).join("\n") : ""), [slice]);
  if (f.error) return <p className="text-muted-foreground">Could not read the file: {f.error}</p>;
  if (!f.data) return <p className="text-muted-foreground">Reading…</p>;
  if (!slice) return <p className="text-muted-foreground">This file is binary or too big to show here. Open it in Code.</p>;
  return (
    <>
      {/* One box scrolls both ways: the numbers are pinned at the left edge, so they stay level with their lines
          and in sight when a long line scrolls (owner, 2026-11-24: the code scrolled in its own box inside the
          outer one, two vertical bars, the numbers out of step). */}
      <div className={cn("bg-muted/40 overflow-auto overscroll-contain rounded-md border font-mono text-[11.5px] leading-[1.55]", box)} data-peek>
        <div className="flex w-max min-w-full">
          <pre aria-hidden className="bg-muted text-muted-foreground sticky left-0 z-[1] shrink-0 border-r px-2 py-1.5 text-right select-none">{nums}</pre>
          <pre className="flex-1 px-2.5 py-1.5">
            <CodeText text={slice.text} lang={fileLang(path)} />
          </pre>
        </div>
      </div>
      {slice.cut ? (
        <p className="text-muted-foreground mt-1.5 text-[11.5px]">
          Lines {slice.from}–{slice.to} shown. Open in Code for the rest.
        </p>
      ) : null}
    </>
  );
}

const LIST = 40;
function More({ n }: { n: number }) {
  return n > LIST ? <li className="text-muted-foreground pt-1 text-[11.5px]">and {n - LIST} more</li> : null;
}

function SymbolFacts(p: InspectorProps & { path: string; qual: string }) {
  const { path, qual, here, cache, onBoard } = p;
  const sym = cache.syms.get(path)?.find((s) => s.qual === qual);
  const id = symId(path, qual);
  const calls = useCalls(id, p.loadCalls, p.mod);
  const { callers, resolved, outside } = calls ? rankCalls(calls) : { callers: [], resolved: [], outside: [] };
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
        {sym?.signature ? <Signature sig={sym.signature} className="mt-2.5" /> : null}
        {sym?.doc ? <p className="text-muted-foreground mt-2 text-[12px] leading-relaxed whitespace-pre-line">{hideEmails(sym.doc).trim()}</p> : null}
      </Sec>
      <Sec title="Source" aside={<OpenLinks href={open} />}>
        {sym ? <Peek repo={here.repo} commit={cache.commit} path={path} from={sym.line} to={sym.end || sym.line} max={PEEK_SYMBOL} /> : <p className="text-muted-foreground">Reading…</p>}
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
                  label={c.to.qual}
                  sub={`${baseOf(c.to.path)}${c.n > 1 ? ` ×${c.n}` : ""}`}
                  tone={toneOf(c.to.kind, c.to.path)}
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
  const open = formatCode({ view: "blob", repo: here.repo, ref: p.ref_, path });
  return (
    <>
      <Sec title="Where">
        <Kv rows={[["Folder", dirOf(path) || "(root)"]]} />
      </Sec>
      <Sec title="Source" aside={<OpenLinks href={open} />}>
        <Peek repo={here.repo} commit={cache.commit} path={path} from={1} to={Infinity} max={PEEK_FILE} />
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
  // Outside Go, imports are not matched to folders: the folders this one calls into, and is called from,
  // come from the calls between the folders on the board.
  const callDirs = (pick: (e: GraphEdge) => string | null, keep: (e: GraphEdge) => boolean) =>
    [...new Set([...cache.edges.values()].flat().filter((e) => e.kind === "calls" && keep(e)).map(pick))]
      .filter((d): d is string => d !== null && d !== dir)
      .sort();
  const callsInto = mod === "" ? callDirs((e) => dirOfId(e.to), (e) => dirOfId(e.from) === dir) : [];
  const calledFrom = mod === "" ? callDirs((e) => dirOfId(e.from), (e) => dirOfId(e.to) === dir) : [];
  const files = tree?.files ?? [];
  const fileItems = worthFiles(files).map((f) => ({ id: fileId(f) }));
  return (
    <>
      <Sec title="Where">
        <Kv
          rows={[
            ["Path", dir || "(root)"],
            ...(mod === "" ? [] : [["Module", mod ? (dir ? `${mod}/${dir}` : mod) : "…"] as [string, ReactNode]]),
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
      {mod === "" ? (
        <>
          <Sec title={`Calls into · ${callsInto.length}`} aside={<AddAll items={callsInto.map((d) => ({ id: pkgId(d) }))} onBoard={onBoard} add={(i) => p.add(i, p.item.id)} />}>
            <DirList dirs={callsInto} {...p} none={cache.edges.has(dir) ? "No call into another folder on the board." : "Reading…"} />
          </Sec>
          <Sec title={`Called from · ${calledFrom.length}`} aside={<AddAll items={calledFrom.map((d) => ({ id: pkgId(d) }))} onBoard={onBoard} add={(i) => p.add(i, p.item.id)} />}>
            <DirList dirs={calledFrom} {...p} none={cache.edges.has(dir) ? "No folder on the board calls into it." : "Reading…"} />
          </Sec>
          <p className="text-muted-foreground px-4 pb-3 text-[11.5px]">Imports are matched to folders for Go only; these links are the calls between folders on the board.</p>
        </>
      ) : (
        <>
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
      )}
    </>
  );
}

/** Folders as inspector rows, or a line when there are none. */
function DirList({ dirs, none, onBoard, pick, add, item }: { dirs: string[]; none: string; onBoard: ReadonlySet<string>; pick: (id: string) => void; add: (i: BoardItem[], parent?: string) => void; item: BoardItem }) {
  if (!dirs.length) return <p className="text-muted-foreground">{none}</p>;
  return (
    <ul>
      {dirs.slice(0, LIST).map((d) => (
        <Line key={d} id={pkgId(d)} label={d || "(root)"} tone="unit" onBoard={onBoard.has(pkgId(d))} pick={() => pick(pkgId(d))} add={() => add([{ id: pkgId(d) }], item.id)} />
      ))}
      <More n={dirs.length} />
    </ul>
  );
}

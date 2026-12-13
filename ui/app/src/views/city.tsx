// The City lens as the design draws it (artifact project/City.dc.html, 2026-11-23): a district per folder and a
// building per file on an isometric board; Layers on the left (height, colour, what to show, the legend and
// the districts), the board with City / Treemap / Who owns what, 3D / 2D / Rotate / zoom / Fit and Find a
// building, and the picked building in the inspector (its facts, why it stands out, who built it, where to go).
// Moved here from views/lenses.tsx on 2026-11-23. Every number is from the lake: lines and bytes from
// ListFileStats or the GetTree walk; commits, last change and owner per file from ListFileStats when it
// answers, else from the newest 400 commits the Overview reads too (useChanges: one StreamHistory with paths).
import { cn } from "@inorbithr/ui/frame/cn";
import { Maximize2, Minus, Plus, RotateCw, Search, X } from "lucide-react";
import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as RPointerEvent,
  type ReactNode,
  type WheelEvent as RWheelEvent,
} from "react";
import { depthOrder, project } from "../city-draw.ts";
import { formatCode } from "../code-route.ts";
import { useFrame } from "../frame.ts";
import { bytesText } from "../format.ts";
import { KeyHint, Note, PICKED, useSize } from "../parts.tsx";
import { churn, groupUnder, languageOf, langTone, roleCounts, roleLabel, treemap, type FileStat } from "../workbench-data.ts";
import { blobHref, join, num, People, useChanges, useFiles } from "./lenses.tsx";
import { Kv, LeftPanel, RightPanel, Sec, type At } from "./workbench.tsx";


// ── Layout ──────────────────────────────────────────────────────────────────

type Building = {
  file: FileStat;
  x: number;
  y: number;
  h: number;
  district: number;
};
type District = {
  name: string;
  folder: boolean;
  x: number;
  y: number;
  w: number;
  files: number;
  lines: number;
};

/** Districts (one per folder right here) laid in rows; inside each, a square grid of buildings, one per
 *  file, tallest first. Height grows with the square root of the value, so one big file does not hide the rest. */
function layoutCity(
  files: FileStat[],
  base: string,
  value: (f: FileStat) => number,
  maxFiles = 1200,
) {
  const groups = groupUnder(files, base);
  const by = new Map<string, FileStat[]>();
  for (const f of files) {
    const rest = base ? f.path.slice(base.length + 1) : f.path;
    const cut = rest.indexOf("/");
    const key = cut < 0 ? "\u0000loose" : rest.slice(0, cut);
    // Linear on a big tree: copying the district's list for every file was quadratic (97k files on Linux).
    const into = by.get(key);
    if (into) into.push(f);
    else by.set(key, [f]);
  }
  // A loop, not Math.max(...files): spreading 97k arguments can overflow the call stack.
  let max = 1;
  for (const f of files) max = Math.max(max, value(f));
  const districts: District[] = [];
  const buildings: Building[] = [];
  const loose = by.get("\u0000loose") ?? [];
  const sets = [
    ...groups
      .filter((g) => g.folder)
      .map((g) => ({ name: g.name, folder: true, files: by.get(g.name) ?? [] })),
    ...(loose.length
      ? [{ name: base ? `files in ${base.split("/").pop()}/` : "top-level files", folder: false, files: loose }]
      : []),
  ].sort((a, b) => b.files.length - a.files.length);
  const budget = Math.max(1, Math.floor(maxFiles / Math.max(1, sets.length)));
  const sides = sets.map(
    (s) => Math.ceil(Math.sqrt(Math.min(s.files.length, budget))) + 1,
  );
  const rowWidth = Math.max(
    8,
    Math.ceil(Math.sqrt(sides.reduce((n, s) => n + s * s, 0)) * 1.25),
  );
  let cx = 0;
  let cy = 0;
  let rowH = 0;
  sets.forEach((s, d) => {
    const side = sides[d];
    if (cx && cx + side > rowWidth) {
      cx = 0;
      cy += rowH + 1;
      rowH = 0;
    }
    districts.push({
      name: s.name,
      folder: s.folder,
      x: cx,
      y: cy,
      w: side,
      files: s.files.length,
      lines: s.files.reduce((n, f) => n + f.lines, 0),
    });
    [...s.files]
      .sort((a, b) => value(b) - value(a))
      .slice(0, budget)
      .forEach((f, i) => {
        buildings.push({
          file: f,
          x: cx + 0.5 + (i % (side - 1)),
          y: cy + 0.5 + Math.floor(i / (side - 1)),
          h: 0.2 + Math.sqrt(value(f) / max) * 7,
          district: d,
        });
      });
    cx += side + 1;
    rowH = Math.max(rowH, side);
  });
  const size = Math.max(
    1,
    ...districts.map((d) => Math.max(d.x + d.w, d.y + d.w)),
  );
  return { districts, buildings, size };
}

const pts = (p: (readonly [number, number])[]) =>
  p.map(([a, b]) => `${a.toFixed(2)},${b.toFixed(2)}`).join(" ");

// ── Layers ──────────────────────────────────────────────────────────────────

type Height = "lines" | "commits" | "bytes";
type Colour = "last" | "owner" | "language";

/** Last change on the design's blue ramp: the oldest dark, the freshest bright. */
const RAMP = ["#64748b", "#4f6aa8", "#3b6fd6", "#2563eb", "#3b82f6", "#60a5fa"];
const rampTone = (t: number) =>
  RAMP[Math.max(0, Math.min(RAMP.length - 1, Math.round(t * (RAMP.length - 1))))];

/** Shades a hex tone for a building's side faces. */
function shade(hex: string, by: number) {
  const n = parseInt(hex.slice(1), 16);
  const f = (v: number) => Math.round(Math.max(0, Math.min(255, v * by)));
  return `rgb(${f(n >> 16)},${f((n >> 8) & 255)},${f(n & 255)})`;
}

const BOX = 0.78;

type TowerProps = {
  b: Building;
  size: number;
  turn: number;
  flat: boolean;
  tone: string;
  dim: boolean;
  /** The 2D outline's width; undefined in 3D, so a zoom leaves 3D towers alone. */
  stroke: number | undefined;
  onEnter: (b: Building, g: SVGGElement) => void;
  onLeave: () => void;
  onPick: (path: string) => void;
  onOpen: (path: string) => void;
};

/** One building: a roof and, in 3D, the two faces that look at the viewer. Memoized: a pan, a zoom or a hover
 *  gives every building the same props except the one or two whose tone changes. */
const Tower = memo(function Tower({ b, size, turn, flat, tone, dim, stroke, onEnter, onLeave, onPick, onOpen }: TowerProps) {
  const x0 = b.x - BOX / 2;
  const y0 = b.y - BOX / 2;
  const z = flat ? 0 : b.h;
  const box4 = (zz: number) => [
    project(size, turn, flat, x0, y0, zz),
    project(size, turn, flat, x0 + BOX, y0, zz),
    project(size, turn, flat, x0 + BOX, y0 + BOX, zz),
    project(size, turn, flat, x0, y0 + BOX, zz),
  ];
  const top = box4(z);
  const base = box4(0);
  // The two faces that look at the viewer after the turn: the ones lowest on the screen.
  const faces = [0, 1, 2, 3].map((i) => {
    const j = (i + 1) % 4;
    return { i, j, mid: (base[i][1] + base[j][1]) / 2 };
  });
  faces.sort((a, b2) => b2.mid - a.mid);
  return (
    <g
      data-building={b.file.path}
      className="cursor-pointer"
      opacity={dim ? 0.15 : 1}
      onPointerEnter={(e) => onEnter(b, e.currentTarget)}
      onPointerLeave={onLeave}
      onClick={() => onPick(b.file.path)}
      onDoubleClick={() => onOpen(b.file.path)}
    >
      {flat
        ? null
        : faces.slice(0, 2).map(({ i, j }, n) => (
            <polygon
              key={i}
              points={pts([base[i], base[j], top[j], top[i]])}
              fill={shade(tone, n === 0 ? 0.62 : 0.8)}
            />
          ))}
      <polygon
        points={pts(top)}
        fill={shade(tone, flat ? 1 : 1.12)}
        stroke={flat ? "var(--background)" : undefined}
        strokeWidth={stroke}
      />
    </g>
  );
});

function Seg<T extends string>({
  value,
  set,
  options,
}: {
  value: T;
  set: (v: T) => void;
  options: { id: T; label: string; off?: string }[];
}) {
  return (
    <div className="grid grid-flow-col auto-cols-fr overflow-hidden rounded-lg border">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          disabled={!!o.off}
          title={o.off}
          onClick={() => set(o.id)}
          className={cn(
            "h-[30px] truncate border-l px-1.5 text-[12.5px] whitespace-nowrap transition-colors first:border-l-0 disabled:opacity-40",
            value === o.id
              ? "bg-[var(--tone-blue)]/12 text-[var(--tone-blue)]" // PICKED, without its border inside the joined group
              : "text-foreground/80 hover:bg-accent",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

const LABEL = "text-muted-foreground mb-1.5 mt-3.5 block text-[12px]";
const EYEBROW =
  "text-muted-foreground text-[10.5px] font-semibold tracking-[0.09em] uppercase";

/** Owners take these by rank (most lines owned first). No amber: amber marks the picked building. */
const OWNER_TONES = ["#3b82f6", "#10b981", "#a855f7", "#ef4444", "#06b6d4", "#ec4899", "#84cc16"];
/** Owners past the palette. */
const OTHERS = "#94a3b8";
/** No commit to the file in the walk, so no owner and no last change to colour by. */
const NONE = "#52525b";
const PICK = "#f59e0b";

type View = { k: number; ox: number; oy: number };
const FIT: View = { k: 1, ox: 0, oy: 0 };
const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v));
const baseName = (p: string) => p.slice(p.lastIndexOf("/") + 1);
const dirName = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/") + 1) : "");
const dateText = (t: number) =>
  new Date(t).toLocaleDateString("en", { month: "short", day: "numeric", year: "numeric" });

const ICON_BTN =
  "hover:bg-accent text-foreground/85 inline-flex h-[28px] min-w-[28px] items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-2 text-[12.5px] transition-colors";

// ── The lens ────────────────────────────────────────────────────────────────

type Tab = "city" | "treemap" | "owners";

export default function City({ here }: { here: At }) {
  const { files: lakeFiles, cut, cutText, from, error } = useFiles(here);
  const { changes, cut: walkCut, error: walkError } = useChanges(here);
  const stats = from === "stats";
  const [height, setHeight] = useState<Height>("lines");
  const [colour, setColour] = useState<Colour>("last");
  // The roles switched off under Show; a role the files carry is on until it is picked off.
  const [hidden, setHidden] = useState<Set<string>>(() => new Set());
  const [tab, setTab] = useState<Tab>("city");
  const [flat, setFlat] = useState(false);
  const [turn, setTurn] = useState(0);
  const [find, setFind] = useState("");
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  const [hover, setHover] = useState<{ b: Building; x: number; y: number } | null>(null);
  // The district whose name chip is under the pointer; its plot is outlined, as a hovered building's is.
  const [plot, setPlot] = useState<number | null>(null);
  const [picked, setPicked] = useState<string | null>(null);
  const [owner, setOwner] = useState<string | null>(null);
  const [view, setView] = useState<View>(FIT);
  const [at, setAt] = useState(here.path);
  if (at !== here.path) {
    setAt(here.path);
    setPicked(null);
    setOwner(null);
    setFind("");
    setView(FIT);
  }
  const board = useSize();
  const svgRef = useRef<SVGSVGElement>(null);
  const findRef = useRef<HTMLInputElement>(null);
  const drag = useRef<{ x: number; y: number; ox: number; oy: number; id: number; on: boolean } | null>(null);

  // Commits, last change and owner per file: the lake's ListFileStats when it answers, else the shared walk.
  const perFile = useMemo(
    () => new Map((changes ? churn(changes, here.path).files : []).map((f) => [f.path, f])),
    [changes, here.path],
  );
  const files = useMemo(
    () =>
      lakeFiles?.map((f) => {
        const c = perFile.get(f.path);
        return c ? { ...f, commits: f.commits ?? c.changes, last: f.last ?? c.last } : f;
      }) ?? null,
    [lakeFiles, perFile],
  );
  const history = stats || perFile.size > 0;
  const ownerOf = (f: FileStat) => perFile.get(f.path)?.owner ?? "";
  const h: Height = !history && height === "commits" ? "lines" : height;
  const c: Colour =
    colour === "owner" && perFile.size ? "owner" : colour === "last" && history ? "last" : "language";
  const value = (f: FileStat) =>
    h === "bytes" ? f.size : h === "commits" ? (f.commits ?? 0) : f.lines;
  const shown = useMemo(
    () => files?.filter((f) => !f.role || !hidden.has(f.role)) ?? null,
    [files, hidden],
  );
  const roles = useMemo(() => roleCounts(files ?? []), [files]);
  const city = useMemo(
    () => (shown ? layoutCity(shown, here.path, value) : null),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [shown, here.path, h],
  );
  const lastRange = useMemo(() => {
    let min = Infinity;
    let max = -Infinity;
    for (const f of files ?? []) {
      if (!f.last) continue;
      if (f.last < min) min = f.last;
      if (f.last > max) max = f.last;
    }
    return max >= min ? { min, max } : null;
  }, [files]);
  const owners = useMemo(() => {
    const by = new Map<string, { files: number; lines: number }>();
    const none = { files: 0, lines: 0 };
    for (const f of shown ?? []) {
      const o = perFile.get(f.path)?.owner;
      let t = none;
      if (o) {
        t = by.get(o) ?? { files: 0, lines: 0 };
        by.set(o, t);
      }
      t.files++;
      t.lines += f.lines;
    }
    const list = [...by]
      .sort((a, b) => b[1].lines - a[1].lines || b[1].files - a[1].files || a[0].localeCompare(b[0]))
      .map(([name, v], i) => ({ name, ...v, tone: OWNER_TONES[i] ?? OTHERS }));
    return { list, none, lines: (shown ?? []).reduce((n, f) => n + f.lines, 0) };
  }, [shown, perFile]);
  const ownerTone = useMemo(() => new Map(owners.list.map((o) => [o.name, o.tone])), [owners]);
  const toneIn = (mode: Colour) => (f: FileStat) => {
    if (mode === "owner") {
      const o = ownerOf(f);
      return o ? (ownerTone.get(o) ?? OTHERS) : NONE;
    }
    if (mode === "last")
      return f.last && lastRange
        ? rampTone((f.last - lastRange.min) / Math.max(1, lastRange.max - lastRange.min))
        : NONE;
    return langTone(languageOf(f.path, f.language));
  };
  const toneOf = toneIn(c);
  const q = find.trim().toLowerCase();
  const lit = (f: FileStat) =>
    (!q || f.path.toLowerCase().includes(q)) && (owner === null || ownerOf(f) === owner);

  const tallest = useMemo(
    () =>
      city?.buildings.reduce<Building | null>(
        (a, b) => (!a || value(b.file) > value(a.file) ? b : a),
        null,
      ) ?? null,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [city],
  );
  // Find: the file name starting with the words first, then containing them, then the path; bigger first.
  const matches = useMemo(() => {
    if (!q || !city) return [];
    const rank = (b: Building) => {
      const n = baseName(b.file.path).toLowerCase();
      return n.startsWith(q) ? 0 : n.includes(q) ? 1 : b.file.path.toLowerCase().includes(q) ? 2 : 3;
    };
    return city.buildings
      .map((b) => ({ b, r: rank(b) }))
      .filter((x) => x.r < 3)
      .sort(
        (a, b) =>
          a.r - b.r || value(b.b.file) - value(a.b.file) || a.b.file.path.localeCompare(b.b.file.path),
      )
      .map((x) => x.b);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q, city]);

  // The wheel zooms the board, so the page must not scroll under it (React's wheel listener is passive).
  useEffect(() => {
    const el = board.el;
    if (!el) return;
    const stop = (e: WheelEvent) => e.preventDefault();
    el.addEventListener("wheel", stop, { passive: false });
    return () => el.removeEventListener("wheel", stop);
  }, [board.el]);
  // "/" jumps to Find a building while the board is up.
  useEffect(() => {
    if (tab !== "city") return;
    const key = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null;
      if (e.key !== "/" || e.metaKey || e.ctrlKey || e.altKey) return;
      if (t && (t.closest("input,textarea,select,[contenteditable='true']") || t.isContentEditable)) return;
      e.preventDefault();
      findRef.current?.focus();
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [tab]);

  // The buildings are the board's weight (up to 1200, three polygons each). A pan, a zoom or a hover redraws the
  // component for the viewBox or the tooltip, so everything a building needs is held here, keyed on what changes
  // it, and each building is a memoized Tower that a frame does not touch (study 0073 finding 8).
  const order = useMemo(() => (city ? depthOrder(city.buildings, city.size, turn) : []), [city, turn]);
  const tones = useMemo(
    () => new Map((city?.buildings ?? []).map((b) => [b.file.path, toneOf(b.file)])),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [city, c, ownerTone, lastRange, perFile],
  );
  const dimmed = useMemo(
    () => new Set((city?.buildings ?? []).filter((b) => !lit(b.file)).map((b) => b.file.path)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [city, q, owner, perFile],
  );
  const hereRef = useRef(here);
  hereRef.current = here;
  const pxRef = useRef(40);
  const boardRef = useRef(board.el);
  boardRef.current = board.el;
  // Hover and pan change at most once per animation frame, the latest value winning; a release, a click and
  // every other way out of a hover apply at once (a waiting hover is dropped first).
  const hoverFrame = useFrame<{ b: Building; g: SVGGElement } | null>((h) => {
    const el = boardRef.current;
    if (!h || drag.current?.on || !el) return setHover(null);
    const r = h.g.getBoundingClientRect();
    const c0 = el.getBoundingClientRect();
    setHover({ b: h.b, x: r.left + r.width / 2 - c0.left, y: r.top - c0.top });
  });
  const panFrame = useFrame<{ d: NonNullable<typeof drag.current>; dx: number; dy: number }>(({ d, dx, dy }) =>
    setView((v) => settle({ ...v, ox: d.ox - dx / pxRef.current, oy: d.oy - dy / pxRef.current })),
  );
  const clearHover = () => {
    hoverFrame.cancel();
    setHover(null);
  };
  const enter = useCallback(
    (b: Building, g: SVGGElement) => {
      if (drag.current?.on || !boardRef.current) return;
      hoverFrame.push({ b, g });
    },
    [hoverFrame],
  );
  const leave = useCallback(() => hoverFrame.push(null), [hoverFrame]);
  // A click applies the waiting hover in the same batch, so the click is one render, not two.
  const choosePath = useCallback(
    (path: string) => {
      hoverFrame.flush();
      setPicked(path);
    },
    [hoverFrame],
  );
  const openPath = useCallback((path: string) => {
    location.hash = blobHref(hereRef.current, path).replace(/^#/, "");
  }, []);

  if (error) return <Note>{error}</Note>;
  if (!city || !files) return <Note>Walking the folders to build the city…</Note>;

  const pick = city.buildings.find((b) => b.file.path === picked) ?? tallest ?? null;
  const rel = (p: string) => (here.path && p.startsWith(`${here.path}/`) ? p.slice(here.path.length + 1) : p);

  // Rotation turns the board a quarter at a time around its middle; 2D looks straight down.
  const S = city.size;
  const P = (x: number, y: number, z = 0) => project(S, turn, flat, x, y, z);
  const corners = city.districts.flatMap((d) => [
    P(d.x, d.y),
    P(d.x + d.w, d.y),
    P(d.x, d.y + d.w),
    P(d.x + d.w, d.y + d.w),
    P(d.x, d.y, flat ? 0 : 7.5),
    P(d.x + d.w, d.y + d.w, flat ? 0 : 7.5),
  ]);
  const minX = Math.min(...corners.map((p) => p[0])) - 1.5;
  const maxX = Math.max(...corners.map((p) => p[0])) + 1.5;
  const minY = Math.min(...corners.map((p) => p[1])) - 1.5;
  const maxY = Math.max(...corners.map((p) => p[1])) + 2.5;
  const W0 = maxX - minX;
  const H0 = maxY - minY;
  const midX = (minX + maxX) / 2;
  const midY = (minY + maxY) / 2;
  const vw = W0 / view.k;
  const vh = H0 / view.k;
  const vx = midX + view.ox - vw / 2;
  const vy = midY + view.oy - vh / 2;
  // Screen pixels per board unit (the svg keeps its aspect and centres the view).
  const px = Math.min(board.w / vw, board.h / vh) || 40;
  pxRef.current = px;
  const settle = (v: View): View => {
    const k = clamp(v.k, 0.6, 8);
    return { k, ox: clamp(v.ox, -W0 / 2, W0 / 2), oy: clamp(v.oy, -H0 / 2, H0 / 2) };
  };
  const zoomBy = (f: number) => setView((v) => settle({ ...v, k: v.k * f }));
  const fly = (b: Building) => {
    const [x, y] = P(b.x, b.y, flat ? 0 : b.h / 2);
    setView((v) => settle({ k: Math.max(v.k, 2.4), ox: x - midX, oy: y - midY }));
  };
  const choose = (b: Building) => {
    setPicked(b.file.path);
    fly(b);
    setFind("");
    setOpen(false);
    setActive(0);
  };
  const totalLines = files.reduce((n, f) => n + f.lines, 0);

  // A press only becomes a drag after it moves, so a click on a building, label or tile still lands.
  const down = (e: RPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    drag.current = { x: e.clientX, y: e.clientY, ox: view.ox, oy: view.oy, id: e.pointerId, on: false };
  };
  const move = (e: RPointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    if (!d) return;
    if (e.buttons === 0) {
      panFrame.flush();
      drag.current = null;
      return;
    }
    const dx = e.clientX - d.x;
    const dy = e.clientY - d.y;
    if (!d.on) {
      if (Math.hypot(dx, dy) < 4) return;
      d.on = true;
      clearHover();
      e.currentTarget.setPointerCapture(d.id);
    }
    panFrame.push({ d, dx, dy });
  };
  const up = () => {
    panFrame.flush();
    drag.current = null;
  };
  const wheel = (e: RWheelEvent<HTMLDivElement>) => {
    const m = svgRef.current?.getScreenCTM();
    if (!m) return;
    const p = new DOMPoint(e.clientX, e.clientY).matrixTransform(m.inverse());
    const dy = e.deltaY * (e.deltaMode === 1 ? 16 : 1);
    const f = Math.exp(-dy * (e.ctrlKey ? 0.01 : 0.0015));
    setView((v) => {
      const nk = clamp(v.k * f, 0.6, 8);
      const cx = midX + v.ox;
      const cy = midY + v.oy;
      return settle({
        k: nk,
        ox: p.x - ((p.x - cx) * v.k) / nk - midX,
        oy: p.y - ((p.y - cy) * v.k) / nk - midY,
      });
    });
  };
  const reset = () => {
    panFrame.cancel();
    setView(FIT);
    clearHover();
  };

  // District names: an upright chip inside each district's own plot, as near its front as it fits, drawn
  // over the buildings, largest district first. A chip that fits its plot with neither the count nor a
  // shorter name, or that would cover another chip, goes without (the plot's outline and the tooltip
  // still name the district). Before 2026-11-24 the chip hung below the plot's front corner, in the
  // street, where it read as naming the plot in front (ahto's report: devops/Dockerfile under "cmd").
  const fs = 11 / px;
  const pad = 0.55 * fs;
  const hh = 1.75 * fs;
  const placed: { x0: number; y0: number; x1: number; y1: number }[] = [];
  const chips = city.districts.map((d, di) => {
    const ground = [P(d.x, d.y), P(d.x + d.w, d.y), P(d.x + d.w, d.y + d.w), P(d.x, d.y + d.w)];
    const xs = ground.map((p) => p[0]);
    const ys = ground.map((p) => p[1]);
    const [left, right, top, bottom] = [Math.min(...xs), Math.max(...xs), Math.min(...ys), Math.max(...ys)];
    const cx = (left + right) / 2;
    const cy = (top + bottom) / 2;
    const count = `${num(d.files)} ${d.files === 1 ? "file" : "files"}`;
    const widthOf = (text: string) => text.length * 0.62 * fs + pad * 2;
    // The plot, inset by a margin: an axis-aligned square in 2D, a diamond in 3D.
    const A = (right - left) / 2 - pad;
    const B = (bottom - top) / 2 - pad;
    const fit = (w: number): { x0: number; y0: number } | null => {
      if (flat) return w <= 2 * A && hh <= 2 * B ? { x0: left + pad * 2, y0: bottom - pad * 2 - hh } : null;
      // In the diamond |x-cx|/A + |y-cy|/B <= 1 a chip centred on cx is widest at cy; it sits as low as it
      // can while its lower corners stay inside, and its upper corners must stay inside too.
      const room = 1 - w / 2 / A;
      if (A <= 0 || B <= 0 || room <= 0) return null;
      const y1 = cy + B * room;
      const y0 = y1 - hh;
      return y0 >= cy - B * room ? { x0: cx - w / 2, y0 } : null;
    };
    const short = d.name.length > 24 ? `${d.name.slice(0, 23)}…` : d.name;
    const tries = [`${short} · ${count}`, short, short.length > 10 ? `${short.slice(0, 9)}…` : ""].filter(Boolean);
    let label = "";
    let at: { x0: number; y0: number } | null = null;
    for (const t of tries) {
      at = fit(widthOf(t));
      if (at) {
        label = t;
        break;
      }
    }
    if (!at) return null;
    const w = widthOf(label);
    const { x0, y0 } = at;
    const r = { x0, y0, x1: x0 + w, y1: y0 + hh };
    if (placed.some((o) => r.x0 < o.x1 && r.x1 > o.x0 && r.y0 < o.y1 && r.y1 > o.y0)) return null;
    placed.push(r);
    const [name, rest] = label.includes(" · ") ? label.split(" · ") : [label, ""];
    const href = d.folder
      ? formatCode({ view: "city", repo: here.repo, ref: here.ref || "HEAD", path: join(here.path, d.name) })
      : undefined;
    const chip = (
      <>
        <title>
          {d.folder ? `${d.name}/: ${count}, ${num(d.lines)} lines. Open its city.` : `${d.name}: ${count}`}
        </title>
        <rect
          x={x0}
          y={y0}
          width={w}
          height={hh}
          rx={0.45 * fs}
          fill="var(--card)"
          stroke="var(--border)"
          strokeWidth={1 / px}
        />
        <text x={x0 + pad} y={y0 + hh / 2} fontSize={fs} dominantBaseline="central" className="font-mono">
          <tspan fill="var(--foreground)" fontWeight={600}>
            {name}
          </tspan>
          {rest ? <tspan fill="var(--muted-foreground)"> · {rest}</tspan> : null}
        </text>
      </>
    );
    return (
      <g
        key={d.name}
        data-district-label={d.name}
        className={d.folder ? "cursor-pointer" : undefined}
        onPointerEnter={() => setPlot(di)}
        onPointerLeave={() => setPlot((p) => (p === di ? null : p))}
      >
        {href ? <a href={href}>{chip}</a> : chip}
      </g>
    );
  });

  const ownerLegend = (
    <ul className="space-y-0.5 text-[12px]">
      {owners.list.slice(0, OWNER_TONES.length).map((o) => (
        <li key={o.name}>
          <button
            type="button"
            aria-pressed={owner === o.name}
            onClick={() => setOwner(owner === o.name ? null : o.name)}
            className={cn(
              "hover:bg-accent -mx-1.5 flex h-[24px] w-[calc(100%+0.75rem)] items-center gap-1.5 rounded-md px-1.5 text-left",
              owner === o.name && "bg-accent",
            )}
          >
            <span className="size-2.5 shrink-0 rounded-[2px]" style={{ background: o.tone }} />
            <span className="min-w-0 flex-1 truncate">{o.name}</span>
            <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{num(o.files)}</span>
          </button>
        </li>
      ))}
      {owners.list.length > OWNER_TONES.length ? (
        <li className="text-muted-foreground flex h-[24px] items-center gap-1.5">
          <span className="size-2.5 shrink-0 rounded-[2px]" style={{ background: OTHERS }} />
          {owners.list.length - OWNER_TONES.length} more people
        </li>
      ) : null}
      {owners.none.files ? (
        <li className="text-muted-foreground flex h-[24px] items-center gap-1.5">
          <span className="size-2.5 shrink-0 rounded-[2px]" style={{ background: NONE }} />
          no commit in the walk
        </li>
      ) : null}
    </ul>
  );
  const legend =
    c === "owner" ? (
      ownerLegend
    ) : c === "last" && lastRange ? (
      <div>
        <div
          className="h-2 rounded-full"
          style={{ background: `linear-gradient(90deg, ${RAMP.join(",")})` }}
        />
        <div className="text-muted-foreground mt-1.5 flex justify-between font-mono text-[10.5px]">
          <span>{new Date(lastRange.min).getUTCFullYear()}</span>
          <span>{new Date(lastRange.max).getUTCFullYear()}</span>
        </div>
        {walkCut && !stats ? (
          <p className="text-muted-foreground mt-1.5 flex items-center gap-1.5 text-[11px]">
            <span className="size-2.5 shrink-0 rounded-[2px]" style={{ background: NONE }} />
            not changed in the newest 400 commits
          </p>
        ) : null}
      </div>
    ) : (
      <LanguageLegend files={shown ?? []} />
    );
  const walking = !stats && !changes && !walkError;
  const noHistory = walking ? "Reading the commits…" : walkError ? `The commits did not load: ${walkError}` : "No commits touch these files";
  const colourText = c === "last" ? "last change" : c === "owner" ? "owner" : "language";

  const hoverAt = hover
    ? {
        left: clamp(hover.x, 150, Math.max(150, board.w - 150)),
        top: hover.y,
        below: hover.y < 70,
      }
    : null;

  return (
    <div className="flex h-full min-h-0 flex-col">
      <LeftPanel>
        <div className="px-3.5 py-3.5">
          <h3 className={EYEBROW}>Layers</h3>
          <span className={LABEL}>Height</span>
          <Seg
            value={h}
            set={setHeight}
            options={[
              { id: "lines", label: "Lines" },
              { id: "commits", label: "Commits", off: history ? undefined : noHistory },
              { id: "bytes", label: "Bytes" },
            ]}
          />
          <span className={LABEL}>Colour</span>
          <Seg
            value={c}
            set={setColour}
            options={[
              { id: "last", label: "Last change", off: history ? undefined : noHistory },
              { id: "owner", label: "Owner", off: perFile.size ? undefined : noHistory },
              { id: "language", label: "Language" },
            ]}
          />
          {roles.length ? (
            <>
              <span className={LABEL}>Show</span>
              <div className="flex flex-wrap gap-1.5">
                {roles.map(({ role, files: n }) => (
                  <button
                    key={role}
                    type="button"
                    aria-pressed={!hidden.has(role)}
                    title={`${num(n)} ${n === 1 ? "file" : "files"} tagged ${role} by the crawl`}
                    onClick={() =>
                      setHidden((s) => {
                        const next = new Set(s);
                        if (next.has(role)) next.delete(role);
                        else next.add(role);
                        return next;
                      })
                    }
                    className={cn(
                      "h-[26px] rounded-md border px-2.5 text-[12px] transition-colors",
                      hidden.has(role) ? "text-muted-foreground hover:bg-accent" : PICKED,
                    )}
                  >
                    {roleLabel(role)} <span className="tabular-nums opacity-60">{num(n)}</span>
                  </button>
                ))}
              </div>
            </>
          ) : null}
          <div className="mt-4">{legend}</div>
          {history && !stats && walkCut ? (
            <p className="text-muted-foreground mt-3 text-[11px] leading-relaxed">
              Commits, last change and owner are read from the newest 400 commits.
            </p>
          ) : null}
        </div>
        <div className="border-t px-3.5 py-3.5">
          <div className="mb-2 flex items-center justify-between">
            <h3 className={EYEBROW}>Districts</h3>
            <span className="text-muted-foreground text-[11px]">files · lines</span>
          </div>
          <ul className="space-y-0.5">
            {city.districts.map((d) => (
              <li key={d.name}>
                <a
                  href={
                    d.folder
                      ? formatCode({
                          view: "city",
                          repo: here.repo,
                          ref: here.ref || "HEAD",
                          path: join(here.path, d.name),
                        })
                      : undefined
                  }
                  className="hover:bg-accent -mx-1.5 flex h-[26px] items-center gap-2 rounded-md px-1.5 text-[12.5px]"
                >
                  <span className="size-2 shrink-0 rounded-[2px] bg-[var(--tone-blue)]" />
                  <span className="min-w-0 flex-1 truncate font-mono">{d.name}</span>
                  {/* Wide enough for Linux's drivers (38,199 files, 26,838,880 lines); the name truncates instead. */}
                  <span className="text-muted-foreground w-11 shrink-0 text-right font-mono text-[11px] tabular-nums">
                    {num(d.files)}
                  </span>
                  <span className="text-muted-foreground w-[4.5rem] shrink-0 text-right font-mono text-[11px] tabular-nums">
                    {num(d.lines)}
                  </span>
                </a>
              </li>
            ))}
          </ul>
          {cut ? (
            <p className="text-muted-foreground mt-2 text-[11px]">Showing {cutText}.</p>
          ) : null}
        </div>
      </LeftPanel>

      {pick ? (
        <RightPanel>
          <div data-picked={pick.file.path} className="contents">
            <BuildingFacts
              here={here}
              b={pick}
              district={city.districts[pick.district]}
              tone={toneIn(tab === "owners" ? "owner" : c)(pick.file)}
              colour={tab === "owners" ? "owner" : c}
              owner={ownerOf(pick.file)}
              commits={walking ? "reading…" : pick.file.commits ? num(pick.file.commits) : "—"}
              files={files}
              totalLines={totalLines}
            />
          </div>
        </RightPanel>
      ) : null}

      <div className="flex h-[38px] shrink-0 items-stretch overflow-x-auto border-b pr-4">
        {(
          [
            ["city", "City"],
            ["treemap", "Treemap"],
            ["owners", "Who owns what"],
          ] as const
        ).map(([id, label]) => (
          <button
            key={id}
            type="button"
            aria-pressed={tab === id}
            onClick={() => {
              setTab(id);
              clearHover();
            }}
            className={cn(
              "shrink-0 border-r px-4 text-[13px] whitespace-nowrap transition-colors",
              tab === id
                ? "bg-background text-foreground shadow-[inset_0_-2px_0_var(--foreground)]"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {label}
          </button>
        ))}
        <span className="text-muted-foreground ml-auto hidden self-center truncate pl-4 text-[12.5px] sm:block">
          Height is {h} · colour is {tab === "owners" ? "owner" : colourText}
        </span>
      </div>

      {tab === "owners" ? (
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          <aside className="max-h-[45%] shrink-0 overflow-y-auto border-b px-3.5 py-3.5 md:max-h-none md:w-[300px] md:border-r md:border-b-0">
            <h3 className={EYEBROW}>Who owns what</h3>
            <p className="text-muted-foreground mt-1.5 text-[12px] leading-relaxed">
              A file's owner is whoever committed to it most
              {walkCut && !stats ? " in the newest 400 commits" : ""}; on a tie, the latest of them. Pick a
              person to light up their files.
            </p>
            {walkError ? (
              <p className="mt-3 text-[12px] text-[var(--tone-red,#ef4444)]">
                The commits did not load: {walkError}
              </p>
            ) : !changes ? (
              <p className="text-muted-foreground mt-3 text-[12px]">Reading the commits…</p>
            ) : (
              <ul className="mt-3 space-y-1">
                {owners.list.map((o) => {
                  const share = owners.lines ? o.lines / owners.lines : 0;
                  return (
                    <li key={o.name}>
                      <button
                        type="button"
                        data-owner={o.name}
                        aria-pressed={owner === o.name}
                        onClick={() => setOwner(owner === o.name ? null : o.name)}
                        className={cn(
                          "hover:bg-accent w-full rounded-lg border px-2.5 py-2 text-left transition-colors",
                          owner === o.name ? "border-foreground/40 bg-accent" : "border-transparent",
                        )}
                      >
                        <span className="flex items-center gap-2 text-[12.5px]">
                          <span className="size-2.5 shrink-0 rounded-[2px]" style={{ background: o.tone }} />
                          <span className="min-w-0 flex-1 truncate font-medium">{o.name}</span>
                          <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
                            {pct(o.lines, owners.lines)}
                          </span>
                        </span>
                        <span className="bg-muted mt-1.5 block h-1 overflow-hidden rounded-full">
                          <span
                            className="block h-full rounded-full"
                            style={{ width: `${Math.max(2, share * 100)}%`, background: o.tone }}
                          />
                        </span>
                        <span className="text-muted-foreground mt-1 block text-[11px]">
                          {num(o.files)} {o.files === 1 ? "file" : "files"} · {num(o.lines)} lines
                        </span>
                      </button>
                    </li>
                  );
                })}
                {owners.none.files ? (
                  <li>
                    <button
                      type="button"
                      data-owner=""
                      aria-pressed={owner === ""}
                      onClick={() => setOwner(owner === "" ? null : "")}
                      className={cn(
                        "hover:bg-accent w-full rounded-lg border px-2.5 py-2 text-left transition-colors",
                        owner === "" ? "border-foreground/40 bg-accent" : "border-transparent",
                      )}
                    >
                      <span className="flex items-center gap-2 text-[12.5px]">
                        <span className="size-2.5 shrink-0 rounded-[2px]" style={{ background: NONE }} />
                        <span className="text-muted-foreground min-w-0 flex-1 truncate">
                          Nobody in the walk
                        </span>
                        <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
                          {pct(owners.none.lines, owners.lines)}
                        </span>
                      </span>
                      <span className="text-muted-foreground mt-1 block text-[11px]">
                        {num(owners.none.files)} {owners.none.files === 1 ? "file" : "files"} not changed
                        {walkCut ? " in the newest 400 commits" : " by any commit read"}
                      </span>
                    </button>
                  </li>
                ) : null}
              </ul>
            )}
            {owner !== null ? (
              <button
                type="button"
                onClick={() => setOwner(null)}
                className="hover:bg-accent mt-2 h-[28px] rounded-md border px-2.5 text-[12px]"
              >
                Show everyone
              </button>
            ) : null}
          </aside>
          <Treemap
            here={here}
            districts={city.districts}
            buildings={city.buildings}
            toneOf={toneIn("owner")}
            lit={lit}
            pick={pick}
            onPick={setPicked}
          />
        </div>
      ) : tab === "treemap" ? (
        <Treemap
          here={here}
          districts={city.districts}
          buildings={city.buildings}
          toneOf={toneOf}
          lit={lit}
          pick={pick}
          onPick={setPicked}
        />
      ) : (
        <div className="relative min-h-0 flex-1 overflow-hidden bg-[radial-gradient(ellipse_at_50%_40%,color-mix(in_oklab,var(--foreground)_5%,transparent),transparent_70%)]">
          <div
            ref={board.ref}
            className={cn("absolute inset-0", drag.current?.on ? "cursor-grabbing" : "cursor-grab")}
            onPointerDown={down}
            onPointerMove={move}
            onPointerUp={up}
            onPointerCancel={up}
            onWheel={wheel}
          >
            <svg
              ref={svgRef}
              viewBox={`${vx} ${vy} ${vw} ${vh}`}
              className="h-full w-full touch-none select-none"
              role="img"
              aria-label="The code as a city"
            >
              {city.districts.map((d, di) => {
                const ground = [
                  P(d.x, d.y),
                  P(d.x + d.w, d.y),
                  P(d.x + d.w, d.y + d.w),
                  P(d.x, d.y + d.w),
                ];
                const on = di === (plot ?? hover?.b.district);
                return (
                  <polygon
                    key={d.name}
                    data-plot={d.name}
                    data-on={on || undefined}
                    points={pts(ground)}
                    fill={`color-mix(in oklab, var(--foreground) ${on ? 12 : 7}%, var(--background))`}
                    stroke={`color-mix(in oklab, var(--foreground) ${on ? 55 : 14}%, transparent)`}
                    strokeWidth={(on ? 2 : 1) / px}
                  />
                );
              })}
              {order.map((b) => {
                const on = hover?.b === b || pick === b;
                return (
                  <Tower
                    key={b.file.path}
                    b={b}
                    size={S}
                    turn={turn}
                    flat={flat}
                    tone={on ? PICK : (tones.get(b.file.path) ?? NONE)}
                    dim={dimmed.has(b.file.path)}
                    stroke={flat ? 1 / px : undefined}
                    onEnter={enter}
                    onLeave={leave}
                    onPick={choosePath}
                    onOpen={openPath}
                  />
                );
              })}
              {chips}
            </svg>
          </div>

          <div className="pointer-events-none absolute inset-x-3.5 top-3.5 z-10 flex flex-wrap items-start justify-between gap-2">
            <div className="bg-card pointer-events-auto flex items-center gap-0.5 rounded-lg border p-1 shadow-sm">
              {(
                [
                  ["3D", !flat, false],
                  ["2D", flat, true],
                ] as const
              ).map(([l, on, f]) => (
                <button
                  key={l}
                  type="button"
                  aria-pressed={on}
                  onClick={() => {
                    setFlat(f);
                    reset();
                  }}
                  className={cn(
                    "h-[28px] rounded-md border px-2.5 text-[12.5px] font-medium transition-colors",
                    on ? PICKED : "hover:bg-accent text-foreground/85 border-transparent",
                  )}
                >
                  {l}
                </button>
              ))}
              <span className="bg-border mx-1 h-4 w-px" />
              <button
                type="button"
                title="Turn the city a quarter"
                onClick={() => {
                  setTurn((t) => t + 1);
                  reset();
                }}
                className={ICON_BTN}
              >
                <RotateCw className="size-3.5" />
                <span className="hidden sm:inline">Rotate</span>
              </button>
              <span className="bg-border mx-1 h-4 w-px" />
              <button type="button" aria-label="Zoom out" title="Zoom out" onClick={() => zoomBy(1 / 1.4)} className={ICON_BTN}>
                <Minus className="size-3.5" />
              </button>
              <span className="text-muted-foreground w-10 text-center font-mono text-[11px] tabular-nums">
                {Math.round(view.k * 100)}%
              </span>
              <button type="button" aria-label="Zoom in" title="Zoom in" onClick={() => zoomBy(1.4)} className={ICON_BTN}>
                <Plus className="size-3.5" />
              </button>
              <button type="button" title="Show the whole city" onClick={reset} className={ICON_BTN}>
                <Maximize2 className="size-3.5" />
                Fit
              </button>
            </div>

            <div className="pointer-events-auto relative w-full sm:w-[300px]">
              <label className="bg-card flex h-[36px] items-center gap-2 rounded-lg border px-2.5 shadow-sm focus-within:border-[var(--tone-blue)]">
                <Search className="text-muted-foreground size-3.5 shrink-0" />
                <input
                  ref={findRef}
                  role="combobox"
                  aria-label="Find a building"
                  aria-expanded={open && !!q}
                  aria-controls="city-find-list"
                  aria-autocomplete="list"
                  aria-activedescendant={open && matches[active] ? `city-find-${active}` : undefined}
                  value={find}
                  onChange={(e) => {
                    setFind(e.target.value);
                    setOpen(true);
                    setActive(0);
                  }}
                  onFocus={() => setOpen(true)}
                  onBlur={() => setOpen(false)}
                  onKeyDown={(e) => {
                    const n = Math.min(matches.length, 8);
                    if (e.key === "ArrowDown" && n) {
                      e.preventDefault();
                      setOpen(true);
                      setActive((a) => (a + 1) % n);
                    } else if (e.key === "ArrowUp" && n) {
                      e.preventDefault();
                      setActive((a) => (a - 1 + n) % n);
                    } else if (e.key === "Enter" && matches[active]) {
                      e.preventDefault();
                      choose(matches[active]);
                    } else if (e.key === "Escape") {
                      setFind("");
                      setOpen(false);
                    }
                  }}
                  placeholder="Find a building"
                  className="min-w-0 flex-1 self-stretch bg-transparent text-[13px] outline-none"
                />
                {find ? (
                  <button
                    type="button"
                    aria-label="Clear"
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => {
                      setFind("");
                      setActive(0);
                    }}
                    className="text-muted-foreground hover:text-foreground grid size-5 place-items-center rounded"
                  >
                    <X className="size-3.5" />
                  </button>
                ) : (
                  <KeyHint combo="/" wide />
                )}
              </label>
              {open && q ? (
                <div className="bg-popover absolute inset-x-0 top-[40px] z-20 overflow-hidden rounded-lg border shadow-lg">
                  {matches.length ? (
                    <ul id="city-find-list" role="listbox" aria-label="Buildings" className="max-h-[320px] overflow-y-auto p-1">
                      {matches.slice(0, 8).map((b, i) => (
                        <li
                          key={b.file.path}
                          id={`city-find-${i}`}
                          role="option"
                          aria-selected={i === active}
                          onMouseDown={(e) => {
                            e.preventDefault();
                            choose(b);
                          }}
                          onMouseEnter={() => setActive(i)}
                          className={cn(
                            "flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5",
                            i === active && "bg-accent",
                          )}
                        >
                          <span className="size-2 shrink-0 rounded-[2px]" style={{ background: toneOf(b.file) }} />
                          <span className="min-w-0 flex-1 truncate font-mono text-[12px]">
                            <span className="text-muted-foreground">{dirName(rel(b.file.path))}</span>
                            <span className="font-semibold">{baseName(b.file.path)}</span>
                          </span>
                          <span className="text-muted-foreground shrink-0 font-mono text-[11px] tabular-nums">
                            {num(b.file.lines)} lines
                          </span>
                        </li>
                      ))}
                    </ul>
                  ) : (
                    <p className="text-muted-foreground px-3 py-2.5 text-[12.5px]">
                      No building matches “{find.trim()}”.
                    </p>
                  )}
                  {matches.length > 8 ? (
                    <p className="text-muted-foreground border-t px-3 py-1.5 text-[11px]">
                      {num(matches.length - 8)} more; keep typing to narrow
                    </p>
                  ) : matches.length ? (
                    <p className="text-muted-foreground border-t px-3 py-1.5 text-[11px]">
                      ↑ ↓ to move · Enter to go there
                    </p>
                  ) : null}
                </div>
              ) : null}
            </div>
          </div>

          {hover && hoverAt ? (
            <div
              className={cn(
                "bg-popover pointer-events-none absolute z-20 max-w-[300px] -translate-x-1/2 rounded-lg border px-3 py-2 shadow-lg",
                hoverAt.below ? "translate-y-4" : "-translate-y-full",
              )}
              style={{ left: hoverAt.left, top: hoverAt.below ? hoverAt.top + 20 : hoverAt.top - 10 }}
            >
              <p className="truncate font-mono text-[12px] font-medium">{rel(hover.b.file.path)}</p>
              <p className="text-muted-foreground text-[11.5px]" data-tip-district>
                in {city.districts[hover.b.district].name}
                {city.districts[hover.b.district].folder ? "/" : ""}
                {hover.b.file.role ? ` · ${roleLabel(hover.b.file.role)}` : ""}
              </p>
              <p className="text-muted-foreground text-[11.5px]">
                {num(hover.b.file.lines)} lines · {bytesText(hover.b.file.size)}
                {hover.b.file.commits ? ` · ${num(hover.b.file.commits)} commits` : ""}
                {hover.b.file.last ? ` · changed ${dateText(hover.b.file.last)}` : ""}
              </p>
              {ownerOf(hover.b.file) ? (
                <p className="text-muted-foreground text-[11.5px]">owner {ownerOf(hover.b.file)}</p>
              ) : null}
            </div>
          ) : null}
          {tallest ? (
            <button
              type="button"
              onClick={() => choose(tallest)}
              className="bg-card hover:bg-accent absolute bottom-3.5 left-3.5 z-10 max-w-[calc(100%-1.75rem)] rounded-lg border px-3 py-2 text-left shadow-sm transition-colors sm:max-w-[340px]"
            >
              <p className="truncate text-[12.5px] font-semibold">
                Tallest: <span className="font-mono">{rel(tallest.file.path)}</span>
              </p>
              <p className="text-muted-foreground text-[11.5px]">
                {h === "bytes"
                  ? `${bytesText(tallest.file.size)}`
                  : h === "commits"
                    ? `${num(tallest.file.commits ?? 0)} commits`
                    : `${num(tallest.file.lines)} lines`}
                , {pct(value(tallest.file), files.reduce((n, f) => n + value(f), 0))} of the
                repository{here.path ? " here" : ""}
              </p>
            </button>
          ) : null}
          <p className="text-muted-foreground pointer-events-none absolute right-3.5 bottom-3.5 hidden font-mono text-[10.5px] lg:block">
            drag to move · wheel to zoom · click to pick · double-click to open
          </p>
        </div>
      )}
    </div>
  );
}

const pct = (a: number, b: number) => {
  if (!a || !b) return "0%";
  const s = a / b;
  return s < 0.001 ? "<0.1%" : `${(s * 100).toFixed(s < 0.1 ? 1 : 0)}%`;
};

function LanguageLegend({ files }: { files: FileStat[] }) {
  const by = new Map<string, number>();
  for (const f of files) {
    const l = languageOf(f.path, f.language);
    by.set(l, (by.get(l) ?? 0) + f.lines);
  }
  const top = [...by].sort((a, b) => b[1] - a[1]).slice(0, 6);
  return (
    <ul className="flex flex-wrap gap-x-3 gap-y-1.5 text-[11.5px]">
      {top.map(([l]) => (
        <li key={l} className="flex items-center gap-1.5">
          <span className="size-2 rounded-[2px]" style={{ background: langTone(l) }} />
          {l}
        </li>
      ))}
    </ul>
  );
}

/** The same districts and buildings as nested rectangles sized by lines, squarified (workbench-data treemap):
 *  a district per folder with its name on top, a tile per file; a click picks the file. */
function Treemap({
  here,
  districts,
  buildings,
  toneOf,
  lit,
  pick,
  onPick,
}: {
  here: At;
  districts: District[];
  buildings: Building[];
  toneOf: (f: FileStat) => string;
  lit: (f: FileStat) => boolean;
  pick: Building | null;
  onPick: (path: string) => void;
}) {
  const box = useSize();
  const laid = useMemo(() => {
    if (!box.w || !box.h) return [];
    const inside = districts.map((_, i) => buildings.filter((b) => b.district === i));
    const outer = treemap(
      districts.map((_, i) => ({
        value: inside[i].reduce((n, b) => n + Math.max(1, b.file.lines), 0),
        item: i,
      })),
      { w: box.w, h: box.h },
    );
    return outer.map((t) => {
      const head = t.h > 44 && t.w > 70 ? 20 : 0;
      const ix = t.x + 2;
      const iy = t.y + head + 2;
      const tiles = treemap(
        inside[t.item].map((b) => ({ value: Math.max(1, b.file.lines), item: b })),
        { w: Math.max(0, t.w - 4), h: Math.max(0, t.h - head - 4) },
      ).map((s) => ({ ...s, x: s.x + ix, y: s.y + iy }));
      return { ...t, d: districts[t.item], head, tiles };
    });
  }, [districts, buildings, box.w, box.h]);
  return (
    <div className="relative m-3 min-h-[240px] flex-1">
      <div ref={box.ref} className="absolute inset-0">
        {laid.map((t) => (
          <section
            key={t.d.name}
            className="bg-muted/40 absolute overflow-hidden rounded-md border"
            style={{ left: t.x, top: t.y, width: t.w, height: t.h }}
          >
            {t.head ? (
              t.d.folder ? (
                <a
                  href={formatCode({ view: "city", repo: here.repo, ref: here.ref || "HEAD", path: join(here.path, t.d.name) })}
                  className="hover:text-foreground text-muted-foreground block truncate px-1.5 font-mono text-[11px] leading-[20px]"
                  title={`Open the ${t.d.name} district`}
                >
                  <span className="text-foreground font-semibold">{t.d.name}/</span> · {num(t.d.files)} files ·{" "}
                  {num(t.d.lines)} lines
                </a>
              ) : (
                <p className="text-muted-foreground truncate px-1.5 font-mono text-[11px] leading-[20px]">
                  <span className="text-foreground font-semibold">{t.d.name}</span> · {num(t.d.files)} files
                </p>
              )
            ) : null}
          </section>
        ))}
        {laid.flatMap((t) =>
          t.tiles.map((s) => {
            const f = s.item.file;
            const on = pick === s.item;
            return (
              <button
                key={f.path}
                type="button"
                data-tile={f.path}
                title={`${f.path} · ${num(f.lines)} lines · ${bytesText(f.size)}`}
                onClick={() => onPick(f.path)}
                className="absolute overflow-hidden rounded-[3px] px-1 text-left font-mono text-[10.5px] leading-[18px] text-white transition-[filter,opacity] [text-shadow:0_1px_1px_rgb(0_0_0/0.55)] hover:brightness-125"
                style={{
                  left: s.x,
                  top: s.y,
                  width: Math.max(1, s.w - 1),
                  height: Math.max(1, s.h - 1),
                  background: on ? PICK : toneOf(f),
                  opacity: lit(f) ? 1 : 0.18,
                  outline: on ? `2px solid ${PICK}` : undefined,
                  outlineOffset: on ? 1 : undefined,
                  zIndex: on ? 1 : undefined,
                }}
              >
                {s.w > 64 && s.h > 20 ? <span className="block truncate">{baseName(f.path)}</span> : null}
              </button>
            );
          }),
        )}
      </div>
    </div>
  );
}

// ── The inspector ───────────────────────────────────────────────────────────

const ordinal = (n: number) =>
  n === 1 ? "" : `${n}${n % 10 === 2 && n % 100 !== 12 ? "nd" : n % 10 === 3 && n % 100 !== 13 ? "rd" : n % 10 === 1 && n % 100 !== 11 ? "st" : "th"} `;

function BuildingFacts({
  here,
  b,
  district,
  tone,
  colour,
  owner,
  commits,
  files,
  totalLines,
}: {
  here: At;
  b: Building;
  district: District;
  tone: string;
  colour: Colour;
  owner: string;
  commits: string;
  files: FileStat[];
  totalLines: number;
}) {
  const f = b.file;
  const lang = languageOf(f.path, f.language);
  const rank = files.filter((x) => x.lines > f.lines).length + 1;
  const avg = district.files ? district.lines / district.files : 0;
  const times = avg ? f.lines / avg : 0;
  const why: ReactNode[] = [
    `The ${ordinal(rank)}tallest of ${num(files.length)} buildings: ${num(f.lines)} of ${num(totalLines)} lines (${pct(f.lines, totalLines)}).`,
  ];
  if (district.files > 1 && times >= 1.5)
    why.push(` ${times.toFixed(1)}× the average file in ${district.name}.`);
  else if (district.files > 1 && times <= 0.5)
    why.push(` Small for ${district.name}, where a file averages ${num(Math.round(avg))} lines.`);
  if (district.files === 1) why.push(` The only file in ${district.name}.`);
  const go = (label: string, href: string) => (
    <a
      href={href}
      className="hover:bg-accent flex h-[30px] items-center rounded-md border px-2.5 text-[12.5px]"
    >
      {label}
    </a>
  );
  return (
    <>
      <Sec title="Building">
        <p className="font-mono text-[13px] font-semibold break-all">{f.path}</p>
        <p className="text-muted-foreground mt-0.5 mb-3 text-[12px]">
          {lang} · district {district.name}
        </p>
        <Kv
          rows={[
            ["Lines", num(f.lines)],
            ["Size", bytesText(f.size)],
            ["Commits", commits],
            ["Last change", f.last ? dateText(f.last) : "—"],
            ["Owner", owner || "—"],
            [
              "Colour",
              <span className="flex items-center gap-1.5 font-sans">
                <span className="size-2.5 rounded-[2px]" style={{ background: tone }} />
                {colour === "last"
                  ? f.last
                    ? "last change"
                    : "no change in the walk"
                  : colour === "owner"
                    ? owner || "no owner in the walk"
                    : lang}
              </span>,
            ],
          ]}
        />
      </Sec>
      <Sec title="Why it stands out">
        <p className="text-[12.5px] leading-relaxed text-pretty">{why}</p>
      </Sec>
      <Sec title="Built by">
        <People here={here} path={f.path} max={4} />
      </Sec>
      <Sec title="Go to">
        <div className="flex flex-col gap-1.5">
          {go("Open the file", blobHref(here, f.path))}
          {go(
            "Its commits in History",
            formatCode({ view: "commits", repo: here.repo, ref: here.ref || "HEAD", path: f.path }),
          )}
          {district.folder
            ? go(
                `The ${district.name} district`,
                formatCode({ view: "city", repo: here.repo, ref: here.ref || "HEAD", path: join(here.path, district.name) }),
              )
            : null}
        </div>
      </Sec>
    </>
  );
}

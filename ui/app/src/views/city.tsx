// The City lens as the design draws it (artifact project/City.dc.html, 2026-11-23): a district per folder and a
// building per file on an isometric board; Layers on the left (height, colour, what to show, the legend and
// the districts), the board with City / Treemap / Who owns what, 3D / 2D / Rotate / Fit and Find a building,
// and the picked building in the inspector (its facts, why it stands out, who built it, where to go next).
// Moved here from views/lenses.tsx on 2026-11-23. Every number is from the lake: lines and bytes from
// ListFileStats or the GetTree walk; commits, last change and owners only when ListFileStats answers.
import { cn } from "@inorbithr/ui/frame/cn";
import { Search } from "lucide-react";
import {
  useMemo,
  useRef,
  useState,
  type PointerEvent as RPointerEvent,
  type ReactNode,
} from "react";
import { formatCode } from "../code-route.ts";
import { bytesText } from "../format.ts";
import { Note } from "../parts.tsx";
import { groupUnder, languageOf, langTone, type FileStat } from "../workbench-data.ts";
import { blobHref, join, num, People, useFiles } from "./lenses.tsx";
import {
  Kv,
  LeftPanel,
  NotYet,
  RightPanel,
  Sec,
  type At,
} from "./workbench.tsx";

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
    by.set(key, [...(by.get(key) ?? []), f]);
  }
  const max = Math.max(1, ...files.map(value));
  const districts: District[] = [];
  const buildings: Building[] = [];
  const loose = by.get("\u0000loose") ?? [];
  const sets = [
    ...groups
      .filter((g) => g.folder)
      .map((g) => ({ name: g.name, folder: true, files: by.get(g.name) ?? [] })),
    ...(loose.length ? [{ name: "(root)", folder: false, files: loose }] : []),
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

const ISO = { c: Math.cos(Math.PI / 6), s: Math.sin(Math.PI / 6) };
const pts = (p: (readonly [number, number])[]) =>
  p.map(([a, b]) => `${a.toFixed(2)},${b.toFixed(2)}`).join(" ");

// ── Layers ──────────────────────────────────────────────────────────────────

type Height = "lines" | "commits" | "bytes";
type Colour = "last" | "owner" | "language";
type Kind = "code" | "docs" | "tests" | "config";
const KINDS: Kind[] = ["code", "docs", "tests", "config"];

const DOC = /\.(md|markdown|txt|rst|adoc)$|(^|\/)(LICENSE|PATENTS|AUTHORS|CONTRIBUTORS|NOTICE|README)[^/]*$|(^|\/)docs?\//i;
const TEST = /(_test\.go|\.test\.[jt]sx?|\.spec\.[jt]sx?|_test\.py)$|(^|\/)(tests?|testdata|__tests__)\//i;
const CONFIG = /(^|\/)(go\.(mod|sum|work)|package(-lock)?\.json|Cargo\.(toml|lock)|Makefile|Dockerfile|\.gitignore|[^/]*\.(ya?ml|toml|ini|cfg|lock))$/i;
const kindOf = (path: string): Kind =>
  TEST.test(path)
    ? "tests"
    : DOC.test(path)
      ? "docs"
      : CONFIG.test(path)
        ? "config"
        : "code";


/** Last change on the design's blue ramp: the oldest dark, the freshest bright. */
const RAMP = ["#1e293b", "#1e3a8a", "#1d4ed8", "#2563eb", "#3b82f6", "#60a5fa"];
const rampTone = (t: number) =>
  RAMP[Math.max(0, Math.min(RAMP.length - 1, Math.round(t * (RAMP.length - 1))))];

/** Shades a hex tone for a building's side faces. */
function shade(hex: string, by: number) {
  const n = parseInt(hex.slice(1), 16);
  const f = (v: number) => Math.round(Math.max(0, Math.min(255, v * by)));
  return `rgb(${f(n >> 16)},${f((n >> 8) & 255)},${f(n & 255)})`;
}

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
              ? "bg-[var(--tone-blue)]/12 text-[var(--tone-blue)]"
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

// ── The lens ────────────────────────────────────────────────────────────────

type Tab = "city" | "treemap" | "owners";

export default function City({ here }: { here: At }) {
  const { files, cut, cutText, from, error } = useFiles(here);
  const stats = from === "stats";
  const [height, setHeight] = useState<Height>("lines");
  const [colour, setColour] = useState<Colour>("last");
  const [show, setShow] = useState<Set<Kind>>(() => new Set(KINDS));
  const [tab, setTab] = useState<Tab>("city");
  const [flat, setFlat] = useState(false);
  const [turn, setTurn] = useState(0);
  const [find, setFind] = useState("");
  const [hover, setHover] = useState<{ b: Building; x: number; y: number } | null>(null);
  const [picked, setPicked] = useState<string | null>(null);
  const [view, setView] = useState({ k: 1, dx: 0, dy: 0 });
  const box = useRef<HTMLDivElement>(null);
  const drag = useRef<{ x: number; y: number; dx: number; dy: number } | null>(null);

  const h: Height = !stats && height === "commits" ? "lines" : height;
  const c: Colour = stats ? colour : "language";
  const value = (f: FileStat) =>
    h === "bytes" ? f.size : h === "commits" ? (f.commits ?? 0) : f.lines;
  const shown = useMemo(
    () => files?.filter((f) => show.has(kindOf(f.path))) ?? null,
    [files, show],
  );
  const city = useMemo(
    () => (shown ? layoutCity(shown, here.path, value) : null),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [shown, here.path, h],
  );
  const lastRange = useMemo(() => {
    const t = (files ?? []).map((f) => f.last ?? 0).filter(Boolean);
    return t.length ? { min: Math.min(...t), max: Math.max(...t) } : null;
  }, [files]);
  const toneOf = (f: FileStat) =>
    c === "last" && lastRange && f.last
      ? rampTone((f.last - lastRange.min) / Math.max(1, lastRange.max - lastRange.min))
      : langTone(languageOf(f.path, f.language));

  const tallest = useMemo(
    () =>
      city?.buildings.reduce<Building | null>(
        (a, b) => (!a || value(b.file) > value(a.file) ? b : a),
        null,
      ) ?? null,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [city],
  );
  const pick =
    city?.buildings.find((b) => b.file.path === picked) ?? tallest ?? null;
  const q = find.trim().toLowerCase();
  const match = (b: Building) => !q || b.file.path.toLowerCase().includes(q);

  if (error) return <Note>{error}</Note>;
  if (!city || !files) return <Note>Walking the folders to build the city…</Note>;

  // Rotation turns the board a quarter at a time around its middle; 2D looks straight down.
  const S = city.size;
  const turnXY = (x: number, y: number): [number, number] => {
    for (let i = 0; i < turn % 4; i++) [x, y] = [S - y, x];
    return [x, y];
  };
  const P = (x: number, y: number, z = 0) => {
    const [a, b] = turnXY(x, y);
    return flat
      ? ([a, b] as const)
      : ([(a - b) * ISO.c, (a + b) * ISO.s - z] as const);
  };
  const corners = city.districts.flatMap((d) => [
    P(d.x, d.y),
    P(d.x + d.w, d.y),
    P(d.x, d.y + d.w),
    P(d.x + d.w, d.y + d.w),
    P(d.x, d.y, 7.5),
    P(d.x + d.w, d.y + d.w, 7.5),
  ]);
  const minX = Math.min(...corners.map((p) => p[0])) - 1.5;
  const maxX = Math.max(...corners.map((p) => p[0])) + 1.5;
  const minY = Math.min(...corners.map((p) => p[1])) - 1.5;
  const maxY = Math.max(...corners.map((p) => p[1])) + 1.5;
  const vw = (maxX - minX) / view.k;
  const vh = (maxY - minY) / view.k;
  const vx = minX + (maxX - minX - vw) / 2 - view.dx * vw;
  const vy = minY + (maxY - minY - vh) / 2 - view.dy * vh;
  const depth = (b: Building) => {
    const [a, d] = turnXY(b.x, b.y);
    return a + d;
  };
  const order = [...city.buildings].sort((a, b) => depth(a) - depth(b));
  const k = 0.78;
  const totalLines = files.reduce((n, f) => n + f.lines, 0);

  const down = (e: RPointerEvent) => {
    if ((e.target as Element).closest("[data-building]")) return;
    drag.current = { x: e.clientX, y: e.clientY, dx: view.dx, dy: view.dy };
    (e.currentTarget as Element).setPointerCapture(e.pointerId);
  };
  const move = (e: RPointerEvent) => {
    const d = drag.current;
    const r = box.current?.getBoundingClientRect();
    if (!d || !r) return;
    setView((v) => ({
      ...v,
      dx: d.dx + (e.clientX - d.x) / r.width,
      dy: d.dy + (e.clientY - d.y) / r.height,
    }));
  };
  const wheel = (e: React.WheelEvent) =>
    setView((v) => ({
      ...v,
      k: Math.max(0.6, Math.min(6, v.k * (e.deltaY < 0 ? 1.12 : 1 / 1.12))),
    }));

  const legend =
    c === "last" && lastRange ? (
      <div>
        <div
          className="h-2 rounded-full"
          style={{ background: `linear-gradient(90deg, ${RAMP.join(",")})` }}
        />
        <div className="text-muted-foreground mt-1.5 flex justify-between font-mono text-[10.5px]">
          <span>{new Date(lastRange.min).getUTCFullYear()}</span>
          <span>{new Date(lastRange.max).getUTCFullYear()}</span>
        </div>
      </div>
    ) : (
      <LanguageLegend files={shown ?? []} />
    );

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
              { id: "commits", label: "Commits", off: stats ? undefined : "Commits per file come with ListFileStats (not served yet)" },
              { id: "bytes", label: "Bytes" },
            ]}
          />
          <span className={LABEL}>Colour</span>
          <Seg
            value={c}
            set={setColour}
            options={[
              { id: "last", label: "Last change", off: stats ? undefined : "Last change per file comes with ListFileStats (not served yet)" },
              { id: "owner", label: "Owner", off: "Owners per file come with ListAuthors per file (not in the lake yet)" },
              { id: "language", label: "Language" },
            ]}
          />
          <span className={LABEL}>Show</span>
          <div className="flex flex-wrap gap-1.5">
            {KINDS.map((kd) => (
              <button
                key={kd}
                type="button"
                aria-pressed={show.has(kd)}
                onClick={() =>
                  setShow((s) => {
                    const n = new Set(s);
                    if (n.has(kd)) n.delete(kd);
                    else n.add(kd);
                    return n;
                  })
                }
                className={cn(
                  "h-[26px] rounded-md border px-2.5 text-[12px] transition-colors",
                  show.has(kd)
                    ? "bg-foreground text-background border-foreground"
                    : "text-muted-foreground hover:bg-accent",
                )}
              >
                {kd === "config" ? "go.mod / config" : kd}
              </button>
            ))}
          </div>
          <div className="mt-4">{legend}</div>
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
                  <span className="text-muted-foreground w-8 text-right font-mono text-[11px] tabular-nums">
                    {num(d.files)}
                  </span>
                  <span className="text-muted-foreground w-12 text-right font-mono text-[11px] tabular-nums">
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
          <BuildingFacts
            here={here}
            b={pick}
            district={city.districts[pick.district]}
            tone={toneOf(pick.file)}
            colour={c}
            files={files}
            totalLines={totalLines}
          />
        </RightPanel>
      ) : null}

      <div className="flex h-[38px] shrink-0 items-stretch border-b pr-4">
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
            onClick={() => setTab(id)}
            className={cn(
              "border-r px-4 text-[13px] transition-colors",
              tab === id
                ? "bg-background text-foreground shadow-[inset_0_-2px_0_var(--foreground)]"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {label}
          </button>
        ))}
        <span className="text-muted-foreground ml-auto self-center truncate pl-4 text-[12.5px]">
          Height is {h === "bytes" ? "bytes" : h} · colour is{" "}
          {c === "last" ? "last change" : "language"}
        </span>
      </div>

      {tab === "owners" ? (
        <div className="p-5">
          <NotYet
            what="Who owns what"
            by="Owners per file come with ListAuthors per path; the board colours each building by its top author then."
          />
        </div>
      ) : tab === "treemap" ? (
        <Treemap
          here={here}
          districts={city.districts}
          buildings={city.buildings}
          toneOf={toneOf}
          pick={pick}
          onPick={setPicked}
        />
      ) : (
        <div
          ref={box}
          className="relative min-h-0 flex-1 overflow-hidden bg-[radial-gradient(ellipse_at_50%_40%,color-mix(in_oklab,var(--foreground)_5%,transparent),transparent_70%)]"
          onPointerDown={down}
          onPointerMove={move}
          onPointerUp={() => (drag.current = null)}
          onWheel={wheel}
        >
          <div className="bg-card/90 absolute top-3.5 left-3.5 z-10 flex items-center gap-1 rounded-lg border p-1 backdrop-blur">
            {[
              ["3D", !flat, () => setFlat(false)],
              ["2D", flat, () => setFlat(true)],
            ].map(([l, on, f]) => (
              <button
                key={l as string}
                type="button"
                onClick={f as () => void}
                className={cn(
                  "h-[26px] rounded-md px-2.5 text-[12.5px]",
                  on ? "bg-foreground text-background" : "hover:bg-accent",
                )}
              >
                {l as string}
              </button>
            ))}
            <span className="bg-border mx-0.5 h-4 w-px" />
            <button
              type="button"
              onClick={() => setTurn((t) => t + 1)}
              className="hover:bg-accent h-[26px] rounded-md border px-2.5 text-[12.5px]"
            >
              Rotate
            </button>
            <button
              type="button"
              onClick={() => setView({ k: 1, dx: 0, dy: 0 })}
              className="hover:bg-accent h-[26px] rounded-md border px-2.5 text-[12.5px]"
            >
              Fit
            </button>
          </div>
          <label className="bg-card/90 absolute top-3.5 right-3.5 z-10 flex h-[30px] w-[184px] items-center gap-2 rounded-lg border px-2.5 backdrop-blur">
            <Search className="text-muted-foreground size-3.5 shrink-0" />
            <input
              value={find}
              onChange={(e) => setFind(e.target.value)}
              onKeyDown={(e) => {
                const hit = city.buildings.find(match);
                if (e.key === "Enter" && hit) setPicked(hit.file.path);
                if (e.key === "Escape") setFind("");
              }}
              placeholder="Find a building"
              aria-label="Find a building"
              className="min-w-0 flex-1 bg-transparent text-[12.5px] outline-none"
            />
          </label>
          <svg
            viewBox={`${vx} ${vy} ${vw} ${vh}`}
            className="h-full w-full touch-none select-none"
            role="img"
            aria-label="The code as a city"
          >
            {city.districts.map((d) => {
              const ground = [
                P(d.x, d.y),
                P(d.x + d.w, d.y),
                P(d.x + d.w, d.y + d.w),
                P(d.x, d.y + d.w),
              ];
              const lip = [
                P(d.x, d.y + d.w),
                P(d.x + d.w, d.y + d.w),
                P(d.x + d.w, d.y),
              ];
              const label = P(d.x + 0.15, d.y + d.w - 0.15);
              return (
                <g key={d.name}>
                  {flat ? null : (
                    <polyline
                      points={pts(lip.map(([a, b]) => [a, b + 0.18] as const))}
                      fill="none"
                      stroke="color-mix(in oklab, var(--foreground) 4%, transparent)"
                      strokeWidth={0.36}
                    />
                  )}
                  <polygon
                    points={pts(ground)}
                    fill="color-mix(in oklab, var(--foreground) 7%, var(--background))"
                    stroke="color-mix(in oklab, var(--foreground) 10%, transparent)"
                    strokeWidth={0.03}
                  />
                  <text
                    x={label[0]}
                    y={label[1]}
                    fontSize={0.42}
                    fill="var(--muted-foreground)"
                    className="font-mono"
                    transform={
                      flat
                        ? undefined
                        : `rotate(-30 ${label[0]} ${label[1]})`
                    }
                    dy={-0.12}
                  >
                    {d.name.length > 14 ? `${d.name.slice(0, 13)}…` : d.name}
                  </text>
                </g>
              );
            })}
            {order.map((b) => {
              const x0 = b.x - k / 2;
              const y0 = b.y - k / 2;
              const z = flat ? 0 : b.h;
              const box4 = (zz: number) => [
                P(x0, y0, zz),
                P(x0 + k, y0, zz),
                P(x0 + k, y0 + k, zz),
                P(x0, y0 + k, zz),
              ];
              const top = box4(z);
              const base = box4(0);
              const on = hover?.b === b || pick === b;
              const dim = q && !match(b);
              const tone = on ? "#f59e0b" : toneOf(b.file);
              // The two faces that look at the viewer after the turn: the ones with the lowest screen x and
              // the highest screen y, found from the corners themselves.
              const faces = [0, 1, 2, 3].map((i) => {
                const j = (i + 1) % 4;
                const mid = (base[i][1] + base[j][1]) / 2;
                return { i, j, mid };
              });
              faces.sort((a, b2) => b2.mid - a.mid);
              return (
                <g
                  key={b.file.path}
                  data-building
                  className="cursor-pointer"
                  opacity={dim ? 0.18 : 1}
                  onPointerEnter={(e) => {
                    const r = (e.currentTarget as SVGGElement).getBoundingClientRect();
                    const c0 = box.current!.getBoundingClientRect();
                    setHover({ b, x: r.left + r.width / 2 - c0.left, y: r.top - c0.top });
                  }}
                  onPointerLeave={() => setHover(null)}
                  onClick={() => setPicked(b.file.path)}
                  onDoubleClick={() =>
                    (location.hash = blobHref(here, b.file.path).replace(/^#/, ""))
                  }
                >
                  {flat ? null : (
                    <>
                      {faces.slice(0, 2).map(({ i, j }, n) => (
                        <polygon
                          key={i}
                          points={pts([base[i], base[j], top[j], top[i]])}
                          fill={shade(tone, n === 0 ? 0.62 : 0.8)}
                        />
                      ))}
                    </>
                  )}
                  <polygon
                    points={pts(top)}
                    fill={shade(tone, flat ? 1 : 1.12)}
                    stroke={flat ? "var(--background)" : undefined}
                    strokeWidth={flat ? 0.05 : undefined}
                  />
                </g>
              );
            })}
          </svg>
          {hover ? (
            <div
              className="bg-popover pointer-events-none absolute z-20 -translate-x-1/2 -translate-y-full rounded-lg border px-3 py-2 shadow-lg"
              style={{ left: hover.x, top: hover.y - 10 }}
            >
              <p className="font-mono text-[12px] font-medium">{hover.b.file.path}</p>
              <p className="text-muted-foreground text-[11.5px]">
                {num(hover.b.file.lines)} lines · {bytesText(hover.b.file.size)}
                {hover.b.file.commits ? ` · ${num(hover.b.file.commits)} commits` : ""}
                {hover.b.file.last
                  ? ` · changed ${new Date(hover.b.file.last).toLocaleDateString("en", { month: "short", day: "numeric", year: "numeric" })}`
                  : ""}
              </p>
            </div>
          ) : null}
          {tallest ? (
            <button
              type="button"
              onClick={() => setPicked(tallest.file.path)}
              className="bg-card/90 absolute bottom-3.5 left-3.5 z-10 max-w-[320px] rounded-lg border px-3 py-2 text-left backdrop-blur"
            >
              <p className="truncate text-[12.5px] font-semibold">
                Tallest: {tallest.file.path}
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
          <p className="text-muted-foreground pointer-events-none absolute right-3.5 bottom-3.5 font-mono text-[10.5px]">
            drag to move · wheel to zoom · double-click to open
          </p>
        </div>
      )}
    </div>
  );
}

const pct = (a: number, b: number) =>
  b ? `${((a / b) * 100).toFixed(a / b < 0.1 ? 1 : 0)}%` : "0%";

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

/** The same districts and buildings as nested rectangles, sized by lines: squarified by rows. */
function Treemap({
  here,
  districts,
  buildings,
  toneOf,
  pick,
  onPick,
}: {
  here: At;
  districts: District[];
  buildings: Building[];
  toneOf: (f: FileStat) => string;
  pick: Building | null;
  onPick: (path: string) => void;
}) {
  const total = Math.max(1, districts.reduce((n, d) => n + Math.max(d.lines, 1), 0));
  return (
    <div className="flex min-h-0 flex-1 flex-wrap content-start gap-1 overflow-auto p-4">
      {districts.map((d, i) => {
        const inside = buildings.filter((b) => b.district === i);
        const dl = Math.max(1, inside.reduce((n, b) => n + b.file.lines, 0));
        return (
          <section
            key={d.name}
            className="flex min-h-[90px] flex-col rounded-md border p-1"
            style={{ flex: `${Math.max(d.lines, 1) / total} 1 ${Math.max(120, (Math.max(d.lines, 1) / total) * 1400)}px` }}
          >
            <a
              href={
                d.folder
                  ? formatCode({ view: "city", repo: here.repo, ref: here.ref || "HEAD", path: join(here.path, d.name) })
                  : undefined
              }
              className="text-muted-foreground truncate px-1 pb-1 font-mono text-[11px]"
            >
              {d.name} · {num(d.lines)}
            </a>
            <div className="flex flex-1 flex-wrap gap-px">
              {inside.map((b) => (
                <button
                  key={b.file.path}
                  type="button"
                  title={`${b.file.path} · ${num(b.file.lines)} lines`}
                  onClick={() => onPick(b.file.path)}
                  className={cn("min-h-6 rounded-[3px]", pick === b && "ring-2 ring-[#f59e0b]")}
                  style={{
                    flex: `${Math.max(b.file.lines, 1) / dl} 1 ${Math.max(14, (b.file.lines / dl) * 300)}px`,
                    background: pick === b ? "#f59e0b" : toneOf(b.file),
                  }}
                />
              ))}
            </div>
          </section>
        );
      })}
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
  files,
  totalLines,
}: {
  here: At;
  b: Building;
  district: District;
  tone: string;
  colour: Colour;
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
            ["Height", `${num(f.lines)} lines`],
            ["Size", bytesText(f.size)],
            ["Commits", f.commits ? num(f.commits) : "—"],
            [
              "Last change",
              f.last
                ? new Date(f.last).toLocaleDateString("en", { month: "short", day: "numeric", year: "numeric" })
                : "—",
            ],
            [
              "Colour",
              <span className="flex items-center gap-1.5 font-sans">
                <span className="size-2.5 rounded-[2px]" style={{ background: tone }} />
                {colour === "last" ? "last change" : lang}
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

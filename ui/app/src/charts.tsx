// One chart set for every page (atlas/studies/0033-a-home-page-built-on-what-ahto-has.md, step 1): the
// tooltip, thin bars, bars of one measure, columns and a line over time, shares and the stat tile, drawn by
// hand in SVG and CSS on the theme's tokens with no chart library. Every mark has a hover tooltip (a tap on
// a phone) through useTip, and its numbers are also written as text. The Security lens's own charts
// (severity, safety ring, risk matrix, scatter) stay in views/security-charts.tsx and draw on these.
import { cn } from "@inorbithr/ui/frame/cn";
import { ShieldAlert, ShieldCheck, ShieldQuestion, TriangleAlert } from "lucide-react";
import { useEffect, useId, useState, type PointerEvent as RPointerEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useSize } from "./parts.tsx";
import { LEVEL_TEXT, type Level } from "./security-data.ts";
import { fractionText, num } from "./format.ts";

// ── Status ──────────────────────────────────────────────────────────────────────────────────────────────

export const LEVEL_COLOR: Record<Level, string> = {
  risk: "var(--destructive)",
  watch: "var(--warning)",
  good: "var(--success)",
  unchecked: "color-mix(in oklab, var(--muted-foreground) 35%, transparent)",
};
export const LEVEL_TEXT_CLASS: Record<Level, string> = {
  risk: "text-destructive",
  watch: "text-warning",
  good: "text-success",
  unchecked: "text-muted-foreground",
};
export const LEVEL_ICON: Record<Level, typeof ShieldCheck> = {
  risk: ShieldAlert,
  watch: TriangleAlert,
  good: ShieldCheck,
  unchecked: ShieldQuestion,
};

export const pct = (n: number, of: number) => (of > 0 ? `${n / of < 0.001 && n > 0 ? "<0.1" : (Math.round((n / of) * 1000) / 10).toString()}%` : "—");
export const pctText = (x: number) => `${x >= 0.9995 ? "99.9" : x < 0.001 && x > 0 ? "<0.1" : (Math.round(x * 1000) / 10).toString()}%`;

// ── Tooltip ─────────────────────────────────────────────────────────────────────────────────────────────

type TipAt = { x: number; y: number; body: ReactNode; pinned: boolean };

/** One tooltip for a chart's marks: it follows the mouse, a tap or a keyboard focus pins it until a press
 *  elsewhere, a scroll or Escape. Spread `on(body)` on each mark and render `layer` once. */
export function useTip() {
  const [tip, setTip] = useState<TipAt | null>(null);
  useEffect(() => {
    if (!tip?.pinned) return;
    const close = () => setTip(null);
    const down = (e: PointerEvent) => {
      if (!(e.target instanceof Element) || !e.target.closest("[data-tipmark]")) close();
    };
    const key = (e: KeyboardEvent) => e.key === "Escape" && close();
    addEventListener("pointerdown", down, true);
    addEventListener("scroll", close, true);
    addEventListener("keydown", key);
    return () => {
      removeEventListener("pointerdown", down, true);
      removeEventListener("scroll", close, true);
      removeEventListener("keydown", key);
    };
  }, [tip?.pinned]);
  const on = (body: ReactNode) => ({
    "data-tipmark": "",
    onPointerMove: (e: RPointerEvent) => {
      if (e.pointerType === "mouse") setTip({ x: e.clientX, y: e.clientY, body, pinned: false });
    },
    onPointerLeave: (e: RPointerEvent) => {
      if (e.pointerType === "mouse") setTip((t) => (t?.pinned ? t : null));
    },
    onPointerDown: (e: RPointerEvent) => {
      if (e.pointerType !== "mouse") setTip({ x: e.clientX, y: e.clientY, body, pinned: true });
    },
    onFocus: (e: { currentTarget: Element }) => {
      const r = e.currentTarget.getBoundingClientRect();
      setTip({ x: r.left + r.width / 2, y: r.bottom, body, pinned: true });
    },
    onBlur: () => setTip(null),
  });
  const layer = tip
    ? createPortal(
        <div
          role="tooltip"
          className="bg-background text-foreground pointer-events-none fixed z-[60] max-w-[300px] rounded-lg border px-2.5 py-2 text-[12px] leading-snug shadow-lg"
          style={{
            left: tip.x > innerWidth - 260 ? undefined : tip.x + 14,
            right: tip.x > innerWidth - 260 ? Math.max(8, innerWidth - tip.x + 14) : undefined,
            top: tip.y > innerHeight - 140 ? undefined : tip.y + 14,
            bottom: tip.y > innerHeight - 140 ? innerHeight - tip.y + 14 : undefined,
          }}
        >
          {tip.body}
        </div>,
        document.body,
      )
    : null;
  return { on, layer };
}

/** A tooltip's line: a swatch, the name, the value on the right. */
export function TipRow({ color, label, value }: { color?: string; label: ReactNode; value?: ReactNode }) {
  return (
    <span className="flex items-center gap-2">
      {color ? <span className="size-2.5 shrink-0 rounded-[3px]" style={{ background: color }} /> : null}
      <span className="min-w-0 flex-1">{label}</span>
      {value !== undefined ? <span className="font-mono tabular-nums">{value}</span> : null}
    </span>
  );
}


// ── Bars ────────────────────────────────────────────────────────────────────────────────────────────────

/** A thin bar, `value` 0 to 1 of its track: a load, or a share of the largest. A value above zero always
 *  shows a sliver; `color` is the fill (one hue, blue unless the caller says a status or a severity). */
export function Fill({ value, color = "var(--tone-blue)", className }: { value: number; color?: string; className?: string }) {
  const v = Math.max(0, Math.min(1, value));
  return (
    <span className={cn("bg-muted relative block h-1.5 w-full min-w-0 overflow-hidden rounded-full", className)}>
      <span className="absolute inset-y-0 left-0 rounded-full transition-[width] duration-300" style={{ width: `${v > 0 ? Math.max(2, v * 100) : 0}%`, background: color }} />
    </span>
  );
}

export type HBar = { key: string; label: ReactNode; value: number; tip?: ReactNode; strong?: boolean; color?: string; onPick?: () => void };

/** Horizontal bars of one measure in one hue, the label on the left and the value on the right; a `strong`
 *  row (this repository's own) keeps full ink, the others are lighter. */
export function HBars({ rows, max, format = num, className }: { rows: readonly HBar[]; max?: number; format?: (n: number) => string; className?: string }) {
  const tip = useTip();
  const top = max ?? Math.max(1, ...rows.map((r) => r.value));
  return (
    <ul className={cn("flex flex-col gap-1.5", className)}>
      {rows.map((r) => {
        const inner = (
          <>
            <span className={cn("min-w-0 truncate text-left text-[12px]", r.strong ? "text-foreground font-medium" : "text-muted-foreground")}>{r.label}</span>
            <span className="bg-muted/60 relative h-2 overflow-hidden rounded-r-[4px]">
              <span
                className="absolute inset-y-0 left-0 rounded-r-[4px]"
                style={{
                  width: `${r.value > 0 ? Math.max(1.5, (r.value / top) * 100) : 0}%`,
                  background: r.color ?? (r.strong ? "var(--tone-blue)" : "color-mix(in oklab, var(--tone-blue) 45%, transparent)"),
                }}
              />
            </span>
            <span className="text-right font-mono text-[12px] tabular-nums">{format(r.value)}</span>
          </>
        );
        const cls = "grid w-full grid-cols-[minmax(0,9rem)_minmax(0,1fr)_4.5rem] items-center gap-2.5";
        return (
          <li key={r.key} {...tip.on(r.tip ?? <TipRow label={r.label} value={format(r.value)} />)}>
            {r.onPick ? (
              <button type="button" onClick={r.onPick} className={cn(cls, "hit hover:bg-muted/50 -mx-1 rounded px-1")}>
                {inner}
              </button>
            ) : (
              <span className={cls}>{inner}</span>
            )}
          </li>
        );
      })}
      {tip.layer}
    </ul>
  );
}

/** EPSS in a list or a table: the chance of exploitation in the next 30 days and, under it, its rank among
 *  all scored CVEs, red in the top tenth (where "act first" starts on the map). */
// ── Over time ───────────────────────────────────────────────────────────────────────────────────────────

const MONTH_FMT = new Intl.DateTimeFormat("en", { month: "short", year: "numeric", timeZone: "UTC" });

/** Counts per month as columns in one hue, 2 px apart, the year marked under each January and the top
 *  value on a dashed line. Hover a column for its month and count; a single series needs no legend. */
export function Columns({
  months,
  what,
  color = "var(--tone-blue)",
  height = 120,
}: {
  months: readonly { start: number; count: number }[];
  what: string;
  color?: string;
  height?: number;
}) {
  const tip = useTip();
  const box = useSize();
  const w = Math.max(200, box.w);
  const max = Math.max(1, ...months.map((m) => m.count));
  // Room on the right for the peak's label: 10px mono is about 6.2px a character.
  const pad = { l: 4, r: Math.max(28, 12 + num(max).length * 6.2), t: 8, b: 18 };
  const ih = height - pad.t - pad.b;
  const step = months.length ? (w - pad.l - pad.r) / months.length : 0;
  const bw = Math.max(1, step - 2);
  const Y = (n: number) => pad.t + (1 - n / max) * ih;
  return (
    <div ref={box.ref} className="w-full">
      {box.w > 0 ? (
        <svg width={w} height={height} role="img" aria-label={`${what} per month, ${months.length} months`} className="block">
          <line x1={pad.l} x2={w - pad.r} y1={Y(max)} y2={Y(max)} stroke="var(--border)" strokeDasharray="2 3" />
          <text x={w - pad.r + 6} y={Y(max) + 3.5} className="fill-[var(--muted-foreground)] font-mono text-[10px]">
            {num(max)}
          </text>
          <line x1={pad.l} x2={w - pad.r} y1={Y(0)} y2={Y(0)} stroke="var(--border)" />
          {months.map((m, i) => {
            const x = pad.l + i * step + 1;
            const h = Math.max(m.count > 0 ? 1.5 : 0, Y(0) - Y(m.count));
            const jan = new Date(m.start).getUTCMonth() === 0;
            return (
              <g key={m.start}>
                <rect
                  x={x - 1}
                  y={pad.t}
                  width={step}
                  height={ih}
                  fill="transparent"
                  tabIndex={0}
                  className="outline-none"
                  {...tip.on(<TipRow color={color} label={MONTH_FMT.format(m.start)} value={num(m.count)} />)}
                />
                <rect x={x} y={Y(0) - h} width={bw} height={h} rx={Math.min(2, bw / 2)} fill={color} className="pointer-events-none" />
                {jan ? (
                  <text x={x} y={height - 4} className="fill-[var(--muted-foreground)] font-mono text-[10px]">
                    {new Date(m.start).getUTCFullYear()}
                  </text>
                ) : null}
              </g>
            );
          })}
        </svg>
      ) : (
        <div style={{ height }} />
      )}
      {tip.layer}
    </div>
  );
}

/** A round top for a y axis: 1, 2 or 5 times a power of ten, at or above `n`. */
const niceMax = (n: number) => {
  if (n <= 1) return 1;
  const p = 10 ** Math.floor(Math.log10(n));
  return ([1, 2, 5, 10].find((k) => k * p >= n) ?? 10) * p;
};

/** One number per month over time as a line over a soft area, Grafana's time series: a recessive grid at
 *  zero, half and the top with their values, the years (or the months, for two years or fewer) under it,
 *  and a crosshair with the month and its value under the pointer. A click (or Enter on the focused chart,
 *  arrows to move) hands the month to `onPick`; `picked` draws that month as a band. `bare` is the KPI
 *  tiles' sparkline: the same line and hover, no grid, no labels. A single series needs no legend; the
 *  panel's title names it. `partial` says the last point is a month still running: it is drawn as a
 *  dashed segment to a hollow dot, with no area under it, and its tip reads "so far". */
export function Trend({
  points,
  what,
  value = num,
  color = "var(--tone-blue)",
  height = 168,
  bare = false,
  picked = null,
  onPick,
  partial = false,
}: {
  points: readonly { start: number; value: number }[];
  what: string;
  value?: (n: number) => string;
  color?: string;
  height?: number;
  bare?: boolean;
  picked?: number | null;
  onPick?: (start: number) => void;
  partial?: boolean;
}) {
  const tip = useTip();
  const box = useSize();
  const gid = `trend${useId().replace(/[^\w-]/g, "")}`;
  const [hi, setHi] = useState<number | null>(null);
  const w = Math.max(bare ? 60 : 200, box.w);
  const top = niceMax(Math.max(0, ...points.map((p) => p.value)));
  const pad = bare ? { l: 1, r: 1, t: 3, b: 2 } : { l: 10 + num(top).length * 6.2, r: 8, t: 10, b: 20 };
  const iw = w - pad.l - pad.r;
  const ih = height - pad.t - pad.b;
  const n = points.length;
  const X = (i: number) => pad.l + (n <= 1 ? iw / 2 : (i / (n - 1)) * iw);
  const Y = (v: number) => pad.t + (1 - v / top) * ih;
  // The solid line and its area cover the whole months; a running last month only gets the dashed tail.
  const cut = partial && n > 1;
  const solid = cut ? n - 1 : n;
  const line = points.slice(0, solid).map((p, i) => `${i ? "L" : "M"}${X(i).toFixed(1)},${Y(p.value).toFixed(1)}`).join("");
  const area = solid > 1 ? `${line}L${X(solid - 1).toFixed(1)},${Y(0)}L${X(0).toFixed(1)},${Y(0)}Z` : "";
  const tail = cut ? `M${X(n - 2).toFixed(1)},${Y(points[n - 2].value).toFixed(1)}L${X(n - 1).toFixed(1)},${Y(points[n - 1].value).toFixed(1)}` : "";
  const few = n <= 24;
  // Ticks under the chart: every month when few, else each January, thinned to one per 44 px at least.
  const ticks = bare
    ? []
    : points
        .map((p, i) => ({ i, d: new Date(p.start) }))
        .filter(({ d }) => few || d.getUTCMonth() === 0)
        .filter((_, k, all) => k % Math.max(1, Math.ceil((all.length * 44) / Math.max(1, iw))) === 0);
  const pick = picked === null ? -1 : points.findIndex((p) => p.start === picked);
  const slot = n > 1 ? iw / (n - 1) : iw;
  const body = (i: number) => (
    <TipRow color={color} label={`${MONTH_FMT.format(points[i].start)}${partial && i === n - 1 ? " so far" : ""}`} value={value(points[i].value)} />
  );
  const at = (clientX: number, el: Element) => {
    const r = el.getBoundingClientRect();
    return Math.max(0, Math.min(n - 1, Math.round(((clientX - r.left - pad.l) / Math.max(1, iw)) * (n - 1))));
  };
  return (
    <div ref={box.ref} className="w-full">
      {box.w > 0 && n ? (
        <svg
          width={w}
          height={height}
          role="img"
          aria-label={`${what} per month, ${n} months${n ? `, from ${MONTH_FMT.format(points[0].start)} to ${MONTH_FMT.format(points[n - 1].start)}` : ""}`}
          tabIndex={bare ? undefined : 0}
          className={cn("block outline-none", onPick && "cursor-pointer", !bare && "focus-visible:ring-ring rounded-md focus-visible:ring-2")}
          onKeyDown={(e) => {
            if (bare) return;
            const k = e.key;
            if (k === "ArrowLeft" || k === "ArrowRight") {
              e.preventDefault();
              const i = Math.max(0, Math.min(n - 1, (hi ?? (pick >= 0 ? pick : n - 1)) + (k === "ArrowLeft" ? -1 : 1)));
              setHi(i);
              const r = e.currentTarget.getBoundingClientRect();
              tip.on(body(i)).onFocus({ currentTarget: { getBoundingClientRect: () => ({ left: r.left + X(i) - 0.5, width: 1, bottom: r.top + Y(points[i].value) }) } as unknown as Element });
            } else if (k === "Enter" && hi !== null && onPick) onPick(points[hi].start);
            else if (k === "Escape") setHi(null);
          }}
          onBlur={() => {
            setHi(null);
            tip.on(null).onBlur();
          }}
        >
          <defs>
            <linearGradient id={gid} x1="0" x2="0" y1="0" y2="1">
              <stop offset="0%" stopColor={color} stopOpacity={bare ? 0.28 : 0.32} />
              <stop offset="100%" stopColor={color} stopOpacity={0.02} />
            </linearGradient>
          </defs>
          {bare
            ? null
            : [0, top / 2, top].map((v) => (
                <g key={v}>
                  <line x1={pad.l} x2={w - pad.r} y1={Y(v)} y2={Y(v)} stroke="var(--border)" strokeDasharray={v ? "2 3" : undefined} />
                  <text x={pad.l - 6} y={Y(v) + 3.5} textAnchor="end" className="fill-[var(--muted-foreground)] font-mono text-[10px]">
                    {num(Math.round(v))}
                  </text>
                </g>
              ))}
          {pick >= 0 ? (
            <rect x={X(pick) - Math.max(3, slot / 2)} y={pad.t} width={Math.max(6, slot)} height={ih} rx={3} fill={color} fillOpacity={0.14} stroke={color} strokeOpacity={0.5} />
          ) : null}
          {area ? <path d={area} fill={`url(#${gid})`} /> : null}
          {solid > 1 ? (
            <path d={line} fill="none" stroke={color} strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" />
          ) : (
            <circle cx={X(0)} cy={Y(points[0].value)} r={bare ? 2.5 : 4} fill={color} />
          )}
          {tail ? (
            <>
              <path d={tail} fill="none" stroke={color} strokeOpacity={0.6} strokeWidth={bare ? 1.5 : 2} strokeDasharray="3 4" strokeLinecap="round" />
              <circle cx={X(n - 1)} cy={Y(points[n - 1].value)} r={bare ? 2 : 3.5} fill="var(--card)" stroke={color} strokeWidth={1.5} />
            </>
          ) : null}
          {ticks.map(({ i, d }) => (
            <text key={i} x={X(i)} y={height - 5} textAnchor="middle" className="fill-[var(--muted-foreground)] font-mono text-[10px]">
              {few ? MONTH_SHORT.format(d) : d.getUTCFullYear()}
            </text>
          ))}
          {hi !== null ? (
            <g className="pointer-events-none">
              <line x1={X(hi)} x2={X(hi)} y1={pad.t} y2={pad.t + ih} stroke="var(--muted-foreground)" strokeOpacity={0.6} strokeDasharray={bare ? undefined : "3 3"} />
              <circle cx={X(hi)} cy={Y(points[hi].value)} r={bare ? 3 : 4} fill={color} stroke="var(--card)" strokeWidth={2} />
            </g>
          ) : null}
          <rect
            x={0}
            y={0}
            width={w}
            height={height}
            fill="transparent"
            data-tipmark=""
            onPointerMove={(e) => {
              const i = at(e.clientX, e.currentTarget);
              setHi(i);
              tip.on(body(i)).onPointerMove(e);
            }}
            onPointerLeave={(e) => {
              setHi(null);
              tip.on(null).onPointerLeave(e);
            }}
            onPointerDown={(e) => {
              const i = at(e.clientX, e.currentTarget);
              if (e.pointerType !== "mouse") {
                setHi(i);
                tip.on(body(i)).onPointerDown(e);
              }
            }}
            onClick={(e) => onPick?.(points[at(e.clientX, e.currentTarget)].start)}
          />
        </svg>
      ) : (
        <div style={{ height }} />
      )}
      {tip.layer}
    </div>
  );
}

const MONTH_SHORT = new Intl.DateTimeFormat("en", { month: "short", timeZone: "UTC" });


// ── Shares ──────────────────────────────────────────────────────────────────────────────────────────────

/** A part of a whole as a thin bar with its share; the colour is the caller's (a status or a severity). */
export function ShareBar({ n, of, color, label }: { n: number; of: number; color: string; label: string }) {
  const tip = useTip();
  return (
    <span className="flex items-center gap-2" {...tip.on(<TipRow color={color} label={label} value={`${num(n)} of ${num(of)} · ${pct(n, of)}`} />)}>
      <Fill value={of > 0 ? n / of : 0} color={color} className="flex-1" />
      <span className="text-muted-foreground w-11 text-right font-mono text-[11px] tabular-nums">{pct(n, of)}</span>
      {tip.layer}
    </span>
  );
}

/** A ShareBar under its words and count, for a panel's few parts of one whole. */
export function ShareRow({ label, n, of, color, icon }: { label: string; n: number; of: number; color: string; icon?: ReactNode }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="flex items-center justify-between gap-2 text-[12.5px]">
        <span className="flex min-w-0 items-center gap-1.5">
          {icon}
          <span className="truncate">{label}</span>
        </span>
        <span className="font-mono text-[12.5px] font-semibold tabular-nums">
          {fractionText(n, of) === "–" ? <span className="text-muted-foreground font-normal">–</span> : (
            <>
              {num(n)}
              <span className="text-muted-foreground font-normal"> / {num(of)}</span>
            </>
          )}
        </span>
      </span>
      <ShareBar n={n} of={of} color={color} label={label} />
    </div>
  );
}


// ── Tiles ───────────────────────────────────────────────────────────────────────────────────────────────

/** A headline number with its words, a status tone (always with an icon) and a small chart under it. */
export function Kpi({
  label,
  value,
  sub,
  level,
  chart,
  onOpen,
  className,
}: {
  label: string;
  value: ReactNode;
  sub?: ReactNode;
  level?: Level;
  chart?: ReactNode;
  onOpen?: () => void;
  className?: string;
}) {
  const Icon = level ? LEVEL_ICON[level] : null;
  const body = (
    <>
      <span className="text-muted-foreground flex flex-wrap items-center justify-between gap-x-2 text-[11.5px] font-medium">
        <span className="min-w-0 truncate" title={label}>{label}</span>
        {Icon && level ? (
          <span className={cn("flex shrink-0 items-center gap-1 text-[11px]", LEVEL_TEXT_CLASS[level])}>
            <Icon className="size-3.5" />
            {LEVEL_TEXT[level]}
          </span>
        ) : null}
      </span>
      <span className="text-[24px] leading-none font-semibold tabular-nums">{value}</span>
      {sub ? <span className="text-muted-foreground text-[11.5px] leading-snug text-pretty">{sub}</span> : null}
      {chart ? <span className="mt-auto block pt-1.5">{chart}</span> : null}
    </>
  );
  const cls = cn("bg-card flex w-full min-w-0 flex-col gap-1.5 rounded-xl border px-3.5 py-3 text-left", className);
  return onOpen ? (
    <button type="button" onClick={onOpen} className={cn(cls, "hover:border-foreground/30 transition-colors")}>
      {body}
    </button>
  ) : (
    <div className={cls}>{body}</div>
  );
}

/** A line saying a number is not about this repository: the help icon and the words. */

// The Security lens's own charts (atlas/prd/0002-ahto-ui-code-browser.md, chunk 50), drawn by hand in SVG and
// CSS on the theme's tokens: no chart library; the shared pieces (tooltip, bars, Trend, Kpi) are charts.tsx.
// Severity is one red ramp (--sev-*, styles.css), the worst the strongest; a check's level is a status colour
// that always comes with its icon and words. Every mark has a hover tooltip (a tap on a phone) through useTip,
// and its numbers are also written as text or a table.
import { cn } from "@inorbithr/ui/frame/cn";
import { CircleHelp } from "lucide-react";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import type { ReactNode } from "react";
import type { FeedState } from "../gen/ahto/security/v1/security_pb.ts";
import { useSize } from "../parts.tsx";
import { feedNotice, heatLevel, LEVEL_TEXT, SEVERITIES, SEVERITY_TEXT, sevLabel, type Check, type Level, type SeverityKey } from "../security-data.ts";
import { num } from "../format.ts";
import { LEVEL_COLOR, LEVEL_ICON, LEVEL_TEXT_CLASS, pct, pctText, TipRow, useTip } from "../charts.tsx";

export const SEV_COLOR: Record<SeverityKey, string> = {
  critical: "var(--sev-critical)",
  high: "var(--sev-high)",
  medium: "var(--sev-medium)",
  low: "var(--sev-low)",
  none: "var(--sev-none)",
  unknown: "var(--sev-unknown)",
};


// ── Severity ────────────────────────────────────────────────────────────────────────────────────────────

/** A severity's badge: its swatch and its name. */
export function SevBadge({ sev, score, notCounted, short }: { sev: SeverityKey; score?: number; notCounted?: boolean; short?: boolean }) {
  const word = sevLabel(sev, score, short);
  return (
    <span className="inline-flex items-center gap-1.5 text-[12px] whitespace-nowrap" title={notCounted ? "Set aside: not counted" : undefined}>
      {/* a set-aside finding has a hollow swatch: the severity is real, the finding is not counted */}
      <span className="size-2.5 shrink-0 rounded-[3px]" style={notCounted ? { border: `1.5px solid ${SEV_COLOR[sev]}` } : { background: SEV_COLOR[sev] }} />
      {/* `short`: at phone width the word gives way to the swatch and the score (the word stays for a screen reader); with no score it stays */}
      <span className={cn(sev === "unknown" || sev === "none" || notCounted ? "text-muted-foreground" : "text-foreground", word.phoneHidden && "max-sm:sr-only")}>{word.text}</span>
      {score !== undefined ? <span className="text-muted-foreground font-mono tabular-nums">{score.toFixed(1)}</span> : null}
    </span>
  );
}

/** Counts by severity as one stacked bar, the worst first, with 2 px gaps between the parts. Hover a part
 *  for its count and share. Empty counts draw an empty track. */
export function SeverityBar({ counts, height = 10, className, what = "advisories" }: { counts: Record<SeverityKey, number>; height?: number; className?: string; what?: string }) {
  const tip = useTip();
  const total = SEVERITIES.reduce((n, k) => n + counts[k], 0);
  const parts = SEVERITIES.filter((k) => counts[k] > 0);
  return (
    <div
      role="img"
      aria-label={total ? parts.map((k) => `${SEVERITY_TEXT[k]} ${num(counts[k])}`).join(", ") : `no ${what}`}
      className={cn("flex w-full gap-[2px]", className)}
      style={{ height }}
    >
      {!total ? <span className="bg-muted h-full w-full rounded-[4px]" /> : null}
      {parts.map((k, i) => (
        <span
          key={k}
          className={cn("h-full min-w-[3px] rounded-[1px]", i === 0 && "rounded-l-[4px]", i === parts.length - 1 && "rounded-r-[4px]")}
          style={{ flex: `${counts[k]} 1 0`, background: SEV_COLOR[k] }}
          {...tip.on(
            <TipRow color={SEV_COLOR[k]} label={SEVERITY_TEXT[k]} value={`${num(counts[k])} · ${pct(counts[k], total)}`} />,
          )}
        />
      ))}
      {tip.layer}
    </div>
  );
}

/** The severity bar's key: each severity that has any, its count and share. */
export function SeverityLegend({ counts, className, onPick }: { counts: Record<SeverityKey, number>; className?: string; onPick?: (k: SeverityKey) => void }) {
  const total = SEVERITIES.reduce((n, k) => n + counts[k], 0);
  return (
    <ul className={cn("flex flex-wrap gap-x-4 gap-y-1 text-[12px]", className)}>
      {SEVERITIES.filter((k) => counts[k] > 0).map((k) => {
        const body = (
          <>
            <span className="size-2.5 shrink-0 rounded-[3px]" style={{ background: SEV_COLOR[k] }} />
            <span className="text-muted-foreground">{SEVERITY_TEXT[k]}</span>
            <span className="font-mono tabular-nums">{num(counts[k])}</span>
            <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{pct(counts[k], total)}</span>
          </>
        );
        return (
          <li key={k}>
            {onPick && k !== "unknown" && k !== "none" ? (
              <button type="button" onClick={() => onPick(k)} className="hit hover:bg-muted -mx-1 flex items-center gap-1.5 rounded px-1">
                {body}
              </button>
            ) : (
              <span className="flex items-center gap-1.5">{body}</span>
            )}
          </li>
        );
      })}
    </ul>
  );
}

// ── Safety level ────────────────────────────────────────────────────────────────────────────────────────

/** The safety level as a ring: one segment per check in its level's colour (grey while it waits), the
 *  overall level's shield in the middle. Hover a segment for its check. */
export function SafetyRing({ checks, level, size = 132 }: { checks: readonly Check[]; level: Level; size?: number }) {
  const tip = useTip();
  const sw = 11;
  const r = (size - sw) / 2;
  const c = 2 * Math.PI * r;
  const seg = c / Math.max(1, checks.length);
  const gap = checks.length > 1 ? sw + 5 : 0;
  const Icon = LEVEL_ICON[level];
  const ran = checks.filter((x) => x.level !== "unchecked").length;
  return (
    <div className="relative shrink-0" style={{ width: size, height: size }}>
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} className="-rotate-90" role="img" aria-label={`${LEVEL_TEXT[level]}: ${ran} of ${checks.length} checks ran`}>
        {checks.map((x, i) => (
          <circle
            key={x.key}
            cx={size / 2}
            cy={size / 2}
            r={r}
            fill="none"
            stroke={LEVEL_COLOR[x.level]}
            strokeWidth={sw}
            strokeLinecap="round"
            strokeDasharray={`${Math.max(0.5, seg - gap)} ${c}`}
            strokeDashoffset={-(i * seg + gap / 2)}
            className="cursor-default outline-none"
            tabIndex={0}
            {...tip.on(
              <span className="flex flex-col gap-0.5">
                <span className="font-medium">{x.name}</span>
                <span className={LEVEL_TEXT_CLASS[x.level]}>{x.answer}</span>
                <span className="text-muted-foreground">{x.why}</span>
              </span>,
            )}
          />
        ))}
      </svg>
      <span className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-0.5">
        <Icon className={cn("size-7", LEVEL_TEXT_CLASS[level])} strokeWidth={1.75} />
        <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
          {ran}/{checks.length} ran
        </span>
      </span>
      {tip.layer}
    </div>
  );
}

// ── Bars, meters, matrix ────────────────────────────────────────────────────────────────────────────────

export function Epss({ epss, percentile }: { epss?: number; percentile?: number }) {
  if (epss === undefined) return <span className="text-muted-foreground">—</span>;
  return (
    <span className="inline-flex flex-col items-end gap-1 leading-tight" title="EPSS: the chance of exploitation in the next 30 days, and its rank among all scored CVEs">
      <span className="font-mono text-[12px] tabular-nums">{pctText(epss)}</span>
      {percentile !== undefined ? (
        <span className={cn("font-mono text-[11px] tabular-nums", percentile >= 0.9 ? "text-destructive" : "text-muted-foreground")}>top {pctText(Math.max(0.001, 1 - percentile))}</span>
      ) : null}
    </span>
  );
}

/** A probability (EPSS) as a short bar and its percent. */
export function Meter({ value, width = 48 }: { value?: number; width?: number }) {
  if (value === undefined || value === null) return <span className="text-muted-foreground">—</span>;
  return (
    <span className="inline-flex items-center gap-2" title={`EPSS ${pctText(value)}: the chance of exploitation in the next 30 days`}>
      <span className="bg-muted relative h-1.5 overflow-hidden rounded-full" style={{ width }}>
        <span
          className="absolute inset-y-0 left-0 rounded-full"
          style={{ width: `${Math.max(3, value * 100)}%`, background: value >= 0.5 ? "var(--sev-high)" : value >= 0.1 ? "var(--sev-medium)" : "var(--sev-unknown)" }}
        />
      </span>
      <span className="w-11 text-right font-mono text-[12px] tabular-nums">{pctText(value)}</span>
    </span>
  );
}

const MIX = [0, 14, 26, 40, 55];

/** Rows (EPSS bands) × severity as a grid of one-hue shades with the count written in each cell; the
 *  severities nobody has are left out. Hover a cell for what it counts. */
export function RiskMatrix({ rows, labels, what }: { rows: readonly Record<SeverityKey, number>[]; labels: readonly string[]; what: string }) {
  const tip = useTip();
  const cols = SEVERITIES.filter((k) => rows.some((r) => r[k] > 0) || k === "critical" || k === "high");
  const max = Math.max(0, ...rows.flatMap((r) => cols.map((k) => r[k])));
  const grid = { gridTemplateColumns: `5.5rem repeat(${cols.length}, minmax(0, 1fr))` };
  return (
    <div className="flex flex-col gap-[3px]" role="table" aria-label={what}>
      <div className="grid items-end gap-[3px]" style={grid} role="row">
        <span className="text-muted-foreground text-[10.5px]" role="columnheader">
          EPSS
        </span>
        {cols.map((k) => (
          <span key={k} role="columnheader" className="text-muted-foreground flex items-center justify-center gap-1 truncate pb-1 text-center text-[11px]">
            <span className="size-2 shrink-0 rounded-[2px]" style={{ background: SEV_COLOR[k] }} />
            <span className="truncate">{SEVERITY_TEXT[k]}</span>
          </span>
        ))}
      </div>
      {rows.map((r, i) => (
        <div key={labels[i]} className="grid gap-[3px]" style={grid} role="row">
          <span className="text-muted-foreground flex items-center font-mono text-[11.5px]" role="rowheader">
            {labels[i]}
          </span>
          {cols.map((k) => {
            const n = r[k];
            const hot = i === 0 && (k === "critical" || k === "high") && n > 0;
            return (
              <span
                key={k}
                role="cell"
                tabIndex={0}
                className={cn("flex h-10 items-center justify-center rounded-[4px] font-mono text-[13px] tabular-nums outline-none", n ? "text-foreground" : "text-muted-foreground/60", hot && "ring-destructive/70 ring-1")}
                style={{ background: n ? `color-mix(in oklab, var(--sev-high) ${MIX[heatLevel(n, max)]}%, var(--card))` : "var(--muted)" }}
                {...tip.on(
                  <span className="flex flex-col gap-0.5">
                    <TipRow color={SEV_COLOR[k]} label={`${SEVERITY_TEXT[k]}, EPSS ${labels[i]}`} value={num(n)} />
                    <span className="text-muted-foreground">{what}</span>
                  </span>,
                )}
              >
                {n ? num(n) : "0"}
              </span>
            );
          })}
        </div>
      ))}
      {tip.layer}
    </div>
  );
}

// ── Scatter ─────────────────────────────────────────────────────────────────────────────────────────────

export type Dot = { id: string; x: number; p?: number; y: number; sev: SeverityKey; label: string; kev?: boolean };

/** Exploit likelihood (the EPSS percentile, x: the rank among all scored CVEs, as the raw probability is
 *  under 1% for most) against the CVSS base score (y), one dot per advisory in its severity's colour with a
 *  ring for KEV; the top tenth by EPSS with a high score is shaded "act first". Hover a dot for both EPSS
 *  numbers; a click opens it. Advisories without the numbers are not drawn (the caption says how many). */
export function Scatter({ dots, onPick, height = 240 }: { dots: readonly Dot[]; onPick?: (id: string) => void; height?: number }) {
  const tip = useTip();
  const box = useSize();
  const w = Math.max(240, box.w);
  const pad = { l: 34, r: 12, t: 22, b: 28 };
  const iw = w - pad.l - pad.r;
  const ih = height - pad.t - pad.b;
  const X = (x: number) => pad.l + x * iw;
  const Y = (y: number) => pad.t + (1 - y / 10) * ih;
  return (
    <div ref={box.ref} className="w-full">
      {box.w > 0 ? (
        <svg width={w} height={height} role="img" aria-label={`${dots.length} advisories by EPSS and CVSS score`} className="block">
          <rect x={X(0.9)} y={Y(10)} width={X(1) - X(0.9)} height={Y(7) - Y(10)} fill="var(--destructive)" opacity={0.07} rx={4} />
          <text x={X(1)} y={pad.t - 8} textAnchor="end" className="fill-[var(--destructive)] text-[10.5px] font-medium">
            act first ↓
          </text>
          {[0, 4, 7, 9, 10].map((y) => (
            <g key={y}>
              <line x1={pad.l} x2={w - pad.r} y1={Y(y)} y2={Y(y)} stroke="var(--border)" strokeDasharray={y === 0 ? undefined : "2 3"} />
              <text x={pad.l - 6} y={Y(y) + 3.5} textAnchor="end" className="fill-[var(--muted-foreground)] font-mono text-[10px]">
                {y}
              </text>
            </g>
          ))}
          {[0, 0.25, 0.5, 0.75, 1].map((x) => (
            <g key={x}>
              <line x1={X(x)} x2={X(x)} y1={pad.t} y2={pad.t + ih} stroke="var(--border)" strokeDasharray={x === 0 ? undefined : "2 3"} />
              <text x={X(x)} y={height - 10} textAnchor={x === 0 ? "start" : x === 1 ? "end" : "middle"} className="fill-[var(--muted-foreground)] font-mono text-[10px]">
                {x === 0 ? "0" : x === 1 ? "100th" : `${Math.round(x * 100)}th`}
              </text>
            </g>
          ))}
          {dots.map((d) => (
            <circle
              key={d.id}
              cx={X(d.x)}
              cy={Y(d.y)}
              r={d.kev ? 6 : 4.5}
              fill={SEV_COLOR[d.sev]}
              stroke={d.kev ? "var(--foreground)" : "var(--card)"}
              strokeWidth={d.kev ? 1.75 : 2}
              className={cn("outline-none", onPick && "cursor-pointer")}
              tabIndex={0}
              onClick={() => onPick?.(d.id)}
              onKeyDown={(e) => e.key === "Enter" && onPick?.(d.id)}
              {...tip.on(
                <span className="flex flex-col gap-0.5">
                  <span className="font-mono font-medium">{d.id}</span>
                  <span className="line-clamp-2">{d.label}</span>
                  <TipRow color={SEV_COLOR[d.sev]} label={`CVSS · ${SEVERITY_TEXT[d.sev]}`} value={d.y.toFixed(1)} />
                  <TipRow label="EPSS, 30 days" value={d.p === undefined ? "—" : pctText(d.p)} />
                  <TipRow label="EPSS rank" value={`top ${pctText(Math.max(0.001, 1 - d.x))}`} />
                  {d.kev ? <span className="text-destructive font-medium">Exploited in the wild (CISA KEV)</span> : null}
                </span>,
              )}
            />
          ))}
        </svg>
      ) : (
        <div style={{ height }} />
      )}
      <div className="text-muted-foreground flex justify-between px-1 text-[10.5px]">
        <span>CVSS base score ↑</span>
        <span>EPSS rank among scored CVEs →</span>
      </div>
      {tip.layer}
    </div>
  );
}

// ── Status ────────────────────────────────────────────────────────────────────────────────────

/** The safety status in a tile of its level's colour: the level's icon and, under it, its words. No letter grade is
 *  shown anywhere in the UI (owner, 2026-12-07); the API keeps its grade field. */
export function StatusMark({ level, size = 76, caption = true, label }: { level: Level; size?: number; caption?: boolean; label?: string }) {
  const Icon = LEVEL_ICON[level];
  return (
    <span className="flex shrink-0 flex-col items-center gap-1.5">
      <span
        className={cn("flex items-center justify-center", size < 40 ? "rounded-md" : "rounded-2xl")}
        style={{
          width: size,
          height: size,
          color: LEVEL_COLOR[level],
          background: `color-mix(in oklab, ${LEVEL_COLOR[level]} 12%, var(--card))`,
          boxShadow: `inset 0 0 0 1.5px color-mix(in oklab, ${LEVEL_COLOR[level]} 45%, transparent)`,
        }}
        role="img"
        aria-label={label ?? LEVEL_TEXT[level]}
      >
        <Icon style={{ width: size * 0.5, height: size * 0.5 }} />
      </span>
      {caption ? (
        <span className={cn("flex items-center gap-1 text-[11.5px] font-medium", LEVEL_TEXT_CLASS[level])}>
          <Icon className="size-3.5" />
          {label ?? LEVEL_TEXT[level]}
        </span>
      ) : null}
    </span>
  );
}

export const Scope = ({ children }: { children: ReactNode }) => (
  <span className="text-muted-foreground inline-flex items-center gap-1.5 text-[11.5px]">
    <CircleHelp className="size-3.5 shrink-0" />
    <span className="text-pretty">{children}</span>
  </span>
);

/** The notice over a grade the advisory feeds cannot back: grey while they never synced, amber when stale, the
 *  fix command beside the reason. Nothing for synced feeds or a posture that does not say (security-data.ts feedNotice). */
export function FeedsBanner({ posture, className }: { posture: { feeds: FeedState; feedsSynced?: Timestamp } | null; className?: string }) {
  const n = posture ? feedNotice(posture.feeds, posture.feedsSynced ? timestampMs(posture.feedsSynced) : undefined) : null;
  if (!n) return null;
  const Icon = LEVEL_ICON[n.level];
  return (
    <div role="status" data-feeds={n.level} className={cn("bg-card flex items-start gap-3 rounded-xl border p-3.5", className)} style={{ borderColor: LEVEL_COLOR[n.level] }}>
      <Icon className={cn("mt-0.5 size-4 shrink-0", LEVEL_TEXT_CLASS[n.level])} aria-hidden />
      <div className="min-w-0 flex-1">
        <div className={cn("text-[13px] font-medium", LEVEL_TEXT_CLASS[n.level])}>{n.title}</div>
        <p className="text-muted-foreground mt-0.5 text-[12.5px] text-pretty">
          {n.text} <code className="bg-muted rounded px-1.5 py-0.5 font-mono text-[12px] select-all">{n.command}</code>.
        </p>
      </div>
    </div>
  );
}

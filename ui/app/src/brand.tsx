// ahto's mark and logo: an "A" for a gateway with the InOrbit amber dot where traffic crosses it.
// Written for ahto on 2026-11-23 with a mark of its own.
// The drawing lives in one place, public/favicon.svg (docs/design-tokens.md, "The mark"): this file reads its
// paths, stroke width and dot from that file, so the mark is never typed a second time.
import { cn } from "./cn.ts";
import favicon from "../public/favicon.svg?raw";

/** The mark's geometry, read from favicon.svg. The file's stroke colour follows the system's scheme; here the
 *  strokes use currentColor so they follow the app's own theme. */
export const MARK = (() => {
  const attr = (tag: string, name: string) => new RegExp(`<${tag}\\b[^>]*\\s${name}="([^"]+)"`).exec(favicon)?.[1] ?? "";
  return {
    paths: [...favicon.matchAll(/<path d="([^"]+)"/g)].map((m) => m[1]),
    strokeWidth: Number(attr("g", "stroke-width")),
    dot: { cx: attr("circle", "cx"), cy: attr("circle", "cy"), r: attr("circle", "r") },
  };
})();

export function AhtoMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" fill="none" aria-hidden className={className}>
      <g stroke="currentColor" strokeWidth={MARK.strokeWidth} strokeLinecap="round" strokeLinejoin="round">
        {MARK.paths.map((d) => (
          <path key={d} d={d} />
        ))}
      </g>
      <circle cx={MARK.dot.cx} cy={MARK.dot.cy} r={MARK.dot.r} fill="var(--brand-amber)" />
    </svg>
  );
}

/** The one link home (#1214): wraps the mark and the name of either top bar, so a click, a keyboard Enter and a
 *  middle click all open /#/home. A real <a href>, named "ahto home" for a screen reader. */
export function HomeLink({ className, children }: { className?: string; children: React.ReactNode }) {
  return (
    <a href="#/home" aria-label="ahto home" title="ahto home" className={cn("focus-visible:ring-ring/50 outline-none focus-visible:ring-[3px]", className)}>
      {children}
    </a>
  );
}

/** The mark and the word, for the Simple top bar. */
export function AhtoLogo({ className }: { className?: string }) {
  return (
    <span className={cn("inline-flex items-center gap-2 text-[15px] font-semibold tracking-[-0.01em]", className)}>
      <AhtoMark className="size-5" />
      ahto
    </span>
  );
}

// ahto's mark and logo: an "A" for a gateway with the InOrbit amber dot where traffic crosses it.
// Written for ahto on 2026-11-23 with a mark of its own.
// The same drawing is public/favicon.svg.
import { cn } from "@inorbithr/ui/frame/cn";

export function AhtoMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" fill="none" aria-hidden className={className}>
      <g stroke="currentColor" strokeWidth={2.4} strokeLinecap="round" strokeLinejoin="round">
        <path d="M6 25 16 6l10 19" />
        <path d="M10.5 17.5h11" />
      </g>
      <circle cx="16" cy="17.5" r="2.6" fill="var(--brand-amber, #ff9e1b)" />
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

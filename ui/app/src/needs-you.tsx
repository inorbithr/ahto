// "Needs you": the attention strip. Copied from eye (ui/app/src/needs-you.tsx, 2026-11-23), cut down:
// no asks and no hover card, no "is handling" line, no ages. It shows only what a person must act on,
// blocking before degraded, with the one step that fixes it. Snooze hides an item until reload and the
// header still counts it. The Need type is the bell's (notifications.tsx).
import { cn } from "@inorbithr/ui/frame/cn";
import { BellOff, Check, ChevronRight } from "lucide-react";
import { useState } from "react";
import type { Act, Need } from "./notifications.tsx";
import { GLASS } from "./parts.tsx";

const LEVEL = {
  blocking: { bar: "bg-destructive", word: "Blocking" },
  degraded: { bar: "bg-warning", word: "Degraded" },
} as const;

const order = (a: Need, b: Need) => (a.level === b.level ? 0 : a.level === "blocking" ? -1 : 1);

const ACT = "inline-flex items-center gap-1 rounded-md font-medium whitespace-nowrap transition-colors h-7 px-2.5 text-[12px] bg-primary text-primary-foreground hover:bg-primary/90 shadow-sm";

function ActButton({ act }: { act: Act }) {
  if (act.href)
    return (
      <a href={act.href} onClick={act.onClick} className={ACT}>
        {act.label}
        <ChevronRight className="-mr-0.5 size-3.5" />
      </a>
    );
  return (
    <button type="button" className={ACT} onClick={act.onClick}>
      {act.label}
      <ChevronRight className="-mr-0.5 size-3.5" />
    </button>
  );
}

/** The panel. `compact` is eye's flag for a strip at the top of a pane; ahto has no cause line to drop,
 *  so it only keeps the call sites alike. */
export function NeedsYou({
  needs,
  title = "Needs attention",
  empty = "Nothing needs you.",
  className,
}: {
  needs: Need[];
  title?: string;
  empty?: string;
  className?: string;
  compact?: boolean;
}) {
  const [snoozed, setSnoozed] = useState<string[]>([]);
  const [showSnoozed, setShowSnoozed] = useState(false);
  const sorted = [...needs].sort(order);
  const shown = sorted.filter((n) => showSnoozed || !snoozed.includes(n.id));
  const hidden = sorted.length - sorted.filter((n) => !snoozed.includes(n.id)).length;
  const blocking = needs.filter((n) => n.level === "blocking").length;

  return (
    <section aria-label={title} className={cn("rounded-xl border", GLASS, className)}>
      <header className="flex flex-wrap items-center gap-x-2.5 gap-y-1 px-3.5 pt-3 pb-2">
        <h2 className="text-[13px] font-semibold">{title}</h2>
        {needs.length ? (
          <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
            {needs.length}
            {blocking ? <span className="text-destructive"> · {blocking} blocking</span> : null}
          </span>
        ) : null}
        {hidden ? (
          <button
            type="button"
            className="text-muted-foreground hover:text-foreground ml-auto text-[11.5px] underline-offset-2 hover:underline"
            onClick={() => setShowSnoozed(!showSnoozed)}
            aria-pressed={showSnoozed}
          >
            {showSnoozed ? "hide snoozed" : `${hidden} snoozed · show`}
          </button>
        ) : null}
      </header>

      {needs.length === 0 ? (
        <p className="flex items-center gap-2 px-3.5 pb-3 text-[13px]">
          <span className="bg-success/15 text-success inline-flex size-5 items-center justify-center rounded-full">
            <Check className="size-3" />
          </span>
          {empty}
        </p>
      ) : (
        <ul className="divide-y border-t">
          {shown.map((n) => {
            const l = LEVEL[n.level];
            const off = snoozed.includes(n.id);
            return (
              <li key={n.id} className={cn("relative flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5 pr-3 pl-4", off && "opacity-55")}>
                <span aria-hidden className={cn("absolute top-2 bottom-2 left-0 w-[3px] rounded-r", l.bar)} />
                <div className="min-w-[min(100%,16rem)] flex-1">
                  <p className="flex flex-wrap items-baseline gap-x-2 text-[13px] font-medium">
                    <span className="sr-only">{l.word}: </span>
                    {n.title}
                  </p>
                  {n.impact ? <p className="text-muted-foreground mt-0.5 text-[12.5px] text-pretty">{n.impact}</p> : null}
                </div>
                <div className="flex max-w-full flex-wrap items-center gap-1">
                  {n.act ? <ActButton act={n.act} /> : null}
                  <button
                    type="button"
                    title={off ? "Bring back" : "Snooze until reload"}
                    aria-label={off ? `Bring back ${n.id}` : `Snooze ${n.id}`}
                    onClick={() => setSnoozed(off ? snoozed.filter((x) => x !== n.id) : [...snoozed, n.id])}
                    className="text-muted-foreground hover:bg-accent hover:text-foreground inline-flex size-7 items-center justify-center rounded-md"
                  >
                    <BellOff className="size-3.5" />
                  </button>
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

// What waits on the person: the bell at the top bar's right end, beside the menu (top-menu.tsx). The shape
// (one provider at the root, `count(page)` for rail badges, an amber count on the bell and a panel that
// closes on a click away, Escape or a page change) was added on 2026-11-23. Other sources (asks, scouts,
// crawlers, settings) were left out; ahto's one source is the gateway itself. The Need shape is shared with needs-you.tsx, so the same list feeds the menu and the NeedsYou strip (needs-you.tsx).
import { cn } from "@inorbithr/ui/frame/cn";
import { Bell } from "lucide-react";
import { createContext, type ReactNode, useCallback, useContext, useRef, useState } from "react";
import { allowedBy, getGateway, READ_ONLY, useLoad, type Gateway } from "./api.ts";
import { outageNote, useGatewayDown } from "./outage.ts";
import { EYEBROW, useDismiss } from "./parts.tsx";

/** A step a person takes: a link, or a handler. */
export type Act = { label: string; href?: string; onClick?: () => void };

export type Need = {
  id: string;
  /** The page whose rail badge counts it. */
  page: string;
  /** blocking: work has stopped; degraded: it runs, worse. */
  level: "blocking" | "degraded";
  title: string;
  impact?: string;
  act?: Act;
};

type Notifications = {
  needs: Need[];
  /** How many needs each page holds, for its rail badge. */
  count: (page: string) => number;
  /** The gateway as last read, shared so pages do not each poll it. */
  gateway: { data: Gateway | null; error: string | null; loading: boolean; reload: () => void };
};

/** Exported so a test can mount a page under a given gateway answer. */
export const NotificationsContext = createContext<Notifications>({
  needs: [],
  count: () => 0,
  gateway: { data: null, error: null, loading: true, reload: () => {} },
});

/** What the gateway's state asks of the person: it is not answering, or a backend is not ready. */
export function gatewayNeeds(g: { data: Gateway | null; error: string | null }): Need[] {
  if (g.error)
    return [
      {
        id: "gateway:unreachable",
        page: "home",
        level: "blocking",
        title: "The gateway is not answering",
        impact: `${g.error}. It is tried again by itself; if it stays down, check that ahto is running.`,
        act: { label: "Open Home", href: "#/home" },
      },
    ];
  return (g.data?.services.backends ?? [])
    .filter((b) => !b.ready)
    .map((b) => ({
      id: `backend:${b.name}`,
      page: "home",
      level: "degraded" as const,
      title: `Backend ${b.name} is not ready`,
      impact: b.error || `${b.address} does not answer yet.`,
      act: { label: "Open Home", href: "#/home" },
    }));
}

/** Reads the gateway once for the whole app, every 10 s; mount it at the root. */
export function NotificationsProvider({ children }: { children: ReactNode }) {
  const gateway = useLoad(getGateway, "gateway", 10_000);
  const needs = gatewayNeeds(gateway);
  const count = (page: string) => needs.filter((n) => n.page === page).length;
  return <NotificationsContext.Provider value={{ needs, count, gateway }}>{children}</NotificationsContext.Provider>;
}

/** The one app-wide line while the gateway does not answer (502, 503, 504, no connection): reads are being
 *  tried again (outage.ts), so the panels wait instead of each drawing an error. Gone on the first answer. */
export function ServerBanner() {
  const note = outageNote(useGatewayDown());
  if (!note) return null;
  return (
    <div
      role="status"
      aria-live="polite"
      className="bg-background text-foreground fixed top-2 left-1/2 z-[60] flex max-w-[calc(100vw-1.5rem)] -translate-x-1/2 items-center gap-2 rounded-full border px-3.5 py-1.5 text-[13px] shadow-lg"
    >
      <span aria-hidden className="size-2 shrink-0 animate-pulse rounded-full bg-[var(--brand-amber)]" />
      {note}
    </div>
  );
}

/** The one list. */
export const useNotifications = () => useContext(NotificationsContext);

/** Whether this server is public, from GetInfo.public and nowhere else (ADR 0005): null until GetInfo has answered.
 *  A view that behaves differently on a public server waits for it, and asks nothing a public server refuses. */
export const usePublic = (): boolean | null => {
  const info = useNotifications().gateway.data?.info;
  return info ? info.public === true : null;
};

/** Whether the gateway takes `rpc` (api.ts RPC): false on the read-only demo for its writes. */
export const useAllowed = (rpc: string) => allowedBy(useNotifications().gateway.data?.info, rpc);

/** Around a write the gateway refuses: the button inside is off (its `disabled`), and since an off button takes
 *  no hover, this says why. Leaves `children` alone where the write is allowed. */
export function ReadOnly({ off, children }: { off: boolean; children: ReactNode }) {
  if (!off) return children;
  return (
    <span title={READ_ONLY} className="inline-flex cursor-not-allowed">
      {children}
    </span>
  );
}

/** The bell: an amber count of what waits on the person, and the list in a panel under it. A gateway that
 *  does not answer is one of the needs, so it is counted here. */
export function NotifyBell() {
  const { needs } = useNotifications();
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const close = useCallback(() => setOpen(false), []);
  const box = useDismiss(open, close);
  const n = needs.length;
  return (
    <div ref={box} className="relative">
      <button
        ref={button}
        type="button"
        aria-label={n ? `Notifications, ${n} waiting on you` : "Notifications"}
        title={n ? `${n} waiting on you` : "Nothing waits on you"}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className={cn(
          "focus-visible:ring-ring/50 relative grid size-8 place-items-center rounded-lg outline-none transition-colors focus-visible:ring-[3px] [&>svg]:size-4",
          open ? "bg-muted text-foreground" : "text-muted-foreground hover:bg-muted hover:text-foreground",
        )}
      >
        <Bell />
        {n ? (
          <span
            aria-hidden
            className="absolute -top-0.5 -right-0.5 min-w-4 rounded-full bg-[var(--brand-amber)] px-1 text-center font-mono text-[10px] leading-4 font-semibold text-black"
          >
            {n}
          </span>
        ) : null}
      </button>
      {open ? (
        <div
          role="dialog"
          aria-label="Waiting on you"
          onKeyDown={(e) => {
            if (e.key !== "Escape") return;
            e.stopPropagation();
            close();
            button.current?.focus();
          }}
          className="bg-background z-50 max-h-[70vh] overflow-y-auto rounded-xl border shadow-lg max-sm:fixed max-sm:inset-x-4 max-sm:top-14 sm:absolute sm:top-full sm:right-0 sm:mt-2 sm:w-[24rem]"
        >
          <p className={cn(EYEBROW, "px-4 pt-3 pb-1")}>Waiting on you{n ? ` · ${n}` : ""}</p>
          <NeedsList needs={needs} onAct={close} />
        </div>
      ) : null}
    </div>
  );
}

/** Everything that waits on the person, each with its action: the bell's panel. `onAct` runs after a link in a row is followed, so the menu closes with it. */
export function NeedsList({ needs, onAct }: { needs: Need[]; onAct?: () => void }) {
  if (!needs.length) return <p className="text-muted-foreground px-4 pb-3 text-[13px]">Nothing waits on you.</p>;
  return (
    <ul className="pb-1">
      {needs.map((x) => (
        <li key={x.id} className="flex items-start gap-3 px-4 py-2">
          <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-[var(--brand-amber)]" aria-hidden />
          <span className="min-w-0 flex-1">
            <span className="block text-[13px] font-medium">{x.title}</span>
            {x.impact ? <span className="text-muted-foreground block text-[12px]">{x.impact}</span> : null}
          </span>
          {x.act ? (
            x.act.href ? (
              <a href={x.act.href} onClick={onAct} className="text-foreground shrink-0 text-[12px] underline-offset-2 hover:underline">
                {x.act.label}
              </a>
            ) : (
              <button
                type="button"
                onClick={() => {
                  x.act?.onClick?.();
                  onAct?.();
                }}
                className="text-foreground shrink-0 text-[12px] underline-offset-2 hover:underline"
              >
                {x.act.label}
              </button>
            )
          ) : null}
        </li>
      ))}
    </ul>
  );
}

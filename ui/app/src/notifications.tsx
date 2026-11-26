// What waits on the person, and the bell in the top bar. The shape (one provider at the root, `count(page)`
// for rail badges, a bell with an amber count and a panel that closes on a click away, Escape or a page
// change) is copied from eye (ui/app/src/notifications.tsx, 2026-11-23). eye's sources (asks, scouts,
// crawlers, settings) were left out; ahto's one source is the gateway itself. The Need shape is eye's
// (ui/app/src/needs-you.tsx), so the same list feeds the bell and the NeedsYou strip (needs-you.tsx).
import { cn } from "@inorbithr/ui/frame/cn";
import { Bell } from "lucide-react";
import { createContext, type ReactNode, useCallback, useContext, useState } from "react";
import { allowedBy, getGateway, READ_ONLY, useLoad, type Gateway } from "./api.ts";
import { useDismiss } from "./parts.tsx";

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

const Ctx = createContext<Notifications>({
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
        impact: `${g.error}. Is \`mise run dev\` running?`,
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
  return <Ctx.Provider value={{ needs, count, gateway }}>{children}</Ctx.Provider>;
}

/** The one list. */
export const useNotifications = () => useContext(Ctx);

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

/** The gateway's state in a top bar (the app's and the docs'): a green pill while it answers. */
export function GatewayStatus() {
  const { gateway } = useNotifications();
  const up = !gateway.error && !!gateway.data;
  return (
    <span
      role="status"
      aria-label={up ? "gateway up" : "gateway down"}
      title={up ? "The gateway answers on /api" : (gateway.error ?? "Checking the gateway")}
      className={cn(
        "flex h-7 items-center gap-1.5 rounded-full border px-2.5 font-mono text-[10.5px] tracking-[0.12em] uppercase",
        up ? "border-success/30 bg-success/8 text-foreground/80" : "border-border text-muted-foreground",
      )}
    >
      <span className="relative flex size-1.5">
        {up ? <span className="bg-success absolute inset-0 animate-ping rounded-full opacity-60 motion-reduce:hidden" /> : null}
        <span className={cn("relative size-1.5 rounded-full", up ? "bg-success" : "bg-muted-foreground/50")} />
      </span>
      <span className="max-sm:hidden">{up ? "up" : "down"}</span>
    </span>
  );
}

/** The bell in the top bar: everything that waits on the person, with its action, from any page. */
export function NotifyBell() {
  const { needs } = useNotifications();
  const [open, setOpen] = useState(false);
  // A link in a row moves to its page; the panel closes with it.
  const box = useDismiss(open, useCallback(() => setOpen(false), []));
  const n = needs.length;
  return (
    <div ref={box} className="relative">
      <button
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
          <span className="absolute -top-0.5 -right-0.5 min-w-4 rounded-full bg-[var(--brand-amber)] px-1 text-center font-mono text-[10px] leading-4 font-semibold text-black">
            {n}
          </span>
        ) : null}
      </button>
      {open ? (
        <div role="dialog" aria-label="Waiting on you" className="bg-background absolute top-full right-0 z-50 mt-2 max-h-[70vh] w-[min(26rem,calc(100vw-2rem))] overflow-y-auto rounded-xl border shadow-lg">
          <p className="text-muted-foreground px-4 pt-3 pb-1 font-mono text-[10.5px] tracking-[0.12em] uppercase">Waiting on you</p>
          {n ? (
            <ul className="divide-y pb-1">
              {needs.map((x) => (
                <li key={x.id} className="flex items-start gap-3 px-4 py-2.5">
                  <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-[var(--brand-amber)]" />
                  <span className="min-w-0 flex-1">
                    <span className="block text-[13px] font-medium">{x.title}</span>
                    {x.impact ? <span className="text-muted-foreground block text-[12px]">{x.impact}</span> : null}
                  </span>
                  {x.act ? (
                    <a href={x.act.href} className="text-foreground shrink-0 text-[12px] underline-offset-2 hover:underline">
                      {x.act.label}
                    </a>
                  ) : null}
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-muted-foreground px-4 pt-1 pb-3 text-[13px]">Nothing waits on you.</p>
          )}
        </div>
      ) : null}
    </div>
  );
}

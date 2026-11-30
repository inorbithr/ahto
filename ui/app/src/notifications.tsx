// What waits on the person, for the top bar's menu (top-menu.tsx). The shape (one provider at the root,
// `count(page)` for rail badges, an amber count on the trigger and a panel that closes on a click away,
// Escape or a page change) is copied from eye (ui/app/src/notifications.tsx, 2026-11-23). eye's sources (asks, scouts,
// crawlers, settings) were left out; ahto's one source is the gateway itself. The Need shape is eye's
// (ui/app/src/needs-you.tsx), so the same list feeds the menu and the NeedsYou strip (needs-you.tsx).
import { createContext, type ReactNode, useContext } from "react";
import { allowedBy, getGateway, READ_ONLY, useLoad, type Gateway } from "./api.ts";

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

/** Everything that waits on the person, each with its action: the "Waiting on you" part of the top bar's
 *  menu (top-menu.tsx). `onAct` runs after a link in a row is followed, so the menu closes with it. */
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

// The top bar's menu: one button at the right end of the top bar, in both modes, that holds what used to
// sit there one by one (the gateway's state, the lake's "updated", the account or "Sign-in is off" and
// Help; Docs is the link beside it, DocsLink). The bell (what waits on the person, notifications.tsx) sits beside it, not inside it. The
// button carries the gateway's dot and a short amber ring when the lake moves, so nothing is lost by
// folding them in. Written for ahto on 2026-11-30 (atlas/prd/0005, chunk 2). The panel's position on a phone and on a desktop is the account
// menu's (views/signin.tsx); its rows are the repository menu's (MENU_ITEM in parts.tsx).
import { cn } from "@inorbithr/ui/frame/cn";
import { BookOpen, ChevronLeft, ChevronRight, KeyRound, LifeBuoy, Menu } from "lucide-react";
import { useCallback, useContext, useEffect, useRef, useState } from "react";
import { personName, roleOf } from "./identity.ts";
import { go, plainClick } from "./nav.ts";
import { ShellNav } from "./pages.tsx";
import { destinationName } from "./shell-nav.ts";
import { useNotifications } from "./notifications.tsx";
import { Avatar, MENU_ITEM, Pill, useDismiss } from "./parts.tsx";
import { useLakeMoved } from "./views/code.tsx";
import { AccountPanel, SignInOffPanel, useIdentity, useSignInOff } from "./views/signin.tsx";

/** Help is Settings › About and system. */
export const ABOUT = "#/settings?pane=about";
const DOCS = "/docs";

type View = "main" | "account" | "signin";

/** The Docs link of the top bar, on every page (#1213). A plain left click is handled by the page; any other opens
 *  /docs the browser's way. `inDocs` marks it as the page you are on. */
export function DocsLink({ inDocs }: { inDocs: boolean }) {
  return (
    <a
      href={DOCS}
      aria-current={inDocs ? "page" : undefined}
      aria-label="Docs"
      title="Docs: guides, reference, API"
      onClick={(e) => {
        if (!plainClick(e)) return;
        e.preventDefault();
        go(DOCS);
      }}
      className={cn(
        "text-muted-foreground hover:text-foreground hover:bg-accent focus-visible:ring-ring/50 inline-flex h-8 items-center gap-1.5 rounded-lg px-2 text-[13px] font-medium outline-none focus-visible:ring-[3px] sm:px-2.5",
        inDocs && "bg-muted text-foreground [&>svg]:text-[var(--brand-amber)]",
      )}
    >
      <BookOpen className="size-4" aria-hidden />
      <span className="max-sm:sr-only">Docs</span>
    </a>
  );
}

/** The top bar's menu. `helpHere` marks Help as the page you are on. */
export function TopMenu({ helpHere }: { helpHere: boolean }) {
  const { gateway } = useNotifications();
  const me = useIdentity();
  const off = useSignInOff();
  const moved = useLakeMoved();
  const [open, setOpen] = useState(false);
  const [view, setView] = useState<View>("main");
  const pages = useContext(ShellNav);
  const trigger = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const pagesNav = useRef<HTMLElement>(null);
  const close = useCallback(() => {
    setOpen(false);
    setView("main");
  }, []);
  const box = useDismiss(open, close);

  // Opening, and moving between views, puts the focus in the panel (on the first page where the list shows); Escape gives it back to the button.
  // Where the menu lists the pages (below sm) the focus goes to the first destination; elsewhere to the panel.
  useEffect(() => {
    if (!open) return;
    const first = view === "main" ? [...(pagesNav.current?.querySelectorAll("a") ?? [])].find((a) => a.offsetParent !== null) : undefined;
    (first ?? panel.current)?.focus();
  }, [open, view]);

  const up = !gateway.error && !!gateway.data;
  const down = !!gateway.error;
  const name = me ? personName(me.person) : "";
  const label = [me ? `Menu for ${name}` : "Menu", down ? "gateway down" : ""].filter(Boolean).join(", ");

  return (
    <div ref={box} className="relative">
      <span role="status" aria-live="polite" className="sr-only">
        {moved ? "The lake was updated" : ""}
      </span>
      <button
        ref={trigger}
        type="button"
        aria-label={label}
        title={me ? name : "Menu"}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => (open ? close() : setOpen(true))}
        className={cn(
          "focus-visible:ring-ring/50 relative grid size-8 place-items-center rounded-lg outline-none transition-colors focus-visible:ring-[3px] [&>svg]:size-4",
          open ? "bg-muted text-foreground" : "text-muted-foreground hover:bg-muted hover:text-foreground",
        )}
      >
        {me ? <Avatar name={name} size={22} /> : <Menu />}
        {moved ? (
          <span
            aria-hidden
            className="pointer-events-none absolute inset-0 rounded-lg ring-2 ring-[color-mix(in_oklab,var(--brand-amber)_70%,transparent)] motion-safe:animate-pulse"
          />
        ) : null}
        <span
          aria-hidden
          className={cn(
            "ring-background absolute right-0.5 bottom-0.5 size-2 rounded-full ring-2",
            up ? "bg-success" : down ? "bg-red-500" : "bg-muted-foreground/50",
          )}
        />
      </button>
      {open ? (
        <div
          ref={panel}
          tabIndex={-1}
          role="dialog"
          aria-label={view === "account" ? "Your account" : view === "signin" ? "Sign-in is off" : "Menu"}
          onKeyDown={(e) => {
            if (e.key !== "Escape") return;
            e.stopPropagation();
            close();
            trigger.current?.focus();
          }}
          className="bg-background z-50 max-h-[75vh] overflow-y-auto rounded-xl border shadow-lg outline-none max-sm:fixed max-sm:inset-x-4 max-sm:top-14 sm:absolute sm:top-full sm:right-0 sm:mt-2 sm:w-[22rem]"
        >
          {view === "main" ? (
            <>
              {/* The gateway in one row; a gateway that does not answer says why underneath. */}
              <section className="border-b px-4 py-2.5">
                <div className="flex items-center gap-2.5">
                  <span aria-hidden className={cn("size-2 shrink-0 rounded-full", up ? "bg-success" : down ? "bg-red-500" : "bg-muted-foreground/50")} />
                  <span className="flex-1 text-[13px] font-medium">{up ? "Gateway up" : down ? "Gateway down" : "Checking the gateway"}</span>
                  {moved ? (
                    <span
                      className="text-muted-foreground flex items-center gap-1.5 text-[11.5px]"
                      title={`The lake published manifest ${moved.seq}; branches and the repositories were read again`}
                    >
                      <span className="size-1.5 rounded-full bg-[var(--brand-amber)]" aria-hidden />
                      Lake updated {new Date(moved.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
                    </span>
                  ) : null}
                </div>
                {down ? (
                  <p className="text-muted-foreground mt-0.5 line-clamp-2 pl-[18px] text-[12px] break-words" title={gateway.error ?? ""}>
                    {gateway.error}
                  </p>
                ) : null}
              </section>

              {/* The icon rail's destinations, where the rail is not drawn (below sm): the same list the rail is. */}
              {pages ? (
                <nav ref={pagesNav} className="border-b p-2 sm:hidden" aria-label={pages.label}>
                  {pages.items.map((d) => (
                    <a
                      key={d.href + d.label}
                      href={d.href}
                      aria-label={destinationName(d)}
                      aria-current={d.active ? "page" : undefined}
                      onClick={close}
                      className={cn(MENU_ITEM, "gap-3 py-2 text-[13px]", d.active && "bg-muted", d.dim && "opacity-60")}
                    >
                      {d.icon}
                      <span className="flex-1">{d.label}</span>
                      {d.badge ? (
                        <span aria-hidden className="min-w-4 rounded-full bg-[var(--brand-amber)] px-1 text-center font-mono text-[10px] leading-4 font-semibold text-black">
                          {d.badge}
                        </span>
                      ) : null}
                    </a>
                  ))}
                </nav>
              ) : null}

              {me || off ? (
                <section className="border-b p-2">
                  {me ? (
                    <button type="button" className={cn(MENU_ITEM, "gap-3 py-2")} onClick={() => setView("account")}>
                      <Avatar name={name} size={28} />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-[13px] font-medium">{name}</span>
                        <span className="text-muted-foreground block text-[11.5px]">Sessions, passkeys and sign out</span>
                      </span>
                      {roleOf(me.person) ? <Pill tone="muted">{roleOf(me.person)}</Pill> : null}
                      <ChevronRight />
                    </button>
                  ) : off ? (
                    <button type="button" className={cn(MENU_ITEM, "py-2")} onClick={() => setView("signin")}>
                      <KeyRound />
                      <span className="min-w-0 flex-1">
                        <span className="block text-[13px]">Sign-in is off</span>
                        <span className="text-muted-foreground block text-[11.5px]">How to turn it on</span>
                      </span>
                      <ChevronRight />
                    </button>
                  ) : null}
                </section>
              ) : null}

              <nav className="p-2" aria-label="Docs and help">
                <a href={ABOUT} aria-current={helpHere ? "page" : undefined} onClick={close} className={cn(MENU_ITEM, "text-[13px]", helpHere && "bg-muted")}>
                  <LifeBuoy />
                  <span className="flex-1">Help</span>
                  <span className="text-muted-foreground text-[11.5px]">About and system</span>
                </a>
              </nav>
            </>
          ) : (
            <>
              <div className="border-b p-1.5">
                <button type="button" className={cn(MENU_ITEM, "w-auto")} onClick={() => setView("main")}>
                  <ChevronLeft />
                  Back
                </button>
              </div>
              {view === "account" && me ? <AccountPanel me={me} close={close} /> : null}
              {view === "signin" && off ? <SignInOffPanel remote={off.remote} close={close} /> : null}
            </>
          )}
        </div>
      ) : null}
    </div>
  );
}

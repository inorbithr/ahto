// The top bar's menu: one button at the right end of the top bar, in both modes, that holds what used to
// sit there one by one (the gateway's state, the lake's "updated", the bell, the account or "Sign-in is
// off", Docs and Help). The button carries the gateway's dot, the count of what waits on the person and a
// short amber ring when the lake moves, so nothing is lost by folding them in. Written for ahto on
// 2026-11-30 (atlas/prd/0005, chunk 2). The panel's position on a phone and on a desktop is the account
// menu's (views/signin.tsx); its rows are the repository menu's (MENU_ITEM in parts.tsx).
import { cn } from "@inorbithr/ui/frame/cn";
import { BookOpen, ChevronLeft, ChevronRight, KeyRound, LifeBuoy, Menu } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { personName, roleOf } from "./identity.ts";
import { go } from "./nav.ts";
import { NeedsList, useNotifications } from "./notifications.tsx";
import { Avatar, EYEBROW, MENU_ITEM, Pill, useDismiss } from "./parts.tsx";
import { useLakeMoved } from "./views/code.tsx";
import { AccountPanel, SignInOffPanel, useIdentity, useSignInOff } from "./views/signin.tsx";

/** Help is Settings › About and system. */
export const ABOUT = "#/settings?pane=about";
const DOCS = "/docs";

type View = "main" | "account" | "signin";

/** A plain left click, which the page handles itself; any other opens the link the browser's way. */
const plainClick = (e: React.MouseEvent) => e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;

/** The top bar's menu. `inDocs` and `helpHere` mark Docs or Help as the page you are on. */
export function TopMenu({ inDocs, helpHere }: { inDocs: boolean; helpHere: boolean }) {
  const { needs, gateway } = useNotifications();
  const me = useIdentity();
  const off = useSignInOff();
  const moved = useLakeMoved();
  const [open, setOpen] = useState(false);
  const [view, setView] = useState<View>("main");
  const trigger = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const close = useCallback(() => {
    setOpen(false);
    setView("main");
  }, []);
  const box = useDismiss(open, close);

  // Opening, and moving between views, puts the focus in the panel; Escape gives it back to the button.
  useEffect(() => {
    if (open) panel.current?.focus();
  }, [open, view]);

  const up = !gateway.error && !!gateway.data;
  const down = !!gateway.error;
  const n = needs.length;
  const name = me ? personName(me.person) : "";
  const label = [me ? `Menu for ${name}` : "Menu", n ? `${n} waiting on you` : "", down ? "gateway down" : ""].filter(Boolean).join(", ");

  return (
    <div ref={box} className="relative flex items-center gap-1.5">
      {down ? (
        // A gateway that does not answer is the one state worth seeing without opening the menu.
        <span
          title={gateway.error ?? ""}
          className="border-border text-muted-foreground flex h-7 items-center gap-1.5 rounded-full border px-2.5 font-mono text-[10.5px] tracking-[0.12em] uppercase"
        >
          <span className="size-1.5 rounded-full bg-red-500" aria-hidden />
          <span className="max-sm:sr-only">down</span>
        </span>
      ) : null}
      <span role="status" aria-live="polite" className="sr-only">
        {moved ? "The lake was updated" : ""}
      </span>
      <button
        ref={trigger}
        type="button"
        aria-label={label}
        title={n ? `${n} waiting on you` : me ? name : "Menu"}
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
        {n ? (
          <span
            aria-hidden
            className="absolute -top-1 -right-1 min-w-4 rounded-full bg-[var(--brand-amber)] px-1 text-center font-mono text-[10px] leading-4 font-semibold text-black"
          >
            {n}
          </span>
        ) : null}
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
              <section className="flex items-start gap-3 border-b px-4 py-3">
                <span
                  aria-hidden
                  className={cn("mt-1.5 size-2 shrink-0 rounded-full", up ? "bg-success" : down ? "bg-red-500" : "bg-muted-foreground/50")}
                />
                <span className="min-w-0 flex-1">
                  <span className="block text-[13px] font-medium">{up ? "Gateway up" : down ? "Gateway down" : "Checking the gateway"}</span>
                  <span className="text-muted-foreground line-clamp-2 block text-[12px] break-words" title={down ? (gateway.error ?? "") : undefined}>
                    {up ? "It answers on /api." : down ? gateway.error : "Waiting for its first answer."}
                  </span>
                  {moved ? (
                    <span
                      className="text-muted-foreground mt-1 flex items-center gap-1.5 text-[12px]"
                      title={`The lake published manifest ${moved.seq}; branches and the repositories were read again`}
                    >
                      <span className="size-1.5 rounded-full bg-[var(--brand-amber)]" aria-hidden />
                      Lake updated at {new Date(moved.at).toLocaleTimeString()}
                    </span>
                  ) : null}
                </span>
              </section>

              <section className="border-b pt-2">
                <p className={cn(EYEBROW, "px-4 pb-1")}>Waiting on you{n ? ` · ${n}` : ""}</p>
                <NeedsList needs={needs} onAct={close} />
              </section>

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
                <a
                  href={DOCS}
                  aria-current={inDocs ? "page" : undefined}
                  onClick={(e) => {
                    if (!plainClick(e)) return;
                    e.preventDefault();
                    close();
                    go(DOCS);
                  }}
                  className={cn(MENU_ITEM, "text-[13px]", inDocs && "bg-muted [&>svg]:text-[var(--brand-amber)]")}
                >
                  <BookOpen />
                  <span className="flex-1">Docs</span>
                  <span className="text-muted-foreground text-[11.5px]">Guides, reference, API</span>
                </a>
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

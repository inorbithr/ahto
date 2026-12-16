// Addresses outside the hash routes (atlas/prd/0003). The app's pages live in the hash (#/home); the docs live in
// the path (/docs, /docs/install, /docs/api/source/RunQuery), so a search engine, an agent and a shared link see
// a real address. The build writes each docs page as its own HTML file (src/seo.ts) and the server answers
// /docs/<slug> with it, /docs/api/* with the explorer's file and an unknown page with 404 (scripts/demo-server.sh,
// atlas/rfc/0025).
import { useEffect, useState } from "react";
import { isInviteHash } from "./identity.ts";

/** Whether a path is the docs': /docs and below, but not the Markdown and text files served next to them. */
export const isDocsPath = (path: string) => (path === "/docs" || path.startsWith("/docs/")) && !/\.(md|txt)$/.test(path);

/** Moves to `href` without loading the page again, as a link would. */
export function go(href: string) {
  if (href === location.pathname + location.search + location.hash) return;
  history.pushState(null, "", href);
  dispatchEvent(new PopStateEvent("popstate"));
}

/** A plain left click, which the page handles itself; any other opens the link the browser's way. */
export const plainClick = (e: { button: number; metaKey: boolean; ctrlKey: boolean; shiftKey: boolean; altKey: boolean }) => e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;

/** The address's path and hash, kept current on back, forward and `go`. */
export function useLocation() {
  const read = () => ({ path: location.pathname, hash: decodeURIComponent(location.hash.slice(1)) });
  const [at, setAt] = useState(read);
  useEffect(() => {
    const on = () => {
      if (!isInviteHash(location.hash)) setAt(read());
    };
    addEventListener("popstate", on);
    addEventListener("hashchange", on);
    return () => {
      removeEventListener("popstate", on);
      removeEventListener("hashchange", on);
    };
  }, []);
  return at;
}

/** A click on a link this page can follow itself: same site, a docs path, no modifier key, no new tab. */
export function ownLink(e: { target: EventTarget | null; button: number; metaKey: boolean; ctrlKey: boolean; shiftKey: boolean; altKey: boolean; defaultPrevented: boolean }) {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return null;
  const a = (e.target as HTMLElement | null)?.closest?.("a");
  if (!a || a.target || a.hasAttribute("download")) return null;
  const url = new URL(a.href, location.href);
  if (url.origin !== location.origin || !isDocsPath(url.pathname)) return null;
  return url.pathname + url.search + url.hash;
}

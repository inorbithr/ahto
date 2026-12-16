// The app entry point.
import { lazy, StrictMode, Suspense, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { ContextMenuHost } from "@inorbithr/ui/frame/context-menu";
import { App } from "./app.tsx";
import { NotificationsProvider, ServerBanner } from "./notifications.tsx";
import { IdentityGate } from "./views/signin.tsx";
import "./styles.css";
// index.html set the first theme; theme.ts follows the system when it switches, unless a theme was picked.
import "./theme.ts";
import { reloadForNewBuild } from "./new-build.ts";
import { WriteTokenPrompt } from "./write-token-ui.tsx";
import { isDocsPath, useLocation } from "./nav.ts";

// The docs (/docs, atlas/prd/0003) have their own code, loaded when first opened; they draw inside the app's
// own window, its top bar and rail (owner, 2026-11-26).
const DocsApp = lazy(() => import("./views/docs.tsx").then((m) => ({ default: m.DocsApp })));

/** An app page's address under /docs (/docs#/home): from a rail link or ⌥ key, the search, the bell, or such a
 *  link opened in a new tab. The app's address for it is /#/home. */
const stray = (path: string) => isDocsPath(path) && location.hash.startsWith("#/");
if (stray(location.pathname)) history.replaceState(null, "", "/" + location.hash);

/** The app at "/", with its pages in the hash; the docs under /docs, in the same window. One App for both, so
 *  moving between them keeps its state (the mode, the bell, the search). */
function Root() {
  const { path } = useLocation();
  const away = stray(path);
  useEffect(() => {
    if (!away) return;
    history.replaceState(null, "", "/" + location.hash);
    dispatchEvent(new PopStateEvent("popstate"));
  }, [away]);
  if (!isDocsPath(path) || away) return <App />;
  return (
    <App
      docs={
        <Suspense fallback={<div className="bg-background h-full" />}>
          <DocsApp />
        </Suspense>
      }
    />
  );
}

// A deploy replaces the build's files; a tab opened before it then fails to load a page's code.
// Vite says so with this event: load the new build instead of showing the page as broken.
window.addEventListener("vite:preloadError", (e) => {
  if (reloadForNewBuild()) e.preventDefault();
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    {/* Above the gate: the sign-in check is the first read to meet a gateway that is down. */}
    <ServerBanner />
    <IdentityGate>
      <NotificationsProvider>
        <Root />
        <WriteTokenPrompt />
      </NotificationsProvider>
    </IdentityGate>
    <ContextMenuHost />
  </StrictMode>,
);

// Copied from eye (ui/app/src/main.tsx, 2026-11-23).
import { lazy, StrictMode, Suspense } from "react";
import { createRoot } from "react-dom/client";
import { ContextMenuHost } from "@inorbithr/ui/frame/context-menu";
import { App } from "./app.tsx";
import { NotificationsProvider } from "./notifications.tsx";
import "./styles.css";
// index.html set the first theme; theme.ts follows the system when it switches, unless a theme was picked.
import "./theme.ts";
import { reloadForNewBuild } from "./new-build.ts";
import { isDocsPath, useLocation } from "./nav.ts";

// The docs (/docs, atlas/prd/0003) are their own page with their own code, loaded when first opened.
const DocsApp = lazy(() => import("./views/docs.tsx").then((m) => ({ default: m.DocsApp })));

/** The app at "/", with its pages in the hash; the docs under /docs. */
function Root() {
  const { path } = useLocation();
  if (!isDocsPath(path)) return <App />;
  return (
    <Suspense fallback={<div className="bg-background h-dvh" />}>
      <DocsApp />
    </Suspense>
  );
}

// A deploy replaces the build's files; a tab opened before it then fails to load a page's code.
// Vite says so with this event: load the new build instead of showing the page as broken.
window.addEventListener("vite:preloadError", (e) => {
  if (reloadForNewBuild()) e.preventDefault();
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <NotificationsProvider>
      <Root />
    </NotificationsProvider>
    <ContextMenuHost />
  </StrictMode>,
);

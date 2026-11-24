// Copied from eye (ui/app/src/main.tsx, 2026-11-23).
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { ContextMenuHost } from "@inorbithr/ui/frame/context-menu";
import { App } from "./app.tsx";
import { NotificationsProvider } from "./notifications.tsx";
import "./styles.css";
// index.html set the first theme; theme.ts follows the system when it switches, unless a theme was picked.
import "./theme.ts";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <NotificationsProvider>
      <App />
    </NotificationsProvider>
    <ContextMenuHost />
  </StrictMode>,
);

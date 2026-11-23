// Copied from eye (ui/app/src/main.tsx, 2026-11-23).
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { ContextMenuHost } from "@inorbithr/ui/frame/context-menu";
import { App } from "./app.tsx";
import { NotificationsProvider } from "./notifications.tsx";
import "./styles.css";

// index.html set the first theme; this follows the system when it switches.
matchMedia("(prefers-color-scheme: dark)").addEventListener("change", (e) => document.documentElement.classList.toggle("dark", e.matches));

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <NotificationsProvider>
      <App />
    </NotificationsProvider>
    <ContextMenuHost />
  </StrictMode>,
);

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { readFileSync } from "node:fs";
import { defineConfig } from "vite";

// Copied from eye (ui/app/vite.config.ts, 2026-11-23). The ahto gateway (`mise run dev`) listens on
// 127.0.0.1:8080 and has no /api prefix: REST owns "/". The dev server forwards /api to it with the
// prefix taken off, so /api/healthz reaches /healthz. WebSocket too (/api/ws reaches /ws).
const api = process.env.AHTO_API ?? "http://127.0.0.1:8080";
const port = Number(process.env.AHTO_UI_PORT ?? 8081);
// The About page shows the UI's own version and when it was built (src/env.d.ts declares them).
const pkg = JSON.parse(readFileSync(new URL("./package.json", import.meta.url), "utf8")) as { version?: string };

export default defineConfig({
  plugins: [react(), tailwindcss()],
  define: {
    __UI_VERSION__: JSON.stringify(pkg.version ?? "0.0.0"),
    __UI_BUILT_AT__: JSON.stringify(new Date().toISOString()),
  },
  build: { assetsInlineLimit: 0 },
  server: {
    host: "127.0.0.1",
    port,
    strictPort: true,
    proxy: {
      "/api": { target: api, changeOrigin: true, ws: true, rewrite: (path) => path.replace(/^\/api(?=\/|$)/, "") || "/" },
    },
  },
});

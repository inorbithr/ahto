// Stamped by vite.config.ts (define) when the UI is built or served; shown on the About page. The time is the commit's.
declare const __UI_VERSION__: string;
declare const __UI_BUILT_AT__: string;

// The docs pages, split from the README and docs/*.md by vite.config.ts (ahtoDocs).
declare module "virtual:ahto-docs" {
  export const pages: import("./docs-data.ts").DocPage[];
}

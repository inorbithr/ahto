// An example of fit "full": the app gives the page the whole frame (h-full) with no padding, for canvases
// and split views. Written for ahto on 2026-11-23 as a placeholder; eye's canvases use it.
import { EYEBROW } from "../parts.tsx";

export function FullPage() {
  return (
    <div className="grid h-full grid-rows-[auto_1fr]">
      <div className="flex items-center justify-between border-b px-4 py-2">
        <span className={EYEBROW}>Example › Full</span>
        <span className="text-muted-foreground text-[12px]">fit: "full"</span>
      </div>
      <div className="bg-muted/20 grid place-items-center [background-image:radial-gradient(var(--border)_1px,transparent_1px)] [background-size:16px_16px]">
        <p className="bg-background text-muted-foreground rounded-lg border px-4 py-3 text-[13px] shadow-xs">
          This page fills the frame edge to edge. A canvas or a split view goes here.
        </p>
      </div>
    </div>
  );
}

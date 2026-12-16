// The parts a windowed list shares (row-window.ts is the arithmetic): the filter box over it and the blank row that
// stands for the rows it leaves out. Held here so the probe and hit tables, the people table, the history and the
// folder listing do not each carry a copy.
import { useState } from "react";
import { Search } from "lucide-react";
import { cn } from "@inorbithr/ui/frame/cn";
import { useFrame } from "./frame.ts";
import { FIELD_LG } from "./views/lake.tsx";

/** What is typed in a list's filter box, and the text the list is filtered by. The box shows each key at once; the list
 *  (up to thousands of rows to refilter) follows once a frame, the last text winning. */
export function useTyped() {
  const [typed, setTyped] = useState("");
  const [applied, setApplied] = useState("");
  const frame = useFrame<string>(setApplied);
  return {
    typed,
    applied,
    set: (v: string) => {
      setTyped(v);
      frame.push(v);
    },
  };
}

/** The box over a windowed table: it narrows the rows to those with the text in them (the table's whole list, before it
 *  is windowed), says how many are left in a live region, and Escape clears it. The browser's find in page sees only the
 *  drawn rows; this is the way to search every one. */
export function FilterBox({ value, set, label, placeholder, count, className }: { value: string; set: (v: string) => void; label: string; placeholder: string; count: string; className?: string }) {
  return (
    <label className={cn("relative min-w-56 flex-1", className)}>
      <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2" />
      <input
        value={value}
        onChange={(e) => set(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape" && value) {
            e.preventDefault();
            set("");
          }
        }}
        placeholder={placeholder}
        aria-label={label}
        spellCheck={false}
        className={cn(FIELD_LG, "pl-8")}
      />
      <span aria-live="polite" className="text-muted-foreground absolute top-1/2 right-3 -translate-y-1/2 text-[12px] tabular-nums">
        {count}
      </span>
    </label>
  );
}

/** The rows a windowed table leaves out, as one blank row of their height. `cols` is the columns always shown:
 *  a span wider than the table adds a column to a fixed layout, so one hidden on a phone is not counted. */
export function Gap({ rows, px, cols }: { rows: number; px: number; cols: number }) {
  return rows > 0 ? (
    <tr aria-hidden="true" style={{ height: rows * px }}>
      <td colSpan={cols} className="p-0" />
    </tr>
  ) : null;
}

/** The rows a windowed <ol> or <ul> leaves out, as one blank item of their height. */
export function ListGap({ rows, px }: { rows: number; px: number }) {
  return rows > 0 ? <li aria-hidden="true" style={{ height: rows * px }} /> : null;
}

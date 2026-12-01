// The keys of a popover list (the agent picker): what a key press does, given the row that is lit and how
// many rows there are. Pure, so test/listbox.test.ts checks it without a page.

export type ListAction =
  | { kind: "move"; to: number }
  | { kind: "pick"; index: number }
  | { kind: "close"; refocus: boolean }
  | { kind: "none" };

/** Up and Down wrap, Home and End jump, Enter and Space pick the lit row, Esc closes and gives focus back to
 *  the button, Tab closes and lets focus go on. */
export function listKey(key: string, active: number, count: number): ListAction {
  if (count <= 0) return key === "Escape" ? { kind: "close", refocus: true } : key === "Tab" ? { kind: "close", refocus: false } : { kind: "none" };
  const at = active >= 0 && active < count ? active : -1;
  switch (key) {
    case "ArrowDown":
      return { kind: "move", to: at < 0 ? 0 : (at + 1) % count };
    case "ArrowUp":
      return { kind: "move", to: at < 0 ? count - 1 : (at - 1 + count) % count };
    case "Home":
      return { kind: "move", to: 0 };
    case "End":
      return { kind: "move", to: count - 1 };
    case "Enter":
    case " ":
      return at < 0 ? { kind: "none" } : { kind: "pick", index: at };
    case "Escape":
      return { kind: "close", refocus: true };
    case "Tab":
      return { kind: "close", refocus: false };
    default:
      return { kind: "none" };
  }
}

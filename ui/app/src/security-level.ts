// The safety level words. Split from security-data.ts (which reads the security protobuf) so charts.tsx, in the entry,
// does not pull that protobuf in (study 0073, follow-up 2026-12-14).
export type Level = "risk" | "watch" | "good" | "unchecked";
/** Worst first. */
export const LEVELS: readonly Level[] = ["risk", "watch", "good", "unchecked"];
export const LEVEL_TEXT: Record<Level, string> = { risk: "Needs attention", watch: "Needs attention", good: "Looks safe", unchecked: "Not checked yet" };

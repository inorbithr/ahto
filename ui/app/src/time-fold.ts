// The folded time panel on a phone: what its slim bar says, so a visitor never has a hidden filter.

import type { Scale } from "./workbench-data.ts";

/** The panel's title, as the time bar shows it: the same words in both places. */
export const timeTitle = (lens: string, file: boolean, scale: Scale): string =>
  lens === "city" ? "Rebuild the city at" : file ? "This file in time" : `Commits per ${scale}`;

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

/** What the folded bar adds to its title: the month the page is filtered to (`?month=`, UTC ms), such as
 *  `Nov 2026 selected`; empty when nothing is selected. */
export const timeNote = (month: number | null): string => {
  if (month === null) return "";
  const d = new Date(month);
  return `${MONTHS[d.getUTCMonth()]} ${d.getUTCFullYear()} selected`;
};

/** The fold button's name: `Show commits per month`, with the selection after a comma when there is one. */
export const timeButtonName = (open: boolean, title: string, note: string): string =>
  `${open ? "Hide" : "Show"} ${title.charAt(0).toLowerCase()}${title.slice(1)}${note ? `, ${note}` : ""}`;

// Developer mode, one switch for the whole app. Copied from eye (ui/app/src/devmode.ts, 2026-11-23),
// which copied it from the Mac app's devmode.ts. Off, the default, is Simple: a top bar with the
// everyday pages. On is the full Frame with the sidebar. Kept in this browser only.
import { useSyncExternalStore } from "react";

const KEY = "ahto.devmode";
const listeners = new Set<() => void>();
let on = false;
try {
  on = localStorage.getItem(KEY) === "1";
} catch {
  /* no storage: stays off */
}

export function setDevMode(next: boolean) {
  on = next;
  try {
    localStorage.setItem(KEY, next ? "1" : "0");
  } catch {
    /* no storage: holds for this tab only */
  }
  listeners.forEach((l) => l());
}

/**
 * Simple mode is parked (owner, 2026-11-23: "disable for now non developer mode without removing
 * it"). While this is false the app is always in Developer mode and the switches are hidden; set it
 * back to true to bring Simple mode and its switches back as they were.
 */
export const SIMPLE_MODE = false;

export const devModeOn = (): boolean => !SIMPLE_MODE || on;

export function onDevMode(l: () => void): () => void {
  listeners.add(l);
  return () => void listeners.delete(l);
}

export function useDevMode(): boolean {
  return useSyncExternalStore(onDevMode, devModeOn);
}

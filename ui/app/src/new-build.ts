// A deploy replaces the build's files. A tab opened before it then fails to load a page's code
// ("Failed to fetch dynamically imported module"). These helpers notice that and load the new build.

/** True when an error says this tab's build is gone: a deploy replaced the files it was loaded from. */
export const isStaleBuild = (err: Error) =>
  /dynamically imported module|Importing a module script failed|error loading dynamically imported/i.test(err.message);

const KEY = "ahto:new-build-reload";

/** Reloads the page to get the new build, at most once a minute, so a server that is really down does not
 *  reload forever. False when it did not reload (it did so a moment ago, or storage is blocked). */
export function reloadForNewBuild(
  store: Pick<Storage, "getItem" | "setItem"> = sessionStorage,
  now = Date.now(),
  reload: () => void = () => location.reload(),
): boolean {
  try {
    const last = Number(store.getItem(KEY) ?? 0);
    if (now - last < 60_000) return false;
    store.setItem(KEY, String(now));
  } catch {
    return false;
  }
  reload();
  return true;
}

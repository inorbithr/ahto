// A page's code loads when its route opens. If that import fails (offline, or a tab whose build was replaced),
// the error boundary's "Try again" must ask for the chunk again: React.lazy keeps a rejected promise for good,
// and so would a cache of import promises. So a rejection drops the cached promise and swaps in a fresh lazy.
import { createElement, lazy, type ComponentType } from "react";

/** `lazy()` that recovers: after the import rejects, the next render imports again. `started` is the caller's cache
 *  of import promises; the rejected entry is dropped from it. */
export function lazyPage<P extends object>(
  load: () => Promise<{ default: ComponentType<P> }>,
  forget: () => void = () => {},
): ComponentType<P> {
  const fresh = (): ComponentType<P> =>
    lazy(() =>
      load().catch((e) => {
        forget();
        Lazy = fresh();
        throw e;
      }),
    );
  let Lazy = fresh();
  return (props: P) => createElement(Lazy, props as P & React.JSX.IntrinsicAttributes);
}

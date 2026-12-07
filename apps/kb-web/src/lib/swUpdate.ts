// Keeps an installed copy of the app current without anyone clicking anything.
//
// The service worker skips waiting and claims its clients (src/sw.ts), so a new build takes over as
// soon as the browser has fetched it. This module does the two remaining jobs: (1) go and look for a
// new build regularly and whenever the app returns to the foreground (a browser alone only checks on
// navigation, and an installed PWA that stays open can go days without one), and (2) reload the page
// once when a new worker takes over, so the old JavaScript never keeps running against a new API.
// Kept free of browser globals so it can be tested.

/** How often an open app looks for a new build. */
export const UPDATE_CHECK_MS = 15 * 60_000;
/** A foreground check is skipped when one ran this recently. */
export const MIN_CHECK_GAP_MS = 60_000;
/** A second reload inside this window is ignored: a worker that keeps changing must not loop. */
export const RELOAD_GUARD_MS = 30_000;

const RELOAD_KEY = "kb-sw-reloaded-at";

export interface AutoUpdateEnv {
  registration: { update: () => Promise<unknown> };
  serviceWorker: EventTarget & { controller: unknown };
  document: EventTarget & { visibilityState: string };
  reload: () => void;
  now: () => number;
  storage: Pick<Storage, "getItem" | "setItem">;
  setInterval: (fn: () => void, ms: number) => unknown;
}

export function wireAutoUpdate(env: AutoUpdateEnv): void {
  // Without a controller this is the first install: nothing old is running, so nothing to replace.
  let hadController = env.serviceWorker.controller !== null;
  let lastCheck = env.now();

  const check = (): void => {
    lastCheck = env.now();
    // Offline or a transient failure: the next trigger tries again.
    env.registration.update().catch(() => undefined);
  };

  env.setInterval(check, UPDATE_CHECK_MS);

  env.document.addEventListener("visibilitychange", () => {
    if (env.document.visibilityState !== "visible") return;
    if (env.now() - lastCheck < MIN_CHECK_GAP_MS) return;
    check();
  });

  env.serviceWorker.addEventListener("controllerchange", () => {
    if (!hadController) {
      hadController = true;
      return;
    }
    const last = Number(env.storage.getItem(RELOAD_KEY) ?? "0");
    if (env.now() - last < RELOAD_GUARD_MS) return;
    env.storage.setItem(RELOAD_KEY, String(env.now()));
    env.reload();
  });
}

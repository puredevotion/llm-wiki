// PWA plumbing: service-worker registration (updates apply by themselves, see swUpdate.ts), cache
// clearing on sign-out, and the install prompt through the <pwa-install> web component
// (@khmyznikov/pwa-install), which is downloaded only when someone taps Install.
import type { PWAInstallElement } from "@khmyznikov/pwa-install";
import { useEffect, useSyncExternalStore } from "react";
import { CLEAR_API_CACHE, SKIP_WAITING } from "./swCache";
import { wireAutoUpdate } from "./swUpdate";

interface InstallPromptEvent extends Event {
  prompt: () => Promise<unknown>;
}

const listeners = new Set<() => void>();
let started = false;
let installed = false;
let updateReady = false;
let deferredPrompt: InstallPromptEvent | undefined;
let element: PWAInstallElement | undefined;
let building: Promise<PWAInstallElement> | undefined;
let updateSW: ((reload?: boolean) => Promise<void>) | undefined;

const notify = (): void => {
  for (const l of listeners) l();
};
const subscribe = (l: () => void): (() => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};

function runsStandalone(): boolean {
  const ios = (navigator as Navigator & { standalone?: boolean }).standalone === true;
  return ios || window.matchMedia("(display-mode: standalone)").matches;
}

const isInstallPrompt = (e: Event): e is InstallPromptEvent =>
  typeof Reflect.get(e, "prompt") === "function";

/** Called from main.tsx before the first render: beforeinstallprompt fires once and early. */
export function startPwa(): void {
  if (started || typeof window === "undefined") return;
  started = true;
  installed = runsStandalone();
  window.addEventListener("beforeinstallprompt", (event) => {
    event.preventDefault();
    if (isInstallPrompt(event)) {
      deferredPrompt = event;
      if (element !== undefined) element.externalPromptEvent = event;
    }
    notify();
  });
  window.addEventListener("appinstalled", () => {
    installed = true;
    notify();
  });
  if ("serviceWorker" in navigator && import.meta.env.PROD) {
    void import("virtual:pwa-register").then(({ registerSW }) => {
      updateSW = registerSW({
        immediate: true,
        onNeedRefresh() {
          // Normally the worker has already skipped waiting; this covers a browser that parked it.
          updateReady = true;
          notify();
          void updateSW?.(true);
        },
        onRegisteredSW(_url, registration) {
          if (registration === undefined) return;
          wireAutoUpdate({
            registration,
            serviceWorker: navigator.serviceWorker,
            document,
            reload: () => window.location.reload(),
            now: () => Date.now(),
            storage: window.sessionStorage,
            setInterval: (fn, ms) => window.setInterval(fn, ms),
          });
        },
      });
    });
  }
}

export function useUpdateReady(): boolean {
  return useSyncExternalStore(
    subscribe,
    () => updateReady,
    () => false,
  );
}

/** Applies the waiting worker and reloads once. */
export async function applyUpdate(): Promise<void> {
  await updateSW?.(true);
}

/** Drops cached API answers (sign-out): they belong to the principal that fetched them. */
export async function clearApiCache(): Promise<void> {
  if (!("serviceWorker" in navigator)) return;
  const registration = await navigator.serviceWorker.getRegistration();
  registration?.active?.postMessage({ type: CLEAR_API_CACHE });
}

/** Re-exported for the worker's message contract. */
export { SKIP_WAITING };

async function build(): Promise<PWAInstallElement> {
  const { PWAInstallElement: InstallElement } = await import("@khmyznikov/pwa-install");
  const el = document.createElement("pwa-install");
  if (!(el instanceof InstallElement)) throw new Error("<pwa-install> is not registered");
  el.setAttribute("manifest-url", `${import.meta.env.BASE_URL}manifest.webmanifest`);
  // The dialog opens from our Install button only, never on its own.
  el.setAttribute("manual-apple", "");
  el.setAttribute("manual-chrome", "");
  if (deferredPrompt !== undefined) el.externalPromptEvent = deferredPrompt;
  el.addEventListener("pwa-install-success-event", () => {
    installed = true;
    notify();
  });
  document.body.append(el);
  element = el;
  return el;
}

export function useInstalled(): boolean {
  const value = useSyncExternalStore(
    subscribe,
    () => installed,
    () => false,
  );
  useEffect(() => {
    // Warm the component so the tap opens it within the user gesture.
    if (!value && import.meta.env.PROD) {
      building ??= build();
      building.catch(() => {
        building = undefined;
      });
    }
  }, [value]);
  return value;
}

/** The tap on Install: the real prompt where the browser offers one, else the guided dialog. */
export async function showInstallDialog(): Promise<void> {
  building ??= build();
  const el = await building;
  if (el.isInstallAvailable) {
    await el.install();
    return;
  }
  el.showDialog(true);
}

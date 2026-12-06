// The stored theme preference. Dark is the default (dark-first); "system" follows the device. Storage
// may be blocked (private window), so every access is guarded and the default stands without it.
import { useSyncExternalStore } from "react";

export type ThemePref = "dark" | "light" | "system";
const KEY = "kb.theme";
const listeners = new Set<() => void>();

export function parseThemePref(raw: string | null): ThemePref {
  return raw === "light" || raw === "system" || raw === "dark" ? raw : "dark";
}

export function getThemePref(): ThemePref {
  try {
    return parseThemePref(localStorage.getItem(KEY));
  } catch {
    return "dark";
  }
}

export function setThemePref(pref: ThemePref): void {
  try {
    localStorage.setItem(KEY, pref);
  } catch {
    // Not persisted; the choice still applies for this session through the notify below.
    memory = pref;
  }
  for (const listener of listeners) listener();
}

let memory: ThemePref | undefined;
const read = (): ThemePref => memory ?? getThemePref();

/** The concrete theme for a preference and the device's colour scheme. */
export function resolveTheme(pref: ThemePref, deviceDark: boolean): "dark" | "light" {
  if (pref === "system") return deviceDark ? "dark" : "light";
  return pref;
}

export function useThemePref(): ThemePref {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    read,
    () => "dark",
  );
}

// The bearer token. In memory by default (gone on reload, never written anywhere); an explicit
// "remember on this device" opt-in persists it in localStorage. Revisit with passkeys later
// (ADR 0005). Storage may be blocked, so access is guarded.
import { useSyncExternalStore } from "react";

const KEY = "kb.token";

export interface AuthState {
  token: string | undefined;
  persisted: boolean;
}

export interface AuthStore {
  get: () => AuthState;
  set: (token: string, persist: boolean) => void;
  clear: () => void;
  subscribe: (listener: () => void) => () => void;
}

export function createAuthStore(
  storage: Pick<Storage, "getItem" | "setItem" | "removeItem"> | undefined,
): AuthStore {
  const listeners = new Set<() => void>();
  const read = (): string | undefined => {
    try {
      return storage?.getItem(KEY) ?? undefined;
    } catch {
      return undefined;
    }
  };
  const stored = read();
  let state: AuthState = { token: stored, persisted: stored !== undefined };
  const emit = (next: AuthState): void => {
    state = next;
    for (const l of listeners) l();
  };
  return {
    get: () => state,
    set(token, persist) {
      try {
        if (persist) storage?.setItem(KEY, token);
        else storage?.removeItem(KEY);
      } catch {
        // Blocked storage: the token still works for this session.
      }
      emit({ token, persisted: persist });
    },
    clear() {
      try {
        storage?.removeItem(KEY);
      } catch {
        // Nothing stored that we could remove.
      }
      emit({ token: undefined, persisted: false });
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

function browserStorage(): Storage | undefined {
  try {
    return window.localStorage;
  } catch {
    return undefined;
  }
}

export const authStore: AuthStore = createAuthStore(browserStorage());

export function useAuth(store: AuthStore = authStore): AuthState {
  return useSyncExternalStore(store.subscribe, store.get, store.get);
}

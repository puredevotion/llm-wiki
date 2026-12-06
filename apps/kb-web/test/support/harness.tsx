import { render } from "@testing-library/react";
import { App } from "../../src/App";
import { createApi } from "../../src/lib/api";
import { AppProvider } from "../../src/lib/app";
import { createAuthStore, type AuthStore } from "../../src/lib/auth";
import { createMockBackend, mockFetch, type MockBackend } from "../../src/mock/server";

export const NOW = new Date("2026-06-10T10:00:00Z");

export function memoryStorage(initial: Record<string, string> = {}): Storage {
  const map = new Map(Object.entries(initial));
  return {
    get length() {
      return map.size;
    },
    clear: () => map.clear(),
    getItem: (k) => map.get(k) ?? null,
    key: (i) => [...map.keys()][i] ?? null,
    removeItem: (k) => void map.delete(k),
    setItem: (k, v) => void map.set(k, v),
  };
}

export interface Harness {
  backend: MockBackend;
  store: AuthStore;
  api: ReturnType<typeof createApi>;
}

export function makeHarness(token: string | undefined): Harness {
  const backend = createMockBackend({ now: () => NOW });
  const store = createAuthStore(memoryStorage());
  if (token !== undefined) store.set(token, false);
  const api = createApi({
    baseUrl: "",
    getToken: () => store.get().token,
    fetch: mockFetch(backend),
    onUnauthorized: () => store.clear(),
  });
  return { backend, store, api };
}

/** Renders the whole app on a hash route, signed in with `token` (or at the token screen). */
export function renderApp(
  options: { token?: string | undefined; hash?: string } = {},
): Harness & ReturnType<typeof render> {
  const harness = makeHarness("token" in options ? options.token : "human-token");
  window.location.hash = options.hash ?? "#/";
  const view = render(
    <AppProvider api={harness.api} store={harness.store} mock now={() => NOW}>
      <App store={harness.store} />
    </AppProvider>,
  );
  return { ...harness, ...view };
}

// App-wide context: the API client (real or mock), the auth store and the principal kind. Tests and
// the e2e inject their own api; the app mounts AppProvider with defaults.
import { createContext, useContext, useEffect, useMemo, useState } from "react";
import { createApi, type Api, type Principal } from "./api";
import { authStore, useAuth, type AuthStore } from "./auth";
import { createMockBackend, mockFetch } from "../mock/server";
import { clearApiCache } from "./pwa";

interface AppValue {
  api: Api;
  principal: Principal | "loading";
  signOut: () => void;
  mock: boolean;
  /** The clock; injected so due-date buckets are deterministic in tests. */
  now: () => Date;
}

const AppContext = createContext<AppValue | undefined>(undefined);

export function useApp(): AppValue {
  const value = useContext(AppContext);
  if (value === undefined) throw new Error("useApp outside AppProvider");
  return value;
}

export const useApi = (): Api => useApp().api;

/** The real client over same-origin fetch, or the mock backend under VITE_API_MOCK=1. */
export function buildApi(store: AuthStore, mock: boolean): Api {
  const backend = mock ? createMockBackend() : undefined;
  return createApi({
    baseUrl: mock ? "" : (import.meta.env.VITE_API_BASE ?? ""),
    getToken: () => store.get().token,
    fetch: backend ? mockFetch(backend, 80) : (input, init) => fetch(input, init),
    onUnauthorized: () => {
      store.clear();
      void clearApiCache();
    },
  });
}

export function AppProvider({
  children,
  api,
  store = authStore,
  mock = import.meta.env.VITE_API_MOCK === "1",
  now = () => new Date(),
}: {
  children: React.ReactNode;
  api?: Api;
  store?: AuthStore;
  mock?: boolean;
  now?: () => Date;
}): React.JSX.Element {
  const client = useMemo(() => api ?? buildApi(store, mock), [api, store, mock]);
  const { token } = useAuth(store);
  const [principal, setPrincipal] = useState<Principal | "loading">("loading");

  // With no token (first start, or an in-memory token lost on reload) nothing cached may outlive
  // the principal that fetched it.
  useEffect(() => {
    if (token === undefined) void clearApiCache();
  }, [token]);

  useEffect(() => {
    if (token === undefined) return;
    let live = true;
    setPrincipal("loading");
    void client.principal().then((p) => {
      if (live) setPrincipal(p);
    });
    return () => {
      live = false;
    };
  }, [client, token]);

  const value = useMemo<AppValue>(
    () => ({
      api: client,
      principal,
      mock,
      now,
      signOut: () => {
        store.clear();
        void clearApiCache();
      },
    }),
    [client, principal, mock, store, now],
  );
  return <AppContext.Provider value={value}>{children}</AppContext.Provider>;
}

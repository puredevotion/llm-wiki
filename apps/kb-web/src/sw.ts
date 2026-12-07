// Service worker (Workbox, injectManifest): an app shell that survives a flaky LAN plus an offline
// read cache for the overview and the task list. The precache holds what the first screens need, so
// one visit is enough to open offline. Navigations go network-first with the precached shell as
// fallback, hashed assets are cache-first, GET /api/v1/overview and /api/v1/tasks are network-first
// with the last good answer used ONLY when the network request fails (no timeout: a slow answer is
// still the fresh one, an old copy must never win over a live backend), and every other API call is
// never cached.
//
// The cached answers belong to whoever was signed in: the page posts CLEAR_API_CACHE on sign-out.
/// <reference lib="webworker" />
import { clientsClaim } from "workbox-core";
import {
  cleanupOutdatedCaches,
  createHandlerBoundToURL,
  precacheAndRoute,
} from "workbox-precaching";
import { registerRoute } from "workbox-routing";
import { CacheFirst, NetworkFirst } from "workbox-strategies";
import {
  CLEAR_API_CACHE,
  SKIP_WAITING,
  isCacheableApiResponse,
  isCacheableAsset,
  isOfflineRead,
  leftToNetwork,
} from "./lib/swCache";

declare const self: ServiceWorkerGlobalScope;

const VERSION = "kb-web-v1";
const ASSETS = `${VERSION}-assets`;
const API_READ = `${VERSION}-api-read`;
const scopeURL = new URL(self.registration.scope);

// oxlint-disable-next-line no-underscore-dangle -- the name Workbox injects the precache list under.
precacheAndRoute(self.__WB_MANIFEST);
cleanupOutdatedCaches();
// A new build replaces the old one at once instead of waiting for every tab to close; the page
// reloads itself when it notices (src/lib/swUpdate.ts).
self.addEventListener("install", () => void self.skipWaiting());
clientsClaim();

self.addEventListener("message", (event) => {
  const data: unknown = event.data;
  if (typeof data !== "object" || data === null || !("type" in data)) return;
  if (data.type === SKIP_WAITING) void self.skipWaiting();
  if (data.type === CLEAR_API_CACHE) event.waitUntil(caches.delete(API_READ));
});

const shell = createHandlerBoundToURL("index.html");
registerRoute(
  ({ request, url }) =>
    request.mode === "navigate" && !leftToNetwork(url.pathname, scopeURL.pathname),
  async (options) => {
    try {
      return await fetch(options.request);
    } catch {
      return shell(options);
    }
  },
);

registerRoute(
  ({ url }) =>
    url.origin === scopeURL.origin && url.pathname.startsWith(`${scopeURL.pathname}assets/`),
  new CacheFirst({
    cacheName: ASSETS,
    plugins: [
      { cacheWillUpdate: async ({ response }) => (isCacheableAsset(response) ? response : null) },
    ],
  }),
);

registerRoute(
  ({ request, url }) =>
    url.origin === scopeURL.origin &&
    isOfflineRead(request.method, url.pathname, scopeURL.pathname, request.headers),
  new NetworkFirst({
    cacheName: API_READ,
    plugins: [
      {
        cacheWillUpdate: async ({ response }) =>
          isCacheableApiResponse(response) ? response : null,
      },
    ],
  }),
);

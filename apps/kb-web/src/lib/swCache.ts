// The service worker's (src/sw.ts) caching rules, kept apart from the worker so they can be tested
// without one. Only the two read endpoints the app must show offline are cached; every other API
// call (writes, approvals, audit, activity) always goes to the network, because a stale approval
// list is worse than an error.

/** Content types a hashed build asset can legitimately have. */
const ASSET_TYPES =
  /^(text\/javascript|application\/javascript|text\/css|application\/wasm|font\/|image\/|application\/json)/;

/**
 * Whether a response for /assets/* may be cached. A static host's SPA fallback answers a chunk that
 * no longer exists (a tab older than the deploy) with 200 and index.html; caching that would serve
 * HTML as JavaScript for that URL forever.
 */
export function isCacheableAsset(response: Pick<Response, "status" | "headers">): boolean {
  if (response.status !== 200) return false;
  return ASSET_TYPES.test((response.headers.get("Content-Type") ?? "").toLowerCase());
}

/** Request header marking a sign-in token check (see api.ts); never served from the cache. */
export const VERIFY_HEADER = "X-KB-Verify";

/** Paths (under the scope) whose GET responses are kept for offline reading. */
export const OFFLINE_READ_PATHS: readonly string[] = ["api/v1/overview", "api/v1/tasks"];

/** Whether a request is an offline-readable API read: a GET of overview or the tasks list. */
export function isOfflineRead(
  method: string,
  pathname: string,
  scopePath: string,
  headers?: Pick<Headers, "has">,
): boolean {
  if (method.toUpperCase() !== "GET" || !pathname.startsWith(scopePath)) return false;
  // A sign-in token check must reach the backend: the cache is keyed by URL, not by token.
  if (headers?.has(VERIFY_HEADER) === true) return false;
  return OFFLINE_READ_PATHS.includes(pathname.slice(scopePath.length));
}

/** Whether a navigation must be left to the network: the API and health routes under the scope. */
export function leftToNetwork(pathname: string, scopePath: string): boolean {
  if (!pathname.startsWith(scopePath)) return false;
  const rest = pathname.slice(scopePath.length);
  return rest.startsWith("api/") || rest === "healthz";
}

/** Only a successful JSON answer is worth keeping; an error page must not replace good data. */
export function isCacheableApiResponse(response: Pick<Response, "status" | "headers">): boolean {
  return (
    response.status === 200 &&
    (response.headers.get("Content-Type") ?? "").toLowerCase().includes("application/json")
  );
}

export const CLEAR_API_CACHE = "CLEAR_API_CACHE";
export const SKIP_WAITING = "SKIP_WAITING";

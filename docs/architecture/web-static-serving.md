# Serving the web UI (apps/kb-web)

Status: plan. Nothing here changes the Go backend or the homelab; it records how the built
`apps/kb-web/dist` is meant to be served so the backend and deployment streams can implement it.

## Constraints

- The UI is a static bundle (hash router, no server rewrites needed) that calls `/api/v1/*` with a
  bearer token. It must be same-origin with the API so no CORS surface exists (ADR 0005).
- The service worker needs a secure context and a stable scope: serve everything under one origin,
  `https://kb.home.arpa/`, at the root path (`base: "/"`, the default). A sub-path works too: build
  with `KB_WEB_BASE=/ui/` and the manifest, scope and worker follow the base.
- `index.html`, `sw.js` and `manifest.webmanifest` must never be cached for long by the server
  (`Cache-Control: no-cache`), otherwise a new release cannot reach installed apps. `assets/*` are
  content-hashed and can be `public, max-age=31536000, immutable`.
- `/api/v1/*` and `/healthz` stay with the backend. The worker leaves them to the network and only
  keeps `GET /api/v1/overview` and `GET /api/v1/tasks` for offline reading.

## Option A: the backend binary serves the bundle (recommended first)

`kbase-server` embeds `dist/` with `embed.FS` and serves it for every path that is not `/api/`,
`/mcp`, `/oauth`, `/.well-known` or `/healthz`, with `index.html` as the fallback (not needed for
routing, but it makes `/` and unknown paths behave).

- One container, one origin, no extra route in Traefik: the existing `kb.home.arpa` router already
  points at the backend.
- The Docker build gains a Node stage: `pnpm install --frozen-lockfile && pnpm build` in
  `apps/kb-web`, then `COPY --from=web /src/apps/kb-web/dist` into the Go build stage before
  `go build`. The image stays a single binary plus the graph library.
- Headers: set `no-cache` on `/`, `/index.html`, `/sw.js`, `/manifest.webmanifest`; immutable on
  `/assets/`. Add a CSP `default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:;
  connect-src 'self'; worker-src 'self'; frame-ancestors 'none'` (Tamagui injects style tags, hence
  `unsafe-inline` for styles only).
- Cost: UI-only changes rebuild and redeploy the backend image.

## Option B: a separate static image behind Traefik

A small `caddy:2-alpine` (or `nginx:alpine`) image copies `dist/` and serves it; Traefik routes
`Host(kb.home.arpa)` with `PathPrefix(/api) || PathPrefix(/mcp) || PathPrefix(/oauth) ||
PathPrefix(/.well-known) || Path(/healthz)` to the backend (higher priority) and everything else to
the static container. Same origin, so still no CORS.

```caddyfile
:80 {
  root * /srv
  encode zstd gzip
  @shell path / /index.html /sw.js /manifest.webmanifest
  header @shell Cache-Control "no-cache"
  header /assets/* Cache-Control "public, max-age=31536000, immutable"
  header Content-Security-Policy "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; worker-src 'self'; frame-ancestors 'none'"
  file_server
}
```

- UI releases are independent of the backend; the cost is one more container and router rule.
- Worth it once the UI changes much faster than the backend, or if the homelab prefers keeping the
  Go image free of a Node build stage.

## Recommendation

Start with Option A (single artifact, nothing to route, matches "served same-origin by the backend
binary" in ADR 0005). Move to Option B only if release cadence demands it; the bundle and the
cache-header rules are identical, so the switch is a deployment change, not a code change.

## Auth and deployment notes

- The token is typed on first use and kept in memory; "Remember on this device" stores it in the
  browser's `localStorage` (opt-in). Signing out clears it and tells the service worker to drop the
  cached overview and task list, which belong to whoever fetched them.
- Create a dedicated human agent for the UI (`kind=human`) with `kb.tasks:*`, `kb.projects:*`,
  `kb.activity:read`, `kb.identity:read`, `admin.approvals:decide` and audit read grants;
  `admin.agents:manage` is not required. Approving needs a human principal and the backend refuses
  self-approval regardless of the UI.
- The UI probes `GET /api/v1/agents` (human-only) to learn whether the principal is human, because
  the shared contract has no `whoami`. A `GET /api/v1/me` returning `{id, name, kind, grants}`
  would replace that probe; until then only the human-only 403 ("human principal required") means
  "machine" (decisions disabled); any other failure, including a capability 403, is "unknown" and
  decisions stay enabled because the backend enforces them.
- The sign-in token check sends `X-KB-Verify: 1`, which the service worker never answers from its
  cache; the API cache is also cleared on a 401 and whenever the app starts without a token.
- Build variables are compile-time only (`VITE_API_MOCK`, `VITE_API_BASE`); there are no secrets in
  the bundle. Leave `VITE_API_BASE` empty for same-origin.

## Local development

- `pnpm dev:mock` runs the whole UI on in-browser fixtures, no backend needed.
- `pnpm dev` proxies `/api` and `/healthz` to `KB_BACKEND_URL` (default `http://127.0.0.1:8080`).

# kb-web

The Phase 1.5 web UI and PWA from ADR 0005: overview, tasks (list and GTD board), projects, people,
approvals and an activity feed over the backend's `/api/v1/*` REST API.

This app is `apps/kb-web`, not `apps/web`: `apps/web` already holds the older shadcn/Tailwind
knowledge-graph client (npm, TanStack Router) and is untouched. Fold the two together, or retire
`apps/web`, as a separate decision.

Stack (the same versions as the sibling proef PWA): React 19, Vite 8, TypeScript 7, Tamagui 3.0.15 on
react-native-web, vite-plugin-pwa with Workbox, `@khmyznikov/pwa-install`, zod 4,
`@use-gesture/react`, Vitest with Testing Library, Playwright, oxlint and oxfmt. pnpm, own root
(`pnpm-workspace.yaml`), because the repository has no JS workspace.

## Commands

```sh
pnpm install
pnpm dev:mock       # whole UI on in-browser fixtures (VITE_API_MOCK=1), no backend
pnpm dev            # proxies /api to KB_BACKEND_URL (default http://127.0.0.1:8080)
pnpm typecheck      # app, vite/playwright config, service worker
pnpm lint           # oxlint --deny-warnings
pnpm format:check
pnpm test           # vitest with coverage thresholds (90% lines/statements)
pnpm build          # dist/ (also builds the service worker)
pnpm test:e2e       # Playwright against a mock-mode production build (pnpm exec playwright install chromium once)
pnpm render:icons   # public/favicon.svg -> public/icons/*.png
```

## Layout

- `src/lib/schemas.ts` zod schemas of the shared REST contract; `src/lib/api.ts` the client.
- `src/mock/` the in-memory contract implementation used by `VITE_API_MOCK=1`, tests and e2e. A mock
  token starting with `agent-` is a machine principal, any other is human.
- `src/lib/tasks.ts` pure move/filter/geometry logic shared by the board and the list.
- `src/ui/` Tamagui config, palette (single source of every colour), theme, kit, shell, global CSS.
- `src/screens/` one file per screen; `src/sw.ts` + `src/lib/swCache.ts` the service worker.
- `test/unit` Vitest, `test/e2e` Playwright.

## Design notes

- Dark first (deep ink, electric cyan primary, violet secondary, amber warning, restrained green
  success), plus a light theme. `test/unit/theme-contrast.unit.test.ts` computes WCAG ratios for the
  token pairs in `palette.ts` (4.5:1 text, 3:1 non-text) for both themes. The 1px `hairline` card edge
  is decorative; controls use the 3:1 `border` token.
- Motion is decoration only and disabled under `prefers-reduced-motion`.
- Board moves have three equivalent inputs: drag the handle (`@use-gesture/react`), the per-card
  "Move to" menu, and Alt+Arrow keys on a focused card. All go through one optimistic move with
  rollback on error.
- Auth: token in memory by default, opt-in persistence, checked against `GET /overview` before use.
  Approve/Deny are enabled only for a human principal (the backend enforces it regardless).
- Offline: the service worker precaches the shell and keeps the last `GET /api/v1/overview` and
  `GET /api/v1/tasks`; everything else is network only. Sign-out clears that cache.

Serving the built `dist/`: see `docs/architecture/web-static-serving.md`.

## Known gaps

- The Go `Actor` and `Team` structs have no JSON tags, so they serialise as PascalCase today. The
  schemas accept either spelling; tagging them snake_case in the backend is still the right fix.
- No team membership or task detail/edit screens yet; offline write queueing is out of scope (ADR).
- Board drag with an active filter inserts relative to the full column, not the filtered view.

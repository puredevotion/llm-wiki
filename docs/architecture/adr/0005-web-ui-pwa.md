# ADR 0005: Web interface and PWA (Phase 1.5)

## Status

Proposed. Sits between Phase 1 (agent safety) and Phase 2 (scheduler).

## Context

Today the knowledge base is reachable only through MCP (Claude Code `/kb`).
The owner wants a human-facing overview: projects, people and tasks, with
both a list view and GTD columns, usable as an installable PWA on phone and
desktop. Phase 1 adds an approval queue and audit log that also need a human
surface (approve or deny an agent's outbound email or WhatsApp message).

## Decision

Build `apps/web`, a React PWA that talks to the backend over REST
(`/api/v1/*`, bearer-protected), served same-origin by the backend binary or
as a separate static deployment behind Traefik on `kb.home.arpa`.

### Stack (same libraries as proef / druif)

Reuse the proef PWA stack so components, tooling and habits carry over:

- React 19, Vite 8, TypeScript 7, pnpm workspace
- Tamagui 3 (`@tamagui/core`, `tamagui`, `@tamagui/vite-plugin`) on
  `react-native-web`
- `vite-plugin-pwa` + workbox, `@khmyznikov/pwa-install`
- zod 4 for API response validation
- Vitest + Testing Library + Playwright; oxlint/oxfmt
- Shared UI primitives are copied/extracted from `proef/apps/pwa/src/ui`
  first; extracting a shared package is a later decision, not a blocker.

### Visual direction

Modern, futuristic: dark-first, deep ink background, a cool neon accent
(electric cyan primary, violet secondary, amber for warnings, a restrained
success green), soft glass surfaces, thin 1px luminous borders, large type
scale, tabular numerals, subtle motion respecting `prefers-reduced-motion`.
Tokens live in one Tamagui config (`src/ui/config.ts`) with light and dark
themes. Contrast must meet WCAG AA in both. This is deliberately distinct
from the proef/druif palette.

### Screens

1. **Overview**: counts and what needs attention (pending approvals, overdue
   and due-today tasks, inbox).
2. **Tasks**: list view and GTD board, switchable, same data.
   GTD columns: Inbox, Next, Waiting, Someday, Done. Drag between columns
   (`@use-gesture/react`), keyboard accessible alternative. Filters by
   project, person, context and due date.
3. **Projects**: list and detail (tasks, people, timeline events, notes).
4. **People**: actors and teams, detail with related tasks, events and notes.
5. **Approvals and audit** (from Phase 1): approve or deny pending agent
   actions, browse the audit log.
6. **Search**: backed by `kb.search` / `/api/v1/search`.

### Data model additions (backend)

Tasks and projects do not exist as first-class entities yet (timeline events
have `kind=task` but no status). Phase 1.5 adds:

- `project` (id, name, status active|paused|done, description, metadata)
- `task` (id, title, notes, status inbox|next|waiting|someday|done,
  project_id?, assignee_actor_id?, waiting_on_actor_id?, context?,
  due_at?, scheduled_at?, completed_at?, position for ordering)
- relations to actors, teams and events reuse the graph store.
- REST CRUD under `/api/v1/projects` and `/api/v1/tasks`, and matching MCP
  tools (`kb.manage_project`, `kb.manage_task`) under the Phase 1 policy and
  audit middleware so agents and the UI share one write path.

### Auth

The UI authenticates as a Phase 1 agent identity with its own token
(a `human-ui` agent with admin grants), entered once and kept in the device
keychain-equivalent (not localStorage for the long term; start with an
in-memory token plus an opt-in persisted one, revisit with passkeys later).
No anonymous access. Same-origin deployment avoids CORS.

### Offline

Read-through cache of the last overview for offline viewing. Writes while
offline are queued and replayed (the backend already has a sync-operations
log). Full offline editing is out of scope for 1.5.

## Delivery order

1. Backend: project and task entities, REST + MCP tools, tests.
2. Web scaffold: Tamagui theme, shell, auth, install prompt, CI.
3. Tasks (list, then GTD board), Projects, People.
4. Approvals and audit screens once Phase 1 lands.
5. Deployment: image build in the homelab workflow, route on `kb.home.arpa`.

## Consequences

- One more build target (Node toolchain) in CI.
- Task and project schemas become public API; migrations must be additive.
- The UI is a client of the policy engine, not a bypass: it holds a normal
  agent token and its actions are audited.
